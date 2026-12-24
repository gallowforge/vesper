package snapshot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The tests in this file pin the edges a mutation run found unpinned: the
// exact point at which a figure becomes a warning, and the wording of what the
// page then says. docs/mutation-testing.md has the run.

// finalized is the healthy server with one change, finalized.
func finalized(change func(*Snapshot)) *Snapshot {
	s := healthy()
	change(s)
	Finalize(s, now)
	return s
}

func items(s *Snapshot) []string {
	out := []string{}
	for _, a := range s.Status.Attention {
		out = append(out, a.Level+": "+a.Title)
	}
	return out
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got  %q\n want %q", what, got, want)
	}
}

func TestMemoryAtItsLimits(t *testing.T) {
	cases := []struct {
		total, avail int64
		level        string
		want         []string
	}{
		{2000, 99, Crit, []string{"crit: Only 5% memory available"}},
		{2000, 100, Warn, []string{"warn: Only 5% memory available"}},
		{2000, 199, Warn, []string{"warn: Only 10% memory available"}},
		{2000, 200, OK, nil},
		{0, 0, OK, nil},
	}
	for _, c := range cases {
		s := finalized(func(s *Snapshot) { s.Host.MemTotal, s.Host.MemAvail = c.total, c.avail })
		if s.Host.Level != c.level {
			t.Errorf("%d of %d available: host level %s, want %s", c.avail, c.total, s.Host.Level, c.level)
		}
		same(t, "memory", items(s), c.want)
	}
}

func TestDisksAtTheirLimits(t *testing.T) {
	cases := []struct {
		size, used int64
		level      string
		want       []string
	}{
		{2000, 1900, Crit, []string{"crit: / is 95% full"}},
		{2000, 1899, Warn, []string{"warn: / is 95% full"}},
		{2000, 1800, Warn, []string{"warn: / is 90% full"}},
		{2000, 1799, OK, nil},
		{0, 5, OK, nil},
		{-1, 5, OK, nil},
	}
	for _, c := range cases {
		s := finalized(func(s *Snapshot) { s.Host.Disks = []Disk{{Mount: "/", Size: c.size, Used: c.used}} })
		if s.Host.Level != c.level {
			t.Errorf("%d of %d used: host level %s, want %s", c.used, c.size, s.Host.Level, c.level)
		}
		same(t, "disk", items(s), c.want)
	}
}

func TestThrottling(t *testing.T) {
	cases := map[string][]string{
		"0x0":     nil,
		"0x10":    nil,
		"junk":    nil,
		"0x50000": {"warn: Throttled earlier this boot"},
		"0x10000": {"warn: Throttled earlier this boot"},
		"0x50005": {"crit: Throttled right now"},
		"0x1":     {"crit: Throttled right now"},
	}
	for v, want := range cases {
		s := finalized(func(s *Snapshot) { s.Host.Throttled = &v })
		same(t, v, items(s), want)
		if len(want) == 1 && want[0][:4] == "warn" {
			a := s.Status.Attention[0]
			if s.Host.Level != Warn || a.Detail != "get_throttled="+v+": check the power supply and cable." || a.Ref != "power" || a.Area != "host" {
				t.Errorf("%s: %+v, host %s", v, a, s.Host.Level)
			}
		}
	}
}

func TestServiceRunbooks(t *testing.T) {
	s := finalized(func(s *Snapshot) {
		s.Services = append(s.Services, Service{ID: "vault", Title: "Second", State: "up", Runbook: "its-own"},
			Service{ID: "plain", Title: "Plain", State: "up"})
		s.Runbooks = append(s.Runbooks, Runbook{ID: "any-service", Match: []string{"services"}})
	})
	if s.Services[0].Runbook != "dns" || s.Services[2].Runbook != "its-own" || s.Services[3].Runbook != "any-service" {
		t.Errorf("a service keeps the runbook it names, and otherwise gets the first that matches: %q %q %q",
			s.Services[0].Runbook, s.Services[2].Runbook, s.Services[3].Runbook)
	}
}

func TestBackupsOffOnlyWhenNothingIsThere(t *testing.T) {
	fresh := BackupSet{Name: "a", MaxAgeH: 48, LastOK: tp(now.Add(-time.Hour))}
	cases := []struct {
		name string
		b    Backups
		want string
	}{
		{"off, nothing there", Backups{Off: true}, Off},
		{"nothing there, not off", Backups{}, OK},
		{"off, but a run is there", Backups{Off: true, Runs: []Run{{Result: "success"}}}, OK},
		{"off, but a set is there", Backups{Off: true, Sets: []BackupSet{fresh}}, OK},
		{"a run and no sets", Backups{Runs: []Run{{Result: "success"}}}, OK},
		{"a set and no runs", Backups{Sets: []BackupSet{fresh}}, OK},
	}
	for _, c := range cases {
		s := finalized(func(s *Snapshot) { s.Backups = c.b })
		if s.Backups.Level != c.want {
			t.Errorf("%s: level %s, want %s", c.name, s.Backups.Level, c.want)
		}
	}
}

func TestBackupSetsAtTheirLimits(t *testing.T) {
	s := finalized(func(s *Snapshot) {
		s.Backups.Bytes = 7
		s.Backups.Sets = []BackupSet{
			{Name: "at-limit", MaxAgeH: 48, LastOK: tp(now.Add(-48 * time.Hour)), Bytes: 10},
			{Name: "no-limit", MaxAgeH: 0, LastOK: tp(now.Add(-720 * time.Hour)), Bytes: 32},
			{Name: "past", MaxAgeH: 48, LastOK: tp(now.Add(-48*time.Hour - time.Second)), Bytes: 100},
			{Name: "never", MaxAgeH: 48, Bytes: 1000},
		}
	})
	if s.Backups.Bytes != 1142 {
		t.Errorf("the newest archive of every set, summed: %d", s.Backups.Bytes)
	}
	type row struct{ level, detail string }
	want := []row{
		{OK, "verified 2d ago"},
		{OK, "verified 30d ago"},
		{Crit, "stale: verified 2d ago, limit 48h"},
		{Crit, "never verified"},
	}
	for i, w := range want {
		if b := s.Backups.Sets[i]; (row{b.Level, b.Detail}) != w {
			t.Errorf("%s: %s %q, want %s %q", b.Name, b.Level, b.Detail, w.level, w.detail)
		}
	}
	same(t, "backups", items(s), []string{"crit: Backup set past is stale", "crit: Backup set never is never verified"})
	if s.Backups.Level != Crit || s.Status.Attention[0].Runbook != "restore" || s.Status.Attention[0].Ref != "past" {
		t.Errorf("level %s, first item %+v", s.Backups.Level, s.Status.Attention[0])
	}
}

func TestDrillAtItsLimits(t *testing.T) {
	day := 24 * time.Hour
	cases := []struct {
		name  string
		d     Drill
		level string
		want  []string
	}{
		{"no unit, no runs", Drill{}, Off, nil},
		{"a unit, no runs", Drill{Unit: "d.service"}, Unknown, nil},
		{"runs with no unit named are still read", Drill{Runs: []DrillRun{{End: now, Passed: 2, Failed: 1}}}, Crit,
			[]string{"crit: Restore drill: 1 of 3 sets failed"}},
		{"a failed run that failed no set", Drill{Unit: "d.service", Runs: []DrillRun{{End: now, Passed: 4, Result: "failed"}}}, Crit,
			[]string{"crit: Restore drill: 0 of 4 sets failed"}},
		{"exactly eight days ago", Drill{Unit: "d.service", Runs: []DrillRun{{End: now.Add(-8 * day), Passed: 2}}}, OK, nil},
		{"a second more", Drill{Unit: "d.service", Runs: []DrillRun{{End: now.Add(-8*day - time.Second), Passed: 2}}}, Warn,
			[]string{"warn: No restore drill for 8d"}},
	}
	for _, c := range cases {
		s := finalized(func(s *Snapshot) { s.Drill = c.d })
		if s.Drill.Level != c.level {
			t.Errorf("%s: level %s, want %s", c.name, s.Drill.Level, c.level)
		}
		same(t, c.name, items(s), c.want)
	}
	s := finalized(func(s *Snapshot) {
		s.Drill.Runs = []DrillRun{{End: now, Passed: 1, Failed: 1, Results: []DrillResult{{Set: "a", OK: true, Detail: "fine"}, {Set: "b", Detail: "differs"}, {Set: "c", Detail: "later"}}}}
	})
	if a := s.Status.Attention[0]; a.Detail != "b: differs" || a.Area != "drill" || a.Ref != "last" {
		t.Errorf("the first set that failed is the detail: %+v", a)
	}
}

func TestAlertsOffRunbooksAndDelivery(t *testing.T) {
	info := Incident{Key: "report", State: "info", Prio: "low"}
	for _, c := range []struct {
		name string
		a    Alerts
		want string
	}{
		{"nothing, not off", Alerts{}, OK},
		{"off, nothing", Alerts{Off: true}, Off},
		{"off, but there is a history", Alerts{Off: true, Incidents: []Incident{info}}, OK},
	} {
		if s := finalized(func(s *Snapshot) { s.Alerts = c.a }); s.Alerts.Level != c.want {
			t.Errorf("%s: level %s, want %s", c.name, s.Alerts.Level, c.want)
		}
	}

	s := finalized(func(s *Snapshot) {
		s.Runbooks = []Runbook{{ID: "net", Match: []string{"health-dns"}}, {ID: "any-alert", Match: []string{"alerts"}}}
		s.Alerts.Incidents = []Incident{
			{Key: "health-dns", State: "resolved", Opened: now.Add(-24 * time.Hour), Failed: 2},
			{Key: "other", State: "resolved", Opened: now.Add(-time.Hour), Failed: 1},
			{Key: "health-dns", State: "resolved", Opened: now.Add(-24*time.Hour - time.Second), Failed: 5, Runbook: "its-own"},
		}
	})
	in := s.Alerts.Incidents
	if in[0].Runbook != "net" || in[1].Runbook != "any-alert" || in[2].Runbook != "its-own" {
		t.Errorf("runbooks: %q %q %q", in[0].Runbook, in[1].Runbook, in[2].Runbook)
	}
	same(t, "delivery", items(s), []string{"warn: Alerts may not reach your phone"})
	if a := s.Status.Attention[0]; a.Detail != "3 pushes failed to send in the last 24 hours." || s.Alerts.Level != Warn || a.Runbook != "any-alert" {
		t.Errorf("failures of the last 24 hours, the one exactly 24 hours old included: %+v", a)
	}
	s = finalized(func(s *Snapshot) {
		s.Alerts.Incidents = []Incident{{Key: "k", State: "resolved", Opened: now, Failed: 1}}
	})
	if a := s.Status.Attention[0]; a.Detail != "1 push failed to send in the last 24 hours." {
		t.Errorf("one failure: %+v", a)
	}
}

func TestTimers(t *testing.T) {
	s := finalized(func(s *Snapshot) {
		s.Timers = []Timer{
			{Unit: "a.timer", Activates: "a.service", Enabled: "disabled"},
			{Unit: "b.timer", Activates: "b.service", Enabled: "disabled", Highlight: true},
			{Unit: "c.timer", Activates: "c.service", Enabled: "static", Highlight: true},
			{Unit: "d.timer", Activates: "d.service", Highlight: true},
			{Unit: "e.timer", Activates: "e.service", Enabled: "enabled", Result: "failed"},
			{Unit: "f.timer", Activates: "f.service", Enabled: "enabled", Result: "failed", Highlight: true},
			{Unit: "g.timer", Activates: "g.service", Enabled: "enabled", Highlight: true},
		}
	})
	var levels []string
	for _, tm := range s.Timers {
		levels = append(levels, tm.Level)
	}
	same(t, "levels", levels, []string{OK, Warn, OK, OK, Warn, Warn, OK})
	same(t, "timers", items(s), []string{"warn: b.timer is disabled", "warn: f.service failed on its last run"})
}

func TestDrift(t *testing.T) {
	files := []DriftFile{{Path: "a", State: "differs"}, {Path: "b", State: "missing"}, {Path: "c", State: "mode"}, {Path: "d", State: "owner"}, {Path: "e", State: "differs"}}
	cases := []struct {
		name   string
		d      Drift
		level  string
		title  string
		detail string
	}{
		{"clean", Drift{Result: "clean"}, OK, "", ""},
		{"clean, with uncommitted work", Drift{Result: "clean", Uncommitted: 1}, Info, "", ""},
		{"off", Drift{Result: "off"}, Off, "", ""},
		{"two files and a timer", Drift{Result: "drift", Files: files[:2], Disabled: []string{"x.timer"}}, Warn,
			"Config drift: 3 files differ from the repo", "a (differs), b (missing), x.timer (disabled)"},
		{"one file", Drift{Result: "drift", Files: files[:1]}, Warn, "Config drift: 1 file differs from the repo", "a (differs)"},
		{"three files", Drift{Result: "drift", Files: files[:3]}, Warn, "Config drift: 3 files differ from the repo", "a (differs), b (missing), c (mode)"},
		{"five files and a timer", Drift{Result: "drift", Files: files, Disabled: []string{"x.timer"}}, Warn,
			"Config drift: 6 files differ from the repo", "a (differs), b (missing), c (mode), and 2 more, x.timer (disabled)"},
	}
	for _, c := range cases {
		s := finalized(func(s *Snapshot) { s.Drift = c.d })
		if s.Drift.Level != c.level {
			t.Errorf("%s: level %s, want %s", c.name, s.Drift.Level, c.level)
		}
		if c.title == "" {
			same(t, c.name, items(s), nil)
			continue
		}
		if a := s.Status.Attention; len(a) != 1 || a[0].Title != c.title || a[0].Detail != c.detail {
			t.Errorf("%s: %+v", c.name, a)
		}
	}
	if filesDiffer(1) != "1 file differs" || filesDiffer(2) != "2 files differ" || filesDiffer(0) != "0 files differ" || FilesDiffer(1) != "1 file differs" {
		t.Error("filesDiffer")
	}
}

func TestHeartbeatAndHealthAtTheirLimits(t *testing.T) {
	s := finalized(func(s *Snapshot) {
		s.Heartbeat.Last = tp(now.Add(-30 * time.Minute))
		s.Health.Last = tp(now.Add(-29 * time.Hour))
	})
	if s.Heartbeat.Level != OK || s.Health.Level != OK || len(s.Status.Attention) != 0 {
		t.Errorf("exactly at the limit is not late: %s %s %v", s.Heartbeat.Level, s.Health.Level, items(s))
	}
	s = finalized(func(s *Snapshot) {
		s.Heartbeat.Last = tp(now.Add(-30*time.Minute - time.Second))
		s.Health.Last = tp(now.Add(-29*time.Hour - time.Second))
	})
	if s.Heartbeat.Level != Warn || s.Health.Level != Warn {
		t.Errorf("a second past the limit: %s %s", s.Heartbeat.Level, s.Health.Level)
	}
	same(t, "late", items(s), []string{"warn: No heartbeat for 30m", "warn: The daily health check has not run for 29h"})

	for _, c := range []struct {
		name string
		h    Health
		want string
	}{
		{"nothing set up", Health{}, Off},
		{"a run and no unit named", Health{Last: tp(now)}, OK},
		{"a unit that has run, no categories", Health{Unit: "h.service", Last: tp(now)}, OK},
		{"a unit that has not run", Health{Unit: "h.service"}, Unknown},
		{"categories alone", Health{Categories: []HealthCategory{{Name: "dns"}}}, OK},
		{"an open category", Health{Unit: "h.service", Last: tp(now), Categories: []HealthCategory{{Name: "dns", Open: true, Prio: "high"}, {Name: "tls", Prio: "urgent"}}}, Crit},
		{"an open category of low priority", Health{Unit: "h.service", Last: tp(now), Categories: []HealthCategory{{Name: "dns", Open: true, Prio: "low"}}}, Info},
	} {
		if s := finalized(func(s *Snapshot) { s.Health = c.h }); s.Health.Level != c.want {
			t.Errorf("%s: level %s, want %s", c.name, s.Health.Level, c.want)
		}
	}
}

// Items of the same level stay in the order the page lists its areas.
func TestAttentionKeepsItsOrderWithinALevel(t *testing.T) {
	s := finalized(func(s *Snapshot) {
		s.Host.MemTotal, s.Host.MemAvail = 2000, 150
		s.Host.Disks = []Disk{{Mount: "/", Size: 100, Used: 99}, {Mount: "/srv", Size: 100, Used: 98}}
		s.Services[0].State = "down"
		s.Backups.Sets[0].LastOK = nil
		s.Heartbeat.OK = false
		s.Timers[0].Result = "failed"
	})
	same(t, "order", items(s), []string{
		"crit: / is 99% full", "crit: /srv is 98% full", "crit: Vaultwarden is down", "crit: Backup set vault is never verified",
		"crit: Heartbeat withheld", "warn: Only 8% memory available", "warn: homelab-backup.service failed on its last run",
	})
	if s.Status.Headline != "7 things need you." || s.Status.Level != Crit {
		t.Errorf("status: %+v", s.Status)
	}
}

// An alert is folded into a service's item only when it names that service.
func TestAlertsFoldOnlyIntoTheServiceTheyName(t *testing.T) {
	s := finalized(func(s *Snapshot) {
		s.Services = []Service{
			{ID: "vault", Title: "Vaultwarden", State: "down"},
			{ID: "dns", Title: "AdGuard", State: "up"},
			{ID: "nameless", State: "degraded"},
		}
		s.Alerts.Incidents = []Incident{
			{Key: "dns-slow", Title: "AdGuard is slow", Prio: "default", State: "open", Opened: now.Add(-2 * time.Hour)},
			{Key: "disk", Title: "Disk almost full", Prio: "low", State: "open", Opened: now.Add(-3 * time.Hour)},
			{Key: "vault-down", Title: "VAULTWARDEN is not answering", Prio: "high", State: "open", Opened: now.Add(-4 * time.Hour)},
		}
	})
	same(t, "items", items(s), []string{"crit: Vaultwarden is down", "warn:  is degraded", "warn: AdGuard is slow"})
	a := s.Status.Attention
	if a[0].Evidence != "VAULTWARDEN is not answering, open since 4h ago" || a[1].Evidence != "" || a[2].Evidence != "" {
		t.Errorf("evidence: %q %q %q", a[0].Evidence, a[1].Evidence, a[2].Evidence)
	}
	if a[2].Detail != "Open since 2h ago" || a[2].Ref != "dns-slow" || a[2].Area != "alerts" {
		t.Errorf("an alert of its own: %+v", a[2])
	}
	if len(s.Alerts.Open) != 3 || s.Alerts.Level != Crit {
		t.Errorf("open alerts: %d, level %s", len(s.Alerts.Open), s.Alerts.Level)
	}
	if foldInto(nil, s.Services, "anything") != -1 || foldInto(a, s.Services, "nothing named") != -1 || foldInto(a, s.Services, "vaultwarden") != 0 {
		t.Error("foldInto")
	}
}

func TestBlindSpotsNameWhatCannotBeSeen(t *testing.T) {
	unknown := func(n int) []Service {
		var out []Service
		for _, name := range []string{"A", "B", "C", "D", "E"}[:n] {
			out = append(out, Service{ID: name, Title: name, State: "unknown"})
		}
		return out
	}
	for n, want := range map[int][2]string{
		1: {"Vesper can't confirm 1 service", "1 service can't be confirmed: A."},
		3: {"Vesper can't confirm 3 services", "3 services can't be confirmed: A, B, C."},
		5: {"Vesper can't confirm 5 services", "5 services can't be confirmed: A, B, C and 2 more."},
	} {
		s := finalized(func(s *Snapshot) { s.Services = unknown(n) })
		b := s.Status.Blind
		if len(b) != 1 || b[0].Title != want[0] || b[0].Detail != want[1] || b[0].Ref != "unknown" || b[0].Level != Unknown || b[0].Area != "services" {
			t.Errorf("%d unknown: %+v", n, b)
		}
		if s.Status.Level != Unknown || s.Status.Headline != want[0]+"." {
			t.Errorf("%d unknown: status %+v", n, s.Status)
		}
	}

	// A source that fails names the spot; the sentence about the services stays.
	s := finalized(func(s *Snapshot) {
		s.Services = unknown(2)
		s.Sources = []Source{
			{Name: "services", Error: "systemctl: exit status 1\nmore"},
			{Name: "host", Error: "open /proc/docker: no such file"},
			{Name: "timers", OK: true, Error: "ignored"},
		}
	})
	want := []Attention{
		{Level: Unknown, Area: "services", Ref: "source-services", Title: "Vesper can't read the service states",
			Detail: "2 services can't be confirmed: A, B.", Evidence: "systemctl: exit status 1"},
		{Level: Unknown, Area: "host", Ref: "source-host", Title: "Vesper can't read the host",
			Detail: "Temperature, memory and disks can't be confirmed.", Evidence: "open /proc/docker: no such file"},
	}
	if !reflect.DeepEqual(s.Status.Blind, want) {
		t.Errorf("got  %+v\nwant %+v", s.Status.Blind, want)
	}
	if s.Status.Headline != "Vesper can't see 2 things." {
		t.Errorf("headline: %q", s.Status.Headline)
	}

	// The drift source and the drift result say the same thing once.
	s = finalized(func(s *Snapshot) {
		s.Drift = Drift{Result: "unknown"}
		s.Sources = []Source{{Name: "drift", Error: "git: not a repository"}}
	})
	want = []Attention{{Level: Unknown, Area: "drift", Ref: "source-drift", Title: "Vesper can't check for config drift",
		Detail: "The live files can't be compared with the repo.", Evidence: "git: not a repository"}}
	if !reflect.DeepEqual(s.Status.Blind, want) {
		t.Errorf("got  %+v\nwant %+v", s.Status.Blind, want)
	}
	s = finalized(func(s *Snapshot) {
		s.Drift = Drift{Result: "unknown", Error: "MANIFEST: unreadable\nline two"}
		s.Sources = []Source{{Name: "drift", Error: "git: not a repository"}}
	})
	if b := s.Status.Blind; len(b) != 1 || b[0].Evidence != "MANIFEST: unreadable" || b[0].Ref != "source-drift" {
		t.Errorf("the later evidence is kept: %+v", b)
	}

	// A source Vesper has no sentence for is named as it is, and what a later
	// check says about its area is added to it.
	s = finalized(func(s *Snapshot) {
		s.Drill = Drill{Unit: "d.service"}
		s.Sources = []Source{{Name: "drill", Error: "no journal"}}
	})
	want = []Attention{{Level: Unknown, Area: "drill", Ref: "source-drill", Title: "Vesper can't read drill",
		Detail: "The drill runs weekly; until one has run, no backup has been proven restorable.", Evidence: "no journal"}}
	if !reflect.DeepEqual(s.Status.Blind, want) {
		t.Errorf("got  %+v\nwant %+v", s.Status.Blind, want)
	}
}

func TestSentence(t *testing.T) {
	for in, want := range map[string]string{
		"":              "",
		"  ":            "",
		"Done.":         "Done.",
		"Why?":          "Why?",
		"Now!":          "Now!",
		"Vault is down": "Vault is down.",
		" padded ":      "padded.",
	} {
		if got := sentence(in); got != want {
			t.Errorf("sentence(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAgoAtItsSteps(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-5 * time.Second:                "0s",
		0:                               "0s",
		59 * time.Second:                "59s",
		time.Minute:                     "1m",
		59*time.Minute + 59*time.Second: "59m",
		time.Hour:                       "1h",
		47*time.Hour + 59*time.Minute:   "47h",
		48 * time.Hour:                  "2d",
		71 * time.Hour:                  "2d",
		72 * time.Hour:                  "3d",
	} {
		if got := Ago(d); got != want {
			t.Errorf("Ago(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestWorstAndTheDayLine(t *testing.T) {
	if Worst() != OK || Worst(Off) != OK || Worst(OK, Off) != OK || Worst(Off, OK, "") != OK {
		t.Error("off, like nothing at all, never raises a level")
	}
	if Worst(Info, Warn, Info) != Warn || Worst(Unknown, Info) != Unknown || Worst(Warn, Crit, Unknown) != Crit {
		t.Error("the worst of several")
	}
	if DaySlot != 5*time.Minute || DaySlot*DaySlots != 24*time.Hour {
		t.Errorf("the day line covers 24 hours: %v of %d", DaySlot, DaySlots)
	}
}

// An error from a write names the snapshot and the reason. It never names the
// temporary file, whose name is new on every call: the collector logs an
// error only when it changes, and would otherwise log one on every tick.
func TestWriteErrorsNameTheSnapshot(t *testing.T) {
	dir := t.TempDir()
	inTheWay := filepath.Join(dir, "state.json")
	if err := os.MkdirAll(filepath.Join(inTheWay, "kept"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		err := WriteBytes(inTheWay, []byte("{}"))
		if err == nil || err.Error() != inTheWay+": file exists" || !errors.Is(err, fs.ErrExist) {
			t.Errorf("a folder where the snapshot goes: %v", err)
		}
	}
	absent := filepath.Join(dir, "absent", "state.json")
	err := Write(absent, &Snapshot{Schema: Schema})
	if err == nil || err.Error() != absent+": no such file or directory" || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no folder to write in: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".state-*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
	good := filepath.Join(dir, "good.json")
	if err := WriteBytes(good, []byte("{}")); err != nil {
		t.Errorf("a write that works: %v", err)
	}
	if info, err := os.Stat(good); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("the snapshot is readable by the web process: %v %v", info, err)
	}
}

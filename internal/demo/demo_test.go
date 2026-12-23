package demo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gallowforge/vesper/internal/snapshot"
)

var clockAt = time.Date(2026, 3, 10, 7, 42, 0, 0, time.UTC)

func TestScenarios(t *testing.T) {
	for scen, want := range map[string]string{Calm: snapshot.OK, Attention: snapshot.Warn, Incident: snapshot.Crit, Blind: snapshot.Unknown} {
		s := (&Generator{Scenario: scen}).Snapshot(clockAt)
		if s.Status.Level != want {
			t.Errorf("%s: level %s, want %s (%+v)", scen, s.Status.Level, want, s.Status.Attention)
		}
		if s.Schema != snapshot.Schema || !s.Demo || len(s.Services) == 0 || len(s.Backups.Sets) != 10 || len(s.Timers) < 10 {
			t.Errorf("%s: incomplete snapshot", scen)
		}
	}
}

// The incident's alert names the service that is down, so it is one problem.
func TestIncidentFoldsItsAlert(t *testing.T) {
	s := (&Generator{Scenario: Incident}).Snapshot(clockAt)
	for _, a := range s.Status.Attention {
		if a.Area == "alerts" && strings.Contains(a.Title, "Immich") {
			t.Fatalf("the monitor's alert should fold into the service: %+v", s.Status.Attention)
		}
	}
	if s.Status.Attention[0].Ref != "immich" || s.Status.Attention[0].Evidence == "" {
		t.Fatalf("first item %+v", s.Status.Attention[0])
	}
}

func TestDeterministic(t *testing.T) {
	a, _ := json.Marshal((&Generator{Scenario: Attention}).Snapshot(clockAt))
	b, _ := json.Marshal((&Generator{Scenario: Attention}).Snapshot(clockAt))
	if string(a) != string(b) {
		t.Fatal("the same clock must give the same snapshot")
	}
}

func TestTimersAreInTheFuture(t *testing.T) {
	for _, tm := range (&Generator{}).Snapshot(clockAt).Timers {
		if tm.Next == nil || !tm.Next.After(clockAt) || tm.Last == nil || tm.Last.After(clockAt) {
			t.Errorf("%s: last %v next %v around %v", tm.Unit, tm.Last, tm.Next, clockAt)
		}
	}
}

// The demo ships in a public repo: nothing in it may look like a real address,
// account or secret.
func TestDemoDataIsObviouslyFake(t *testing.T) {
	b, _ := json.Marshal((&Generator{Scenario: Incident}).Snapshot(clockAt))
	s := string(b)
	for _, re := range []string{`192\.168\.(?:[02-9]|\d{2,})\.`, `\b100\.(?:6[5-9]|[7-9]\d|1[01]\d|12[0-7])\.`, `@[a-z0-9-]+\.(com|net|org)`} {
		if m := regexp.MustCompile(re).FindString(s); m != "" {
			t.Errorf("demo data contains %q", m)
		}
	}
	if !strings.Contains(s, "example-tailnet.ts.net") {
		t.Error("service links should use the placeholder tailnet")
	}
}

func TestWriteRunbooks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rb")
	if err := WriteRunbooks(dir); err != nil {
		t.Fatal(err)
	}
	for _, rb := range Runbooks() {
		if _, err := os.Stat(filepath.Join(dir, rb.ID+".md")); err != nil {
			t.Errorf("%s: %v", rb.ID, err)
		}
	}
}

// The day line covers 24 hours and tells the same story as the alerts.
func TestDayLine(t *testing.T) {
	day := func(scen, id string) string {
		for _, sv := range (&Generator{Scenario: scen}).Snapshot(clockAt).Services {
			if sv.ID == id {
				return sv.Day
			}
		}
		t.Fatalf("%s: no service %s", scen, id)
		return ""
	}
	calm := day(Calm, "immich")
	// 06:39 to 06:43 straddles a slot boundary, so the blip marks two slots
	if len(calm) != snapshot.DaySlots || strings.Count(calm, "x") != 2 || calm[len(calm)-1] != 'u' {
		t.Errorf("calm: one blip an hour ago and up now, got %q", calm[len(calm)-20:])
	}
	if inc := day(Incident, "immich"); inc[len(inc)-1] != 'x' {
		t.Errorf("incident: down now, got %q", inc[len(inc)-5:])
	}
	if b := day(Blind, "nextcloud"); b[len(b)-1] != '?' {
		t.Errorf("blind: a container is unknown now, got %q", b[len(b)-5:])
	}
	if b := day(Blind, "tailscale"); strings.Contains(b, "?") {
		t.Errorf("blind: a systemd unit is still seen, got %q", b[len(b)-5:])
	}
}

func TestRunbookBody(t *testing.T) {
	for _, rb := range Runbooks() {
		body, ok := RunbookBody(rb.ID)
		if !ok || len(body) != rb.Bytes {
			t.Errorf("RunbookBody(%q) = %d bytes, %v; the snapshot lists %d", rb.ID, len(body), ok, rb.Bytes)
		}
	}
	if _, ok := RunbookBody("no-such-runbook"); ok {
		t.Error("RunbookBody found a runbook that does not exist")
	}
}

// The demo machine is a present-day x86-64 home server, and no part of it
// describes one board or one person's host: the first thing a visitor sees
// must be a machine like their own.
func TestDemoMachineIsAGenericHomeServer(t *testing.T) {
	for _, scen := range []string{Calm, Attention, Incident, Blind} {
		s := (&Generator{Scenario: scen}).Snapshot(clockAt)
		h := s.Host
		if s.Title != "homelab" || h.CPUs < 16 || h.MemTotal < 32<<30 || !strings.HasSuffix(h.Kernel, "-amd64") {
			t.Errorf("%s: %q, %d threads, %d bytes, kernel %q", scen, s.Title, h.CPUs, h.MemTotal, h.Kernel)
		}
		if h.TempC == nil || h.TempLimitC == nil || h.Throttled != nil || len(h.Sensors) == 0 || len(h.Disks) < 2 || h.Disks[0].FS == "" {
			t.Errorf("%s: sensors, limit and disks of a server, and no board firmware flags: %+v", scen, h)
		}
		if len(s.Services) != 18 {
			t.Errorf("%s: %d services", scen, len(s.Services))
		}
		b, _ := json.Marshal(s)
		for _, rb := range Runbooks() {
			body, _ := RunbookBody(rb.ID)
			b = append(b, rb.Title+body...)
		}
		for _, word := range []string{"raspberry", "rpi", "vcgencmd", "/home/", "bookworm"} {
			if strings.Contains(strings.ToLower(string(b)), word) {
				t.Errorf("%s: the demo says %q", scen, word)
			}
		}
		if regexp.MustCompile(`\bPi\b`).Match(b) {
			t.Errorf("%s: the demo names a Pi", scen)
		}
	}
	// calm really is calm on this machine: nothing hot, nothing full
	if s := (&Generator{Scenario: Calm}).Snapshot(clockAt); s.Host.Level != snapshot.OK || s.Status.Headline != "Nothing needs you." {
		t.Errorf("calm: %s %q", s.Host.Level, s.Status.Headline)
	}
}

// Every link in the demo goes to the placeholder host, and a service with
// nothing to open (a resolver, a database, a broker) has no link at all.
func TestDemoLinks(t *testing.T) {
	for _, sv := range (&Generator{}).Snapshot(clockAt).Services {
		switch {
		case sv.URL == "":
			if sv.Probe != nil && strings.HasPrefix(sv.Probe.Target, "https://") {
				t.Errorf("%s answers HTTPS and has no link", sv.ID)
			}
		case !strings.HasPrefix(sv.URL, "https://homelab.example-tailnet.ts.net"):
			t.Errorf("%s links to %s", sv.ID, sv.URL)
		}
		if p := sv.Probe; p != nil && !strings.HasPrefix(p.Target, "https://") && (p.Code != 0 || p.CertDays != nil) {
			t.Errorf("%s: a %s probe has no HTTP status or certificate", sv.ID, p.Target)
		}
	}
}

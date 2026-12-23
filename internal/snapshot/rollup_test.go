package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 3, 10, 7, 42, 0, 0, time.UTC)

func tp(t time.Time) *time.Time { return &t }

func healthy() *Snapshot {
	temp := 52.0
	thr := "0x0"
	return &Snapshot{
		Schema: Schema, Generated: now, Title: "homelab",
		Host:     Host{MemTotal: 8e9, MemAvail: 3e9, TempC: &temp, Throttled: &thr, Disks: []Disk{{Mount: "/", Size: 100, Used: 40}}},
		Services: []Service{{ID: "vault", Title: "Vaultwarden", State: "up"}, {ID: "old-job", Title: "old-job", State: "off"}},
		Backups: Backups{Sets: []BackupSet{{Name: "vault", MaxAgeH: 48, LastOK: tp(now.Add(-3 * time.Hour)), Bytes: 10}},
			Runs: []Run{{Result: "success"}}},
		Drill:     Drill{Unit: "drill.service", Runs: []DrillRun{{End: now.Add(-48 * time.Hour), Passed: 9}}},
		Alerts:    Alerts{Incidents: []Incident{{Key: "operator-report", State: "info", Prio: "low"}}},
		Timers:    []Timer{{Unit: "homelab-backup.timer", Activates: "homelab-backup.service", Result: "success", Enabled: "enabled", Highlight: true}},
		Drift:     Drift{Result: "clean"},
		Heartbeat: Heartbeat{Unit: "hb.service", Last: tp(now.Add(-2 * time.Minute)), OK: true},
		Health:    Health{Unit: "health.service", Last: tp(now.Add(-time.Hour)), Categories: []HealthCategory{{Name: "dns"}}},
		Runbooks:  []Runbook{{ID: "restore", Match: []string{"backups", "backup-*"}}, {ID: "dns", Match: []string{"vault"}}},
	}
}

func TestHealthyIsAllNormal(t *testing.T) {
	s := healthy()
	Finalize(s, now)
	if s.Status.Level != OK || s.Status.Headline != "Nothing needs you." || len(s.Status.Attention) != 0 || len(s.Status.Blind) != 0 {
		t.Fatalf("status %+v", s.Status)
	}
	if s.Services[1].Level != Off {
		t.Fatal("a stopped one-off job is off, not a problem")
	}
	if s.Backups.Bytes != 10 || s.Backups.Sets[0].Detail != "verified 3h ago" {
		t.Fatalf("backups %+v", s.Backups)
	}
}

func TestProblemsAreRankedAndLinked(t *testing.T) {
	s := healthy()
	s.Services[0].State = "down"
	s.Services[0].Detail = "unhealthy · 3 failed checks"
	s.Backups.Sets[0].LastOK = tp(now.Add(-50 * time.Hour))
	s.Drift = Drift{Result: "drift", Files: []DriftFile{{Path: "/etc/fail2ban/jail.local", State: "differs"}}}
	s.Alerts.Incidents = append(s.Alerts.Incidents, Incident{Key: "health-dns", Title: "Homelab: dns needs attention", Prio: "low", State: "open", Opened: now})
	Finalize(s, now)
	if s.Status.Level != Crit {
		t.Fatalf("level %s", s.Status.Level)
	}
	if got := len(s.Status.Attention); got != 3 {
		t.Fatalf("down service + stale backup + drift = 3 (a low alert is info), got %d: %+v", got, s.Status.Attention)
	}
	if s.Status.Attention[0].Level != Crit || s.Status.Attention[2].Level != Warn {
		t.Fatalf("worst first: %+v", s.Status.Attention)
	}
	if s.Status.Headline != "3 things need you." {
		t.Fatalf("headline %q", s.Status.Headline)
	}
	for _, a := range s.Status.Attention {
		switch a.Area {
		case "services":
			if a.Runbook != "dns" {
				t.Errorf("service runbook by id: %+v", a)
			}
		case "backups":
			if a.Runbook != "restore" {
				t.Errorf("backup runbook by pattern: %+v", a)
			}
		}
	}
	if len(s.Alerts.Open) != 1 || s.Alerts.Level != Info {
		t.Fatalf("open alerts %+v level %s", s.Alerts.Open, s.Alerts.Level)
	}
}

func TestHostThresholds(t *testing.T) {
	s := healthy()
	hot, limit, thr := 86.0, 85.0, "0x50005"
	s.Host.TempC, s.Host.TempLimitC, s.Host.Throttled = &hot, &limit, &thr
	s.Host.MemAvail = 3e8
	s.Host.Disks[0].Used = 92
	Finalize(s, now)
	if s.Host.Level != Crit || len(s.Status.Attention) != 4 {
		t.Fatalf("temp, throttle, memory, disk: %+v", s.Status.Attention)
	}
}

// A temperature is judged against the limit stated for that sensor and
// nothing else. 86 °C is past a Raspberry Pi's limit and well inside a
// desktop CPU's; the same figure must not read the same on both.
func TestTemperatureAgainstItsOwnLimit(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		temp  float64
		limit *float64
		want  string
		words string
	}{
		{86, nil, OK, ""},
		{86, f(100), OK, ""},
		{95, f(100), Warn, "CPU at 95 °C|Running hot; its limit is 100 °C."},
		{94.9, f(100), OK, ""},
		{100, f(100), Crit, "CPU at 100 °C|At its limit of 100 °C."},
		{80, f(85), Warn, "CPU at 80 °C|Running hot; its limit is 85 °C."},
		{79, f(85), OK, ""},
	}
	for _, tc := range cases {
		s := healthy()
		s.Host.TempC, s.Host.TempLimitC = &tc.temp, tc.limit
		Finalize(s, now)
		got := ""
		if len(s.Status.Attention) == 1 {
			got = s.Status.Attention[0].Title + "|" + s.Status.Attention[0].Detail
		}
		if s.Host.Level != tc.want || got != tc.words {
			t.Errorf("%v against %v: level %s, %q", tc.temp, tc.limit, s.Host.Level, got)
		}
	}

	// a drive is judged against the limit it states, and named
	s := healthy()
	s.Host.Sensors = []Sensor{{Name: "nvme0", C: 82, LimitC: f(84.85)}, {Name: "sda", C: 70}}
	Finalize(s, now)
	if s.Host.Level != Warn || len(s.Status.Attention) != 1 || s.Status.Attention[0].Title != "nvme0 at 82 °C" || s.Status.Attention[0].Ref != "temp-nvme0" {
		t.Errorf("drive: %s %+v", s.Host.Level, s.Status.Attention)
	}
}

// A host with no backup tool, notifier, repo, drill, heartbeat or health
// checks reads all clear: each is off, and none is a blind spot or an item.
func TestPartsThatAreNotSetUpAreOff(t *testing.T) {
	s := &Snapshot{
		Schema: Schema, Generated: now, Title: "homelab",
		Host:     Host{MemTotal: 32e9, MemAvail: 20e9, Disks: []Disk{{Mount: "/", FS: "btrfs", Size: 100, Used: 40}}},
		Services: []Service{{ID: "ssh", Title: "ssh", State: "up"}},
		Backups:  Backups{Off: true},
		Alerts:   Alerts{Off: true},
		Drift:    Drift{Result: "off"},
		Sources:  []Source{{Name: "host", OK: true, At: now}, {Name: "services", OK: true, At: now}},
	}
	Finalize(s, now)
	if s.Status.Level != OK || s.Status.Headline != "Nothing needs you." || len(s.Status.Blind) != 0 {
		t.Fatalf("status: %+v", s.Status)
	}
	for area, l := range map[string]string{"backups": s.Backups.Level, "drill": s.Drill.Level, "alerts": s.Alerts.Level,
		"drift": s.Drift.Level, "heartbeat": s.Heartbeat.Level, "health": s.Health.Level} {
		if l != Off {
			t.Errorf("%s: %q", area, l)
		}
	}

	// off never hides something that is there: a backup run on a host said to
	// have no backups is still judged
	s.Backups.Runs = []Run{{Result: "failed", End: now}}
	Finalize(s, now)
	if s.Backups.Level == Off {
		t.Error("a failed backup run must not read off")
	}
}

func TestDrillAndHeartbeat(t *testing.T) {
	s := healthy()
	s.Drill.Runs[0].End = now.Add(-9 * 24 * time.Hour)
	s.Heartbeat.OK, s.Heartbeat.Reason = false, "uptime-kuma is 'unhealthy' - withholding heartbeat"
	Finalize(s, now)
	if s.Drill.Level != Warn || s.Heartbeat.Level != Crit {
		t.Fatalf("drill %s heartbeat %s", s.Drill.Level, s.Heartbeat.Level)
	}
	s = healthy()
	s.Drill.Runs[0].Failed = 1
	s.Timers[0].Enabled = "disabled"
	s.Maintenance = &Maintenance{Since: now}
	Finalize(s, now)
	if s.Drill.Level != Crit || s.Timers[0].Level != Warn {
		t.Fatalf("drill %s timer %s", s.Drill.Level, s.Timers[0].Level)
	}
	if s.Status.Headline != "Maintenance mode. 2 things need you." {
		t.Fatalf("headline %q", s.Status.Headline)
	}
}

// Not knowing is never shown as fine: a source Vesper cannot read, services it
// cannot confirm and checks with nothing to go on keep the status off all clear.
func TestBlindSpotsAreNotAllClear(t *testing.T) {
	s := healthy()
	s.Services = append(s.Services, Service{ID: "ha", Title: "Home Assistant", State: "unknown"}, Service{ID: "kuma", Title: "Uptime Kuma", State: "unknown"})
	s.Sources = []Source{{Name: "services", OK: false, Error: "docker: dial unix /var/run/docker.sock: permission denied"}, {Name: "host", OK: true}}
	Finalize(s, now)
	if s.Status.Level != Unknown || len(s.Status.Attention) != 0 {
		t.Fatalf("status %+v", s.Status)
	}
	if len(s.Status.Blind) != 1 || s.Status.Blind[0].Title != "Vesper can't read Docker" {
		t.Fatalf("one blind spot for the services area, got %+v", s.Status.Blind)
	}
	if s.Status.Blind[0].Detail != "2 services can't be confirmed: Home Assistant, Uptime Kuma." || !strings.Contains(s.Status.Blind[0].Evidence, "docker.sock") {
		t.Fatalf("detail %q evidence %q", s.Status.Blind[0].Detail, s.Status.Blind[0].Evidence)
	}
	if s.Status.Headline != "Vesper can't read Docker." {
		t.Fatalf("headline %q", s.Status.Headline)
	}

	s = healthy()
	s.Drill.Runs = nil
	s.Drift = Drift{Result: "unknown", Error: "open /srv/homelab/_host/MANIFEST: no such file"}
	Finalize(s, now)
	if s.Status.Level != Unknown || len(s.Status.Blind) != 2 || s.Status.Headline != "Vesper can't see 2 things." {
		t.Fatalf("status %+v", s.Status)
	}

	// a real problem still leads; the blind spot is listed beside it
	s = healthy()
	s.Services[0].State = "down"
	s.Services = append(s.Services, Service{ID: "ha", Title: "Home Assistant", State: "unknown"})
	Finalize(s, now)
	if s.Status.Level != Crit || s.Status.Headline != "Vaultwarden is down." || len(s.Status.Blind) != 1 {
		t.Fatalf("status %+v", s.Status)
	}
}

// A drill or a health check that is not set up is nothing to wait for; one
// that is set up but has never run is a blind spot, not an all-clear.
func TestOnlyExpectWhatIsSetUp(t *testing.T) {
	s := healthy()
	s.Drill = Drill{}
	s.Health = Health{}
	Finalize(s, now)
	if s.Status.Level != OK || len(s.Status.Blind) != 0 || s.Drill.Level != Off || s.Health.Level != Off {
		t.Fatalf("nothing set up: status %+v drill %s health %s", s.Status, s.Drill.Level, s.Health.Level)
	}
	s = healthy()
	s.Health.Last = nil
	Finalize(s, now)
	if s.Status.Level != Unknown || s.Health.Level != Unknown || len(s.Status.Blind) != 1 || s.Status.Blind[0].Area != "health" {
		t.Fatalf("health never ran: status %+v health %s", s.Status, s.Health.Level)
	}
}

// One fault, one item: an alert about a service that is already down is folded
// into that service, and failed pushes raise their own warning.
func TestFoldingAndDelivery(t *testing.T) {
	s := healthy()
	s.Services[0].State = "down"
	s.Alerts.Incidents = append(s.Alerts.Incidents, Incident{Key: "kuma-vault", Title: "Uptime Kuma: Vaultwarden is DOWN", Prio: "high", State: "open", Opened: now.Add(-4 * time.Minute)})
	Finalize(s, now)
	if len(s.Status.Attention) != 1 || s.Status.Attention[0].Area != "services" || !strings.Contains(s.Status.Attention[0].Evidence, "Uptime Kuma: Vaultwarden is DOWN") {
		t.Fatalf("the alert should fold into the service: %+v", s.Status.Attention)
	}
	if len(s.Alerts.Open) != 1 || s.Alerts.Level != Crit {
		t.Fatalf("the alert is still open on the alerts page: %+v", s.Alerts)
	}

	s = healthy()
	s.Alerts.Incidents = append(s.Alerts.Incidents, Incident{Key: "health-dns", Title: "Homelab: dns needs attention", Prio: "default", State: "resolved", Opened: now.Add(-3 * time.Hour), Failed: 2})
	Finalize(s, now)
	if len(s.Status.Attention) != 1 || s.Status.Attention[0].Title != "Alerts may not reach your phone" || s.Status.Level != Warn {
		t.Fatalf("failed pushes: %+v", s.Status)
	}
}

func TestAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{30 * time.Second: "30s", 5 * time.Minute: "5m", 30 * time.Hour: "30h", 72 * time.Hour: "3d", -time.Second: "0s"} {
		if got := Ago(d); got != want {
			t.Errorf("Ago(%v) = %s, want %s", d, got, want)
		}
	}
}

// A snapshot from the previous schema still seeds the collector's history.
func TestReadAcceptsTheOlderSchema(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/state.json"
	if err := os.WriteFile(p, []byte(`{"schema":1,"services":[{"id":"a","beats":"uux"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Read(p)
	if err != nil || len(s.Services) != 1 || s.Services[0].Beats != "uux" {
		t.Fatalf("schema 1: %v %+v", err, s)
	}
	if err := os.WriteFile(p, []byte(`{"schema":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(p); err == nil {
		t.Fatal("a newer schema must be refused")
	}
}

func TestWriteReadAtomic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s := healthy()
	Finalize(s, now)
	if err := Write(p, s); err != nil {
		t.Fatal(err)
	}
	got, err := Read(p)
	if err != nil || got.Title != "homelab" || got.Status.Level != OK {
		t.Fatalf("read back %+v %v", got, err)
	}
	s.Schema = 99
	_ = Write(p, s)
	if _, err := Read(p); err == nil {
		t.Fatal("a newer schema must be refused")
	}
}

// A quiet, empty snapshot must not put null where the UI expects a list.
func TestNoNullLists(t *testing.T) {
	for _, s := range []*Snapshot{{Schema: Schema, Generated: now}, healthy()} {
		Finalize(s, now)
		b, _ := json.Marshal(s)
		if strings.Contains(string(b), "null") {
			t.Fatalf("null in %s", b)
		}
	}
}

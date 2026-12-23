package collect

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gallowforge/vesper/internal/config"
	"github.com/gallowforge/vesper/internal/journal"
	"github.com/gallowforge/vesper/internal/snapshot"
)

// bareHost answers systemd the way a host does that runs the configured
// services and none of the optional parts: every unit it is asked about that
// is not in loaded reads "not-found".
type bareHost struct {
	loaded  map[string]bool
	noShow  bool // systemctl itself fails
	cmds    []string
	journal []string
}

func (b *bareHost) cmd(_ context.Context, name string, args ...string) ([]byte, error) {
	b.cmds = append(b.cmds, name+" "+strings.Join(args, " "))
	switch {
	case name == "systemctl" && args[0] == "list-timers":
		return []byte("[]"), nil
	case name == "systemctl" && args[0] == "show":
		if b.noShow {
			return nil, fmt.Errorf("Failed to connect to bus: No such file or directory")
		}
		var out strings.Builder
		for _, u := range args[len(args)-countUnits(args):] {
			if b.loaded[u] {
				out.WriteString("Id=" + u + "\nLoadState=loaded\nActiveState=active\nSubState=running\nResult=success\nUnitFileState=enabled\nStateChangeTimestamp=@" + fmt.Sprint(now.Add(-time.Hour).Unix()) + "\n\n")
			} else {
				out.WriteString("Id=" + u + "\nLoadState=not-found\nActiveState=inactive\nSubState=dead\n\n")
			}
		}
		return []byte(out.String()), nil
	}
	return nil, fmt.Errorf("unexpected command %s %v", name, args)
}

func (b *bareHost) readJournal(_ context.Context, args []string) ([]byte, error) {
	b.journal = append(b.journal, strings.Join(args, " "))
	return nil, nil
}

func collectOn(t *testing.T, root string, host *bareHost, conf string) *snapshot.Snapshot {
	t.Helper()
	cfg, err := config.FromINI(mustINI(t, conf))
	if err != nil {
		t.Fatal(err)
	}
	cfg.RunbookDir = filepath.Join(t.TempDir(), "runbooks")
	cfg.StatePath = filepath.Join(t.TempDir(), "state.json")
	c := New(cfg)
	c.Root, c.Cmd, c.Journal, c.Now = root, host.cmd, host.readJournal, func() time.Time { return now }
	c.Log = log.New(io.Discard, "", 0)
	return c.Collect(context.Background())
}

func sourceNames(s *snapshot.Snapshot) string {
	var names []string
	for _, src := range s.Sources {
		names = append(names, src.Name)
	}
	return strings.Join(names, " ")
}

const oneService = "[docker]\nenabled = false\n[host]\nmounts =\n[service:ssh]\nunit = ssh.service\n"

// The true minimum: a Linux host with systemd, one service named in the
// config, and nothing else. No backup tool, no notifier, no repo, no health
// checks. Every optional part is off, none of them is a blind spot, and the
// page reads all clear.
func TestBareHostIsAllClear(t *testing.T) {
	root := procOf(t, 16, 32, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	host := &bareHost{loaded: map[string]bool{"ssh.service": true}}
	s := collectOn(t, root, host, oneService)

	if s.Status.Level != snapshot.OK || s.Status.Headline != "Nothing needs you." || len(s.Status.Blind) != 0 || len(s.Status.Attention) != 0 {
		t.Fatalf("status: %+v", s.Status)
	}
	if got := sourceNames(s); got != "host journal runbooks services timers" {
		t.Errorf("sources: %s", got)
	}
	levels := map[string]string{"backups": s.Backups.Level, "drill": s.Drill.Level, "alerts": s.Alerts.Level,
		"drift": s.Drift.Level, "heartbeat": s.Heartbeat.Level, "health": s.Health.Level}
	for area, l := range levels {
		if l != snapshot.Off {
			t.Errorf("%s is %q on a host that has none; it should be off", area, l)
		}
	}
	if !s.Backups.Off || !s.Alerts.Off || s.Drift.Result != "off" || len(s.Health.Categories) != 0 {
		t.Errorf("backups %v alerts %v drift %q health %+v", s.Backups.Off, s.Alerts.Off, s.Drift.Result, s.Health.Categories)
	}
	if len(s.Services) != 1 || s.Services[0].State != "up" {
		t.Errorf("the one service: %+v", s.Services)
	}
	if len(host.journal) != 0 {
		t.Errorf("nothing to read from the journal, yet it was asked: %v", host.journal)
	}
	for _, c := range host.cmds {
		if strings.HasPrefix(c, "git") {
			t.Errorf("no repo is configured, yet git ran: %s", c)
		}
	}
}

// A part the config names is expected. If it is then missing, that is a blind
// spot said in plain words, never a silent "off".
func TestNamedSourceThatIsMissingIsABlindSpot(t *testing.T) {
	root := procOf(t, 4, 8, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	host := &bareHost{loaded: map[string]bool{"ssh.service": true}}
	s := collectOn(t, root, host, oneService+"[homelab]\nbackup_conf = /etc/backups/sets.conf\nrepo = /srv/stack\nnotify_tag = notify\nnotify_state = /var/lib/notify\n")

	if s.Status.Level != snapshot.Unknown || s.Status.Headline != "Vesper can't see 2 things." {
		t.Fatalf("status: %+v", s.Status)
	}
	areas := ""
	for _, b := range s.Status.Blind {
		areas += b.Area + " "
	}
	// a notifier that has not sent anything yet has no state folder: that is
	// "no alerts", so only the two files that must exist are blind spots
	if areas != "backups drift " {
		t.Errorf("blind areas: %s (%+v)", areas, s.Status.Blind)
	}
	if s.Backups.Off || s.Alerts.Off || s.Drift.Result == "off" {
		t.Errorf("named parts must not read off: %+v %+v %+v", s.Backups, s.Alerts, s.Drift)
	}
}

// The default paths count as set up as soon as they exist, with nothing in
// the config: this is how an install made before 3.0 keeps reading them.
func TestDefaultPathsAreFoundWhereTheyExist(t *testing.T) {
	root := fixture(t)
	host := &bareHost{loaded: map[string]bool{"ssh.service": true, "homelab-backup.service": true}}
	s := collectOn(t, root, host, oneService)
	if len(s.Backups.Sets) != 2 || s.Backups.Off || s.Alerts.Off {
		t.Errorf("the default backup config and notify state exist: %+v, alerts off %v", s.Backups.Sets, s.Alerts.Off)
	}
	if s.Drift.Result != "off" {
		t.Errorf("no repo is named and none is guessed: drift %q", s.Drift.Result)
	}
	if s.Drill.Level != snapshot.Off || s.Heartbeat.Level != snapshot.Off {
		t.Errorf("units systemd does not know are off: drill %s heartbeat %s", s.Drill.Level, s.Heartbeat.Level)
	}
	asked := strings.Join(host.journal, "\n")
	if !strings.Contains(asked, "-u homelab-backup.service") || strings.Contains(asked, "homelab-restore-test.service") {
		t.Errorf("journal asked for:\n%s", asked)
	}
}

// [homelab] enabled = false turns every part off, whatever is on the disk.
// Before 3.0 this still left "Vesper can't check for config drift" behind.
func TestHomelabDisabled(t *testing.T) {
	root := fixture(t)
	host := &bareHost{loaded: map[string]bool{"ssh.service": true, "homelab-backup.service": true}}
	s := collectOn(t, root, host, oneService+"[homelab]\nenabled = false\nrepo = /srv/stack\n")
	if s.Status.Headline != "Nothing needs you." || len(s.Status.Blind) != 0 {
		t.Fatalf("status: %+v", s.Status)
	}
	if !s.Backups.Off || !s.Alerts.Off || s.Drift.Result != "off" || len(host.journal) != 0 {
		t.Errorf("backups %v alerts %v drift %q journal %v", s.Backups.Off, s.Alerts.Off, s.Drift.Result, host.journal)
	}
}

// When systemd cannot be asked, not knowing is never read as "not there":
// the default units stay expected and the missing journal shows as it did.
func TestUnitsStayExpectedWhenSystemdIsSilent(t *testing.T) {
	root := procOf(t, 4, 8, "6.12.48+deb13-amd64", "Debian GNU/Linux 13 (trixie)")
	host := &bareHost{noShow: true}
	s := collectOn(t, root, host, oneService)
	if s.Status.Level == snapshot.OK {
		t.Fatalf("a host whose systemd does not answer must not read all clear: %+v", s.Status)
	}
	if !strings.Contains(strings.Join(host.journal, "\n"), "-u homelab-backup.service") {
		t.Errorf("the default units should still be read: %v", host.journal)
	}
}

// The config that shipped with 2.2.2 for a Raspberry Pi, loaded unchanged on
// the layout it was written for: every part it names is read as before.
func TestOldExampleConfigOnItsOwnLayout(t *testing.T) {
	old, err := os.ReadFile("../config/testdata/vesper-2.2.2.conf")
	if err != nil {
		t.Fatal(err)
	}
	// no Docker socket and no network in a test: the containers and probes of
	// that config are left out, everything else is as it shipped
	conf := strings.Replace(string(old), "[docker]\nsocket = /var/run/docker.sock", "[docker]\nenabled = false", 1)
	var kept []string
	for _, line := range strings.Split(conf, "\n") {
		if !strings.HasPrefix(line, "probe = ") {
			kept = append(kept, line)
		}
	}
	conf = strings.Join(kept, "\n")

	// the fixture, moved to where that config points
	root := fixture(t)
	if err := os.MkdirAll(filepath.Join(root, "home/pi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "srv/stack"), filepath.Join(root, "home/pi/docker")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "home/pi/docker/docs/backups-and-restore.md", "# Restore\n", 0o644)
	write(t, root, "home/pi/docker/docs/monitoring-and-alerts.md", "# Alerts\n", 0o644)
	write(t, root, "proc/sys/kernel/osrelease", "6.12.47+rpt-rpi-2712\n", 0o644)
	write(t, root, "sys/firmware/devicetree/base/model", "Raspberry Pi 5 Model B Rev 1.0\x00", 0o644)
	write(t, root, "sys/block/sda/stat", "1 2 3 4 5 6 7000 8 9 10 11\n", 0o644)

	cfg, err := config.FromINI(mustINI(t, conf))
	if err != nil {
		t.Fatal(err)
	}
	cfg.RunbookDir = filepath.Join(t.TempDir(), "runbooks")
	cfg.StatePath = filepath.Join(t.TempDir(), "state.json")
	var calls []string
	c := New(cfg)
	c.Root, c.Cmd, c.Journal, c.Now = root, fakeCmd(&calls), fakeJournal, func() time.Time { return now }
	c.Log = log.New(io.Discard, "", 0)
	s := c.Collect(context.Background())

	if s.Title != "raspberrypi" || s.Host.Kernel != "6.12.47+rpt-rpi-2712" {
		t.Errorf("title %q kernel %q", s.Title, s.Host.Kernel)
	}
	if deg(s.Host.TempC) != "52.9" || deg(s.Host.TempLimitC) != "85" || s.Host.Throttled == nil || *s.Host.Throttled != "0x0" {
		t.Errorf("temperature %s against %s, throttled %v", deg(s.Host.TempC), deg(s.Host.TempLimitC), s.Host.Throttled)
	}
	if len(s.Backups.Sets) != 2 || len(s.Backups.Runs) != 2 || len(s.Drill.Runs) != 1 {
		t.Errorf("backups: %d sets, %d runs, %d drills", len(s.Backups.Sets), len(s.Backups.Runs), len(s.Drill.Runs))
	}
	if s.Drift.Result != "drift" || s.Drift.Tracked != 4 || s.Drift.Uncommitted != 2 {
		t.Errorf("drift: %+v", s.Drift)
	}
	if len(s.Alerts.Incidents) != 3 || !s.Heartbeat.OK || s.Health.Result != "1 problem(s) found" {
		t.Errorf("alerts %d, heartbeat %+v, health %q", len(s.Alerts.Incidents), s.Heartbeat, s.Health.Result)
	}
	if len(s.Runbooks) != 3 {
		t.Errorf("runbooks: %+v", s.Runbooks)
	}
	for _, b := range s.Status.Blind {
		if b.Area != "services" { // the containers, which this test cannot reach
			t.Errorf("blind spot: %+v", b)
		}
	}
	if got := sourceNames(s); got != "alerts backups drift host journal runbooks services timers" {
		t.Errorf("sources: %s", got)
	}
}

// A health check that is not the default one has no list of categories to
// show green. Each of its "health-<name>" alerts still appears while open.
func TestHealthCategoriesAppearAsTheyOpen(t *testing.T) {
	opened := now.Add(-2 * time.Hour)
	h := config.Homelab{HealthCategories: []string{"disks"}}
	got := health(h, nil, []journal.NotifyState{
		{Key: "health-disks", Opened: opened}, {Key: "health-certificates", Opened: opened}, {Key: "monitor-nas", Opened: opened},
	}, []snapshot.Incident{{Key: "health-certificates", Prio: "high"}})
	names := ""
	for _, c := range got.Categories {
		names += fmt.Sprintf("%s:%v:%s ", c.Name, c.Open, c.Prio)
	}
	if names != "disks:true: certificates:true:high " {
		t.Errorf("categories: %s", names)
	}
}

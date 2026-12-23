package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, s string) (*Config, error) {
	t.Helper()
	f, err := ParseINI(strings.NewReader(s))
	if err != nil {
		return nil, err
	}
	return FromINI(f)
}

func TestDefaultsAndOverrides(t *testing.T) {
	c, err := parse(t, `
# comment
[vesper]
title = homelab-one
interval = 15s   # trailing comment
slow_interval = 2m

[web]
listen = systemd
auth = none
username = pilot

[homelab]
repo = /srv/stack
alert_window = 3d
info_keys = operator-* report-*

[service:vault]
title = Vaultwarden
container = vaultwarden
probe = https://127.0.0.1:8222/alive
expect = 200,401
url = https://homelab.example-tailnet.ts.net:8222/#/login

[runbook:restore]
file = /srv/stack/RESTORE.md
match = backups backup-*
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "homelab-one" || c.Interval != 15*time.Second || c.SlowInterval != 2*time.Minute {
		t.Fatalf("vesper section not applied: %+v", c)
	}
	if c.Web.Listen != "systemd" || c.Web.Auth != "none" || c.Web.Username != "pilot" {
		t.Fatalf("web: %+v", c.Web)
	}
	if c.Homelab.Manifest != "/srv/stack/_host/MANIFEST" {
		t.Fatalf("manifest should follow repo, got %q", c.Homelab.Manifest)
	}
	if c.Homelab.AlertWindow != 72*time.Hour || len(c.Homelab.InfoKeys) != 2 {
		t.Fatalf("homelab: %+v", c.Homelab)
	}
	if len(c.Services) != 1 || c.Services[0].URL != "https://homelab.example-tailnet.ts.net:8222/#/login" {
		t.Fatalf("a URL fragment must survive comment stripping: %+v", c.Services)
	}
	if len(c.Runbooks) != 1 || len(c.Runbooks[0].Match) != 2 {
		t.Fatalf("runbooks: %+v", c.Runbooks)
	}
	if len(c.Timers.History) != 4 {
		t.Fatalf("timer history should default to the 4 homelab units, got %v", c.Timers.History)
	}
}

// A config written before the rename to Vesper keeps working.
func TestOldSectionName(t *testing.T) {
	c, err := parse(t, "[cockpit]\ntitle = attic\ninterval = 30s\n")
	if err != nil || c.Title != "attic" || c.Interval != 30*time.Second {
		t.Fatalf("[cockpit] not read: %v %+v", err, c)
	}
}

func TestRejectsMistakes(t *testing.T) {
	cases := map[string]string{
		"unknown section":   "[nope]\n",
		"unknown key":       "[vesper]\ntitel = x\n",
		"bad duration":      "[vesper]\ninterval = soon\n",
		"too fast":          "[vesper]\ninterval = 1s\n",
		"service no target": "[service:x]\ntitle = X\n",
		"bad probe scheme":  "[service:x]\nprobe = ftp://host\n",
		"dns probe shape":   "[service:x]\nprobe = dns://127.0.0.1/example.com\n",
		"bad expect":        "[service:x]\nprobe = https://x\nexpect = 99-700\n",
		"runbook both":      "[runbook:r]\nfile = /a.md\nurl = https://x\n",
		"runbook relative":  "[runbook:r]\nfile = a.md\n",
		"auth mode":         "[web]\nauth = maybe\n",
		"username spaces":   "[web]\nusername = the owner\n",
		"unnamed service":   "[service]\ncontainer = x\n",
		"named vesper":      "[vesper:x]\n",
		"named cockpit":     "[cockpit:x]\n",
		"old and new name":  "[vesper]\ntitle = a\n[cockpit]\ntitle = b\n",
		"temp limit words":  "[host]\ntemp_limit = hot\n",
		"temp limit range":  "[host]\ntemp_limit = 900\n",
	}
	for name, src := range cases {
		if _, err := parse(t, src); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestINISyntaxErrors(t *testing.T) {
	for _, src := range []string{"key = 1\n", "[a\n", "[a]\nnovalue\n", "[a]\nk = 1\nk = 2\n", "[a]\n[a]\n"} {
		if _, err := ParseINI(strings.NewReader(src)); err == nil {
			t.Errorf("%q: expected a syntax error", src)
		} else if !strings.Contains(err.Error(), "line ") {
			t.Errorf("%q: error should name the line: %v", src, err)
		}
	}
}

func TestParseExpect(t *testing.T) {
	r, err := ParseExpect("200-299, 401")
	if err != nil || len(r) != 2 || r[0] != (Range{200, 299}) || r[1] != (Range{401, 401}) {
		t.Fatalf("got %v %v", r, err)
	}
}

func TestMatches(t *testing.T) {
	if !Matches([]string{"homelab-*"}, "homelab-backup.timer") || Matches([]string{"homelab-*"}, "apt-daily.timer") {
		t.Fatal("glob matching is wrong")
	}
}

// The defaults suit any Linux host: no user name, no home directory, no
// board. What a host does not have is found out when it is read, not assumed.
func TestDefaultsNameNoHost(t *testing.T) {
	c, err := parse(t, "[service:ssh]\nunit = ssh.service\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Homelab.Repo != "" || c.Homelab.Manifest != "" || c.Host.TempFile != "" || c.Host.TempLimit != 0 ||
		len(c.Host.ThrottleCmd) != 0 || c.Host.WriteDevice != "" {
		t.Errorf("a default names a path or a board: %+v %+v", c.Homelab, c.Host)
	}
	for _, p := range []string{c.StatePath, c.RunbookDir, c.Web.PasswordHashFile, c.Homelab.BackupConf, c.Homelab.NotifyState, c.Docker.Socket} {
		if strings.Contains(p, "/home/") || strings.Contains(p, "/root") {
			t.Errorf("default path inside a home directory: %s", p)
		}
	}
	if c.Homelab.Named("repo") || c.Homelab.Named("backup_conf", "notify_tag") || c.Timers.Explicit {
		t.Errorf("nothing was named: %+v", c.Homelab.Explicit)
	}

	// Which categories a health check has is the host's own business: there
	// is no built-in list, only the one the config names.
	if len(c.Homelab.HealthCategories) != 0 {
		t.Errorf("a built-in list of health categories: %v", c.Homelab.HealthCategories)
	}
	if own, _ := parse(t, "[homelab]\nhealth_categories = disks certificates\n"); strings.Join(own.Homelab.HealthCategories, " ") != "disks certificates" {
		t.Errorf("the named categories: %v", own.Homelab.HealthCategories)
	}

	c, err = parse(t, "[host]\ntemp_limit = 95\n[homelab]\nrepo = /srv/stack\n[timers]\nhistory = a.service\n")
	if err != nil || c.Host.TempLimit != 95 || !c.Homelab.Named("repo") || c.Homelab.Named("backup_conf") || !c.Timers.Explicit {
		t.Errorf("named keys: %v %+v %+v", err, c.Host, c.Homelab.Explicit)
	}
}

// The example config of 2.2.2, written for a Raspberry Pi, loads without a
// change and means what it meant.
func TestOldExampleConfigLoads(t *testing.T) {
	c := load(t, "testdata/vesper-2.2.2.conf")
	if c.Title != "raspberrypi" || c.Web.Listen != "systemd" || c.Web.Auth != "password" {
		t.Errorf("vesper and web: %+v", c)
	}
	if strings.Join(c.Host.ThrottleCmd, " ") != "vcgencmd get_throttled" || c.Host.WriteDevice != "sda" || len(c.Host.Mounts) != 1 {
		t.Errorf("host: %+v", c.Host)
	}
	h := c.Homelab
	if !h.Enabled || h.Repo != "/home/pi/docker" || h.Manifest != "/home/pi/docker/_host/MANIFEST" ||
		h.BackupConf != "/etc/homelab/backups.conf" || h.NotifyTag != "homelab-notify" || h.BackupUnit != "homelab-backup.service" {
		t.Errorf("homelab: %+v", h)
	}
	if !h.Named("repo") || !h.Named("backup_conf") || !h.Named("notify_tag") {
		t.Errorf("the keys that file names: %+v", h.Explicit)
	}
	if len(c.Services) != 6 || len(c.Runbooks) != 3 || len(c.Timers.Highlight) != 2 {
		t.Errorf("%d services, %d runbooks, %d highlighted timers", len(c.Services), len(c.Runbooks), len(c.Timers.Highlight))
	}
}

// The example config in deploy/ is the one the README tells people to copy.
func TestExampleConfigLoads(t *testing.T) {
	c := load(t, "../../deploy/vesper.conf.example")
	if c.Title != "homelab" || len(c.Services) == 0 {
		t.Errorf("example: %q, %d services", c.Title, len(c.Services))
	}
	for _, sv := range c.Services {
		if strings.Contains(sv.URL+sv.SNI, "raspberrypi") {
			t.Errorf("the example still names a board: %+v", sv)
		}
	}
}

func load(t *testing.T, path string) *Config {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := parse(t, string(b))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return c
}

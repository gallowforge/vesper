package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The tests in this file pin the edges a mutation run found unpinned: the
// exact limit of every range, the wording of an error, and the characters a
// name may hold. docs/mutation-testing.md has the run.

func ini(t *testing.T, s string) *File {
	t.Helper()
	f, err := ParseINI(strings.NewReader(s))
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return f
}

func TestSectionAccessors(t *testing.T) {
	f := ini(t, "[a]\nfirst = 1\nempty =\nlast = 3\n[a:x]\nk = named\n[b]\nk = other\n[a:y]\n")
	s := f.Find("a")
	if s == nil || s.Name != "" || s.Line != 1 {
		t.Fatalf("Find returns the unnamed section: %+v", s)
	}
	if s.Get("first", "def") != "1" || s.Get("empty", "def") != "def" || s.Get("missing", "def") != "def" {
		t.Errorf("Get: %q %q %q", s.Get("first", "def"), s.Get("empty", "def"), s.Get("missing", "def"))
	}
	if !s.Has("empty") || s.Has("missing") {
		t.Error("Has is true for a key set to nothing, and false for one that is absent")
	}
	keys := s.Keys()
	if !reflect.DeepEqual(keys, []string{"first", "empty", "last"}) {
		t.Errorf("keys in file order: %v", keys)
	}
	keys[0] = "changed"
	if s.Keys()[0] != "first" {
		t.Error("Keys hands out its own slice")
	}
	all := f.All("a")
	if len(all) != 3 || all[0].Name != "" || all[1].Name != "x" || all[2].Name != "y" || all[1].Line != 5 || all[2].Line != 9 {
		t.Errorf("All returns named and unnamed sections in file order: %+v", all)
	}
	if f.Find("c") != nil || f.All("c") != nil {
		t.Error("a kind the file does not have")
	}
	if only := ini(t, "[a:x]\n"); only.Find("a") != nil {
		t.Error("Find must not return a named section")
	}
}

func TestINIErrorsNameTheirLine(t *testing.T) {
	cases := map[string]string{
		"# one\n\nkey = 1\n":             "line 3: key outside of a [section]",
		"[a]\n; note\n[b\n":              "line 3: section header must end with ]",
		"[a]\nk = 1\n\nnovalue\n":        "line 4: expected key = value",
		"[a]\nk = 1\nk = 2\n":            `line 3: key "k" set twice in [a]`,
		"[a]\nx = 1\n[b]\n[a]\n":         "line 4: section [a] already defined on line 1",
		"[a:x]\n[a:y]\n[a:x]\n":          "line 3: section [a:x] already defined on line 1",
		"[a]\nKey = 1\n":                 `line 2: bad key "Key"`,
		"[a]\n = 1\n":                    `line 2: bad key ""`,
		"[Bad]\n":                        "line 1: bad section name [Bad]",
		"[]\n":                           "line 1: bad section name []",
		"[:x]\n":                         "line 1: bad section name [:x]",
		"[a:two words]\n":                "line 1: bad section name [a:two words]",
		"[a]\n[b]\n[c]\n[d]\nk\n":        "line 5: expected key = value",
		"[a]\nk = " + long(2<<20) + "\n": "token too long",
	}
	for src, want := range cases {
		_, err := ParseINI(strings.NewReader(src))
		if err == nil || !strings.Contains(err.Error(), want) {
			if len(src) > 60 {
				src = src[:60] + "..."
			}
			t.Errorf("%q: want %q, got %v", src, want, err)
		}
	}
}

func long(n int) string { return strings.Repeat("x", n) }

// A line may be longer than the reader's first buffer.
func TestLongLine(t *testing.T) {
	v := long(100_000)
	f := ini(t, "[a]\nk = "+v+"\n")
	if f.Find("a").Get("k", "") != v {
		t.Error("a line of 100,000 characters was not read whole")
	}
}

func TestSectionHeaders(t *testing.T) {
	f := ini(t, "  [ service : Vault-1.b_c@d ]  \n[a]\n[a:x]\n")
	s := f.Sections[0]
	if s.Kind != "service" || s.Name != "Vault-1.b_c@d" {
		t.Errorf("a header is trimmed inside and out: %+v", s)
	}
	if len(f.Sections) != 3 {
		t.Errorf("[a] and [a:x] are two sections: %d", len(f.Sections))
	}
}

func TestValues(t *testing.T) {
	cases := map[string]string{
		"k = plain":                    "plain",
		"k = a=b":                      "a=b",
		"k=tight":                      "tight",
		"k = two words":                "two words",
		"k = value # note":             "value",
		"k = value ; note":             "value",
		"k = value\t# note":            "value",
		"k = value\t; note":            "value",
		"k = a #b":                     "a",
		"k = a\t#b":                    "a",
		"k = value #":                  "value",
		"k = a#b":                      "a#b",
		"k = a;b":                      "a;b",
		"k = https://x/#y":             "https://x/#y",
		"k = # only":                   "# only",
		`k = "quoted"`:                 "quoted",
		`k = "kept # whole"`:           "kept # whole",
		`k = "  spaces  "`:             "  spaces  ",
		`k = ""`:                       "",
		`k = "`:                        `"`,
		`k = "open`:                    `"open`,
		`k = close"`:                   `close"`,
		`k = x"`:                       `x"`,
		`k = "a" # note`:               `"a" # note`,
		"k = ab":                       "ab",
		"k =":                          "",
		"k = \t padded \t":             "padded",
		"k = one # two # three":        "one",
		"k = keep#this # but not this": "keep#this",
	}
	for line, want := range cases {
		s := ini(t, "[a]\n"+line+"\n").Find("a")
		if got := s.vals["k"]; got != want {
			t.Errorf("%s: got %q, want %q", line, got, want)
		}
		if !s.Has("k") {
			t.Errorf("%s: the key is set", line)
		}
	}
}

func TestIdentifierCharacters(t *testing.T) {
	for _, ok := range []string{"a", "z", "m", "0", "9", "5", "_", "-", "backup_conf", "a-1"} {
		if !validIdent(ok) {
			t.Errorf("validIdent(%q) should hold", ok)
		}
	}
	for _, bad := range []string{"", "`", "{", "/", ":", "A", "Z", " ", ".", "@", "a b", "é", "ab!"} {
		if validIdent(bad) {
			t.Errorf("validIdent(%q) should not hold", bad)
		}
	}
	for _, ok := range []string{"a", "z", "m", "A", "Z", "M", "0", "9", "5", "_", "-", ".", "@", "user@host.example"} {
		if !validName(ok) {
			t.Errorf("validName(%q) should hold", ok)
		}
	}
	for _, bad := range []string{"", "`", "{", "[", "/", ":", " ", "!", "a b", "é", "ab,"} {
		if validName(bad) {
			t.Errorf("validName(%q) should not hold", bad)
		}
	}
}

func TestDefaultValues(t *testing.T) {
	c := Default()
	if c.Interval != 20*time.Second || c.SlowInterval != 5*time.Minute || c.History != 90 {
		t.Errorf("intervals and history: %v %v %d", c.Interval, c.SlowInterval, c.History)
	}
	if c.Homelab.AlertWindow != 192*time.Hour || c.Homelab.EventsDays != 30 || c.Timers.HistoryDays != 30 || c.Web.SessionDays != 365 {
		t.Errorf("windows: %v %d %d %d", c.Homelab.AlertWindow, c.Homelab.EventsDays, c.Timers.HistoryDays, c.Web.SessionDays)
	}
	if h, err := os.Hostname(); err == nil && h != "" && c.Title != h {
		t.Errorf("the title defaults to the host name %q, got %q", h, c.Title)
	}
	if c.Title == "" {
		t.Error("the title is never empty")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if c, err := Load(filepath.Join(dir, "absent.conf")); err == nil || c != nil {
		t.Errorf("a file that is not there: %v %v", c, err)
	}
	p := write("syntax.conf", "[vesper\n")
	if c, err := Load(p); err == nil || c != nil || !strings.HasPrefix(err.Error(), p+": line 1: ") {
		t.Errorf("a syntax error names the file and the line: %v %v", c, err)
	}
	p = write("meaning.conf", "[vesper]\ninterval = 1s\n")
	if c, err := Load(p); err == nil || c != nil || !strings.HasPrefix(err.Error(), p+": 1 problem:") {
		t.Errorf("a wrong value names the file: %v %v", c, err)
	}
	p = write("good.conf", "[vesper]\ntitle = attic\n")
	if c, err := Load(p); err != nil || c == nil || c.Title != "attic" {
		t.Errorf("a good file: %v %v", c, err)
	}
}

func TestLimitsOfEveryRange(t *testing.T) {
	good := map[string]string{
		"temp_limit 1":           "[host]\ntemp_limit = 1\n",
		"temp_limit 150":         "[host]\ntemp_limit = 150\n",
		"interval 2s":            "[vesper]\ninterval = 2s\n",
		"slow_interval the same": "[vesper]\ninterval = 30s\nslow_interval = 30s\n",
		"history 10":             "[vesper]\nhistory = 10\n",
		"history 1000":           "[vesper]\nhistory = 1000\n",
		"events_days 0":          "[homelab]\nevents_days = 0\n",
		"alert_window 1d":        "[homelab]\nalert_window = 1d\n",
		"alert_window 1ns":       "[homelab]\nalert_window = 1ns\n",
		"expect 100":             "[service:x]\nprobe = https://x\nexpect = 100\n",
		"expect 599":             "[service:x]\nprobe = https://x\nexpect = 599\n",
		"expect 100-599":         "[service:x]\nprobe = https://x\nexpect = 100-599\n",
		"expect 200-200":         "[service:x]\nprobe = https://x\nexpect = 200-200\n",
		"username of 64":         "[web]\nusername = " + long(64) + "\n",
		"username with a symbol": "[web]\nusername = owner@example.test!\n",
		"cookie_secure always":   "[web]\ncookie_secure = always\n",
		"cookie_secure never":    "[web]\ncookie_secure = never\n",
		"tcp probe":              "[service:x]\nprobe = tcp://127.0.0.1:22\n",
		"dns probe":              "[service:x]\nprobe = dns://127.0.0.1:53/example.test\n",
		"http probe":             "[service:x]\nprobe = http://127.0.0.1\n",
		"runbook by url":         "[runbook:r]\nurl = https://example.test/r\n",
		"runbook by file":        "[runbook:r]\nfile = /srv/r.md\nmatch = a-* b?\n",
		"service by unit alone":  "[service:x]\nunit = x.service\n",
		"service by container":   "[service:x]\ncontainer = x\n",
	}
	for name, src := range good {
		if _, err := parse(t, src); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	bad := map[string]string{
		"[host]\ntemp_limit = 0.5\n":                          "temp_limit must be a temperature",
		"[host]\ntemp_limit = 150.5\n":                        "temp_limit must be a temperature",
		"[host]\ntemp_limit = 0\n":                            "temp_limit must be a temperature",
		"[vesper]\ninterval = 1999ms\n":                       "interval must be at least 2s",
		"[vesper]\ninterval = 30s\nslow_interval = 29s\n":     "slow_interval must not be shorter than interval",
		"[vesper]\nhistory = 9\n":                             "history must be between 10 and 1000",
		"[vesper]\nhistory = 1001\n":                          "history must be between 10 and 1000",
		"[vesper]\nhistory = -1\n":                            `history: "-1" is not a whole number`,
		"[vesper]\nhistory = many\n":                          `history: "many" is not a whole number`,
		"[vesper]\nstate = run/state.json\n":                  "state must be an absolute path",
		"[homelab]\nevents_days = -1\n":                       `events_days: "-1" is not a whole number`,
		"[homelab]\nalert_window = 0d\n":                      `alert_window: "0d" is not a duration`,
		"[homelab]\nalert_window = -1d\n":                     `alert_window: "-1d" is not a duration`,
		"[homelab]\nalert_window = xd\n":                      `alert_window: "xd" is not a duration`,
		"[homelab]\nalert_window = 0s\n":                      `alert_window: "0s" is not a duration`,
		"[homelab]\nalert_window = -5s\n":                     `alert_window: "-5s" is not a duration`,
		"[homelab]\nenabled = perhaps\n":                      "enabled: expected true or false",
		"[web]\ncookie_secure = sometimes\n":                  `cookie_secure must be auto, always or never, not "sometimes"`,
		"[web]\nusername = " + long(65) + "\n":                "username must be 1 to 64 characters",
		"[web]\nusername = a\x7fb\n":                          "username must be 1 to 64 characters",
		"[service:x]\nprobe = https://x\nexpect = 99\n":       `status out of range in "99"`,
		"[service:x]\nprobe = https://x\nexpect = 600\n":      `status out of range in "600"`,
		"[service:x]\nprobe = https://x\nexpect = 200-600\n":  `status out of range in "200-600"`,
		"[service:x]\nprobe = https://x\nexpect = 300-200\n":  `bad range "300-200"`,
		"[service:x]\nprobe = https://x\nexpect = 200-ok\n":   `bad range "200-ok"`,
		"[service:x]\nprobe = https://x\nexpect = ok\n":       `bad status "ok"`,
		"[service:x]\nprobe = https://x\nexpect = 200,\n":     `bad status ""`,
		"[service:x]\nprobe = https://\n":                     "is not scheme://target",
		"[service:x]\nprobe = 127.0.0.1\n":                    "is not scheme://target",
		"[service:x]\nprobe = tcp://127.0.0.1\n":              "tcp probe needs host:port",
		"[service:x]\nprobe = dns://127.0.0.1:53/\n":          "dns probe is dns://server:port/name",
		"[service:x]\nprobe = dns://127.0.0.1:53\n":           "dns probe is dns://server:port/name",
		"[service:x]\nprobe = dns://127.0.0.1/example.test\n": "dns probe is dns://server:port/name",
		"[service:x]\nprobe = gopher://x\n":                   `unknown probe scheme "gopher"`,
		"[runbook:r]\ntitle = neither\n":                      "needs exactly one of file or url",
		"[runbook:r]\nfile = /r.md\nmatch = [a\n":             `bad match pattern "[a"`,
		"[runbook]\nfile = /r.md\n":                           "needs a name, e.g. [runbook:example]",
		"[web:x]\n":                                           "takes no name",
		"[vesper]\ntitle = a\n\n[web]\n\n[web2]\n":            "line 6 [web2]: unknown section",
		"[vesper]\ntitel = x\n":                               `line 1 [vesper]: unknown key "titel"`,
	}
	for src, want := range bad {
		_, err := parse(t, src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", src, want, err)
		}
	}
}

func TestProblemsAreCounted(t *testing.T) {
	_, err := parse(t, "[vesper]\nhistory = 9\n")
	if err == nil || !strings.HasPrefix(err.Error(), "1 problem:\n  ") {
		t.Errorf("one problem: %v", err)
	}
	_, err = parse(t, "[vesper]\nhistory = 9\nstate = relative\n")
	if err == nil || !strings.HasPrefix(err.Error(), "2 problems:\n  ") || strings.Count(err.Error(), "\n  ") != 2 {
		t.Errorf("two problems: %v", err)
	}
}

func TestProbeAndExpectDirectly(t *testing.T) {
	for _, p := range []string{"http://x", "https://x/path", "tcp://h:1", "dns://s:53/n"} {
		if err := ValidateProbe(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"", "x", "https://", "tcp://h", "dns://s:53/", "dns://s/n", "dns://s:53", "ftp://x"} {
		if err := ValidateProbe(p); err == nil {
			t.Errorf("%q should be refused", p)
		}
	}
	r, err := ParseExpect("100, 200-200 ,599,300-399")
	want := []Range{{100, 100}, {200, 200}, {599, 599}, {300, 399}}
	if err != nil || !reflect.DeepEqual(r, want) {
		t.Errorf("got %v %v", r, err)
	}
	// A number too large to hold is a bad range, not a status out of range.
	if _, err := ParseExpect("200-99999999999999999999"); err == nil || !strings.Contains(err.Error(), "bad range") {
		t.Errorf("an end that is not a number: %v", err)
	}
	for _, s := range []string{"99", "600", "200-600", "300-200", "", "200-", "-200", "a-b"} {
		if r, err := ParseExpect(s); err == nil {
			t.Errorf("%q should be refused, got %v", s, r)
		}
	}
}

func TestUsername(t *testing.T) {
	for _, ok := range []string{"o", "owner", "owner@example.test", "!", "~", long(64), "مالك"} {
		if !validUsername(ok) {
			t.Errorf("%q should be accepted", ok)
		}
	}
	for _, bad := range []string{"", long(65), "a b", " ", "a\tb", "a\nb", "a\x00b", "a\x1fb", "a\x7fb"} {
		if validUsername(bad) {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestDurationsAndNumbers(t *testing.T) {
	c, err := parse(t, "[vesper]\ninterval = 90s\nslow_interval = 1d\nhistory = 10\n"+
		"[homelab]\nalert_window = 36h\nevents_days = 7\n[timers]\nhistory_days = 0\n[web]\nsession_days = 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Interval != 90*time.Second || c.SlowInterval != 24*time.Hour || c.History != 10 {
		t.Errorf("vesper: %v %v %d", c.Interval, c.SlowInterval, c.History)
	}
	if c.Homelab.AlertWindow != 36*time.Hour || c.Homelab.EventsDays != 7 || c.Timers.HistoryDays != 0 || c.Web.SessionDays != 1 {
		t.Errorf("homelab, timers, web: %v %d %d %d", c.Homelab.AlertWindow, c.Homelab.EventsDays, c.Timers.HistoryDays, c.Web.SessionDays)
	}
	// A key set to nothing keeps the default.
	c, err = parse(t, "[vesper]\ninterval =\nhistory =\ntitle =\n[homelab]\nalert_window =\nenabled =\n[web]\ntrust_proxy =\n")
	if err != nil {
		t.Fatal(err)
	}
	d := Default()
	if c.Interval != d.Interval || c.History != d.History || c.Title != d.Title || c.Homelab.AlertWindow != d.Homelab.AlertWindow ||
		!c.Homelab.Enabled || c.Web.TrustProxy {
		t.Errorf("empty values: %+v", c)
	}
}

func TestBooleans(t *testing.T) {
	for _, v := range []string{"true", "yes", "on", "1", "TRUE", "Yes", "On"} {
		c, err := parse(t, "[web]\ntrust_proxy = "+v+"\n[docker]\nenabled = "+v+"\n")
		if err != nil || !c.Web.TrustProxy || !c.Docker.Enabled {
			t.Errorf("%s is true: %v", v, err)
		}
	}
	for _, v := range []string{"false", "no", "off", "0", "FALSE", "No", "Off"} {
		c, err := parse(t, "[web]\ntrust_proxy = "+v+"\n[docker]\nenabled = "+v+"\n[homelab]\nenabled = "+v+"\n")
		if err != nil || c.Web.TrustProxy || c.Docker.Enabled || c.Homelab.Enabled {
			t.Errorf("%s is false: %v", v, err)
		}
	}
	if _, err := parse(t, "[docker]\nenabled = 2\n"); err == nil || !strings.Contains(err.Error(), "line 1 [docker]: enabled: expected true or false") {
		t.Errorf("neither: %v", err)
	}
}

// Which services' runs are read from the journal: the ones the file names, or
// the homelab's own four, or none when the homelab is off.
func TestTimerHistory(t *testing.T) {
	c, err := parse(t, "[timers]\nhistory = a.service b.service\n")
	if err != nil || !reflect.DeepEqual(c.Timers.History, []string{"a.service", "b.service"}) || !c.Timers.Explicit {
		t.Errorf("named: %v %v %v", err, c.Timers.History, c.Timers.Explicit)
	}
	c, err = parse(t, "[homelab]\nenabled = false\n")
	if err != nil || len(c.Timers.History) != 0 || c.Timers.Explicit {
		t.Errorf("homelab off: %v %v", err, c.Timers.History)
	}
	c, err = parse(t, "[homelab]\nbackup_unit = b.service\ndrill_unit = d.service\nhealth_unit = h.service\nheartbeat_unit = p.service\n")
	if err != nil || !reflect.DeepEqual(c.Timers.History, []string{"b.service", "d.service", "h.service", "p.service"}) || c.Timers.Explicit {
		t.Errorf("the homelab's own: %v %v", err, c.Timers.History)
	}
	if got := nonEmpty("", "a", "", "b", ""); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("nonEmpty: %v", got)
	}
	if nonEmpty("", "") != nil {
		t.Error("nothing named, nothing returned")
	}
}

func TestEverySectionIsApplied(t *testing.T) {
	c, err := parse(t, `
[vesper]
state = /run/x/state.json
runbook_dir = /run/x/books
history = 120
[web]
listen = unix:/run/x/web.sock
password_hash_file = /etc/x/hash
cookie_secure = never
session_days = 30
trust_proxy = yes
[host]
mounts = / /srv
temp_file = /sys/t
temp_limit = 85.5
throttle_cmd = vcgencmd get_throttled
write_device = sda
[docker]
enabled = no
socket = /run/x/docker.sock
[homelab]
backup_conf = /etc/x/backups.conf
backup_status = /var/x/status
notify_state = /var/x/notify
maintenance_flag = /run/x/maintenance
manifest = /srv/x/MANIFEST
repo = /srv/x
health_unit = h.service
health_categories = disks certs
backup_unit = b.service
drill_unit = d.service
heartbeat_unit = p.service
notify_tag = x-notify
info_keys = a-* b-*
self_disabling = once.timer
events_days = 14
[timers]
show = a-* b-*
highlight = a-*
history_days = 7
[service:one]
note = the first
group = front
container = one
unit = one.service
probe = https://one.example.test
sni = one.example.test
expect = 200
url = https://one.example.test/
runbook = restore
[service:two]
unit = two.service
[runbook:restore]
title = Restore
url = https://example.test/restore
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.StatePath != "/run/x/state.json" || c.RunbookDir != "/run/x/books" || c.History != 120 {
		t.Errorf("vesper: %+v", c)
	}
	if want := (Web{Listen: "unix:/run/x/web.sock", Auth: "password", Username: "owner", PasswordHashFile: "/etc/x/hash",
		CookieSecure: "never", SessionDays: 30, TrustProxy: true}); c.Web != want {
		t.Errorf("web: %+v", c.Web)
	}
	if want := (Host{Mounts: []string{"/", "/srv"}, TempFile: "/sys/t", TempLimit: 85.5,
		ThrottleCmd: []string{"vcgencmd", "get_throttled"}, WriteDevice: "sda"}); !reflect.DeepEqual(c.Host, want) {
		t.Errorf("host: %+v", c.Host)
	}
	if c.Docker != (Docker{Enabled: false, Socket: "/run/x/docker.sock"}) {
		t.Errorf("docker: %+v", c.Docker)
	}
	h := c.Homelab
	if h.BackupConf != "/etc/x/backups.conf" || h.BackupStatus != "/var/x/status" || h.NotifyState != "/var/x/notify" ||
		h.MaintenanceFlag != "/run/x/maintenance" || h.Manifest != "/srv/x/MANIFEST" || h.Repo != "/srv/x" ||
		h.HealthUnit != "h.service" || h.BackupUnit != "b.service" || h.DrillUnit != "d.service" || h.HeartbeatUnit != "p.service" ||
		h.NotifyTag != "x-notify" || h.EventsDays != 14 ||
		!reflect.DeepEqual(h.HealthCategories, []string{"disks", "certs"}) || !reflect.DeepEqual(h.InfoKeys, []string{"a-*", "b-*"}) ||
		!reflect.DeepEqual(h.SelfDisabling, []string{"once.timer"}) {
		t.Errorf("homelab: %+v", h)
	}
	if len(h.Explicit) != 15 || !h.Named("manifest") || h.Named("enabled") || h.Named() {
		t.Errorf("the keys the file names: %v", h.Explicit)
	}
	if want := (Timers{Show: []string{"a-*", "b-*"}, Highlight: []string{"a-*"},
		History: []string{"b.service", "d.service", "h.service", "p.service"}, HistoryDays: 7}); !reflect.DeepEqual(c.Timers, want) {
		t.Errorf("timers: %+v", c.Timers)
	}
	want := []Service{
		{ID: "one", Title: "one", Note: "the first", Group: "front", Container: "one", Unit: "one.service",
			Probe: "https://one.example.test", SNI: "one.example.test", Expect: "200", URL: "https://one.example.test/", Runbook: "restore"},
		{ID: "two", Title: "two", Unit: "two.service"},
	}
	if !reflect.DeepEqual(c.Services, want) {
		t.Errorf("services: %+v", c.Services)
	}
	if !reflect.DeepEqual(c.Runbooks, []Runbook{{ID: "restore", Title: "Restore", URL: "https://example.test/restore", Match: []string{}}}) &&
		!reflect.DeepEqual(c.Runbooks, []Runbook{{ID: "restore", Title: "Restore", URL: "https://example.test/restore"}}) {
		t.Errorf("runbooks: %+v", c.Runbooks)
	}
}

// A list key set to nothing is an empty list, which is not the default.
func TestAnEmptyListIsNotTheDefault(t *testing.T) {
	c, err := parse(t, "[host]\nmounts =\n[timers]\nshow =\n")
	if err != nil || len(c.Host.Mounts) != 0 || len(c.Timers.Show) != 0 {
		t.Errorf("emptied lists: %v %v %v", err, c.Host.Mounts, c.Timers.Show)
	}
	c, err = parse(t, "[host]\ntemp_file = /sys/t\n[timers]\nhistory_days = 3\n")
	if err != nil || !reflect.DeepEqual(c.Host.Mounts, []string{"/"}) || !reflect.DeepEqual(c.Timers.Show, []string{"*"}) ||
		!reflect.DeepEqual(c.Timers.Highlight, []string{"homelab-*"}) {
		t.Errorf("lists left alone: %v %v %v", err, c.Host.Mounts, c.Timers)
	}
}

func TestMatchesAnyPattern(t *testing.T) {
	if Matches(nil, "a") || Matches([]string{"b", "c*"}, "a") {
		t.Error("no pattern matches")
	}
	if !Matches([]string{"b", "a"}, "a") || !Matches([]string{"[", "a"}, "a") {
		t.Error("the second pattern matches, also after one that is malformed")
	}
}

package collect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gallowforge/vesper/internal/config"
	"github.com/gallowforge/vesper/internal/journal"
	"github.com/gallowforge/vesper/internal/snapshot"
)

// The tests in this file and in mutation_collect_test.go pin the edges a
// mutation run found unpinned. docs/mutation-testing.md has the run.

// newCollector builds a collector from config text. Nothing it is given can
// reach the host: commands and the journal are answered by fakes.
func newCollector(t *testing.T, root, conf string) *Collector {
	t.Helper()
	cfg, err := config.FromINI(mustINI(t, conf))
	if err != nil {
		t.Fatal(err)
	}
	cfg.RunbookDir = filepath.Join(t.TempDir(), "runbooks")
	cfg.StatePath = filepath.Join(t.TempDir(), "state.json")
	c := New(cfg)
	sd := &fakeSystemd{}
	c.Root, c.Cmd, c.Journal = root, sd.cmd, (&fakeLog{}).run
	c.Now = func() time.Time { return now }
	c.Log = log.New(io.Discard, "", 0)
	return c
}

// fakeSystemd answers systemctl from a table of units. A unit it does not
// know reads "not-found", as on a real host.
type fakeSystemd struct {
	mu     sync.Mutex
	units  map[string]string // unit -> its properties, one per line
	timers string            // the JSON list-timers prints
	git    string
	gitErr error
	delay  time.Duration
	calls  []string
}

func (f *fakeSystemd) cmd(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case name == "git":
		return []byte(f.git), f.gitErr
	case name == "systemctl" && len(args) > 0 && args[0] == "list-timers":
		time.Sleep(f.delay)
		if f.timers == "" {
			return []byte("[]"), nil
		}
		return []byte(f.timers), nil
	case name == "systemctl" && len(args) > 0 && args[0] == "show":
		var out strings.Builder
		for _, u := range args[len(args)-countUnits(args):] {
			if u == "" {
				return nil, fmt.Errorf("Failed to mangle name: Invalid argument")
			}
			if props, ok := f.units[u]; ok {
				out.WriteString("Id=" + u + "\n" + props + "\n\n")
			} else {
				out.WriteString("Id=" + u + "\nLoadState=not-found\nActiveState=inactive\nSubState=dead\n\n")
			}
		}
		return []byte(out.String()), nil
	}
	return nil, fmt.Errorf("unexpected command %s %v", name, args)
}

func (f *fakeSystemd) called(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// fakeLog answers journalctl: the lines of a unit on the first read, nothing
// on a read that continues from a cursor.
type fakeLog struct {
	mu     sync.Mutex
	units  map[string][]string
	notify []string
	delay  time.Duration
	calls  []string
}

func (f *fakeLog) run(_ context.Context, args []string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(args, " "))
	time.Sleep(f.delay)
	var lines []string
	for i, a := range args {
		switch {
		case strings.HasPrefix(a, "--after-cursor="):
			return nil, nil
		case a == "-u" && i+1 < len(args):
			lines = f.units[args[i+1]]
		case strings.HasPrefix(a, "SYSLOG_IDENTIFIER="):
			lines = f.notify
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// since returns the start of the window the first read of a query asked for.
func (f *fakeLog) since(t *testing.T, match string) time.Time {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if !strings.HasSuffix(c, " "+match) {
			continue
		}
		for _, a := range strings.Fields(c) {
			if v, ok := strings.CutPrefix(a, "--since=@"); ok {
				var n int64
				fmt.Sscan(v, &n)
				return time.Unix(n, 0).UTC()
			}
		}
	}
	t.Fatalf("no first read of %q among %q", match, f.calls)
	return time.Time{}
}

func (f *fakeLog) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// ---- the day line ----

func TestDayLineEdges(t *testing.T) {
	t0 := time.Date(2026, 3, 10, 7, 40, 0, 0, time.UTC)
	var d dayLine
	d.mark(t0, 'x')
	if got := d.mark(t0.Add(snapshot.DaySlots*snapshot.DaySlot), 'u'); got != "u" {
		t.Errorf("a sample exactly a day later starts the line again, got %d marks", len(got))
	}
	var e dayLine
	e.mark(t0, 'x')
	want := "x" + strings.Repeat("?", snapshot.DaySlots-2) + "u"
	if got := e.mark(t0.Add((snapshot.DaySlots-1)*snapshot.DaySlot), 'u'); got != want {
		t.Errorf("one slot short of a day, the old mark is still the first of %d: %q...", len(got), got[:4])
	}

	// Up and off are equally fine: the later of the two stands. A worse mark stays.
	var f dayLine
	f.mark(t0, 'u')
	if got := f.mark(t0.Add(time.Second), 'o'); got != "o" {
		t.Errorf("off after up in one slot: %q", got)
	}
	if got := f.mark(t0.Add(2*time.Second), 'u'); got != "u" {
		t.Errorf("up after off in one slot: %q", got)
	}
	f.mark(t0.Add(3*time.Second), '?')
	if got := f.mark(t0.Add(4*time.Second), 'u'); got != "?" {
		t.Errorf("unknown is worse than up and stays: %q", got)
	}
	// the clock stepped back: the sample goes into the newest slot
	if got := f.mark(t0.Add(-time.Hour), 'x'); got != "x" {
		t.Errorf("a sample from before the newest slot: %q", got)
	}

	// A seed longer than a day keeps its newest part.
	seed := strings.Repeat("x", 12) + strings.Repeat("u", snapshot.DaySlots)
	if got := seedDay(seed, t0).mark(t0, 'u'); got != strings.Repeat("u", snapshot.DaySlots) {
		t.Errorf("a long seed: %d marks, starting %q", len(got), got[:4])
	}
}

func TestDayMarkFollowsTheNewestBeat(t *testing.T) {
	c := newCollector(t, t.TempDir(), oneService)
	if got := c.dayMark("a", "", now); got != "?" {
		t.Errorf("no beat yet: %q", got)
	}
	if got := c.dayMark("b", "uux", now); got != "x" {
		t.Errorf("the newest beat: %q", got)
	}
	if got := c.dayMark("b", "uuxu", now.Add(5*time.Minute)); got != "xu" {
		t.Errorf("the next slot: %q", got)
	}
}

// ---- containers and units, as text ----

func TestAgoShort(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                               "0s",
		59 * time.Second:                "59s",
		time.Minute:                     "1m",
		59*time.Minute + 59*time.Second: "59m",
		time.Hour:                       "1h",
		47*time.Hour + 59*time.Minute:   "47h",
		48 * time.Hour:                  "2d",
		72 * time.Hour:                  "3d",
	} {
		if got := agoShort(d); got != want {
			t.Errorf("agoShort(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestContainerDetail(t *testing.T) {
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	y2k := time.Date(2000, 6, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		c          container
		configured bool
		state      string
		detail     string
	}{
		{container{State: "running", Health: "healthy", StartedAt: ago(3 * time.Hour)}, true, "up", "healthy · up 3h"},
		{container{State: "running", StartedAt: ago(3 * time.Hour)}, false, "up", "running · up 3h"},
		{container{State: "running", Health: "starting", StartedAt: ago(20 * time.Second)}, true, "degraded", "health check starting · up 20s"},
		{container{State: "running", Health: "unhealthy", Streak: 3}, true, "down", "unhealthy · 3 failed checks"},
		{container{State: "running"}, true, "up", "running · up "},
		{container{State: "restarting", ExitCode: 1}, true, "down", "restarting · exit 1"},
		{container{State: "paused"}, true, "degraded", "paused"},
		{container{State: "exited", EndedAt: ago(30 * time.Minute)}, false, "off", "exited 0 · 30m ago"},
		{container{State: "exited", EndedAt: ago(30 * time.Minute)}, true, "down", "exited (0) · 30m ago"},
		{container{State: "exited", ExitCode: 137}, false, "down", "exited"},
		{container{State: "dead", ExitCode: 1, EndedAt: time.Unix(0, 0)}, false, "down", "dead"},
		{container{State: "created", EndedAt: y2k}, true, "down", "created (0) · " + agoShort(now.Sub(y2k)) + " ago"},
		{container{State: "created", EndedAt: ago(time.Minute)}, false, "down", "created (0) · 1m ago"},
		{container{State: "removing"}, true, "unknown", "removing"},
	}
	for _, tc := range cases {
		state, detail := containerState(tc.c, tc.configured, now)
		if state != tc.state || detail != tc.detail {
			t.Errorf("%+v configured=%v: got %s %q, want %s %q", tc.c, tc.configured, state, detail, tc.state, tc.detail)
		}
	}
}

func TestUnitStateAndDetail(t *testing.T) {
	at := func(d time.Duration) string { return fmt.Sprintf("@%d", now.Add(-d).Unix()) }
	cases := []struct {
		p      unitProps
		state  string
		detail string
		since  time.Duration // 0: none
	}{
		{unitProps{"ActiveState": "active", "SubState": "running", "StateChangeTimestamp": at(2 * time.Hour)}, "up", "running · 2h", 2 * time.Hour},
		{unitProps{"ActiveState": "active", "SubState": "running", "StateChangeTimestamp": at(2 * time.Hour), "NRestarts": "0"}, "up", "running · 2h", 2 * time.Hour},
		{unitProps{"ActiveState": "active", "SubState": "running", "StateChangeTimestamp": at(2 * time.Hour), "NRestarts": "1"}, "up", "running · 2h · 1 restart", 2 * time.Hour},
		{unitProps{"ActiveState": "active", "SubState": "running", "StateChangeTimestamp": at(2 * time.Hour), "NRestarts": "3"}, "up", "running · 2h · 3 restarts", 2 * time.Hour},
		{unitProps{"ActiveState": "active", "SubState": "exited", "StateChangeTimestamp": at(2 * time.Hour), "NRestarts": "2"}, "up", "done · 2h", 2 * time.Hour},
		{unitProps{"ActiveState": "activating", "SubState": "start", "StateChangeTimestamp": "@0", "ActiveEnterTimestamp": at(30 * time.Second)}, "degraded", "activating · 30s", 30 * time.Second},
		{unitProps{"ActiveState": "reloading"}, "degraded", "reloading", 0},
		{unitProps{"ActiveState": "failed", "Result": "exit-code", "StateChangeTimestamp": at(5 * time.Minute)}, "down", "failed (exit-code) · 5m", 5 * time.Minute},
		{unitProps{"ActiveState": "inactive", "LoadState": "not-found", "UnitFileState": "disabled"}, "unknown", "unit not found", 0},
		{unitProps{"ActiveState": "inactive", "LoadState": "loaded", "UnitFileState": "disabled"}, "off", "disabled", 0},
		{unitProps{"ActiveState": "inactive", "LoadState": "loaded", "UnitFileState": "enabled", "StateChangeTimestamp": at(5 * time.Minute)}, "down", "inactive · 5m", 5 * time.Minute},
		{unitProps{"ActiveState": "deactivating", "SubState": "stop-sigterm"}, "unknown", "deactivating/stop-sigterm", 0},
		{unitProps{}, "unknown", "/", 0},
	}
	for _, tc := range cases {
		state, detail, since := unitState(tc.p, now)
		want := time.Time{}
		if tc.since > 0 {
			want = now.Add(-tc.since)
		}
		if state != tc.state || detail != tc.detail || !since.Equal(want) {
			t.Errorf("%v: got %s %q since %v, want %s %q since %v", tc.p, state, detail, since, tc.state, tc.detail, want)
		}
	}
}

func TestSystemdValues(t *testing.T) {
	for _, v := range []string{"", "0", "@0", "@-5", "soon", "@soon"} {
		if !unixProp(v).IsZero() {
			t.Errorf("unixProp(%q) is no time", v)
		}
	}
	if got := unixProp("@1794016801"); !got.Equal(time.Unix(1794016801, 0)) || got.Location() != time.UTC {
		t.Errorf("unixProp: %v", got)
	}
	zero, minus, second := int64(0), int64(-1), int64(1_000_000)
	if usTime(nil) != nil || usTime(&zero) != nil || usTime(&minus) != nil {
		t.Error("no time, zero and a negative number are no time")
	}
	if got := usTime(&second); got == nil || !got.Equal(time.Unix(1, 0)) {
		t.Errorf("a million microseconds: %v", got)
	}

	long := strings.Repeat("x", 100_000)
	p := parseShow([]byte("Id=a.service\nDescription=" + long + "\nExecStart=a=b\nnot a property\n\nActiveState=orphan\n\nId=b.timer\nUnitFileState=enabled"))
	if len(p) != 2 || p["a.service"]["Description"] != long || p["a.service"]["ExecStart"] != "a=b" || p["b.timer"]["UnitFileState"] != "enabled" {
		t.Errorf("parseShow: %d units, description of %d characters", len(p), len(p["a.service"]["Description"]))
	}
}

// ---- the host ----

func TestHostFigures(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	write(t, root, "proc/loadavg", "0.12 0.20 0.18 1/400 999\n", 0o644)
	h, err := hostOf(t, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if h.Load != [3]float64{0.12, 0.2, 0.18} || h.UptimeS != 86400 || h.Kernel != "6.12.0" || h.CPUPct != nil {
		t.Errorf("load, uptime, kernel, and no CPU share on the first reading: %+v", h)
	}

	// Files that say less than usual are read as far as they go.
	write(t, root, "proc/loadavg", "0.50 0.40\n", 0o644)
	write(t, root, "proc/uptime", "", 0o644)
	write(t, root, "proc/meminfo", "MemTotal: 5\nMemAvailable:\nno colon here\nSwapTotal: 7 kB\nSwapFree: 3 MB\n", 0o644)
	h, err = hostOf(t, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if h.Load != [3]float64{0.5, 0.4, 0} || h.UptimeS != 0 {
		t.Errorf("a short loadavg and an empty uptime: %+v", h)
	}
	if h.MemTotal != 5 || h.MemAvail != 0 || h.SwapTotal != 7*1024 || h.SwapFree != 3 {
		t.Errorf("only kB is multiplied: %+v", h)
	}

	os.Remove(filepath.Join(root, "proc/loadavg"))
	os.Remove(filepath.Join(root, "proc/meminfo"))
	if _, err := hostOf(t, root, ""); err == nil || err.Error() != "could not read loadavg, meminfo" {
		t.Errorf("what could not be read is named: %v", err)
	}
}

func TestCPUShare(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	c := collectorOf(t, root, "")
	read := func(line string) *float64 {
		t.Helper()
		write(t, root, "proc/stat", line+"\ncpu0 1 1 1 1\ncpu1 1 1 1 1\n", 0o644)
		h, err := c.readHost(context.Background(), now)
		if err != nil {
			t.Fatal(err)
		}
		return h.CPUPct
	}
	if got := read("cpu  100 0 100 800 0 0 0 0 0 0"); got != nil {
		t.Errorf("the first reading has nothing to compare with: %v", *got)
	}
	if got := read("cpu  100 0 100 800 0 0 0 0 0 0"); got != nil {
		t.Errorf("counters that did not move give no share: %v", *got)
	}
	// 200 ticks passed, 100 of them idle or waiting for a disk; guest time is not counted again
	if got := read("cpu  150 0 150 850 50 0 0 0 1000 1000"); got == nil || *got != 50 {
		t.Errorf("half busy: %s", deg(got))
	}
	if got := read("cpu  150 0 150 950 50 0 0 0 1000 1000"); got == nil || *got != 0 {
		t.Errorf("all idle: %s", deg(got))
	}
	// a counter that stepped back must not turn into a negative share
	if got := read("cpu  140 0 150 1000 50 0 0 0 1000 1000"); got == nil || *got != 0 {
		t.Errorf("more idle time than time: %s", deg(got))
	}
	if got := read("cpu  100 0 100 800 0 0 0 0 0 0"); got != nil {
		t.Errorf("counters that went back to an earlier total: %v", *got)
	}
}

func TestCPUCount(t *testing.T) {
	root := procOf(t, 1, 8, "6.12.0", "Some Linux")
	write(t, root, "proc/stat", "cpu  1 2 3 4\ncpu0 1\ncpu9 1\ncpu10 1\n\ncpu\ncp\nabc def\nxyz1 0\ncpux 1\nintr 5\n", 0o644)
	h, err := hostOf(t, root, "")
	if err != nil || h.CPUs != 3 {
		t.Errorf("cpu0, cpu9 and cpu10 are the threads: %d %v", h.CPUs, err)
	}
}

func TestWriteRate(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	c := collectorOf(t, root, "write_device = sda")
	day := 24 * time.Hour
	const gib8 = 8 << 30 / 512 // sectors in 8 GiB
	read := func(at time.Duration, stat string) *float64 {
		t.Helper()
		if stat == "" {
			os.Remove(filepath.Join(root, "sys/block/sda/stat"))
		} else {
			write(t, root, "sys/block/sda/stat", stat+"\n", 0o644)
		}
		h, err := c.readHost(context.Background(), now.Add(at))
		if err != nil || h.WriteDevice != "sda" {
			t.Fatalf("%v %+v", err, h)
		}
		return h.WritesGiBd
	}
	sectors := func(n int) string { return fmt.Sprintf("1 2 3 4 5 6 %d 8 9 10 11", n) }
	is := func(what string, got *float64, want float64) {
		t.Helper()
		if got == nil || math.Abs(*got-want) > 1e-9 {
			t.Errorf("%s: got %s, want %v", what, deg(got), want)
		}
	}
	none := func(what string, got *float64) {
		t.Helper()
		if got != nil {
			t.Errorf("%s: got %v, want no rate", what, *got)
		}
	}
	none("the first reading", read(0, sectors(1000)))
	none("a second reading at the same instant", read(0, sectors(5000)))
	is("8 GiB in a day", read(day, sectors(5000+gib8)), 8)
	is("then 28: nine parts old, one part new", read(2*day, sectors(5000+gib8+28*gib8/8)), 10)
	is("a day with no writes", read(3*day, sectors(5000+gib8+28*gib8/8)), 9)
	none("a counter that started again", read(4*day, sectors(100)))
	is("the rate goes on from the new count", read(5*day, sectors(100+gib8)), 8.9)
	none("a stat file cut short", read(6*day, "1 2 3 4 5 6"))
	is("two days since the last count", read(7*day, sectors(100+3*gib8)), 8.9*0.9+0.8)
	none("no stat file", read(8*day, ""))
}

func TestThrottleCommand(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	c := collectorOf(t, root, "throttle_cmd = vcgencmd get_throttled")
	var ran []string
	answer, fail := "throttled=0x50005\n", error(nil)
	c.Cmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err // the command is given time to answer
		}
		ran = append(ran, name+" "+strings.Join(args, " "))
		return []byte(answer), fail
	}
	h, err := c.readHost(context.Background(), now)
	if err != nil || h.Throttled == nil || *h.Throttled != "0x50005" || !reflect.DeepEqual(ran, []string{"vcgencmd get_throttled"}) {
		t.Errorf("the value after the equals sign: %v %+v %v", err, h.Throttled, ran)
	}
	answer = " 0x0 \n"
	if h, _ := c.readHost(context.Background(), now); h.Throttled == nil || *h.Throttled != "0x0" {
		t.Errorf("a bare value: %+v", h.Throttled)
	}
	fail = errors.New("not found")
	if h, err := c.readHost(context.Background(), now); h.Throttled != nil || err == nil || err.Error() != "could not read throttle_cmd" {
		t.Errorf("a command that fails: %v %+v", err, h.Throttled)
	}
}

func TestDisksOfOneKindAreNotOneDisk(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	for _, d := range []string{"a", "b", "c", "d", "e"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	write(t, root, "proc/self/mountinfo", strings.Join([]string{
		"36 35 0:30 / /a rw,noatime - tmpfs tmpfs rw",
		"37 35 0:31 / /b rw,noatime - tmpfs tmpfs rw",
		"38 35 8:1 / /c rw,noatime - ext4 /dev/sda1 rw",
		"39 35 8:1 /sub /d rw,noatime - ext4 /dev/sda1 rw",
	}, "\n")+"\n", 0o644)
	h, err := hostOf(t, root, "mounts = /a /b /c /d /e /missing")
	if err == nil || err.Error() != "could not read statfs /missing" {
		t.Errorf("a mount point that is not there: %v", err)
	}
	var got []string
	for _, d := range h.Disks {
		got = append(got, d.Mount+" "+d.FS)
	}
	// two tmpfs are two disks; two mounts of /dev/sda1 are one; /e is not in the list of mounts
	if want := []string{"/a tmpfs", "/b tmpfs", "/c ext4", "/e "}; !reflect.DeepEqual(got, want) {
		t.Errorf("disks: %q, want %q", got, want)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(root, &st); err != nil {
		t.Fatal(err)
	}
	bsize := int64(st.Bsize)
	for _, d := range h.Disks {
		free := d.Size - d.Used
		if d.Size <= 0 || d.Size%bsize != 0 || free%bsize != 0 || free < 0 || (st.Bavail > 0 && free < bsize) {
			t.Errorf("%s: size %d, used %d: both are whole blocks of %d bytes", d.Mount, d.Size, d.Used, bsize)
		}
	}
}

func TestMountInfoLines(t *testing.T) {
	root := t.TempDir()
	write(t, root, "proc/self/mountinfo", strings.Join([]string{
		"36 35 98:0 / /five - ext4 /dev/a",
		"36 35 98:0 /four - ext4 /dev/b",
		"36 35 98:0 / /one-after rw - ext4",
		"36 35 98:0 / /no-dash rw ext4 /dev/c rw",
		`36 35 98:0 / /with\040space rw shared:1 - xfs /dev/d rw`,
		"36 35 98:0 / /twice rw - ext4 /dev/e rw",
		"36 35 98:0 / /twice rw - btrfs /dev/f rw",
		"",
	}, "\n"), 0o644)
	want := map[string]mountInfo{
		"/five":       {"ext4", "/dev/a"},
		"/with space": {"xfs", "/dev/d"},
		"/twice":      {"btrfs", "/dev/f"},
	}
	if got := readMounts(root); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if readMounts(t.TempDir()) != nil {
		t.Error("no mountinfo, no mounts")
	}
	for in, want := range map[string]string{
		`/plain`:           "/plain",
		`/a\040b`:          "/a b",
		`/a\040`:           "/a ",
		`/a\04`:            `/a\04`,
		`/a\0`:             `/a\0`,
		`/a\`:              `/a\`,
		`/a\999b`:          `/a\999b`,
		`/a123\040b`:       "/a123 b",
		`/t\011ab\134here`: "/t\tab\\here",
	} {
		if got := unescapeMount(in); got != want {
			t.Errorf("unescapeMount(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMilliDegrees(t *testing.T) {
	dir := t.TempDir()
	for text, want := range map[string]float64{"-100000": -100, "250000": 250, " 45500\n": 45.5, "0": 0} {
		write(t, dir, "v", text, 0o644)
		if got, ok := milli(filepath.Join(dir, "v")); !ok || got != want {
			t.Errorf("%q: got %v %v, want %v", text, got, ok, want)
		}
	}
	for _, text := range []string{"-100001", "250001", "warm", ""} {
		write(t, dir, "v", text, 0o644)
		if got, ok := milli(filepath.Join(dir, "v")); ok || got != 0 {
			t.Errorf("%q is no temperature: got %v %v", text, got, ok)
		}
	}
	if _, ok := milli(filepath.Join(dir, "absent")); ok {
		t.Error("no file, no temperature")
	}
}

func TestSensorChoices(t *testing.T) {
	// Chips are taken in the order of their numbers, not of their names as text.
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	chip(t, root, 10, "k10temp", map[string]string{"temp1_input": "60000"})
	chip(t, root, 2, "k10temp", map[string]string{"temp1_input": "40000", "temp1_crit": "0"})
	h, _ := hostOf(t, root, "")
	if deg(h.TempC) != "40" || h.TempSensor != "k10temp" || h.TempLimitC != nil {
		t.Errorf("hwmon2 comes before hwmon10, and a limit of zero is no limit: %s %s limit %s", deg(h.TempC), h.TempSensor, deg(h.TempLimitC))
	}
	chip(t, root, 2, "k10temp", map[string]string{"temp1_input": "40000", "temp1_crit": "95000"})
	if h, _ := hostOf(t, root, ""); deg(h.TempLimitC) != "95" {
		t.Errorf("the limit the chip states: %s", deg(h.TempLimitC))
	}

	// Thermal zones: the first kind in Vesper's list that a zone has, not the last zone that matches any.
	root = procOf(t, 2, 8, "6.12.0", "Some Linux")
	zone := func(n int, kind, temp string) {
		dir := fmt.Sprintf("sys/class/thermal/thermal_zone%d/", n)
		write(t, root, dir+"type", kind+"\n", 0o644)
		write(t, root, dir+"temp", temp+"\n", 0o644)
	}
	zone(0, "acpitz", "30000")
	zone(1, "x86_pkg_temp", "50000")
	zone(2, "cpu-thermal", "70000")
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_0_type", "passive\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_0_temp", "80000\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_1_type", "critical\n", 0o644)
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_1_temp", "0\n", 0o644)
	// a board that is not a Raspberry Pi gets no Raspberry Pi limit
	write(t, root, "sys/firmware/devicetree/base/model", "Orange Pi 5\x00", 0o644)
	h, _ = hostOf(t, root, "")
	if deg(h.TempC) != "50" || h.TempSensor != "x86_pkg_temp" || h.TempLimitC != nil {
		t.Errorf("zone 1: %s %s limit %s", deg(h.TempC), h.TempSensor, deg(h.TempLimitC))
	}
	write(t, root, "sys/class/thermal/thermal_zone1/trip_point_1_temp", "105000\n", 0o644)
	if h, _ := hostOf(t, root, ""); deg(h.TempLimitC) != "105" {
		t.Errorf("the zone's critical trip point: %s", deg(h.TempLimitC))
	}
}

func TestDriveSensors(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	link := func(n int, target string) {
		t.Helper()
		dir := filepath.Join(root, "sys/devices", target)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir, filepath.Join(root, fmt.Sprintf("sys/class/hwmon/hwmon%d/device", n))); err != nil {
			t.Fatal(err)
		}
	}
	chip(t, root, 3, "nvme", map[string]string{"temp1_input": "35000", "temp1_crit": "0"})
	link(3, "nvme0")
	chip(t, root, 4, "nvme", map[string]string{"temp1_input": "36000", "temp1_crit": "84850"})
	link(4, "pci0000:00")
	chip(t, root, 5, "drivetemp", map[string]string{"temp1_input": "31000"})
	os.MkdirAll(filepath.Join(root, "sys/class/hwmon/hwmon5/device/block/sda"), 0o755)
	chip(t, root, 6, "drivetemp", map[string]string{"temp1_crit": "70000"})
	chip(t, root, 7, "acpitz", map[string]string{"temp1_input": "20000"})
	h, err := hostOf(t, root, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range h.Sensors {
		got = append(got, fmt.Sprintf("%s %v limit %s", s.Name, s.C, deg(s.LimitC)))
	}
	// no CPU sensor on this host, and the drives are still read
	want := []string{"nvme0 35 limit none", "nvme4 36 limit 84.85", "sda 31 limit none"}
	if h.TempC != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("drives: %q, want %q (CPU %s)", got, want, deg(h.TempC))
	}
}

// ---- backups, notify states, the MANIFEST ----

func TestBackupsConfLines(t *testing.T) {
	base, sets := parseBackupsConf([]byte(`# a comment
; another

[defaults]
base = /srv/backups
keep = 3
[ a ]
type = sqlite
base = /elsewhere
include = [a-z]
[unclosed
max_age_h = 0
not a pair
[b]
max_age_h = -5
[c]
max_age_h = 72
keep = seven
`))
	want := []backupSetConf{{Name: "a", Type: "sqlite", MaxAgeH: 48}, {Name: "b", MaxAgeH: 48}, {Name: "c", MaxAgeH: 72}}
	if base != "/srv/backups" || !reflect.DeepEqual(sets, want) {
		t.Errorf("base %q, sets %+v", base, sets)
	}
}

func TestBackupStatusFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "etc/homelab/backups.conf", "[defaults]\nbase = /srv/backups\n[a]\n[b]\n[c]\ntype = dir\nkeep = 2\n[d]\n", 0o644)
	write(t, root, "var/status/a", "epoch=0\nbytes=5\nmembers=2\nrows_x=7\nrows_bad=many\nfile=/x\nnot a pair\n", 0o600)
	write(t, root, "var/status/b", "epoch=-5\nbytes=lots\n", 0o600)
	write(t, root, "var/status/c", fmt.Sprintf(" epoch=%d \n", now.Unix()), 0o600)
	c := newCollector(t, root, oneService)
	c.slow.homelab = config.Homelab{BackupConf: "/etc/homelab/backups.conf", BackupStatus: "/var/status"}
	sets, err := c.readBackups()
	if err != nil || len(sets) != 4 {
		t.Fatalf("%v %+v", err, sets)
	}
	a, b, cc, d := sets[0], sets[1], sets[2], sets[3]
	if a.LastOK != nil || a.Bytes != 5 || !reflect.DeepEqual(a.Checks, map[string]int{"members": 2, "rows_x": 7}) {
		t.Errorf("a: an epoch of zero is no time, and only members and rows_ are checks: %+v", a)
	}
	if b.LastOK != nil || b.Bytes != 0 || b.Checks != nil {
		t.Errorf("b: a negative epoch is no time: %+v", b)
	}
	if cc.LastOK == nil || !cc.LastOK.Equal(now) || cc.Type != "dir" || cc.Keep != 2 || cc.MaxAgeH != 48 {
		t.Errorf("c: %+v", cc)
	}
	if d.LastOK != nil || d.Name != "d" {
		t.Errorf("d has no status file: %+v", d)
	}
	c.slow.homelab.BackupConf = "/etc/homelab/absent.conf"
	if _, err := c.readBackups(); err == nil || !strings.HasPrefix(err.Error(), "backup config: ") {
		t.Errorf("no config: %v", err)
	}
}

func TestNotifyStateFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "var/notify/health-a", "opened= 100 \nlast_ok=200\nlast_try=0\n", 0o644)
	write(t, root, "var/notify/.hidden", "opened=100\n", 0o644)
	write(t, root, "var/notify/half.tmp.1", "opened=100\n", 0o644)
	write(t, root, "var/notify/zero", "opened=0\n", 0o644)
	write(t, root, "var/notify/negative", "opened=-5\n", 0o644)
	write(t, root, "var/notify/empty", "", 0o644)
	os.MkdirAll(filepath.Join(root, "var/notify/folder"), 0o755)
	c := newCollector(t, root, oneService)
	c.slow.homelab = config.Homelab{NotifyState: "/var/notify"}
	got, err := c.readNotifyStates()
	want := []journal.NotifyState{{Key: "health-a", Opened: time.Unix(100, 0).UTC(), LastOK: time.Unix(200, 0).UTC()}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v %v", got, err)
	}
	c.slow.homelab.NotifyState = "/var/absent"
	if got, err := c.readNotifyStates(); got != nil || err != nil {
		t.Errorf("no folder is no open incident: %+v %v", got, err)
	}
	if !epoch("0").IsZero() || !epoch("-5").IsZero() || !epoch("x").IsZero() || !epoch(" 12 ").Equal(time.Unix(12, 0)) {
		t.Error("epoch")
	}
}

func TestManifestLines(t *testing.T) {
	entries, ignored := parseManifest([]byte("# comment\n\n   \nignore\nignore etc/secrets.env and more\nshort 0644 root\netc/four 0644 root root\netc/five 0755 www data hook\n#etc/off 0644 root root\n"))
	want := []manifestEntry{{"etc/four", "0644", "root", "root"}, {"etc/five", "0755", "www", "data"}}
	if !reflect.DeepEqual(entries, want) || !reflect.DeepEqual(ignored, []string{"etc/secrets.env"}) {
		t.Errorf("entries %+v, ignored %v", entries, ignored)
	}
}

// driftRoot lays out a repo whose MANIFEST lists the given lines; every file
// it names is written to the repo and to the live tree, the same in both.
func driftRoot(t *testing.T, lines ...string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "srv/stack/_host/MANIFEST", strings.Join(lines, "\n")+"\n", 0o644)
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) < 4 || strings.HasPrefix(f[0], "repo-less/") {
			continue
		}
		write(t, root, "srv/stack/_host/"+f[0], "same\n", 0o644)
		write(t, root, f[0], "same\n", 0o644)
	}
	return root
}

func TestDriftTimers(t *testing.T) {
	root := driftRoot(t,
		"etc/a.conf 0644 root root -",
		"etc/systemd/system/on.timer 0644 root root -",
		"etc/systemd/system/static.timer 0644 root root -",
		"etc/systemd/system/linked.timer 0644 root root -",
		"etc/systemd/system/off.timer 0644 root root -",
		"etc/systemd/system/masked.timer 0644 root root -",
		"etc/systemd/system/unknown.timer 0644 root root -",
		"etc/systemd/system/once.timer 0644 root root -",
		"etc/systemd/system/unit.service 0644 root root -",
		"opt/other.timer 0644 root root -",
		"short 0644 root",
	)
	c := newCollector(t, root, oneService)
	sd := &fakeSystemd{units: map[string]string{
		"on.timer": "UnitFileState=enabled", "static.timer": "UnitFileState=static", "linked.timer": "UnitFileState=linked",
		"off.timer": "UnitFileState=disabled", "masked.timer": "UnitFileState=masked", "once.timer": "UnitFileState=disabled",
		"unit.service": "UnitFileState=disabled", "other.timer": "UnitFileState=disabled",
	}, gitErr: errors.New("not a git repository")}
	c.Cmd = sd.cmd
	c.slow.homelab = config.Homelab{Manifest: "/srv/stack/_host/MANIFEST", Repo: "/srv/stack", SelfDisabling: []string{"once.*"}}
	d := c.readDrift(context.Background(), now)
	if d.Result != "drift" || d.Tracked != 10 || len(d.Files) != 0 || !reflect.DeepEqual(d.Disabled, []string{"off.timer", "masked.timer"}) {
		t.Errorf("only the timers that are off count: %+v", d)
	}
	if d.Uncommitted != -1 || d.Error != "" || d.Checked == nil || !d.Checked.Equal(now) {
		t.Errorf("git could not be asked, so the count is not known: %+v", d)
	}
	asked := sd.called("systemctl show")
	want := "systemctl show --timestamp=unix -p Id,UnitFileState -- on.timer static.timer linked.timer off.timer masked.timer unknown.timer once.timer"
	if len(asked) != 1 || asked[0] != want {
		t.Errorf("only timers under etc/systemd/system are asked about:\n got  %q\n want %q", asked, want)
	}
	if git := sd.called("git"); len(git) != 1 || git[0] != "git --no-optional-locks -c safe.directory=* -C "+filepath.Join(root, "srv/stack")+" status --porcelain" {
		t.Errorf("git: %q", git)
	}

	sd.gitErr, sd.git = nil, "\n M a\n\n?? b\n   \n"
	if d := c.readDrift(context.Background(), now); d.Uncommitted != 2 {
		t.Errorf("two lines of git status: %d", d.Uncommitted)
	}
	c.slow.homelab.Repo = ""
	if d := c.readDrift(context.Background(), now); d.Uncommitted != -1 || len(sd.called("git")) != 2 {
		t.Errorf("no repo named, git is not asked: %d", d.Uncommitted)
	}
}

func TestDriftResult(t *testing.T) {
	cases := []struct {
		name   string
		lines  []string
		result string
		files  int
	}{
		{"everything the same", []string{"etc/a.conf 0644 root root -", "etc/systemd/system/on.timer 0644 root root -"}, "clean", 0},
		{"a timer that is off", []string{"etc/a.conf 0644 root root -", "etc/systemd/system/off.timer 0644 root root -"}, "drift", 0},
		{"a file the repo lacks", []string{"etc/a.conf 0644 root root -", "repo-less/b.conf 0644 root root"}, "drift", 1},
		{"nothing tracked", []string{"# nothing"}, "clean", 0},
	}
	for _, tc := range cases {
		c := newCollector(t, driftRoot(t, tc.lines...), oneService)
		c.Cmd = (&fakeSystemd{units: map[string]string{"on.timer": "UnitFileState=enabled", "off.timer": "UnitFileState=disabled"}}).cmd
		c.slow.homelab = config.Homelab{Manifest: "/srv/stack/_host/MANIFEST"}
		d := c.readDrift(context.Background(), now)
		if d.Result != tc.result || len(d.Files) != tc.files {
			t.Errorf("%s: %+v", tc.name, d)
		}
		if tc.files == 1 && (d.Files[0] != snapshot.DriftFile{Path: "/repo-less/b.conf", State: "not-in-repo"}) {
			t.Errorf("%s: %+v", tc.name, d.Files)
		}
	}
}

// Without a test root the owner of a live file is compared too. The live file
// here is one the test made, so its owner is whoever runs the test.
func TestDriftOwner(t *testing.T) {
	me, err := user.Current()
	if err != nil || me.Username == "" {
		t.Skip("the user running the test has no name to compare")
	}
	dir := t.TempDir()
	live := filepath.Join(dir, "live", "app.conf")
	entry := strings.TrimPrefix(live, "/")
	write(t, dir, "live/app.conf", "same\n", 0o644)
	write(t, dir, "repo/_host/"+entry, "same\n", 0o644)
	c := newCollector(t, "", oneService)
	c.slow.homelab = config.Homelab{Manifest: filepath.Join(dir, "repo/_host/MANIFEST")}

	write(t, dir, "repo/_host/MANIFEST", entry+" 0644 "+me.Username+" users -\n", 0o644)
	if d := c.readDrift(context.Background(), now); d.Result != "clean" || len(d.Files) != 0 {
		t.Errorf("the owner the MANIFEST names: %+v", d)
	}
	write(t, dir, "repo/_host/MANIFEST", entry+" 0644 somebody-else users -\n", 0o644)
	d := c.readDrift(context.Background(), now)
	want := snapshot.DriftFile{Path: live, State: "owner", Note: me.Username + " live, somebody-else in MANIFEST"}
	if d.Result != "drift" || len(d.Files) != 1 || d.Files[0] != want {
		t.Errorf("another owner: %+v", d)
	}
}

// ---- the collector's own bookkeeping ----

func TestExecCmd(t *testing.T) {
	ctx := context.Background()
	out, err := ExecCmd(ctx, "sh", "-c", `echo "$LC_ALL $SYSTEMD_COLORS $GIT_OPTIONAL_LOCKS"`)
	if err != nil || string(out) != "C 0 0\n" {
		t.Errorf("the environment a command is given: %q %v", out, err)
	}
	out, err = ExecCmd(ctx, "sh", "-c", "echo partial; echo ' it broke ' >&2; exit 3")
	if string(out) != "partial\n" || err == nil || err.Error() != "sh: exit status 3 it broke" {
		t.Errorf("a failure carries what the command said: %q %v", out, err)
	}
	_, err = ExecCmd(ctx, "sh", "-c", "printf '%0200d' 0 >&2; exit 1")
	if err == nil || err.Error() != "sh: exit status 1 "+strings.Repeat("0", 160) {
		t.Errorf("a long complaint is cut at 160 characters: %v", err)
	}
	if _, err := ExecCmd(ctx, "vesper-no-such-command"); err == nil || !strings.HasPrefix(err.Error(), "vesper-no-such-command: ") {
		t.Errorf("a command that is not there: %v", err)
	}
}

func TestPathUnderRoot(t *testing.T) {
	c := newCollector(t, "/fixture", oneService)
	if c.path("/etc/x") != "/fixture/etc/x" || c.path("") != "" {
		t.Errorf("under a root: %q %q", c.path("/etc/x"), c.path(""))
	}
	c.Root = ""
	if c.path("/etc/x") != "/etc/x" || c.path("") != "" {
		t.Errorf("no root: %q %q", c.path("/etc/x"), c.path(""))
	}
}

func TestNoteLogsOnlyChanges(t *testing.T) {
	c := newCollector(t, t.TempDir(), oneService)
	var buf bytes.Buffer
	c.Log = log.New(&buf, "", 0)
	c.note("host", nil)
	c.note("host", errors.New("boom"))
	c.note("host", errors.New("boom"))
	c.note("timers", errors.New("boom"))
	c.note("host", errors.New("worse"))
	c.note("host", nil)
	c.note("host", nil)
	c.stopping.Store(true)
	c.note("host", errors.New("caused by stopping"))
	if want := "host: boom\ntimers: boom\nhost: worse\nhost: ok again\n"; buf.String() != want {
		t.Errorf("got  %q\nwant %q", buf.String(), want)
	}
}

func TestHostHistory(t *testing.T) {
	for v, want := range map[float64]float64{12.34: 12.3, 12.36: 12.4, 0.04: 0, 0.05: 0.1, 99.96: 100, 50: 50} {
		if got := round1(v); got != want {
			t.Errorf("round1(%v) = %v, want %v", v, got, want)
		}
	}
	c := newCollector(t, t.TempDir(), oneService)
	c.Cfg.History = 3
	cpu := 12.36
	record := func(h snapshot.Host, at time.Duration) []snapshot.Sample {
		c.recordHost(&h, now.Add(at))
		return h.History
	}
	if got := record(snapshot.Host{MemTotal: 3, MemAvail: 1}, 0); len(got) != 0 {
		t.Errorf("no CPU share yet, no sample: %+v", got)
	}
	if got := record(snapshot.Host{CPUPct: &cpu}, 0); len(got) != 0 {
		t.Errorf("no memory total, no sample: %+v", got)
	}
	got := record(snapshot.Host{CPUPct: &cpu, MemTotal: 3, MemAvail: 1}, time.Minute)
	if want := []snapshot.Sample{{T: now.Add(time.Minute), CPU: 12.4, Mem: 66.7}}; !reflect.DeepEqual(got, want) {
		t.Errorf("one sample: %+v", got)
	}
	for i := 2; i <= 5; i++ {
		got = record(snapshot.Host{CPUPct: &cpu, MemTotal: 4, MemAvail: 1}, time.Duration(i)*time.Minute)
	}
	if len(got) != 3 || !got[0].T.Equal(now.Add(3*time.Minute)) || got[2].Mem != 75 {
		t.Errorf("the newest three of five: %+v", got)
	}
}

func TestRecentRestarts(t *testing.T) {
	c := newCollector(t, t.TempDir(), oneService)
	steps := []struct {
		at    time.Duration
		count int
		want  int
	}{
		{0, 5, 0},
		{10 * time.Minute, 6, 1},
		{20 * time.Minute, 8, 3},
		{61 * time.Minute, 8, 2}, // the count of an hour ago is now the one from minute 10
		{3 * time.Hour, 8, 0},    // nothing in the last hour
		{3*time.Hour + 1, 0, 0},  // made again: its count starts over, and that is no restart
		{3*time.Hour + 2, 2, 2},
	}
	for _, s := range steps {
		if got := c.recentRestarts("web", s.count, now.Add(s.at)); got != s.want {
			t.Errorf("at %v with a count of %d: got %d, want %d", s.at, s.count, got, s.want)
		}
	}
	if got := c.recentRestarts("other", 9, now); got != 0 {
		t.Errorf("each container has its own count: %d", got)
	}
}

func TestHeartbeatFromRuns(t *testing.T) {
	run := func(ago time.Duration, result, summary string) snapshot.Run {
		return snapshot.Run{Start: now.Add(-ago), End: now.Add(-ago + time.Second), Result: result, Summary: summary}
	}
	runs := []snapshot.Run{
		run(time.Minute, "running", "in flight"),
		run(2*time.Minute, "unknown", "cut off"),
		run(time.Hour, "success", "ping sent"),
		run(2*time.Hour, "failed", "withheld: backups stale"),
		run(24*time.Hour, "success", ""),
		run(24*time.Hour+time.Second, "success", ""),
	}
	hb := heartbeat("hb.service", runs, now)
	end := now.Add(-time.Hour + time.Second)
	if want := (snapshot.Heartbeat{Unit: "hb.service", Last: &end, OK: true, Runs24h: 3, Pings24h: 2}); !reflect.DeepEqual(hb, want) {
		t.Errorf("got  %+v (last %v)\nwant %+v", hb, hb.Last, want)
	}
	hb = heartbeat("hb.service", runs[3:], now)
	if hb.OK || hb.Reason != "withheld: backups stale" || hb.Runs24h != 2 || hb.Pings24h != 1 {
		t.Errorf("the newest finished run failed: %+v", hb)
	}
	if hb := heartbeat("", runs, now); hb.Last != nil || hb.Runs24h != 0 || hb.Unit != "" {
		t.Errorf("no unit, no heartbeat: %+v", hb)
	}
	if hb := heartbeat("hb.service", nil, now); hb.Last != nil || hb.Unit != "hb.service" {
		t.Errorf("no runs: %+v", hb)
	}
}

func TestHealthCategories(t *testing.T) {
	h := config.Homelab{HealthCategories: []string{"storage", "dns", "tls"}}
	opened := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	states := []journal.NotifyState{
		{Key: "health-storage", Opened: opened(10)},
		{Key: "health-tls", Opened: opened(20)},
		{Key: "health-zfs", Opened: opened(30)},
		{Key: "health-aged", Opened: opened(40)},
		{Key: "other-thing", Opened: opened(50)},
	}
	incidents := []snapshot.Incident{
		{Key: "health-storage", Prio: ""},
		{Key: "health-storage", Prio: "high"},
		{Key: "health-storage", Prio: "low"},
		{Key: "health-tls", State: "stale", Prio: "default"},
		{Key: "health-aged", State: "stale"},
		{Key: "health-zfs", Prio: "urgent"},
	}
	runs := []snapshot.Run{
		{End: now.Add(-time.Minute), Result: "failed", Summary: "broke"},
		{End: now.Add(-time.Hour), Result: "success", Summary: "1 problem(s) found"},
		{End: now.Add(-25 * time.Hour), Result: "success", Summary: "older"},
	}
	got := health(h, runs, states, incidents)
	t10, t30, last := opened(10), opened(30), now.Add(-time.Hour)
	want := snapshot.Health{Last: &last, Result: "1 problem(s) found", Categories: []snapshot.HealthCategory{
		{Name: "storage", Open: true, Since: &t10, Prio: "high"}, // the newest incident that states a priority
		{Name: "dns"}, // nothing open
		{Name: "tls"}, // open, but nobody has been told for too long: stale
		{Name: "zfs", Open: true, Since: &t30, Prio: "urgent"}, // not in the list, shown while it is open
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got := health(config.Homelab{}, nil, nil, nil); got.Last != nil || got.Categories == nil || len(got.Categories) != 0 {
		t.Errorf("nothing known: %+v", got)
	}
}

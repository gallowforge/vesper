package journal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gallowforge/vesper/internal/snapshot"
)

// The tests in this file pin the edges a mutation run found unpinned.
// docs/mutation-testing.md has the run.

// fakeJournalctl puts a journalctl that is a shell script first in PATH.
func fakeJournalctl(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"fail) echo '  no such unit  ' >&2; exit 3;;\n" +
		"long) printf '%0300d' 0 >&2; exit 1;;\n" +
		"esac\n" +
		"echo \"args: $*\"\n"
	if err := os.WriteFile(filepath.Join(dir, "journalctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestExecRunsJournalctl(t *testing.T) {
	fakeJournalctl(t)
	ctx := context.Background()
	out, err := Exec(ctx, []string{"-o", "json"})
	if err != nil || string(out) != "args: -o json\n" {
		t.Fatalf("what journalctl prints is returned: %q %v", out, err)
	}
	out, err = Exec(ctx, []string{"fail"})
	if out != nil || err == nil || err.Error() != "journalctl: exit status 3 no such unit" {
		t.Errorf("a failure carries what journalctl said: %q %v", out, err)
	}
	_, err = Exec(ctx, []string{"long"})
	if err == nil || err.Error() != "journalctl: exit status 1 "+strings.Repeat("0", 200) {
		t.Errorf("a long complaint is cut at 200 characters: %v", err)
	}
}

// A Tail with no Runner of its own runs journalctl.
func TestTailRunsJournalctlByDefault(t *testing.T) {
	fakeJournalctl(t)
	tail := &Tail{Match: []string{"fail"}, Window: time.Hour}
	// "fail" is not the first argument, so the script echoes its arguments,
	// which is not JSON.
	err := tail.Update(context.Background(), t0)
	if err == nil || !strings.Contains(err.Error(), "journal json") {
		t.Errorf("the script's echo is not a journal: %v", err)
	}
}

func TestParseFields(t *testing.T) {
	es, err := Parse([]byte("\n   \n" + strings.Join([]string{
		`{"__REALTIME_TIMESTAMP":"2000000","__CURSOR":"c1","MESSAGE":"from the service","_SYSTEMD_INVOCATION_ID":"inv","_SYSTEMD_UNIT":"a.service","UNIT":"ignored.service","INVOCATION_ID":"ignored","_PID":"1"}`,
		`{"MESSAGE":"systemd about it","INVOCATION_ID":"inv2","UNIT":"b.service","_PID":"1","JOB_RESULT":"done"}`,
		`{"MESSAGE":"PID 1, no unit","_PID":"1"}`,
		`{"MESSAGE":"a unit, another PID","UNIT":"c.service","_PID":"500"}`,
		`{"MESSAGE":"neither","_PID":"500"}`,
		`{"MESSAGE":42,"__REALTIME_TIMESTAMP":"soon"}`,
	}, "\n\n") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Time: time.UnixMicro(2000000).UTC(), Cursor: "c1", Message: "from the service", Invocation: "inv", Unit: "a.service"},
		{Message: "systemd about it", Invocation: "inv2", Unit: "b.service", FromPID1: true, JobResult: "done"},
		{Message: "PID 1, no unit", FromPID1: true},
		{Message: "a unit, another PID", Unit: "c.service", FromPID1: true},
		{Message: "neither"},
		{},
	}
	if !reflect.DeepEqual(es, want) {
		t.Errorf("got  %+v\nwant %+v", es, want)
	}
}

func TestParseStopsAtBadJSON(t *testing.T) {
	es, err := Parse([]byte(`{"MESSAGE":"good"}` + "\n" + `{"MESSAGE":` + "\n" + `{"MESSAGE":"never read"}`))
	if err == nil || !strings.HasPrefix(err.Error(), "journal json: ") || len(es) != 1 || es[0].Message != "good" {
		t.Errorf("the entries before the bad line, and the error: %+v %v", es, err)
	}
	if es, err := Parse(nil); err != nil || es != nil {
		t.Errorf("no output: %+v %v", es, err)
	}
}

// One journal line may be longer than the reader's first buffer.
func TestParseLongLine(t *testing.T) {
	msg := strings.Repeat("x", 300_000)
	es, err := Parse([]byte(`{"MESSAGE":"` + msg + `"}`))
	if err != nil || len(es) != 1 || es[0].Message != msg {
		t.Errorf("a line of 300,000 characters: %d entries, %v", len(es), err)
	}
}

func TestTailArguments(t *testing.T) {
	var calls [][]string
	var reply string
	tail := &Tail{Match: []string{"-u", "u"}, Window: time.Hour, Run: func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, args)
		return []byte(reply), nil
	}}
	ctx := context.Background()
	since := "--since=@" + strconv.FormatInt(t0.Add(-time.Hour).Unix(), 10)
	first := []string{"--no-pager", "-o", "json", "--output-fields=" + Fields, since, "-u", "u"}

	// Nothing in the journal yet: no entries, no cursor, and the next read asks again from the start of the window.
	if err := tail.Update(ctx, t0); err != nil || len(tail.Entries()) != 0 {
		t.Fatalf("an empty journal: %v %v", tail.Entries(), err)
	}
	if !reflect.DeepEqual(calls[0], first) {
		t.Errorf("first read:\n got  %v\n want %v", calls[0], first)
	}
	reply = line(t0, "one", "_SYSTEMD_INVOCATION_ID", "a")
	if err := tail.Update(ctx, t0); err != nil || !reflect.DeepEqual(calls[1], first) {
		t.Errorf("with no cursor the window is asked for again: %v %v", calls[1], err)
	}
	cursor := tail.Entries()[0].Cursor
	if cursor == "" {
		t.Fatal("the entry has a cursor")
	}

	// An entry without a cursor does not lose the one already held.
	reply = `{"__REALTIME_TIMESTAMP":"` + strconv.FormatInt(t0.UnixMicro(), 10) + `","MESSAGE":"two"}`
	if err := tail.Update(ctx, t0); err != nil {
		t.Fatal(err)
	}
	after := []string{"--no-pager", "-o", "json", "--output-fields=" + Fields, "--after-cursor=" + cursor, "-u", "u"}
	if !reflect.DeepEqual(calls[2], after) {
		t.Errorf("a later read continues from the cursor:\n got  %v\n want %v", calls[2], after)
	}
	reply = ""
	if err := tail.Update(ctx, t0); err != nil || !reflect.DeepEqual(calls[3], after) || len(tail.Entries()) != 2 {
		t.Errorf("the cursor is kept: %v %v", calls[3], err)
	}
}

func TestTailErrors(t *testing.T) {
	boom := errors.New("no journal")
	tail := &Tail{Window: time.Hour, Run: func(context.Context, []string) ([]byte, error) { return nil, boom }}
	if err := tail.Update(context.Background(), t0); !errors.Is(err, boom) {
		t.Errorf("the runner's error: %v", err)
	}
	tail.Run = func(context.Context, []string) ([]byte, error) { return []byte("not json"), nil }
	if err := tail.Update(context.Background(), t0); err == nil || len(tail.Entries()) != 0 {
		t.Errorf("output that is not a journal: %v", err)
	}
}

func TestTailWindowAndLimit(t *testing.T) {
	fill := func(tail *Tail, now time.Time, ages ...time.Duration) []string {
		var lines []string
		for i, age := range ages {
			lines = append(lines, line(now.Add(-age), "m"+strconv.Itoa(i), "_SYSTEMD_INVOCATION_ID", "a"))
		}
		tail.Run = func(context.Context, []string) ([]byte, error) { return []byte(strings.Join(lines, "\n")), nil }
		if err := tail.Update(context.Background(), now); err != nil {
			t.Fatal(err)
		}
		var kept []string
		for _, e := range tail.Entries() {
			kept = append(kept, e.Message)
		}
		return kept
	}
	h := time.Hour
	if got := fill(&Tail{Window: h}, t0, 3*h, 2*h); len(got) != 0 {
		t.Errorf("everything is older than the window: %v", got)
	}
	if got := fill(&Tail{Window: h}, t0, 2*h, h, h-time.Microsecond, 0); !reflect.DeepEqual(got, []string{"m1", "m2", "m3"}) {
		t.Errorf("an entry exactly as old as the window stays: %v", got)
	}
	if got := fill(&Tail{Window: h, MaxEntries: 3}, t0, 4, 3, 2, 1, 0); !reflect.DeepEqual(got, []string{"m2", "m3", "m4"}) {
		t.Errorf("the newest three of five: %v", got)
	}
	if got := fill(&Tail{Window: h, MaxEntries: 3}, t0, 2, 1, 0); !reflect.DeepEqual(got, []string{"m0", "m1", "m2"}) {
		t.Errorf("three of three: %v", got)
	}
	if got := fill(&Tail{Window: h, MaxEntries: 3}, t0, 3*h, 2*h, 1, 0); !reflect.DeepEqual(got, []string{"m2", "m3"}) {
		t.Errorf("the window first, then the limit: %v", got)
	}
	if got := fill(&Tail{Window: h, MaxEntries: 5}, t0, 3*h, 2*h, 1, 0); !reflect.DeepEqual(got, []string{"m2", "m3"}) {
		t.Errorf("a limit above what is left changes nothing: %v", got)
	}
	if got := fill(&Tail{Window: h, MaxEntries: 1}, t0, 3*h, 2, 1, 0); !reflect.DeepEqual(got, []string{"m3"}) {
		t.Errorf("the limit after the window: %v", got)
	}
	if got := fill(&Tail{Window: h}, t0, 5, 4, 3, 2, 1, 0); len(got) != 6 {
		t.Errorf("no limit: %v", got)
	}
}

func TestRunsReadsSystemdsOwnLines(t *testing.T) {
	u := "x.service"
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	result := func(lines ...string) snapshot.Run {
		t.Helper()
		runs := Runs(mustParse(t, lines...), u, false)
		if len(runs) != 1 {
			t.Fatalf("want one run, got %+v", runs)
		}
		return runs[0]
	}

	// "Starting" and a clean exit status say nothing bad.
	r := result(
		pid1(at(0), u, "a", "Starting x.service...", ""),
		svc(at(1), u, "a", "all 3 sets written"),
		pid1(at(2), u, "a", u+": Main process exited, code=exited, status=0/SUCCESS", ""),
		pid1(at(3), u, "a", u+": Deactivated successfully.", ""),
	)
	if r.Result != "success" || r.Summary != "all 3 sets written" || !r.Start.Equal(at(0)) || !r.End.Equal(at(3)) || r.Unit != u {
		t.Errorf("a clean run: %+v", r)
	}

	// The job result alone says it failed.
	r = result(pid1(at(0), u, "a", "Failed to start x.service.", "failed"))
	if r.Result != "failed" || r.Summary != "Failed to start x.service." {
		t.Errorf("JOB_RESULT=failed: %+v", r)
	}

	// The exit status alone says it failed, and the unit's name is taken off the front.
	r = result(pid1(at(0), u, "a", u+": Main process exited, code=exited, status=2/FAILURE", ""))
	if r.Result != "failed" || r.Summary != "Main process exited, code=exited, status=2/FAILURE" {
		t.Errorf("status=2/FAILURE: %+v", r)
	}

	// "FAILURE" without a status is not systemd's verdict.
	r = result(pid1(at(0), u, "a", "x.service: FAILURE is in its description", ""))
	if r.Result != "unknown" {
		t.Errorf("a word alone: %+v", r)
	}

	// The first line that looks bad is the summary of a failed run, not the last line.
	r = result(
		svc(at(0), u, "a", "PASS one: no error found"),
		svc(at(1), u, "a", "   "),
		svc(at(2), u, "a", "set two: permission denied"),
		svc(at(3), u, "a", "set three: cannot read"),
		svc(at(4), u, "a", "2 sets with problems"),
		pid1(at(5), u, "a", u+": Failed with result 'exit-code'.", ""),
	)
	if r.Result != "failed" || r.Summary != "set two: permission denied" {
		t.Errorf("the cause: %+v", r)
	}

	// With nothing that looks bad, a failed run is summed up by its last line.
	r = result(
		svc(at(0), u, "a", "working"),
		svc(at(1), u, "a", "stopped early"),
		pid1(at(2), u, "a", "Stopped.", "failed"),
	)
	if r.Result != "failed" || r.Summary != "Stopped." {
		t.Errorf("systemd's line is the cause when the output has none: %+v", r)
	}
}

func TestRunsOfEveryUnitAndInOrder(t *testing.T) {
	es := []Entry{
		{Time: t0, Invocation: "a", Unit: "a.service", Message: "one"},
		{Time: t0.Add(time.Minute), Invocation: "b", Unit: "b.service", Message: "two"},
		{Time: t0.Add(2 * time.Minute), Unit: "a.service", Message: "no invocation"},
		{Time: t0.Add(3 * time.Minute), Invocation: "a", Unit: "a.service", Message: "three"},
	}
	all := Runs(es, "", true)
	if len(all) != 2 || all[0].Unit != "b.service" || all[1].Unit != "a.service" {
		t.Fatalf("no unit named means every unit, newest start first: %+v", all)
	}
	// Only the invocation seen last can still be running.
	if all[0].Result != "running" || all[1].Result != "unknown" || all[1].Summary != "three" || !all[1].End.Equal(t0.Add(3*time.Minute)) {
		t.Errorf("results: %+v", all)
	}
	if one := Runs(es, "b.service", false); len(one) != 1 || one[0].Summary != "two" {
		t.Errorf("one unit: %+v", one)
	}
	if none := Runs(nil, "a.service", true); len(none) != 0 {
		t.Errorf("no entries: %+v", none)
	}
}

func TestLooksBad(t *testing.T) {
	for _, s := range []string{"backup failed", "Failure", "an ERROR occurred", "fatal: x", "file is missing", "connection refused",
		"refusing to run", "cannot read", "could not open", "permission denied", "not found", "nothing pruned",
		"PASSED with 1 error", "3 passed, 10 failed", "x: PASS but it failed"} {
		if !looksBad(s) {
			t.Errorf("%q looks bad", s)
		}
	}
	for _, s := range []string{"all good", "PASS vault: no error found", "3 passed, 0 failed", "restore test: 0 failed, no error",
		"failsafe engaged", "errors", ""} {
		if looksBad(s) {
			t.Errorf("%q does not look bad", s)
		}
	}
	if firstNonEmpty("", "", "a", "b") != "a" || firstNonEmpty("", "") != "" || firstNonEmpty() != "" {
		t.Error("firstNonEmpty")
	}
}

func TestDrillRunsWithoutASummaryLine(t *testing.T) {
	u := "drill.service"
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	es := mustParse(t,
		svc(at(0), u, "a", "starting the restore test"),
		svc(at(1), u, "a", "PASS one: ok"),
		svc(at(2), u, "a", "PASS two: ok"),
		svc(at(3), u, "a", "FAIL three: differs"),
		pid1(at(4), u, "a", u+": Deactivated successfully.", ""),
	)
	d := DrillRuns(es, u)
	if len(d) != 1 || d[0].Passed != 2 || d[0].Failed != 1 || d[0].Result != "failed" || len(d[0].Results) != 3 {
		t.Fatalf("results are counted when no line sums them up, and one failure fails the drill: %+v", d)
	}
	if want := (snapshot.DrillResult{Set: "three", OK: false, Detail: "differs"}); d[0].Results[2] != want || !d[0].Results[0].OK {
		t.Errorf("results: %+v", d[0].Results)
	}
	if !d[0].Start.Equal(at(0)) || !d[0].End.Equal(at(4)) {
		t.Errorf("times: %+v", d[0])
	}

	// The summary line wins over a count of the lines.
	es = mustParse(t,
		svc(at(0), u, "a", "FAIL one: differs"),
		svc(at(1), u, "a", "restore test: 0 passed, 2 failed"),
	)
	if d := DrillRuns(es, u); len(d) != 1 || d[0].Passed != 0 || d[0].Failed != 2 || d[0].Result != "failed" {
		t.Errorf("the summary's own numbers: %+v", d)
	}
}

func TestDrillRunsKeepsOnlyRunsWithAReport(t *testing.T) {
	u := "drill.service"
	day := func(d int) time.Time { return t0.Add(time.Duration(d) * 24 * time.Hour) }
	es := mustParse(t,
		// a start that was cancelled: no report, no failure
		pid1(day(0), u, "cancelled", u+": Deactivated successfully.", ""),
		// a summary and no result lines
		svc(day(1), u, "summary", "restore test: 3 passed, 0 failed"),
		pid1(day(1), u, "summary", u+": Deactivated successfully.", ""),
		// a failure with no report at all
		pid1(day(2), u, "broke", u+": Failed with result 'exit-code'.", ""),
		// output that is not a report
		svc(day(3), u, "chatter", "nothing to test today"),
		pid1(day(3), u, "chatter", u+": Deactivated successfully.", ""),
	)
	d := DrillRuns(es, u)
	if len(d) != 2 {
		t.Fatalf("want the failure and the summary, got %+v", d)
	}
	if !d[0].Start.Equal(day(2)) || d[0].Result != "failed" || d[0].Passed != 0 || d[0].Failed != 0 || len(d[0].Results) != 0 {
		t.Errorf("a failed drill with no report is kept: %+v", d[0])
	}
	if !d[1].Start.Equal(day(1)) || d[1].Result != "success" || d[1].Passed != 3 || d[1].Failed != 0 {
		t.Errorf("a summary alone is a report: %+v", d[1])
	}
}

func TestDrillRunsReadsOnlyTheDrillsOwnLines(t *testing.T) {
	u := "drill.service"
	es := []Entry{
		{Time: t0, Invocation: "a", Unit: u, Message: "PASS one: ok"},
		// the same moment, another unit
		{Time: t0, Invocation: "z", Unit: "other.service", Message: "PASS intruder: ok"},
		// the same moment, no invocation
		{Time: t0, Unit: u, Message: "PASS ghost: ok"},
		// systemd's own line, whatever the unit's description says
		{Time: t0.Add(time.Second), Invocation: "a", Unit: u, FromPID1: true, Message: "Finished restore test: 9 passed, 9 failed."},
		{Time: t0.Add(time.Second), Invocation: "a", Unit: u, FromPID1: true, Message: "PASS systemd: ok"},
	}
	d := DrillRuns(es, u)
	if len(d) != 1 || len(d[0].Results) != 1 || d[0].Results[0].Set != "one" || d[0].Passed != 1 || d[0].Failed != 0 {
		t.Errorf("only the drill's own output is a result: %+v", d)
	}
	// With no unit named, every unit's lines are read.
	every := []Entry{es[0], {Time: t0.Add(time.Minute), Invocation: "z", Unit: "other.service", Message: "FAIL two: differs"}}
	if d := DrillRuns(every, ""); len(d) != 2 || d[0].Results[0].Set != "two" || d[1].Results[0].Set != "one" {
		t.Errorf("every unit: %+v", d)
	}
}

func TestIncidentCounts(t *testing.T) {
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	ev := []Event{
		{Time: at(0), Verb: "sent", Key: "disk-full", Prio: "default", Title: "first"},
		{Time: at(1), Verb: "failed", Key: "disk-full", Prio: "low"},
		{Time: at(2), Verb: "sent", Key: "disk-full", Prio: "high", Title: "second"},
		{Time: at(3), Verb: "sent", Key: "disk-full", Prio: "low"},
		{Time: at(4), Verb: "resolve-failed", Key: "disk-full"},
		{Time: at(5), Verb: "suppressed", Key: "disk-full", Title: "ignored"},
		// the same rank under another name keeps the name it had
		{Time: at(6), Verb: "sent", Key: "same-rank", Prio: "default"},
		{Time: at(7), Verb: "sent", Key: "same-rank", Prio: "3"},
		// opened by a suppressed line
		{Time: at(8), Verb: "suppressed", Key: "quiet", Title: "Quiet one"},
		// nothing open to resolve or to fail at resolving
		{Time: at(9), Verb: "resolved", Key: "never-opened"},
		{Time: at(9), Verb: "closed", Key: "never-opened"},
		{Time: at(9), Verb: "resolve-failed", Key: "never-opened"},
		// opened, closed, opened again
		{Time: at(10), Verb: "sent", Key: "again", Prio: "high"},
		{Time: at(11), Verb: "closed", Key: "again"},
		{Time: at(12), Verb: "failed", Key: "again", Prio: "min"},
		// without a key: only what was sent, or failed to send, is a line of its own
		{Time: at(13), Verb: "sent", Prio: "low", Title: "A note"},
		{Time: at(14), Verb: "failed", Prio: "low"},
		{Time: at(15), Verb: "resolved", Title: "no key"},
		{Time: at(15), Verb: "suppressed", Title: "no key"},
		{Time: at(15), Verb: "closed", Title: "no key"},
		{Time: at(15), Verb: "resolve-failed", Title: "no key"},
	}
	states := []NotifyState{
		{Key: "disk-full", Opened: at(0), LastOK: at(3)},
		{Key: "same-rank", Opened: at(6), LastOK: at(7)},
		{Key: "quiet", Opened: at(8)},
		{Key: "again", Opened: at(12), LastTry: at(12)},
		{Key: "old-one", Opened: at(-600), LastOK: at(1)},
	}
	inc := Incidents(ev, states, nil, time.Hour, at(20))
	a11 := at(11)
	a13, a14 := at(13), at(14)
	want := []snapshot.Incident{
		{Title: "Notification", Prio: "low", Opened: at(14), Resolved: &a14, State: "sent", Failed: 1},
		{Title: "A note", Prio: "low", Opened: at(13), Resolved: &a13, State: "sent", Sends: 1},
		{Key: "again", Title: "Again", Prio: "min", Opened: at(12), State: "open", Failed: 1},
		{Key: "again", Title: "Again", Prio: "high", Opened: at(10), Resolved: &a11, State: "resolved", Sends: 1},
		{Key: "quiet", Title: "Quiet one", Opened: at(8), State: "open", Suppressed: 1},
		{Key: "same-rank", Title: "Same: rank", Prio: "default", Opened: at(6), State: "open", Sends: 2},
		{Key: "disk-full", Title: "second", Prio: "high", Opened: at(0), State: "open", Sends: 3, Failed: 2, Suppressed: 1},
		{Key: "old-one", Title: "Old: one", Opened: at(-600), State: "open", Sends: 1},
	}
	if len(inc) != len(want) {
		t.Fatalf("want %d incidents, got %d: %+v", len(want), len(inc), inc)
	}
	for i := range want {
		if !reflect.DeepEqual(inc[i], want[i]) {
			t.Errorf("incident %d:\n got  %+v\n want %+v", i, show(inc[i]), show(want[i]))
		}
	}
}

func show(in snapshot.Incident) string {
	r := "open"
	if in.Resolved != nil {
		r = in.Resolved.Format(time.RFC3339)
	}
	return strings.Join([]string{in.Key, in.Title, in.Prio, in.State, in.Opened.Format(time.RFC3339), r,
		strconv.Itoa(in.Sends), strconv.Itoa(in.Failed), strconv.Itoa(in.Suppressed)}, " | ")
}

func TestInfoKeysAndTitles(t *testing.T) {
	ev := []Event{
		{Time: t0, Verb: "sent", Key: "report-daily"},
		{Time: t0.Add(time.Minute), Verb: "resolved", Key: "report-daily"},
		{Time: t0.Add(2 * time.Minute), Verb: "sent", Key: "report-daily"},
		{Time: t0.Add(3 * time.Minute), Verb: "sent", Key: "report-gone"},
		{Time: t0.Add(4 * time.Minute), Verb: "sent", Key: "health-storage-almost-full"},
		{Time: t0.Add(5 * time.Minute), Verb: "sent", Key: "reboot"},
	}
	states := []NotifyState{{Key: "report-daily", Opened: t0}, {Key: "health-storage-almost-full", Opened: t0}, {Key: "reboot", Opened: t0}}
	inc := Incidents(ev, states, []string{"[", "report-*"}, 0, t0.Add(time.Hour))
	got := map[string]string{}
	for _, in := range inc {
		got[in.Opened.Sub(t0).String()+" "+in.Title] = in.State
	}
	want := map[string]string{
		"0s Report: daily":                 "resolved", // a periodic note that was resolved stays resolved
		"2m0s Report: daily":               "info",
		"3m0s Report: gone":                "resolved", // no state file: it was cleared
		"4m0s Health: storage almost full": "open",
		"5m0s Reboot":                      "open",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if humanKey("") != "Notification" || humanKey("x") != "X" || humanKey("a-b") != "A: b" {
		t.Error("humanKey")
	}
}

func TestOpenOrStale(t *testing.T) {
	now := t0
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	h := time.Hour
	cases := []struct {
		name   string
		st     NotifyState
		window time.Duration
		want   string
	}{
		{"exactly the window ago is still open", NotifyState{LastOK: ago(h)}, h, "open"},
		{"a moment past the window is stale", NotifyState{LastOK: ago(h + 1)}, h, "stale"},
		{"no window, never stale", NotifyState{LastOK: ago(1000 * h)}, 0, "open"},
		{"a negative window is no window", NotifyState{LastOK: ago(1000 * h)}, -h, "open"},
		{"the later of the two times counts: the try", NotifyState{LastOK: ago(5 * h), LastTry: ago(time.Minute)}, h, "open"},
		{"the later of the two times counts: the success", NotifyState{LastOK: ago(time.Minute), LastTry: ago(5 * h)}, h, "open"},
		{"both old", NotifyState{Opened: ago(time.Minute), LastOK: ago(3 * h), LastTry: ago(2 * h)}, h, "stale"},
		{"neither known: when it was opened", NotifyState{Opened: ago(time.Minute)}, h, "open"},
		{"neither known, opened long ago", NotifyState{Opened: ago(2 * h)}, h, "stale"},
	}
	for _, c := range cases {
		if got := openOrStale(c.st, c.window, now); got != c.want {
			t.Errorf("%s: got %s", c.name, got)
		}
	}
}

func TestRankPrio(t *testing.T) {
	ranks := map[string]int{"min": 1, "1": 1, "low": 2, "2": 2, "default": 3, "3": 3, "high": 4, "4": 4, "urgent": 5, "max": 5, "5": 5, "": 0, "loud": 0}
	for p, want := range ranks {
		if rankPrio(p) != want {
			t.Errorf("rankPrio(%q) = %d, want %d", p, rankPrio(p), want)
		}
	}
}

func TestParseNotifyVerbs(t *testing.T) {
	ev := ParseNotify([]Entry{
		{Time: t0, Message: `FAILED all-clear key=disk-full prio=default title="disk OK again" http=000 attempts=3`},
		{Time: t0, Message: `FAILED prio=urgent key=disk-full title="disk "sda" is full" http=000 attempts=3`},
		{Time: t0, Message: `closed key=disk-full`},
		{Time: t0, Message: `suppressed key=a.b_c@d:e-f title="still full" (already sent 5 min ago)`},
		{Time: t0, Message: `sent title="no key, no priority"`},
		{Time: t0, Message: `sent`},
		{Time: t0, Message: `Sent prio=low key=x`},
		{Time: t0, Message: ``},
	})
	want := []Event{
		{Time: t0, Verb: "resolve-failed", Key: "disk-full", Prio: "default", Title: "disk OK again"},
		{Time: t0, Verb: "failed", Key: "disk-full", Prio: "urgent", Title: `disk "sda" is full`},
		{Time: t0, Verb: "closed", Key: "disk-full"},
		{Time: t0, Verb: "suppressed", Key: "a.b_c@d:e-f", Title: "still full"},
		{Time: t0, Verb: "sent", Title: "no key, no priority"},
		{Time: t0, Verb: "sent"},
	}
	if !reflect.DeepEqual(ev, want) {
		t.Errorf("got  %+v\nwant %+v", ev, want)
	}
}

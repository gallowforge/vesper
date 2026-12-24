# Mutation testing

A mutation run changes the code in one small way at a time (a `<` into a `<=`, an `&&` into an `||`, a `+` into a `-`) and runs the tests against each change. A change that no test notices, a surviving mutant, is either a gap in the tests or a change that makes no difference, and this page lists every one that is left and says which it is.

## The run

| | |
| --- | --- |
| Tool | [Gremlins](https://github.com/go-gremlins/gremlins) v0.10.1. `make mutation` builds it into `.mutation/` at that version; it is not a dependency of the module. |
| Command | `make mutation` |
| Scope | The Go code that reads a server and decides what the page says: `internal/collect`, `internal/config`, `internal/journal`, `internal/redact`, `internal/snapshot` and `internal/web`. |
| Not in scope | `internal/demo`, the generator of the made-up server: every figure in it is invented, so a test for each would be a second copy of the generator, and what it must get right (that every scenario is a valid snapshot, and that the binary and the live demo produce the same one) has tests of its own. `internal/web/ui`, eleven lines that hand over the built interface and behave differently before it is built. `cmd/vesper`, the command line. The interface under `web/`, which is TypeScript. |
| What judges a mutant | The Go tests of the mutated package that execute the changed line. The tests of other packages take no part. |
| Excluded tests | The end-to-end run (`make e2e`): it installs the units under a real systemd, starts a container and needs root, on a machine that may be changed, and a mutation run starts the tests twelve hundred times. The interface's tests and the demo parity check are not Go tests and judge no mutant. Nothing that does run needs root, Docker or a network: Docker is a stand-in API on a unix socket in a temporary folder, `journalctl` and `systemctl` are stand-ins, and probes go to listeners on the loopback address. |
| Workers | 3, under `nice` |
| Limits | A mutant can turn a loop that ends into one that does not. Each run of the tests is stopped after two minutes at most (after 30 seconds for most), and when it holds more than 1 GB of memory; Go's collector is told to stay under 1 GiB (`GOMEMLIMIT`). |
| Time | Three to four minutes on a desktop |
| The floor | The run fails when the score is under 95%. `make mutation MUTATION_FLOOR=90` sets another floor. |

**What keeps a mutant in bounds.** A mutant is code that nobody has read, running with your rights: a step that deletes a folder of its own can become one that deletes `/tmp`. [`scripts/mutation-sandbox.sh`](../scripts/mutation-sandbox.sh) runs Gremlins in a bubblewrap sandbox. The file system is read-only there, except for `.mutation/tree/`, a copy of the clone that stands in the clone's place. `/tmp`, `/var/tmp`, `/run` and every home folder are private and start empty. There is no network, no process but its own, and none of your environment variables but `PATH` and `TERM`. Without such a sandbox, on macOS included, `make mutation` refuses to start. On GitHub it runs directly, because the machine is thrown away afterwards. [`scripts/mutation-sandbox-test.sh`](../scripts/mutation-sandbox-test.sh) plants a step that deletes `/tmp`, the home folder, the folder above the clone and the clone, and checks that all four survive.

The report is written to `.mutation/mutation.json`, which the sandbox leaves in `.mutation/tree/`. One mutant can be run again alone with the id the report gives it:

```bash
make mutation MUTANT='internal/collect/day.go:mark:CONDITIONALS_BOUNDARY#1' MUTATION_SCOPE=./internal/collect
```

## The result

| | Mutants | Killed | Survived | Cut off | Not covered | Score |
| --- | --- | --- | --- | --- | --- | --- |
| First run | 1,195 | 720 | 338 | 4 | 133 | 68.05% |
| Now | 1,202 | 1,158 | 37 | 4 | 3 | 96.90% |

The score is the one Gremlins calls test efficacy: killed, out of killed and survived. A mutant on a line no test executes is in neither, which flatters the first run: a third of its gaps were lines nothing reached. A mutant that was cut off is not counted as killed, although its tests did not pass either. All four, in both runs, were stopped at the memory limit and none by the clock: they are the two ways to break the loop that fills a gap in a day line (`collect/day.go:50`) and the two ways to break the step over an escaped character in a mount point (`collect/sensors.go:244`). Both loops end with their input as they are written.

With `internal/demo` and `internal/web/ui` included, the first run was 1,456 mutants, 783 killed, 518 survived and 138 not covered: 60.18%. Two fixes added the seven mutants between the first run and now.

Of the 338 survivors of the first run, 312 were real gaps, and so were 119 of the 133 mutants on lines no test reached. Of the other fourteen, eleven are among the survivors below now that a test reaches their line, and three are still not reached. The gaps are closed by 122 tests in six packages, in files named `mutation_test.go` (and `mutation_collect_test.go` in `collect`).

Two of the gaps hid a fault, and both are fixed:

- **A snapshot that could not be written was logged on every tick.** The collector logs an error only when it changes, so that a lasting problem costs one line. The error of a failed write named its temporary file, whose name is new each time, so every tick's failure looked new: one line every twenty seconds for as long as `/run/vesper` was full or not writable. The same held for a runbook that could not be copied. A write error now names the file that was meant and the reason.
- **A container that was made again could restart in a loop unnoticed.** "N restarts in the last hour" compares Docker's restart count with the count of an hour ago. A container that is made again starts counting from zero, and until its new count passed the old one, or an hour went by, the comparison came out negative and said nothing. A count that falls now starts the comparison again.

Why so many. Vesper's tests were whole pictures: a fixture of one server, collected and compared; a healthy snapshot with one thing wrong. They prove that the common case reads right and say little about the edge of a range, and the collector's talk with Docker, its probes and its loop had no test at all, because the end-to-end run covers them on a real machine and that run takes no part here. What the new tests pin down:

- **The collector.** Docker's API from a stand-in on a unix socket: what is asked, what each field becomes, a container with no name or no start time, a list or an inspect that fails. Every state of a container and of a unit, with its wording. Probes over HTTP, TLS, TCP and DNS against loopback listeners: the edges of an expected status range, the server name, the days a certificate has left, a timeout, and how each failure is worded. The CPU share and the write rate between two readings, including counters that step back. Mount points, sensors and limits at their edges. Timers: which are shown, in what order, and when "success" is claimed. Which units systemd is asked about and how far back each journal is read. Backup status files, notify states, the MANIFEST and drift. The loop itself: that it writes each tick, stops when told, and says once when it cannot write.
- **The config.** Every range at both ends, every key of every section, the line an error names, and an empty list that is not the default.
- **The journal.** A run read from systemd's own lines, runs of several units in order, a drill with and without a summary, the count and state of incidents, and the arguments `journalctl` is given.
- **The verdicts.** The exact point at which memory, a disk, a backup, a drill, a heartbeat or a temperature becomes a warning and then critical, the order of what needs attention, and the words of the sentence at the top.
- **The web process.** The password hash read strictly, a session at its expiry, the growing wait after wrong passwords, the cookie's flags, the same-origin check, the limit on open streams, runbook names, a reload when the snapshot changes, and a socket handed over by systemd.

### By package

| Package | Mutants | Killed | Survived | Cut off | Not covered |
| --- | --- | --- | --- | --- | --- |
| `collect` | 563 | 533 | 26 | 4 | 0 |
| `config` | 194 | 192 | 2 | 0 | 0 |
| `journal` | 113 | 107 | 5 | 0 | 1 |
| `redact` | 3 | 3 | 0 | 0 | 0 |
| `snapshot` | 200 | 198 | 2 | 0 | 0 |
| `web` | 129 | 125 | 2 | 0 | 2 |

## The survivors that are left

All 37 were read one by one. Each is here with its reason.

### At the limit itself both sides do the same (17)

Each of these changes a `>` into a `>=` on a line that cuts something down to a limit. Cut at exactly the limit, it is what it was.

- `collect/collector.go:38`, `collect/probe.go:122`, `journal/journal.go:39`: a message of exactly 160, 90 or 200 characters, cut to that length.
- `collect/collector.go:279`, `:383`, `:451`, `collect/day.go:31`, `:61`: a history that is exactly as long as it may be loses its first zero entries.
- `collect/collector.go:587`, `:593`, `collect/homelab.go:147`: exactly 40 runs, 12 drills or the number of archives asked for, cut to as many.
- `collect/collector.go:575`: a journal window of exactly sixty days is set to sixty days.
- `journal/journal.go:149`, `:152`: a tail that holds exactly as many entries as it may drops none, and a copy from the first entry on is the same list.
- `collect/collector.go:471`: a difference of zero restarts is reported as zero.
- `collect/host.go:57`: a CPU share of exactly zero is set to zero.
- `snapshot/rollup.go:462`: a duration of exactly zero is set to zero.

### The changed comparison cannot come out differently (9)

- `collect/collector.go:426`, `collect/sensors.go:79`, `:88`: the order of two things in a sort whose keys are never equal: container names, drive names, the numbers of `hwmon` folders.
- `collect/collector.go:466` (two mutants): the loop that drops restart counts older than an hour stops at the newest count, which is the present and never older than an hour, whether or not it is told where the list ends.
- `collect/probe.go:80`: a TLS connection that was made always carries the server's certificate, so "at least one" and "at least none" are the same.
- `snapshot/rollup.go:65`: with a memory total of zero the share is no number, and no comparison with it holds.
- `journal/parse.go:155`: passed plus failed and passed minus failed differ only when a restore failed, and then the drill has already been called failed.
- `web/store.go:78`: the size a snapshot is remembered with before it was ever read. The first read is triggered by the file's time, which is never the zero time.

### A guard that only saves work, or a size that is only a hint (7)

- `collect/collector.go:693`, `collect/homelab.go:275`: systemd is asked about a list of units only when the list has one. Asked about none, the collector runs no command and gets no answer either.
- `collect/day.go:27`: a day line is not seeded from a snapshot with no line or no time. Seeded anyway, it starts again at the first mark.
- `collect/host.go:68`: with no drive sensor the list of sensors is left alone. Set to the empty list, it is written the same.
- `collect/systemd.go:42`, `config/ini.go:69`, `journal/journal.go:54`: how much room a line reader starts with.

### It takes a failure or a wait that no test should stage (4)

- `config/config.go:507`: the title when the kernel will not give the host's name.
- `collect/docker.go:42`, `:44`: an idle connection to Docker is closed after 30 seconds, and a request to it is given up after 10. A test would have to hold a socket silent for as long, on every run.
- `web/auth.go:58`: a password hash of exactly ten million rounds is the most that is accepted. The test would compute ten million rounds on every run. The other end, ten thousand, is tested.

## Not covered (3)

- `web/server.go:341`, `:342`: the comment a stream sends after twenty seconds of silence, and the check of the session that goes with it. The interval is a constant, and a test would wait for it.
- `journal/parse.go:43`: the second line of a `case` that spans two. Go's coverage has no block for it, so Gremlins takes it for unreached. Changed by hand, it fails `TestRunsReadsSystemdsOwnLines`.

## In CI

[`mutation.yml`](../.github/workflows/mutation.yml) runs `make mutation` every Monday and when it is started by hand, never on a push, so it adds nothing to the time of a normal run. It uploads `.mutation/mutation.json` as the artifact `mutation-report` and fails under the same floor. The job is stopped after an hour whatever happens. The command, the scope and the limits are the ones above: there is no difference between the local run and the one in CI.

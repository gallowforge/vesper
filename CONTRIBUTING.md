# Contributing to Vesper

Vesper puts the services, backups and alerts of one Linux server on a read-only page that says in plain words what needs attention, and why: one static Go binary with the interface inside.

## What is welcome, and what is not

Welcome:

- A reader for another backup tool or notifier, so that its plain status files feed the views that exist. [What Vesper reads](docs/sources.md) has the formats.
- A machine the collector reads wrongly: a sensor, a file system, a board. The fix comes with a test that builds that machine's `/proc` and `/sys` as files.
- A fix for a bug, with the test that shows it.
- A correction to the documents, where one says more than the code does.

Not taken, because it would undo something the project promises:

- **Anything that acts.** Vesper does not restart a service, run a backup, send an alert or renew a certificate. It reads what your own tools did, and the process behind the page cannot write.
- **A wider sandbox.** The collector keeps one capability and writes under `/run/vesper` only; the web process has no network and no capability. [SECURITY.md](SECURITY.md) has the model, and a change that needs more than it allows is not a small change.
- **A Go dependency, or a database.** `go.mod` requires nothing, the binary is static, and the state is one file in RAM. The interface ships two libraries, Preact and marked.
- **A guess shown as a fact.** A source that cannot be read is a blind spot and withholds the all-clear. A temperature without a stated limit is shown and not judged.
- **Demo data that could be taken for real.** Every name, address and figure of the made-up server is invented, and obviously so.

The [Limits](README.md#limits) in the README say what Vesper leaves out on purpose: other init systems, more than one host, a metrics store, TLS of its own. If you are not sure whether an idea fits, open an issue before you write it.

## What you need

- Go 1.27 or newer, and `make`. `go test ./...` needs nothing else.
- Node 22.12 or newer with npm, for the interface. CI uses Node 26. `make` builds the interface first, because the binary carries it.
- For `make verify`: a C compiler, because the race detector needs cgo, and `shellcheck`. `gitleaks` is used when it is installed and skipped with a note when it is not.
- For `make e2e`: root, systemd as PID 1, Docker, `curl` and `jq`, on a machine where Vesper is not installed.
- Optional: a Chromium that Playwright can launch, for `make shots`.

Vesper runs on Linux with systemd. The Go tests and the demo need no systemd, no Docker and no root.

## Your first change

```bash
git clone https://github.com/gallowforge/vesper.git && cd vesper
make                                             # the interface, then bin/vesper with the interface inside
go test ./...                                    # the Go tests, a few seconds
bin/vesper demo -write /tmp/vesper-demo.json     # one snapshot of the made-up server
bin/vesper check -state /tmp/vesper-demo.json    # its status in a terminal; exit status 1, because this server has a warning
bin/vesper demo                                  # the interface at http://127.0.0.1:8080; -scenario calm | attention | incident | blind
```

Then make the change, write the test that fails without it, and run everything CI runs that needs no root:

```bash
make verify
```

One package, or one test, while you work:

```bash
go test ./internal/snapshot
go test -run TestHostThresholds ./internal/snapshot
cd web && npm test
```

## Where things are

| Folder | What it holds |
| --- | --- |
| `cmd/vesper` | The command line: `collect`, `serve`, `check`, `demo`, `hash-password`. |
| `cmd/vesper-wasm` | The generator behind `vesper demo` as WebAssembly, for the live demo. |
| `internal/config` | `vesper.conf`: the INI reader, every key and its default. |
| `internal/collect` | The collector. Containers through Docker's API with GET requests, units through `systemctl show`, probes, the host from `/proc` and `/sys`, sensors, and the status files of backups, drills, alerts and drift. It only reads. |
| `internal/journal` | The journal through `journalctl -o json`, turned into runs of a service, restore-drill results and alert events. |
| `internal/snapshot` | `state.json`, the one document the collector writes and everything else reads, and the rollup that decides what needs attention and what cannot be seen. |
| `internal/redact` | Takes what looks like a credential out of a log line before it is shown. |
| `internal/web` | The web process: the interface compiled in, the snapshot as JSON, the event stream, runbooks, login and sessions. Every route only reads. |
| `internal/demo` | The made-up server behind `vesper demo`, the live demo and the README's pictures. |
| `web/` | The interface: Preact and TypeScript, built with Vite, with its tests beside the sources. |
| `deploy/` | The systemd units with their sandbox, the tmpfiles entry, the example config and the Caddy example. |
| `scripts/` | `e2e.sh`, the end-to-end run under systemd, and `wasm-parity.mjs`, which holds the live demo to what `vesper demo` writes. |
| `docs/` | [Configuration](docs/configuration.md), [What Vesper reads](docs/sources.md), [Mutation testing](docs/mutation-testing.md), and the README's pictures with the script that takes them. |

`bin/`, `dist/`, `pages/` and the built interface under `internal/web/ui/dist/` are built, and git ignores them.

## How the tests are organised

| Kind | Where | Command | Needs |
| --- | --- | --- | --- |
| Go tests | `*_test.go` beside the code they test. The collector's tests build a fake `/proc`, `/sys` and journal in a temporary folder and run the real collector against them. | `go test ./...`, or `make test` with the race detector and the interface's tests | nothing: no root, no Docker, no network beyond the loopback address |
| The interface | `web/src/*.test.ts`, run by Vitest, and a typecheck. | `cd web && npm run typecheck && npm test` | Node |
| Demo parity | The WebAssembly build has to return exactly the snapshot `vesper demo` writes, in every scenario. | `make pages && node scripts/wasm-parity.mjs pages bin/vesper` | Node, and `bin/vesper` |
| Unit files | `systemd-analyze verify` on the shipped units. | CI | root, to install the binary where the units expect it |
| End to end | `scripts/e2e.sh`: the shipped units with their sandbox, real Docker containers, real journal entries, Caddy in front. | `make e2e` | root, systemd, Docker, and a machine where Vesper is not installed |
| Mutation testing | Small changes to the code under `internal/`, each of which a test must notice. Tests written for it are in files named `mutation_test.go`. | `make mutation` | Linux with bubblewrap |

`make e2e` installs units under `/run/systemd/system` and removes them when it is done. It refuses to start on a machine where Vesper is installed, because it would replace the running units. Let CI run it unless you have a throwaway machine.

`make mutation` builds Gremlins v0.10.1 into `.mutation/`, takes three to four minutes, and fails when fewer than 95% of the mutants are killed. It runs the Go tests and nothing that needs root: the end-to-end run takes no part in it. [docs/mutation-testing.md](docs/mutation-testing.md) has the last result and the reason for every mutant that is left. When a change adds logic, run it, and either kill what survives in your lines or add the reason to that page.

**A changed step can delete files.** The run executes code that nobody has read, with your rights. So it happens in a sandbox, [scripts/mutation-sandbox.sh](scripts/mutation-sandbox.sh): the file system is read-only, `/tmp` and every home folder are private and empty, there is no network, and the one folder it can change is a copy of the clone in `.mutation/tree/`. That needs Linux with bubblewrap installed. Where there is no sandbox, macOS included, `make mutation` refuses to start; run the `mutation` workflow in your fork instead. Do not run Gremlins without the sandbox.

## What CI runs

[`ci.yml`](.github/workflows/ci.yml) runs on every push to `main` and on every pull request. `make verify` runs the same steps in the same order, apart from the two that need root:

| Step in CI | Locally |
| --- | --- |
| the interface's typecheck, tests and build | `cd web && npm ci && npm run typecheck && npm test && npm run build` |
| gofmt | `gofmt -l .` prints nothing |
| vet, and the tests with the race detector | `go vet ./...` and `go test -race -count=1 ./...` |
| shellcheck | `shellcheck -S warning scripts/*.sh` |
| both architectures build | `GOOS=linux GOARCH=amd64 go build ./cmd/vesper`, and the same with `arm64` |
| the live demo builds, says what `vesper demo` says, and stays out of the binary | `make pages && node scripts/wasm-parity.mjs pages bin/vesper` |
| the unit files are valid (root) | CI only |
| end to end under systemd, with Docker and Caddy (root) | `make e2e` |

A second job, `gitleaks`, searches the whole history for secrets.

[`mutation.yml`](.github/workflows/mutation.yml) is separate: it runs `make mutation` once a week and when started by hand, never on a push. `pages.yml` publishes the live demo and `release.yml` builds a release from a tag.

## Before a change is merged

- **A test that fails without the change.** For a bug, the test comes first and reproduces it.
- **`make verify` passes,** and the code is formatted with `gofmt`.
- **The documents say what the tool now does.** A new or changed key goes into [docs/configuration.md](docs/configuration.md) and `deploy/vesper.conf.example`. A new file, socket or command the collector reads goes into [docs/sources.md](docs/sources.md), and into [SECURITY.md](SECURITY.md) when it changes what a process can reach.
- **The README's figures are still true.** The table under "How it is tested" gives exact numbers. After adding or removing a Go test, count again and correct the row:

  ```bash
  go test -count=1 -v ./... | grep -c '^=== RUN'
  ```

- **A line in [CHANGELOG.md](CHANGELOG.md)** for anything someone who runs Vesper would notice, written as what changed for them and what an upgrade needs. Work that is not released yet goes under `## Unreleased` at the top of the file.
- **One subject per pull request,** with a title that says what changed.

## Bugs and security

Report a bug as a GitHub issue with what the page or `vesper check` showed, what you expected, and the output of `vesper version`. `vesper collect -once -config /etc/vesper/vesper.conf` prints the snapshot the page is drawn from; read it before you attach it, because it names your services, units and mount points.

A vulnerability is reported privately, as [SECURITY.md](SECURITY.md) describes. Please do not open a public issue for one.

## Licence

Vesper is under the [MIT licence](LICENSE). A contribution is accepted under the same licence.

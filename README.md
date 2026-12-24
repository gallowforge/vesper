# Vesper

Services, backups and alerts on one read-only page that says in plain words what needs attention, and why.

[![CI](https://github.com/gallowforge/vesper/actions/workflows/ci.yml/badge.svg)](https://github.com/gallowforge/vesper/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/gallowforge/vesper)](https://github.com/gallowforge/vesper/releases/latest)
[![Licence](https://img.shields.io/github/license/gallowforge/vesper)](LICENSE)

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero-dark.webp"><img src="docs/readme/hero-light.webp" alt="Vesper's Overview on a desktop while one service is down. The page opens with the sentence Immich is down, and under it four facts: down for 4 minutes, its check on port 2283 timed out, an alert was sent to your phone at 10:40, the other 17 services are up. Three buttons open the checklist, the app and the details. Below are the last 24 hours of every service in quarter hours, four figures (17 of 18 services up, 99.92% availability, 10 of 10 backups verified, 1 open alert), the list of services, what happened since you last looked, and the backup sets." width="840"></picture>

<p align="center"><a href="https://gallowforge.dev/vesper/"><b>Live demo</b></a> &nbsp;·&nbsp; <a href="#quickstart"><b>Quickstart</b></a> &nbsp;·&nbsp; <a href="#how-it-works">How it works</a> &nbsp;·&nbsp; <a href="docs/configuration.md">Configuration</a> &nbsp;·&nbsp; <a href="docs/sources.md">What Vesper reads</a></p>

A home server that is looked after already knows a lot about itself. The backup job records what it verified, a restore drill reads the archives back, a notifier remembers every alert it sent, and systemd knows which job failed last night. That knowledge sits in half a dozen places, and the question you have on a phone at night is one question: does anything need me?

Vesper reads those places, adds the health of every service as a client sees it, and answers in one sentence. If nothing needs you, it says so and shows what it checked. If something does, it names it, worst first, with the checklist that covers it. If it cannot see something, it says that instead of guessing. It runs on any Linux server with systemd, it is one binary with the interface inside, and it cannot change anything on the server.

Every picture on this page is a straight capture of `vesper demo`, which serves a made-up server: 18 services, 10 backup sets, invented names and addresses.

## Know in one glance that the server is fine

One sentence first, then the checks behind it. Nothing else on the page asks for your attention when the answer is "Nothing needs you."

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/readme/calm-dark.webp"><img src="docs/readme/calm-light.webp" alt="The top of the Overview when all is well: Nothing needs you, with four ticked facts under it: 18 of 18 services up, 10 backups verified with the oldest 5 hours ago, the restore drill passed on Sunday, the heartbeat steady." width="840"></picture>

The same answer in a terminal, for a script or an SSH session: `vesper check` reads the live snapshot, or a saved one. Here it reads a snapshot saved from the demo's "attention" state. The exit code is 0 when all is well, 1 for a warning and 2 when something is down.

```console
$ vesper check -state demo.json
▲ homelab · Config drift: 1 file differs from the repo.
  warn  Config drift: 1 file differs from the repo
        /etc/fail2ban/jail.local (differs)
        runbook: Config drift

  ● services   18/18 up · 12 probes ok, slowest 27 ms
  ● backups    10/10 verified · newest 17h ago · 5.7 GB
  ● drill      10 passed, 0 failed · 3d ago
  ● alerts     1 open · 3 sent in 24 h, 7 in 7 days
  ● timers     18 timers, 0 failed · next homelab-netprobe in 30s
  ● drift      1 file differs · 64 files tracked
  ● heartbeat  288/288 pings in 24 h · last 4m ago
  ● host       cpu 6% · mem 30% · 43 °C · / 21% · /tank 42% · up 38d
```

## Every service, seen the way a client sees it

A service joins a Docker container, a systemd unit and a probe, in any combination. The probe can go through your reverse proxy with the right TLS name, so an expiring certificate or a broken route shows up, not only a stopped container. Each service keeps a day line in five-minute slots that survives a restart, so its uptime and outages are counted over the last 24 hours, and time Vesper did not watch stays unknown instead of green. Press <kbd>Ctrl</kbd> <kbd>K</kbd> and type three letters to land on any service, backup set, alert, job or checklist.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/readme/service-dark.webp"><img src="docs/readme/service-light.webp" alt="The page of one service, Immich, while it is down: down for 4 minutes, unhealthy after 4 failed checks, its probe timing out. Four figures: 98.6% availability with 2 outages in 24 hours, a median answer of 9.0 ms, 58 days left on the certificate, 0 restarts. Below, its last 24 hours in five-minute slots with the outage now and a short one an hour earlier, then the last 30 minutes sample by sample with the answer time drawn as a line." width="840"></picture>

## Backups you can trust, with the proof beside them

Each set shows when it was last verified, its age against its own limit, its size and how much it grew. Thirty nights of runs come from the journal, with the line that explains a failed one. The restore drill's result for every set sits beside them, so you know the archive you would restore from has already been read back.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/readme/backups-dark.webp"><img src="docs/readme/backups-light.webp" alt="The Backups page: thirty nightly runs as squares, twenty-nine green and one red, with the newest one described as 10 of 10 sets written, verified and pruned. Below, the restore drill: all 10 sets restored into memory and compared with the live data, with one line of proof for each set, such as pg_restore lists 214 tables in 4 databases, row counts match live." width="840"></picture>

Vesper does not make backups. It reads the status files and journal lines your own backup script writes. The formats are short and plain, and [What Vesper reads](docs/sources.md) lists them.

## Honest about what it cannot see

If a source cannot be read, a service cannot be confirmed, or a check that is set up has never run, Vesper says what it cannot see and shows the error. It never gives an all-clear it cannot prove. Every page works on a phone, by night and by day, and installs to the home screen.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/readme/phone-dark.webp"><img src="docs/readme/phone-light.webp" alt="The Overview on a phone when the Docker socket cannot be read. The sentence is Vesper can't read Docker: 14 services can't be confirmed, everything it can see is fine. The error is shown under it: permission denied on /var/run/docker.sock. Services up reads 4 of 18 with 14 that can't be confirmed, and there is no all-clear." width="320"></picture></p>

## Why it is different

- **It only reads.** The collector keeps one capability, the one for reading files, and writes only under `/run/vesper`, in RAM. The web process has no network, no capabilities and no write access. A dashboard you open on a phone cannot restart, delete or reconfigure anything, because the process behind it cannot.
- **It answers a question instead of drawing charts.** The answer comes from facts that are not metrics: which backup set was verified, which drill line failed, which alert never got its all-clear, which config file differs from the repo.
- **It withholds the all-clear.** A blind spot is a state of its own, shown as plainly as "up" and "down".
- **It is small.** One static binary of 8.8 MB for amd64 (8.1 MB for arm64) with the interface inside, built from the Go standard library with no other Go dependency, and no database. On an x86-64 home server watching 25 services, 12 backup sets and 31 timers, the collector of release 2.2.2 held 17 MB of memory and used 0.1% of one CPU core.
- **Your runbooks become checklists.** Point it at the Markdown files you already keep, and their numbered steps become a list you tick through on the phone, linked from the problem they cover.

## Quickstart

The quickest look is the [live demo](https://gallowforge.dev/vesper/): the real interface in a browser tab, on the made-up server, in any of four situations.

Or run the demo yourself, with nothing to set up:

```bash
docker run --rm -p 8080:8080 ghcr.io/gallowforge/vesper       # then open http://localhost:8080
```

or with the release binary (Linux, amd64 or arm64):

```bash
curl -fsSLO https://github.com/gallowforge/vesper/releases/latest/download/vesper-linux-amd64
chmod +x vesper-linux-amd64 && ./vesper-linux-amd64 demo     # -scenario calm | attention | incident | blind
```

With [Homebrew](https://brew.sh) on Linux, `brew install gallowforge/tap/vesper` installs the same binary as `vesper`, and `vesper demo` runs it.

The image is only a demo. Reading a host's journal, systemd and Docker socket from inside a container would hand that container most of the host, so on a real server the binary runs under systemd with exactly what it needs.

### Run it on your server

It needs Linux with systemd. Everything else is optional and is left off the page where it does not exist: Docker, temperature sensors, backups, alerts, config drift.

```bash
git clone https://github.com/gallowforge/vesper.git && cd vesper
curl -fsSLO https://github.com/gallowforge/vesper/releases/latest/download/vesper-linux-amd64   # or vesper-linux-arm64
sudo install -m 755 vesper-linux-amd64 /usr/local/bin/vesper
sudo install -D -m 644 deploy/vesper.conf.example /etc/vesper/vesper.conf      # then edit it: your services, [web] username
sudo install -m 644 deploy/systemd/* /etc/systemd/system/
sudo install -m 644 deploy/tmpfiles.d/vesper.conf /etc/tmpfiles.d/ && sudo systemd-tmpfiles --create
vesper hash-password | sudo tee /etc/vesper/password.hash >/dev/null && sudo chmod 600 /etc/vesper/password.hash
sudo systemctl daemon-reload && sudo systemctl enable --now vesper-collect.service vesper-web.socket
vesper check -config /etc/vesper/vesper.conf                                    # the same status in a terminal
```

Only the `[service:...]` blocks of the config need writing; [docs/configuration.md](docs/configuration.md) lists every key. The web process listens on a unix socket, so put any reverse proxy in front of it for TLS ([`deploy/caddy/Caddyfile.example`](deploy/caddy/Caddyfile.example) is the whole Caddy side), or set `[web] listen` to an address on a private network and use no proxy at all.

Upgrading from 2.x: read the 3.0.0 entry in the [changelog](CHANGELOG.md) first. A config with a `repo =` line keeps working as it is.

### Build from source

```bash
git clone https://github.com/gallowforge/vesper.git && cd vesper
make            # builds the UI (Node 22.12 or newer), then bin/vesper with the UI inside (Go 1.27)
make verify     # every check CI runs that needs no root
make e2e        # the end-to-end run under systemd (needs root and Docker, on a machine where Vesper is not installed)
```

## How it works

Two small processes from the same binary, with one file in RAM between them.

```text
 the journal · systemd · Docker (GET only) · /proc and /sys · your status files · probes
        │  read
        ▼
 vesper collect      root, with only the capability to read; no listener
        │  writes one snapshot every 20 seconds
        ▼
 /run/vesper/state.json      in RAM, nothing on disk
        │  read
        ▼
 vesper serve        a throwaway user with no network; systemd hands it a socket
        │  Server-Sent Events
        ▼
 your reverse proxy (TLS)  ──▶  browser
```

| Question | Method |
| --- | --- |
| How is the day counted? | Each pass marks the service's current five-minute slot with the worst state seen in it; 288 slots make the day, kept across restarts in `state.json`. A slot with no sample stays unknown, so uptime is counted only over the time Vesper watched. |
| How is state gathered? | Containers, units, probes and the host every 20 s; journal, backups, alerts, drift and runbooks every 5 min. Journal reads continue from the last cursor, so each pass reads only what is new. |
| Which parts appear? | A part is shown when the config names its source or its default exists on the host. A part that is not set up is left out. A part you named that cannot be read is a blind spot, and the all-clear is withheld. |
| How is a temperature judged? | Only against a limit somebody stated: yours in the config, or the one the sensor reports for itself. Without a limit the figure is shown and nothing is claimed about it. |
| Where do backups and drills come from? | Per-set status files and the archive directory, plus the journal for each run's result and the drill's `PASS` and `FAIL` lines, grouped by invocation ID. |
| How are alerts turned into incidents? | The notifier's `sent`, `suppressed`, `resolved` and `closed` lines are grouped per key; its state directory decides what is still open, and an incident whose push has not repeated in 8 days is marked stale. |
| How is drift found? | Every entry of a manifest is compared with the live file (content, mode and owner), and `git status --porcelain` counts uncommitted changes. |
| How is the web process isolated? | Socket activation, `DynamicUser`, `PrivateNetwork=yes`, no capabilities and a strict system-call filter; the password hash arrives as a `LoadCredential`. |
| How is a login protected? | A username compared in constant time and a PBKDF2-SHA256 hash with 600,000 rounds; a wrong username gets the same answer, delay and back-off as a wrong password. Then an HMAC-signed `HttpOnly`, `SameSite=Strict` cookie, one password check at a time, and back-off after 5 failures. |
| How are log lines and runbooks kept safe to show? | A redactor drops URL paths and credentials, `key=value` and `--password` secrets, bearer and basic tokens, JWTs, AWS keys, UUIDs and long hex or base64 runs. Runbook HTML is escaped, only `http`, `https`, `mailto` and relative links survive, and a strict Content-Security-Policy forbids inline script. |

## How it is tested

`make verify` runs every row below except the two that need root. [`ci.yml`](.github/workflows/ci.yml) runs all of them on every push.

| Suite | Count | Command |
| --- | --- | --- |
| Go tests, with the race detector | 204 tests in 7 packages | `go test -race -count=1 ./...` |
| UI tests and typecheck | 105 tests in 14 files | `cd web && npm run typecheck && npm test` |
| Demo parity | 8 snapshots compared | `make pages && node scripts/wasm-parity.mjs pages bin/vesper` |
| Static checks | 3 tools | `gofmt -l .`, `go vet ./...`, `shellcheck -S warning scripts/*.sh` |
| Both architectures build | 2 binaries | `GOOS=linux GOARCH=amd64 go build ./cmd/vesper`, and the same with `arm64` |
| Unit files (root) | 3 files | `systemd-analyze verify deploy/systemd/*.service deploy/systemd/*.socket` |
| End to end under systemd (root) | 35 checks | `sudo scripts/e2e.sh bin/vesper` |
| Secrets | the full history | `gitleaks git --no-banner --redact .` |

What the suites prove:

- **The collector on many machines.** The Go tests build a fake `/proc`, `/sys` and journal and run the real collector against them: an Intel and an AMD machine with NVMe and SATA drives, a Raspberry Pi with its firmware flags, a virtual machine with no sensor at all, a machine with 128 threads and 1 TiB of memory, and one with ext4, xfs, zfs and several btrfs subvolumes of one disk.
- **Optional means optional.** A host with only systemd reports "Nothing needs you" with no blind spot, and the interface draws no empty panel for a part that is not set up. A source you named that is missing is reported as a blind spot.
- **Old configs keep working.** The example config of 2.2.2 is loaded and run on its own layout.
- **The status and its honesty.** The rollup, its blind spots, the day line, incidents, the redactor, login, sessions, rate limits and the event stream.
- **The real thing under systemd.** The end-to-end run installs the shipped units with their sandbox, starts real Docker containers and transient units that write real journal entries, and puts Caddy in front for TLS, cookies and streaming. It prints `systemd-analyze security` for both units: 2.4 for the collector and 0.5 for the web process, where lower is tighter.
- **The live demo is the product.** The WebAssembly build returns exactly the snapshot `vesper demo` writes, in all four scenarios at two points in time, and the interface inside the binary carries no demo code.

## Limits

- **Linux with systemd only.** Units, timers and the journal are read through `systemctl` and `journalctl`. There is no support for other init systems, the BSDs, macOS or Windows.
- **Proven platforms.** Release binaries are static and built for `linux/amd64` and `linux/arm64`, and the demo image for the same two. The amd64 binary is run end to end in CI on Ubuntu 24.04. The arm64 binary is compiled in CI and not run there. Other machines are covered by tests that feed the collector their files, as listed above, not by running on the hardware.
- **Containers mean Docker.** Vesper reads the Docker socket. A Podman socket that speaks the same API may work and is not tested. Services without a container can still be watched by unit or by probe.
- **It never acts.** It does not restart a service, run a backup, send an alert or renew a certificate. It reads what your own tools did.
- **Backups, drills, alerts and drift need your tools to write plain files.** There is no built-in reader for restic, Borg, Alertmanager or any other tool. [What Vesper reads](docs/sources.md) gives the formats, and each view is left out until its files exist.
- **A temperature without a stated limit is only shown.** Vesper does not guess what is too hot for a CPU or a drive it does not know.
- **One server, one account.** One instance watches the host it runs on. There is no multi-host view, and no roles: one username and password, or your proxy's sign-in.
- **Not a metrics store.** It keeps one day of five-minute slots for each service and a short run of recent samples. For months of history, use a metrics system beside it.
- **No TLS of its own.** Put a reverse proxy in front, or keep it on a private network.
- **A mount point with a space in its path** cannot be named in `[host] mounts`.

## FAQ

<details>
<summary><b>Why is it called Vesper?</b></summary>
<br />
Vesper is the evening star, the first light that appears when night falls: the one you look up at when everything has gone quiet. Until version 2.0 it was called Cockpit; the new name also keeps it clear of the unrelated Cockpit Project, a server console that can change the system. A config file with the old <code>[cockpit]</code> section still works.
</details>

<details>
<summary><b>How does the live demo run without a server?</b></summary>
<br />
The generator behind <code>vesper demo</code> is compiled to WebAssembly (<code>make pages</code>) and runs in your tab, so the page is the same interface on the same made-up server, live, at your own time. Nothing is sent anywhere, and there is nothing to sign in to.
</details>

<details>
<summary><b>Why not Prometheus and Grafana?</b></summary>
<br />
They are the right tools for metrics over time. Vesper answers a different question, "is everything fine, and if not, what do I do?", from facts that are not metrics. It needs no database, and it sits well beside them.
</details>

<details>
<summary><b>Why does the collector run as root?</b></summary>
<br />
Because the journal, the Docker socket and the backup state are root's. It keeps only <code>CAP_DAC_READ_SEARCH</code>, cannot write outside <code>/run/vesper</code>, has no listening socket and cannot reach the internet. Everything that talks to a browser runs in the other, unprivileged process.
</details>

<details>
<summary><b>Why is the config section for backups and alerts called <code>[homelab]</code>?</b></summary>
<br />
It is the name the section has had since the first release, and renaming it would break every existing config. It holds the paths of the optional views, and none of them is required.
</details>

## Security, changes, licence

- [SECURITY.md](SECURITY.md): the model, what each process can reach, and how to report a problem.
- [CHANGELOG.md](CHANGELOG.md): every release, with what an upgrade needs.
- [docs/readme/IDENTITY.md](docs/readme/IDENTITY.md): the look, and how the images on this page are made (`make shots`).
- [MIT](LICENSE).

Issues and pull requests are welcome, especially a reader for another backup tool or notifier. Run `make verify` first, and keep demo data obviously made up. [CONTRIBUTING.md](CONTRIBUTING.md) has the rest: what is welcome, how to build and test, and what a change needs before it is merged.

Made by [Ali Husain](https://gallowforge.dev).

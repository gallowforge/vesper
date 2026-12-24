# Changelog

## 3.0.2

A safer `make mutation` for people who work on Vesper. The collector and the page are unchanged.

- **`make mutation` runs only in a sandbox.** This concerns only people who run `make mutation` in a clone; using Vesper was never affected. That command runs the tests against the code with one step changed at a time, and in 3.0.1 nothing kept a changed step from deleting or overwriting files outside the tests. No such change is known in this project; in another one, Verbatim, a run deleted everything its user had in `/tmp`. The run now sees a read-only file system, a private `/tmp` and home folder and no network, and can change only a copy of the clone. It needs Linux with bubblewrap. Without a sandbox, on macOS included, it refuses to start and says why.

## 3.0.1

Two fixes to the collector, and the mutation run that found them.

- **A snapshot that cannot be written is logged once.** The collector logs an error only when it changes, so that a lasting problem costs one line in the journal. The error of a failed write named its temporary file, whose name is new each time, so every failure looked new: one line every twenty seconds for as long as `/run/vesper` was full or not writable. A runbook that could not be copied had the same fault. The error now names the file that was meant and the reason.
- **A container that is made again and then restarts in a loop is reported.** "N restarts in the last hour" compares Docker's restart count with the count of an hour ago. A container that is made again counts from zero, and until its new count passed the old one, or an hour went by, the page said nothing. A count that falls now starts the comparison again.
- **Checks.** `make mutation` changes the Go code under `internal/` in one small way at a time and holds the tests to noticing each change; [`mutation.yml`](.github/workflows/mutation.yml) runs it every week. 122 new tests close the gaps the first run found, in the collector most of all: its talk with Docker, its probes and its loop had only the end-to-end run to test them. [docs/mutation-testing.md](docs/mutation-testing.md) has the result and the reason for every mutant that is left.
- [CONTRIBUTING.md](CONTRIBUTING.md) is new: what is welcome and what is not, the first build, where things are, how each kind of test is run, and what a change needs before it is merged.

## 3.0.0 "Any server"

Vesper is no longer tuned for one board. It began on a Raspberry Pi, and its defaults, its temperature marks and its demo all assumed one. From this release it is a dashboard for any Linux server with systemd, and a Raspberry Pi is one supported machine among the others, with its own test.

**Upgrading from 2.x.** A config that names its paths keeps working; a test loads the example config of 2.2.2 and runs it on its own layout. Four defaults changed, which is why this is a major version:

- `[homelab] repo` has no default. It was `/home/pi/docker`. If your config has no `repo =` line and you use the drift view, add the line. With it, nothing changes.
- The CPU temperature is judged against a stated limit, not against fixed marks. It used to warn at 80 °C and turn critical at 85 °C on every machine, which is right for one board and wrong for most CPUs. Now the limit is `[host] temp_limit`, or the one the sensor reports for itself, or 85 °C on a Raspberry Pi, where the firmware throttles. Within 5 °C of the limit is a warning and at the limit it is critical, so a Raspberry Pi keeps the marks it had. Where no limit is known the temperature is shown and not judged: set `temp_limit` if you want it judged.
- `[homelab] health_categories` has no built-in list. The old one named the checks of one particular server. To keep a row for each of your health check's categories, name them: `health_categories = backups storage units tls dns updates`, with your own names. Without the line, a category still appears while its `health-<category>` alert is open.
- A view whose default path does not exist is left out instead of being reported as unreadable. A path you name in the config is still expected: if it cannot be read, Vesper says so and withholds the all-clear.

What changed:

- **Temperatures from any machine.** The CPU sensor is found by itself: `coretemp`, `k10temp` or `zenpower` on x86, the SoC sensor on ARM boards, then the thermal zones. `temp_file` still names one by hand. Drive temperatures are read from `nvme` and `drivetemp` sensors and shown on the System page, each against its own limit where the drive states one. A machine with no sensor, such as most virtual machines, shows no temperature, and that is not an error.
- **The host, counted right.** The thread count comes from the numbered `cpu` lines only. Disks carry their file system (ext4, xfs, btrfs, zfs and the rest), and two mount points of one device, such as btrfs subvolumes, count as one disk. Memory and swap are shown in binary units, so a machine with 32 GiB reads 32, and the word is "threads", not "cores".
- **Optional means optional.** Docker, sensors, backups, the restore drill, alerts, drift, the heartbeat and the health checks are each shown when the config names their source or their default exists on the host. A part that is not set up has no panel, no figure and no row in "How Vesper decides", and Backups leaves the navigation when there are no backups to show. A host with only systemd and one `[service:...]` block reports "Nothing needs you".
- **New key.** `[host] temp_limit`.
- **A new demo.** `vesper demo`, the live demo and every image now show a made-up x86-64 server: 18 services, 10 backup sets, 24 threads, an NVMe system disk and a ZFS pool. Every name, address and figure in it is invented.
- **Docs.** [What Vesper reads](docs/sources.md) is new: every file, socket and command, which of them are optional, and the plain formats behind the backup, drill, alert and drift views, so that your own tools can feed them. The README has a Limits section. The example config and the Caddy example name no board, user or home directory, and the docs say that any reverse proxy, or none on a private network, will do.
- A service's page showed "not reported" for the restarts of a container that had never restarted. It now shows 0.
- The collector's log line says "1 restart", not "1 restarts".
- **README images** are straight captures of the running demo, in a night and a day version, and `make shots` takes them again. The staged glass scenes and their renderer are gone.
- **Checks.** `make verify` runs everything CI runs that needs no root. The end-to-end script refuses to run on a machine where Vesper is installed, because it would replace the running units, and it uses ports of its own. The release workflow runs the tests before it publishes, gives each job only the permissions it needs, and labels the image with its version and revision. The Pages workflow deploys only when the repository's Pages source is GitHub Actions, and says so when it is not.
- Built with Go 1.27 and Node 26.

## 2.2.2

One fix, for a browser window that is not full screen.

- In a window between about 1100 and 1400 pixels wide (a browser that is not full screen), the Overview's service table was wider than the column between the sidebar and the rail, and its last columns ran under the rail, over the backups and the jobs. In that range the rows now take the two-line form tablets use: the name and response time, with the day's ribbon below. Wider windows keep the full table.

## 2.2.1

A live demo, and three small fixes.

- **A live demo.** [gallowforge.dev/vesper](https://gallowforge.dev/vesper/) is the real interface with no server behind it. The generator behind `vesper demo` is compiled to WebAssembly and runs in the visitor's tab, so the page shows the same synthetic homelab, live, at the visitor's own time, in any of the four scenarios. One line above the app says what the page is; everything under it is what the binary serves. `make pages` builds it.
- The demo's code takes the place of the server's API while the page is built, so the UI inside the binary is built without it. CI checks that, and that the browser build returns exactly the snapshot `vesper demo` writes (`scripts/wasm-parity.mjs`).
- A link that arrives with a fragment that is not a Vesper address (GitHub appends `#gh-dark-mode-only` to themed README links) opens the Overview instead of "Page not found". Pages are still `#/name`.
- A backup set's page wrote the date of its last restore drill in lower case ("last sun, mar 8"). A date now keeps its capitals ("last Sun, Mar 8"); only "today" and "yesterday" are lowered.
- A build made between two releases has a long version, such as `v2.2.0-2-gcb7d3ca`, and the foot of the sidebar broke it across two or three lines. It now takes one line of its own, whole. A release build looks as it did.

## 2.2.0 "Daybreak"

Vesper by day: a second theme, and a control to choose it.

- **A day theme.** The same forest in morning fog: a pale sage ground, forest ink for the text, and the sky thinned to a wash. It is the night design with its values changed, not a second design. Every colour in the stylesheet is a token; night's values sit on the root and day's in one block, so no rule asks which theme it is in. The masthead's ribbon follows the light: by night its threads add light to a dark sky, by day they are ink on a pale one, so a lane keeps the colour of its service.
- **System, light or dark.** Vesper follows the device until you choose. The control is at the foot of the sidebar, under More on a phone, and in the command bar (<kbd>Ctrl</kbd> <kbd>K</kbd>, then "theme"). The choice is kept in that browser, other open tabs follow it at once, and a device that changes theme at sunset is followed live. The page is painted in the right theme from its first frame. The change is a short dissolve, or immediate with reduced motion.
- **Contrast by day.** State colours were tuned again for a pale ground instead of being reused from the night. Every text colour keeps 4.5:1 and every mark 3:1 against each ground it can sit on, checked token against token.
- Installed on an iPhone, the day theme keeps a strip of ink under the status bar, so the white clock stays readable.
- Files that keep their name from one release to the next (the icons, the manifest, the theme script) are checked on every load and answered with `304 Not Modified` when nothing changed, so an upgrade cannot leave an old script in a browser. Hashed assets are still cached for a year.
- README: the light images now show the day theme, captured from the real UI like the dark ones.

## 2.1.0 "First light"

A new look after the film *Vesper*, an Overview that shows the fleet as light, and a pass over every page.

- **The look.** A green-black forest ground, moss surfaces and fog-coloured text. The console itself is solid: a panel is the ground raised one step inside one hairline, the four key figures are one readout strip, the primary button is fog white, and nothing glows behind the data. The light has one place, the sky: a still layer at the top of the page, cyan from a source just beyond the top right corner over a spread of moss green, grained so it never bands and eased out at every edge. New mark, favicon, app icons and theme colour.
- **The Overview's masthead.** The answer stands on a stage of its own above the console. On a desktop a ribbon of fine threads pours out of the sky's source across the right of it: one lane for each service, lit by that service's state (cool cyan to green when it is up, amber when it is degraded, red when it is down, a grey ghost when Vesper cannot see it), so a lane that turns can be seen turning. Each snapshot sends a few glints down the threads, and the collector's last round is typed out, three lines at a time, above the rail. Under the masthead runs the horizon, a hairline in the colour of the answer, and the sky dims when something is down or cannot be seen. The ribbon and the lines are decoration: hidden from assistive technology, out of reach of the pointer, and saying nothing the page does not already say in words. They rest while the tab is hidden; reduced motion and `?shot` get one still frame; a phone gets the masthead and the horizon without the ribbon.
- Key figures ease to their new value when a live update changes them, instead of jumping.
- **Colour still only means state.** State colours stay the only colours on marks, and cyan means live or pressable. Every text keeps 4.5:1 and every mark 3:1 against the ground and the surfaces; text was also measured against the rendered page, with the sky, the ribbon and the grain painted.
- **Status never by colour alone.** Day lines also show an outage by height, and a failed backup run carries the same bar cut as the down mark.
- **Fixed, page by page** (every page checked at 1440x900 and 390x844 in all four demo scenarios):
  - titles, lines and captions wrap on a phone instead of being cut off (History, Jobs, Backups, search results);
  - a tap on a day line on a phone now keeps its tooltip open, taps between the thin cells land, and a tooltip no longer stays pinned when the page scrolls;
  - backup age bars line up; restore drill check marks keep their size;
  - the search sheet on a phone has a Cancel button, no keyboard hints, a full placeholder and two-line results;
  - a checklist no longer repeats its title, History no longer repeats each duration, and the outage list under a service lines up;
  - a missing service, set, alert or page gets a proper page with a way back;
  - the daily health check shows a note mark, not a green tick, beside "1 problem found";
  - section headers with a toggle keep their title on one line; the sidebar background reaches the end of long pages.
- A config with both `[vesper]` and its old name `[cockpit]` is refused with a clear error, instead of quietly ignoring `[cockpit]`.
- The demo runs on UTC and its operator jobs have generic names.

## 2.0.0 "Vesper"

Cockpit is now **Vesper**, with a ground-up redesign of the UI, a real day of history, and a stricter rule: Vesper never calls something fine that it cannot see.

- **New name.** Vesper is the evening star, the first light of the night. The binary, the config and the units follow it: `vesper`, `/etc/vesper/vesper.conf`, `vesper-collect.service` and `vesper-web.socket`, with the state in `/run/vesper`. A config that still has the old `[cockpit]` section is read the same way. The session cookie is new, so every device signs in once more.
- **Upgrading from Cockpit 1.x**: stop and disable `cockpit-collect.service`, `cockpit-web.socket` and `cockpit-web.service`; install the `vesper` binary; copy `/etc/cockpit/cockpit.conf` to `/etc/vesper/vesper.conf` and `password.hash` beside it (change any `/run/cockpit` or `/etc/cockpit` path inside); install the units and the tmpfiles entry from `deploy/`; enable `vesper-collect.service` and `vesper-web.socket`; point your reverse proxy at `/run/vesper/web.sock` (a Caddy in Docker also needs its volume changed to `/run/vesper:/run/vesper:ro`); then remove the old `cockpit-*` unit files and `/etc/tmpfiles.d/cockpit.conf`, run `systemctl daemon-reload`, and delete `/etc/cockpit` once Vesper is running.
- **A console, not a poster.** A sidebar with Overview, Services, Backups, History, Jobs, System and Checklists (on a phone, a tab bar with a More tab). The Overview opens with one sentence and the facts behind it, then the last 24 hours of every service in quarter hours, four key figures, the services table and a rail with what happened since you last looked, backups, the next jobs, the host and what Vesper can see. Colour only means state: green up, amber needs you, red down, hatched grey can't see. Type is IBM Plex Sans and Plex Mono, vendored with their licences; a new neutral mark and app icons.
- **24 hours of history.** Every service carries a day line, one mark per five minutes, kept across restarts. A slot holds the worst state sampled in it; time Vesper did not watch stays unknown instead of being assumed up. Uptime and outages on the Services pages come from it.
- **Honest states.** A source that cannot be read, a service that cannot be confirmed, an unreadable MANIFEST, or a drill, heartbeat or health check that is set up but has never run, is a blind spot: the status is "Vesper can't see", never "Nothing needs you", and `vesper check` exits 1. An alert about a service that is already down is folded into it; failed pushes raise "Alerts may not reach your phone".
- **Jobs** have their own page: the next 24 hours on one line, daily and weekly jobs apart from the ones that run every few minutes.
- Schema 2 (`status.blind`, `services[].day`, `drill.unit`, `health.unit`). A page served to an older collector treats its snapshot as a blind spot until the collector is restarted. Nothing else to change in the config.
- README images and the social preview show the new UI; `scripts/readme-visuals.sh` captures it as before.

## 1.2.0

- **Username and password.** The login is now a real form with a username and a password, so Bitwarden and other password managers save and fill one complete login. The fields are read when the form is sent, so a filled-in login works without any typing, and the button never waits for keystrokes. A UI test fills the fields the way a password manager does and signs in.
- One owner account: `[web] username` in `cockpit.conf` (default `owner`), compared in constant time. A wrong username gets the same answer, delay and back-off as a wrong password, so nobody can tell whether a name exists. Renaming the account signs every device out.
- Upgrading: add `username = ...` under `[web]` if you want a name other than `owner`; the password hash file is unchanged.

## 1.1.1

- The demo container image now builds both architectures natively: the UI is built once and Go cross-compiles for arm64. The 1.1.0 image build ran `npm ci` under arm64 emulation, which crashed with an illegal instruction and hung, so 1.1.0 has binaries but no image. The program itself is unchanged from 1.1.0.

## 1.1.0 "Night flight"

A new face, and three ways to get to the answer faster.

- **Night flight.** The Overview is an artificial horizon: level and blue while nothing needs you, banked amber or red when something does. Eight status lamps sit under it and only the ones that need you light; a lamp-test button lights them all. Live gauges for CPU, memory, temperature and disk, with a caution arc. Barlow and Barlow Condensed throughout.
- **Command bar.** <kbd>Ctrl</kbd> <kbd>K</kbd> or <kbd>/</kbd> jumps to any service, backup set, alert, timer or checklist, or opens an app; <kbd>G</kbd> then a letter jumps to a page.
- **While you were away.** One line on the Overview says what happened since you last looked: backup runs, the drill, alerts that opened and cleared. The time you last looked stays in your browser.
- **Checklists.** Runbooks are now checklists: numbered steps become boxes you tick as you go, kept on that device for 12 hours and dropped if the runbook changes.
- **Home-screen app.** A web app manifest and icons, so it installs on a phone and opens full screen.
- Plain wording: "1 file differs" instead of "1 file(s) differ", in the UI, `cockpit check` and config errors.

Security:

- Password checks run one at a time, so a burst of parallel logins cannot outrun the limiter.
- A failed login's back-off starts after the password check. It used to be stamped with the time before the check, so on a machine where the check takes about a second, the first one-second wait had already lapsed.
- The global login limit no longer counts clients that are already locked out, so one attacker cannot lock everybody else out.
- The event stream re-checks the session on every keep-alive and stops when it has expired or the password changed.
- When `cockpit serve` opens its own unix socket, it is created with mode 0660 from the start instead of being changed afterwards.
- The redactor also removes credentials in any URL, `Basic` tokens, JWTs, AWS access keys, `--password` flags and `pwd`/`passwd` values.
- Unknown `/api/` routes answer 404 in JSON instead of the app page.

## 1.0.0

The first release.

- `cockpit collect`: containers (Docker API, GET only), systemd units, HTTPS, TCP and DNS probes, host vitals and Raspberry Pi throttle flags every 20 s; backup sets and runs, the restore drill, notifier incidents, config drift, the heartbeat and the daily health check every 5 minutes. Writes one snapshot to `/run/cockpit/state.json`.
- `cockpit serve`: the dashboard (Overview, Services, Backups, Alerts, Timers, Drift and checks, Runbooks), live over Server-Sent Events, password login with signed sessions, socket activation.
- `cockpit check`: the same status in a terminal, with exit codes 0, 1 and 2.
- `cockpit demo`: three synthetic scenarios, also as a container image.
- Sandboxed systemd units (`systemd-analyze security` 2.4 and 0.5), an end-to-end test under real systemd with Docker and Caddy, CI on every push.

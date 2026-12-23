# Configuration

Vesper reads one INI file, `/etc/vesper/vesper.conf` by default (`-config`
changes it). Sections are `[name]` or `[name:id]`, values are `key = value`, and
`#` or `;` start a comment. Unknown sections and keys are errors, with the line
number, so a typo never passes silently. Start from
[`deploy/vesper.conf.example`](../deploy/vesper.conf.example).

Only the `[service:<id>]` blocks need writing. Every other key has a default
that suits any Linux host with systemd, and none of them names a user, a home
directory or a board. [What Vesper reads](sources.md) lists every source and
which of them are optional.

Durations are Go durations (`20s`, `5m`) or days (`8d`). Lists are separated by spaces.

## `[vesper]`

| Key | Default | Meaning |
| --- | --- | --- |
| `title` | the hostname | shown in the UI and the browser tab |
| `state` | `/run/vesper/state.json` | where the collector writes and the web reads |
| `runbook_dir` | `/run/vesper/runbooks` | where local runbooks are copied for the web process |
| `interval` | `20s` | containers, units, probes, host (at least `2s`) |
| `slow_interval` | `5m` | journal, backups, alerts, drift, runbooks |
| `history` | `90` | samples kept for heartbeat bars and sparklines |

## `[web]`

| Key | Default | Meaning |
| --- | --- | --- |
| `listen` | `127.0.0.1:8080` | `systemd` (socket activation), `unix:/path`, or `host:port` |
| `auth` | `password` | or `none` when the proxy authenticates |
| `username` | `owner` | the one account's username, 1 to 64 characters with no spaces; renaming it signs every device out |
| `password_hash_file` | `/etc/vesper/password.hash` | from `vesper hash-password`; a systemd credential named `password.hash` wins |
| `session_days` | `365` | how long a sign-in lasts |
| `cookie_secure` | `auto` | `auto` (when TLS or `X-Forwarded-Proto: https`), `always`, `never` |
| `trust_proxy` | `false` | trust `X-Forwarded-*`; always on for `systemd` and `unix:` listeners |

## `[host]`

| Key | Default | Meaning |
| --- | --- | --- |
| `mounts` | `/` | file systems shown as disk dials, e.g. `/ /srv /tank`; two mount points of one device count once |
| `temp_file` | found by itself | a file of millidegrees Celsius, if the CPU sensor Vesper finds is the wrong one |
| `temp_limit` | the sensor's own | the limit in °C the CPU temperature is judged against; without any limit it is shown and not judged |
| `write_device` | none | block device for the writes-per-day figure, e.g. `nvme0n1` or `sda` |
| `throttle_cmd` | none | a command that prints firmware power and heat flags; on a Raspberry Pi, `vcgencmd get_throttled` |

## `[docker]`

`enabled` (default `true`) and `socket` (default `/var/run/docker.sock`).
Vesper only sends `GET` requests: the container list and one inspect per container.

## `[homelab]`

The backup, drill, alert, drift, heartbeat and health views. Each one reads
plain files or journal lines that a tool of yours writes;
[What Vesper reads](sources.md) gives the formats.

A view is on when the config names its key, or when its default below exists
on the host. Otherwise it is off and absent from the page. A key you name is
expected to be there: if it cannot be read, that is a blind spot, said so.

| Key | Default | Meaning |
| --- | --- | --- |
| `enabled` | `true` | `false` turns all of the below off |
| `backup_conf` | `/etc/homelab/backups.conf` | `[defaults] base`, and each set's `type`, `keep`, `max_age_h` |
| `backup_status` | `/var/lib/homelab/backup-status` | one `key=value` file per verified set (`epoch`, `bytes`, `members`, `rows_*`) |
| `notify_state` | `/var/lib/homelab/notify` | one file per open incident (`opened`, `last_ok`, `last_try`) |
| `maintenance_flag` | `/run/homelab/maintenance` | shows a maintenance banner while it exists |
| `repo` | none | a git repo with the host's files under `_host/`; turns the drift view on |
| `manifest` | `<repo>/_host/MANIFEST` | `path mode owner group follow-up` per line, `ignore path` lines |
| `backup_unit`, `drill_unit`, `health_unit`, `heartbeat_unit` | `homelab-backup.service`, `homelab-restore-test.service`, `homelab-health.service`, `homelab-heartbeat.service` | units whose runs are read from the journal |
| `health_categories` | none | categories shown green while `health-<category>` is not open, e.g. `disks certificates updates`; an open one always shows |
| `notify_tag` | `homelab-notify` | the notifier's syslog identifier |
| `info_keys` | none | glob patterns for routine notes, never counted as open |
| `self_disabling` | none | MANIFEST timers that may be disabled (they turn themselves off) |
| `alert_window` | `8d` | an open incident with no push for this long is "stale" |
| `events_days` | `30` | how much of the notifier's log to read |

## `[timers]`

| Key | Default | Meaning |
| --- | --- | --- |
| `show` | `*` | glob patterns of timers to list |
| `highlight` | `homelab-*` | timers that count towards the status (failed or disabled) |
| `history` | the four homelab units | services whose last 40 runs are kept |
| `history_days` | `30` | how far back to read them |

## `[service:<id>]`

One row on the Services page. At least one of `container`, `unit` or `probe`.

| Key | Meaning |
| --- | --- |
| `title`, `note`, `group` | how it is shown; rows are grouped by `group` in file order |
| `container` | a Docker container name |
| `unit` | a systemd unit |
| `probe` | `https://127.0.0.1:8222/alive`, `http://...`, `tcp://host:port` or `dns://server:port/name` |
| `sni` | the TLS name to ask for (and to verify) when the probe uses an address |
| `expect` | accepted HTTP statuses, default `200-399`; `200-499` means "the proxy and the app answer" |
| `url` | where the row's Open button goes |
| `runbook` | a runbook id, if the automatic matching is not enough |

A probe that fails marks the row down; a certificate with less than 14 days left marks it degraded.

## `[runbook:<id>]`

| Key | Meaning |
| --- | --- |
| `title` | shown in the list and on links |
| `file` or `url` | a local Markdown file (rendered in Vesper) or a link |
| `match` | glob patterns matched against alert keys, service ids, unit names and areas (`backups`, `drill`, `alerts`, `timers`, `drift`, `heartbeat`, `health`, `host`, `services`); the first runbook that matches wins |

## In front of Vesper

Vesper serves plain HTTP and leaves TLS to whatever is in front of it. Any of
these works:

- **A reverse proxy on a unix socket.** `listen = systemd` with the shipped
  `vesper-web.socket` puts the dashboard on `/run/vesper/web.sock`.
  [`deploy/caddy/Caddyfile.example`](../deploy/caddy/Caddyfile.example) is a
  ready Caddy site. nginx, Traefik and HAProxy do the same job: proxy to the
  socket, pass `X-Forwarded-Proto` and `X-Forwarded-For`, and do not buffer
  the response, because `/api/events` is a long-lived stream.
- **A reverse proxy on a local port.** `listen = 127.0.0.1:8080` and point the
  proxy there. Set `trust_proxy = true` so the sign-in limiter sees the real
  client address.
- **No proxy.** `listen = 0.0.0.0:8080` on a network you trust, or bound to a
  VPN address. The password then travels in the clear on that network, which
  is fine inside a WireGuard or Tailscale tunnel and nowhere else.

If the proxy authenticates people itself, set `auth = none`.

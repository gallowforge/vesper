# What Vesper reads

Vesper only reads. This page lists every file, socket and command it reads,
which of them every host has, and the plain formats behind the optional
views, so that your own backup script or notifier can feed them.

## The minimum

A Linux host with systemd, and one `[service:...]` block in the config. That
is all. On such a host Vesper shows the services you named, the scheduled
jobs, and the machine: CPU, memory, swap, load, uptime and the disks.

Everything below the first table is optional. A part that is not there is
left out of the page: no empty panel, no warning, and it does not count as
something Vesper "can't see". A part you **name in the config** is expected:
if it then cannot be read, Vesper says so in plain words and withholds the
all-clear.

## Always read

| What | From |
| --- | --- |
| Load, uptime, memory, swap | `/proc/loadavg`, `/proc/uptime`, `/proc/meminfo` |
| CPU use and thread count | `/proc/stat` |
| Kernel and distribution | `/proc/sys/kernel/osrelease`, `/etc/os-release` |
| Disks | `statfs` on each of `[host] mounts`; the file system type from `/proc/self/mountinfo` |
| Units and timers | `systemctl show`, `systemctl list-timers --all -o json` |
| Runs of timer jobs | `journalctl -o json` for the units in `[timers] history` |

Two mount points of one device (btrfs subvolumes, a bind mount) are shown as
one disk. ZFS datasets each have their own space, so each is its own dial.

## Read where it exists

| What | From | When |
| --- | --- | --- |
| CPU temperature | `/sys/class/hwmon/*` (`coretemp`, `k10temp`, `zenpower`, the SoC sensor on ARM boards), then `/sys/class/thermal/thermal_zone*` | a sensor is found, or `[host] temp_file` names one |
| Drive temperatures | `/sys/class/hwmon/*` named `nvme` or `drivetemp` | such a chip is found |
| Containers | the Docker socket, `GET` requests only | `[docker] enabled` (the default) |
| Writes per day | `/sys/block/<device>/stat` | `[host] write_device` is set |
| Firmware power and heat flags | the command in `[host] throttle_cmd` | it is set (Raspberry Pi: `vcgencmd get_throttled`) |
| Probes | HTTP, HTTPS, TCP or DNS to the address you give | a service has `probe` |

A temperature is judged only against a limit that somebody stated: `[host]
temp_limit`, the limit the sensor reports for itself, or 85 °C on a Raspberry
Pi, where the firmware throttles. Within 5 °C of the limit is a warning, at
the limit it is critical. Where no limit is known the figure is shown and
nothing is said about it, because one CPU's normal is another's emergency.

A host with no sensor at all (most virtual machines) shows no temperature.
That is not an error.

## The optional views

These read files and journal lines that a tool of yours writes. The defaults
are the names in the tables; a default that does not exist on the host turns
that view off. Set the key to point somewhere else.

### Backups

`[homelab] backup_conf` (default `/etc/homelab/backups.conf`) lists the sets:

```ini
[defaults]
base = /tank/backups        # archives live in <base>/<set>/

[forgejo]
type = dir                  # shown as written; any word
keep = 14                   # how many archives are kept
max_age_h = 48              # the set is late when its last verified backup is older (default 48)
```

After each verified backup, write one file per set into `backup_status`
(default `/var/lib/homelab/backup-status`), named like the set:

```
epoch=1773118822
bytes=688000000
members=3
rows_repository=37
```

`epoch` is when the backup was verified, in Unix seconds. `bytes` is its
size. `members` and any `rows_<name>` are counts your tool checked, shown on
the set's page. The newest 60 files in `<base>/<set>/` are listed as its
archives, by modification time and size.

`backup_unit` (default `homelab-backup.service`) is the systemd unit that
runs the backups. Each run is read from the journal: its start and end, its
result as systemd reports it, and its last line of output as the summary.

### Restore drill

`drill_unit` (default `homelab-restore-test.service`) is a unit that restores
the backups somewhere harmless and checks them. Vesper reads these lines
from its output:

```
PASS forgejo: dump opens, repository=37 (live now 37)
FAIL immich: database dump does not restore
restore test: 9 passed, 1 failed
```

A drill older than 8 days, or one with a failure, needs attention.

### Alerts

`notify_tag` (default `homelab-notify`) is the syslog identifier your
notifier logs under. One line per event:

```
sent prio=high key=gatus-immich title="Gatus: Immich is DOWN" http=200
resolved key=gatus-immich
FAILED prio=high key=gatus-immich title="Gatus: Immich is DOWN"
suppressed key=gatus-immich
```

`prio` is `low`, `default`, `high` or `urgent`. Anything that looks like a
token or a password in a title is removed before it is stored.

`notify_state` (default `/var/lib/homelab/notify`) holds one file per open
alert, named by its key:

```
opened=1773128400
last_ok=1773128400
last_try=1773128400
```

### Heartbeat and health check

`heartbeat_unit` (default `homelab-heartbeat.service`): a unit that pings a
dead-man switch. A run that succeeded is a ping; one that failed was
withheld, and its last line is the reason.

`health_unit` (default `homelab-health.service`): a daily check. Its last
line is shown as the result. Each alert key of the form `health-<name>` is a
category, shown while it is open. `health_categories` lists the ones to show
green when they are not.

### Config drift

`repo` names a git repository that holds the host's files under `_host/` at
their live paths, with a `_host/MANIFEST`:

```
# path                              mode owner group
etc/fail2ban/jail.local             0644 root  root
etc/systemd/system/nightly.timer    0644 root  root
ignore etc/homelab/secrets.env
```

Each file is compared with the live one: content, mode and owner. A timer in
the MANIFEST that is disabled counts too, and so do uncommitted changes
(`git status --porcelain`, read-only). No default: without `repo` there is
no drift view.

### Maintenance

While the file `maintenance_flag` (default `/run/homelab/maintenance`)
exists, the page says "Maintenance mode".

## What Vesper writes

`state.json` and copies of your local runbooks, both under `/run/vesper`.
Nothing else, anywhere. The shipped unit enforces it: the collector runs with
the one capability that lets it read, and the only path it may write is
`/run/vesper`.

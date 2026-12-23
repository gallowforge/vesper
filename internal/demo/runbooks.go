package demo

import (
	"os"
	"path/filepath"

	"github.com/gallowforge/vesper/internal/snapshot"
)

type runbook struct {
	id, title string
	match     []string
	body      string
}

var runbooks = []runbook{
	{"restore", "Restore a backup", []string{"backups", "backup-*", "drill", "unit-failed-homelab-backup*", "health-backups"}, `# Restore a backup

Every set in ` + "`backups.conf`" + ` is written at 05:00, verified, and only then are old archives pruned. The weekly drill restores the newest archive of every set into RAM and compares it with live data, so the archive you are about to use has already been read back once.

## Before you start

1. Pause the watchdogs: ` + "`sudo touch /run/homelab/maintenance`" + `
2. Take a fresh backup of the set, so the restore itself can be undone: ` + "`sudo homelab-backup --only <set>`" + `
3. Check the drill's last result for the set in Vesper (Backups → Restore drill).

## Restore one set

| Set type | Restore |
| --- | --- |
| sqlite | stop the container, ` + "`tar -xzf`" + ` the archive over the data directory, start it |
| dir | stop the container, replace the directory from the archive, start it |
| files | copy the single files back to their live paths, keep the old ones as ` + "`*.bak`" + ` |
| postgres | stop the apps that use it, ` + "`pg_restore --clean`" + ` each dump, start them |

` + "```bash" + `
cd /srv/stack/forgejo && docker compose stop
sudo tar -xzf /tank/backups/forgejo/forgejo_<stamp>.tar.gz -C /srv/stack/forgejo/data
docker compose up -d && docker compose ps
` + "```" + `

## Afterwards

- Test from a client, not from the server: sign in, sync, open a note.
- ` + "`sudo homelab-health.sh --dry-run`" + ` must end with **all healthy**.
- Remove the flag: ` + "`sudo rm /run/homelab/maintenance`" + `
`},
	{"dns", "When DNS stops", []string{"blocky", "health-dns"}, `# When DNS stops

Blocky is the only resolver on the network, on purpose: a fallback resolver broke every local name on phones that race their resolvers. So when it stops, everything looks like "the internet is down".

## First aid (two minutes)

1. Is it this server or the ISP? ` + "`homelab-netprobe report`" + ` separates DNS failures from packet loss.
2. Is the container up? Vesper → Services → Blocky. If it is restarting, read ` + "`docker logs --tail 50 blocky`" + `.
3. Still down after a restart? Point the router's DHCP DNS at a public resolver **for now**, and say so in the journal.

## Never

- Never point clients at a second resolver "just in case": they will use it at random.
- Never test from the server itself. It resolves through a different path than the phones do.
`},
	{"service", "When a service is down", []string{"services", "gatus-*", "health-containers"}, `# When a service is down

Vesper marks a service down when its container is unhealthy or stopped, its unit has failed, or its probe gets no answer. The row says which.

## Look before you restart

1. Open the service in Vesper: since when, what the probe says, how often it restarted in the last hour.
2. Read its own words: ` + "`docker logs --tail 80 <name>`" + ` or ` + "`journalctl -u <unit> -n 80`" + `.
3. Check what it leans on. Most apps here need PostgreSQL and the pool at ` + "`/tank`" + `; if either is the one that is down, start there.

## Then

- A container that is **unhealthy but running** usually recovers with ` + "`docker compose restart <name>`" + ` in its stack folder.
- A container that **keeps restarting** has a reason in its log. Do not loop restarts; fix the reason.
- After an image update: go back to the previous tag in the compose file, ` + "`docker compose up -d`" + `, and note it for later.

Finish by opening the app from a phone, not from the server.
`},
	{"drift", "Config drift", []string{"drift", "config-drift", "health-config-drift"}, `# Config drift

Every host file lives in the repo under ` + "`_host/`" + ` at its live path. Drift means the live machine no longer matches the repo.

## Find it

` + "```bash" + `
sudo /srv/stack/_host/install.sh          # ends with RESULT: no drift, or the difference
` + "```" + `

## Decide which side is right

- **The live file is right** (a hand fix during an incident): copy it into ` + "`_host/`" + `, commit with the reason.
- **The repo is right** (someone edited the live file): ` + "`sudo _host/install.sh --apply`" + ` installs the repo's version and keeps the old file next to it.

Either way, finish with ` + "`RESULT: no drift`" + `. Vesper re-checks every five minutes.
`},
	{"alerts", "Alerts and the notifier", []string{"alerts", "health-*", "unit-failed-*", "netprobe-*"}, `# Alerts and the notifier

Every alert goes through one notifier, which sends **at most one push per key per interval** and one all-clear when the problem clears. Silence means healthy.

| Key | Comes from | Repeats |
| --- | --- | --- |
| ` + "`health-<category>`" + ` | the 07:30 health check | every 20 h while it lasts |
| ` + "`unit-failed-<unit>`" + ` | any timer job that fails | once, then the all-clear |
| ` + "`gatus-<endpoint>`" + ` | Gatus | per endpoint |

## An alert you did not expect

1. Open it in Vesper → History: when it opened, how often it was sent, whether it resolved.
2. Read the unit's own log: ` + "`journalctl -u <unit> -n 50`" + `
3. Fix the cause, then ask why the machinery did not prevent it, and write that down.
`},
	{"rebuild", "Rebuild the server", []string{"host", "host-*", "heartbeat", "health"}, `# Rebuild the server

Target: every service answering again from a bare machine, in one sitting. Any x86-64 or arm64 box with enough disk will do; nothing below depends on the hardware.

1. Install Debian stable from the netinst image, enable SSH, set the hostname.
2. Install Docker Engine with Compose and Tailscale; join the tailnet.
3. Import the pool if its disks survived: ` + "`sudo zpool import tank`" + `
4. Clone the repo to ` + "`/srv/stack`" + `, restore ` + "`/etc/homelab/secrets.env`" + ` from the newest ` + "`secrets`" + ` archive on the second machine.
5. ` + "`sudo _host/install.sh --apply && sudo _host/install.sh --bootstrap`" + `
6. Start the stacks in order: Blocky and PostgreSQL first, Gatus last.
7. Restore each data set (see *Restore a backup*), then run the drill: ` + "`sudo _host/backup-restore-test.sh`" + `
`},
}

// Runbooks lists the demo runbooks as the snapshot carries them.
func Runbooks() []snapshot.Runbook {
	out := make([]snapshot.Runbook, 0, len(runbooks))
	for _, rb := range runbooks {
		out = append(out, snapshot.Runbook{ID: rb.id, Title: rb.title, Local: true, Match: rb.match, Bytes: len(rb.body)})
	}
	return out
}

// RunbookBody returns the Markdown of one demo runbook.
func RunbookBody(id string) (string, bool) {
	for _, rb := range runbooks {
		if rb.id == id {
			return rb.body, true
		}
	}
	return "", false
}

// WriteRunbooks writes the demo runbooks into dir for the web server to serve.
func WriteRunbooks(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, rb := range runbooks {
		if err := os.WriteFile(filepath.Join(dir, rb.id+".md"), []byte(rb.body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

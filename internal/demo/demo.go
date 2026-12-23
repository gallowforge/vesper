// Package demo generates a synthetic but realistic home server snapshot, so
// the dashboard can be tried, tested and photographed without a real one. The
// machine is an x86-64 box of the kind people build for the job: 24 threads,
// 64 GB of memory, an NVMe system disk and a ZFS pool, 18 services. Every name
// and number here is made up; the shapes match what the collector emits.
package demo

import (
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/gallowforge/vesper/internal/snapshot"
)

// Scenarios.
const (
	Calm      = "calm"      // everything fine
	Attention = "attention" // one config drift, one low alert
	Incident  = "incident"  // a container down and an urgent alert
	Blind     = "blind"     // Docker cannot be read: nothing is wrong that Vesper can see
)

// Generator builds snapshots for a fixed scenario. Histories are seeded, so
// the same clock gives the same picture.
type Generator struct {
	Scenario string
	Title    string
}

func (g *Generator) title() string {
	if g.Title != "" {
		return g.Title
	}
	return "homelab"
}

type svcDef struct {
	id, title, note, group, kind, image, unit, probe string
	port                                             int
	ms                                               float64
}

// host is the name the demo's links go to.
const host = "homelab.example-tailnet.ts.net"

// down is the service the incident scenario takes down, and the one that
// blipped an hour ago in every scenario.
const down = "immich"

var services = []svcDef{
	{"blocky", "Blocky", "DNS for every device", "Network", "container", "spx01/blocky:v0.26", "", "dns 127.0.0.1:53", 0, 0.9},
	{"traefik", "Traefik", "the TLS front door", "Network", "container", "traefik:v3.3", "", "https://127.0.0.1:443", 443, 3.1},
	{"tailscale", "Tailscale", "access from away", "Network", "unit", "", "tailscaled.service", "", 0, 0},
	{"nextcloud", "Nextcloud", "files and calendars", "Apps", "container", "nextcloud:31-apache", "", "https://127.0.0.1:9443", 9443, 21.4},
	{"immich", "Immich", "photos", "Apps", "container", "ghcr.io/immich-app/immich-server:v1.131", "", "https://127.0.0.1:2283", 2283, 8.6},
	{"jellyfin", "Jellyfin", "films and music", "Apps", "container", "jellyfin/jellyfin:10.10", "", "https://127.0.0.1:8920", 8920, 5.2},
	{"paperless", "Paperless-ngx", "scanned documents", "Apps", "container", "ghcr.io/paperless-ngx/paperless-ngx:2.14", "", "https://127.0.0.1:8010", 8010, 12.7},
	{"forgejo", "Forgejo", "git hosting", "Apps", "container", "codeberg.org/forgejo/forgejo:10", "", "https://127.0.0.1:3000", 3000, 4.4},
	{"postgres", "PostgreSQL", "the apps' database", "Apps", "container", "postgres:17", "", "tcp 127.0.0.1:5432", 0, 0.3},
	{"frigate", "Frigate", "cameras", "Home", "container", "ghcr.io/blakeblackshear/frigate:0.15", "", "https://127.0.0.1:8971", 8971, 7.9},
	{"zigbee2mqtt", "Zigbee2MQTT", "sensors and switches", "Home", "container", "koenkk/zigbee2mqtt:2.1", "", "", 0, 0},
	{"mosquitto", "Mosquitto", "MQTT broker", "Home", "container", "eclipse-mosquitto:2", "", "tcp 127.0.0.1:8883", 0, 0.2},
	{"gatus", "Gatus", "endpoint monitors", "Operations", "container", "twinproduction/gatus:v5", "", "https://127.0.0.1:8084", 8084, 2.6},
	{"grafana", "Grafana", "dashboards", "Operations", "container", "grafana/grafana:11.5", "", "https://127.0.0.1:3030", 3030, 6.3},
	{"diun", "Diun", "image update notices", "Operations", "container", "crazymax/diun:4", "", "", 0, 0},
	{"docker", "Docker Engine", "container runtime", "Host", "unit", "", "docker.service", "", 0, 0},
	{"ssh", "OpenSSH", "remote shell", "Host", "unit", "", "ssh.service", "", 0, 0},
	{"smartd", "smartd", "drive health", "Host", "unit", "", "smartd.service", "", 0, 0},
}

type setDef struct {
	name, typ string
	keep      int
	maxAge    int
	bytes     int64
	checks    map[string]int
	growth    float64
}

var sets = []setDef{
	{"postgres", "postgres", 14, 26, 1_840_000_000, map[string]int{"rows_tables": 214, "members": 4}, 0.004},
	{"nextcloud", "dir", 14, 48, 96_300_000, map[string]int{"members": 37}, 0.002},
	{"immich", "dir", 7, 48, 412_000_000, map[string]int{"members": 12}, 0.009},
	{"paperless", "dir", 14, 48, 2_310_000_000, map[string]int{"rows_documents": 2316, "members": 5}, 0.006},
	{"forgejo", "dir", 14, 48, 688_000_000, map[string]int{"rows_repository": 37, "members": 3}, 0.003},
	{"jellyfin", "sqlite", 7, 48, 318_000_000, map[string]int{"rows_items": 6140, "members": 2}, 0.001},
	{"frigate", "sqlite", 7, 48, 88_400_000, map[string]int{"rows_event": 1904, "members": 2}, 0.005},
	{"zigbee2mqtt", "files", 30, 48, 96_200, map[string]int{"members": 4}, 0},
	{"platform", "files", 30, 48, 2_740_000, map[string]int{"members": 118}, 0.002},
	{"secrets", "files", 14, 48, 11_600, map[string]int{"members": 8}, 0},
}

// Snapshot returns the state of the synthetic homelab at now.
func (g *Generator) Snapshot(now time.Time) *snapshot.Snapshot {
	now = now.UTC().Truncate(time.Second)
	r := rand.New(rand.NewPCG(42, 7))
	s := &snapshot.Snapshot{Schema: snapshot.Schema, Generated: now, Title: g.title(), Demo: true}

	s.Host = g.host(now, r)
	s.Services = g.services(now, r)
	s.Backups = g.backups(now, r)
	s.Drill = g.drill(now)
	s.Drill.Unit = "homelab-restore-test.service"
	s.Alerts = g.alerts(now)
	s.Timers = g.timers(now)
	s.Drift = g.drift(now)
	s.Heartbeat = g.heartbeat(now)
	s.Health = g.health(now)
	s.Runbooks = Runbooks()
	for _, n := range []string{"alerts", "backups", "drift", "host", "journal", "runbooks", "services", "timers"} {
		src := snapshot.Source{Name: n, OK: true, At: now, DurationMS: 2 + float64(len(n))}
		if g.Scenario == Blind && n == "services" {
			src.OK, src.Error = false, "docker: dial unix /var/run/docker.sock: connect: permission denied"
		}
		s.Sources = append(s.Sources, src)
	}
	snapshot.Finalize(s, now)
	return s
}

// wave is a smooth, deterministic "live" signal in [0,1] for a given time.
func wave(now time.Time, period float64, phase float64) float64 {
	t := float64(now.Unix())
	return 0.5 + 0.5*math.Sin(2*math.Pi*t/period+phase)
}

func jitter(now time.Time, key string) float64 {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s-%d", key, now.Unix()/2)
	return float64(h.Sum32()%1000) / 1000
}

func (g *Generator) host(now time.Time, r *rand.Rand) snapshot.Host {
	cpu := 3 + 6*wave(now, 300, 0) + 4*jitter(now, "cpu")
	temp := 41 + 4*wave(now, 600, 1) + jitter(now, "temp")
	limit, driveLimit := 100.0, 84.8
	writes := 41.3
	h := snapshot.Host{
		Name: g.title(), OS: "Debian GNU/Linux 13 (trixie)", Kernel: "6.12.48+deb13-amd64", CPUs: 24,
		UptimeS:  int64(38*86400 + 9*3600 + now.Unix()%3600),
		Load:     [3]float64{0.62 + 0.9*wave(now, 240, 0), 0.81, 0.74},
		CPUPct:   &cpu,
		MemTotal: 67_320_000_000, MemAvail: int64(46_900_000_000 + 900_000_000*wave(now, 900, 2)),
		SwapTotal: 8_589_934_592, SwapFree: 8_310_000_000,
		TempC: &temp, TempLimitC: &limit, TempSensor: "coretemp",
		Sensors: []snapshot.Sensor{
			{Name: "nvme0", C: 38.9 + math.Round(10*wave(now, 1200, 0))/10, LimitC: &driveLimit},
			{Name: "sda", C: 33}, {Name: "sdb", C: 34}, {Name: "sdc", C: 33}, {Name: "sdd", C: 35},
		},
		WritesGiBd: &writes, WriteDevice: "nvme0n1",
		Disks: []snapshot.Disk{
			{Mount: "/", FS: "btrfs", Size: 1_000_204_886_016, Used: 214_600_000_000},
			{Mount: "/tank", FS: "zfs", Size: 23_600_000_000_000, Used: 9_870_000_000_000},
		},
	}
	for i := 89; i >= 0; i-- {
		t := now.Add(-time.Duration(i) * 20 * time.Second)
		c := 3 + 6*wave(t, 300, 0) + 4*r.Float64()
		m := 29 + 1.3*wave(t, 900, 2+math.Pi) + 0.3*r.Float64()
		h.History = append(h.History, snapshot.Sample{T: t, CPU: math.Round(c*10) / 10, Mem: math.Round(m*10) / 10})
	}
	return h
}

func (g *Generator) services(now time.Time, r *rand.Rand) []snapshot.Service {
	var out []snapshot.Service
	for i, d := range services {
		up := time.Duration(2+i*3)*24*time.Hour + time.Duration(i*37)*time.Minute
		if d.id == "blocky" {
			up = 21 * time.Hour
		}
		since := now.Add(-up)
		sv := snapshot.Service{ID: d.id, Title: d.title, Note: d.note, Group: d.group, Kind: d.kind, State: "up", Since: &since}
		if d.kind == "container" {
			sv.Image = d.image
			sv.Detail = "healthy · up " + snapshot.Ago(up)
		} else {
			sv.Detail = "running · up " + snapshot.Ago(up)
		}
		switch d.port {
		case 0: // nothing to open: a resolver, a database, a broker
		case 443:
			sv.URL = "https://" + host
		default:
			sv.URL = fmt.Sprintf("https://%s:%d", host, d.port)
		}
		beats := make([]byte, 90)
		for j := range beats {
			beats[j] = 'u'
		}
		if d.id == down { // a short blip an hour ago, already over
			beats[60], beats[61] = 'd', 'x'
		}
		if d.probe != "" {
			p := &snapshot.Probe{Target: d.probe, OK: true}
			if strings.HasPrefix(d.probe, "https://") { // a DNS or TCP probe has no status and no certificate
				p.Code = 200
				days := 58
				p.CertDays = &days
			}
			for j := 0; j < 90; j++ {
				v := d.ms * (0.8 + 0.5*r.Float64())
				if r.Float64() < 0.03 {
					v *= 3
				}
				p.Latencies = append(p.Latencies, math.Round(v*10)/10)
			}
			p.LatencyMS = math.Round(d.ms*(0.85+0.4*jitter(now, d.id))*10) / 10
			p.Latencies[89] = p.LatencyMS
			if d.id == down {
				p.Latencies[61] = -1
			}
			sv.Probe = p
			if p.LatencyMS < 1 {
				sv.Detail += fmt.Sprintf(" · %.1f ms", p.LatencyMS)
			} else {
				sv.Detail += fmt.Sprintf(" · %.0f ms", p.LatencyMS)
			}
		}
		if g.Scenario == Incident && d.id == down {
			since := now.Add(-4 * time.Minute)
			sv.State, sv.Since = "down", &since
			sv.Detail = "unhealthy · 4 failed checks · " + d.probe + " timeout"
			for j := 84; j < 90; j++ {
				beats[j] = 'x'
			}
			if sv.Probe != nil {
				sv.Probe.OK, sv.Probe.Code, sv.Probe.Error = false, 0, "timeout" // nothing answered, so there is no status
				for j := 84; j < 90; j++ {
					sv.Probe.Latencies[j] = -1
				}
			}
		}
		if g.Scenario == Blind && d.kind == "container" { // the Docker API cannot be read
			sv.State, sv.Detail, sv.Since, sv.Image = "unknown", "Docker could not be read", nil, d.image
			for j := 84; j < 90; j++ {
				beats[j] = '?'
			}
		}
		sv.Beats = string(beats)
		sv.Day = g.dayLine(now, d)
		out = append(out, sv)
	}
	return out
}

// dayLine draws the demo's last 24 hours: up throughout, apart from what the
// scenario tells. Immich's blip an hour ago matches the resolved alert from
// the monitor; the outage and the blind spot run up to now.
func (g *Generator) dayLine(now time.Time, d svcDef) string {
	type span struct {
		from, to time.Duration // how long ago it started and ended
		ch       byte
	}
	var spans []span
	if d.id == down {
		spans = append(spans, span{63 * time.Minute, 59 * time.Minute, 'x'})
		if g.Scenario == Incident {
			spans = append(spans, span{4 * time.Minute, 0, 'x'})
		}
	}
	if g.Scenario == Blind && d.kind == "container" {
		spans = append(spans, span{2 * time.Minute, 0, '?'})
	}
	step := int64(snapshot.DaySlot / time.Second)
	end := now.Unix() / step
	out := make([]byte, snapshot.DaySlots)
	for i := range out {
		slot := end - int64(snapshot.DaySlots-1-i)
		a, b := time.Unix(slot*step, 0), time.Unix((slot+1)*step, 0)
		out[i] = 'u'
		for _, sp := range spans {
			if now.Add(-sp.from).Before(b) && !now.Add(-sp.to).Before(a) {
				out[i] = sp.ch
			}
		}
	}
	return string(out)
}

// at returns today's (or an earlier day's) wall-clock time in the demo's
// zone, so the nightly jobs land at believable hours.
func at(now time.Time, daysAgo, hh, mm, ss int) time.Time {
	l := now.UTC() // demo schedules are wall-clock times in UTC
	return time.Date(l.Year(), l.Month(), l.Day()-daysAgo, hh, mm, ss, 0, time.UTC)
}

func lastDaily(now time.Time, hh, mm int) (time.Time, int) {
	t := at(now, 0, hh, mm, 0)
	if t.After(now) {
		return at(now, 1, hh, mm, 0), 1
	}
	return t, 0
}

func (g *Generator) backups(now time.Time, r *rand.Rand) snapshot.Backups {
	last, off := lastDaily(now, 5, 0)
	b := snapshot.Backups{}
	for _, d := range sets {
		bs := snapshot.BackupSet{Name: d.name, Type: d.typ, Keep: d.keep, MaxAgeH: d.maxAge, Checks: d.checks}
		size := float64(d.bytes)
		for i := 0; i < d.keep; i++ {
			t := at(now, off+i, 5, 0, 2+r.IntN(40))
			if d.name == "postgres" { // dumped by its own job, a little before the rest
				t = at(now, off+i, 4, 48+r.IntN(8), r.IntN(60))
			}
			v := size * (1 - d.growth*float64(i)) * (1 + 0.01*(r.Float64()-0.5))
			bs.Archives = append(bs.Archives, snapshot.Archive{Time: t, Bytes: int64(v)})
		}
		bs.Bytes = bs.Archives[0].Bytes
		ok := bs.Archives[0].Time
		if d.name != "postgres" {
			ok = last.Add(time.Duration(20+len(d.name)*3) * time.Second)
		}
		bs.LastOK = &ok
		b.Sets = append(b.Sets, bs)
	}
	for i := 0; i < 30; i++ {
		start := at(now, off+i, 5, 0, 1)
		dur := time.Duration(140+r.IntN(30)) * time.Second
		run := snapshot.Run{Unit: "homelab-backup.service", Start: start, End: start.Add(dur), Result: "success",
			Summary: "10 of 10 sets written, verified and pruned"}
		if i == 9 {
			run.Result = "failed"
			run.Summary = "[forgejo] required file is missing: app.ini - nothing pruned"
		}
		b.Runs = append(b.Runs, run)
	}
	return b
}

var drillDetails = [][2]string{
	{"postgres", "pg_restore lists 214 tables in 4 databases, row counts match live"},
	{"nextcloud", "config.php parses, 3 users (live 3), 37 app folders present"},
	{"immich", "database dump restores, assets=41870 (live now 41912)"},
	{"paperless", "manifest.json readable, documents=2316 (live now 2316)"},
	{"forgejo", "dump opens, repository=37 (live now 37), app.ini present"},
	{"jellyfin", "integrity_check ok, library.db and jellyfin.db open, items=6140"},
	{"frigate", "integrity_check ok, config.yml parses, 6 cameras"},
	{"zigbee2mqtt", "configuration.yaml + coordinator_backup.json, 43 devices (live 43)"},
	{"platform", "bundle clones (118 files, HEAD = live), backups.conf present, 41 units"},
	{"secrets", "8 files, all identical to live (contents not shown)"},
}

func (g *Generator) drill(now time.Time) snapshot.Drill {
	back := int(now.UTC().Weekday()) // days since Sunday
	first := at(now, back, 5, 45, 0)
	if first.After(now) {
		first = at(now, back+7, 5, 45, 0)
	}
	var d snapshot.Drill
	for w := 0; w < 8; w++ {
		start := first.AddDate(0, 0, -7*w)
		run := snapshot.DrillRun{Start: start, End: start.Add(time.Duration(9+w%3) * time.Second), Result: "success"}
		for _, x := range drillDetails {
			run.Results = append(run.Results, snapshot.DrillResult{Set: x[0], OK: true, Detail: x[1]})
		}
		run.Passed = len(run.Results)
		d.Runs = append(d.Runs, run)
	}
	return d
}

func (g *Generator) alerts(now time.Time) snapshot.Alerts {
	res := func(t time.Time) *time.Time { return &t }
	in := []snapshot.Incident{
		{Key: "report-daily", Title: "Daily report: 18 services up, nothing changed", Prio: "low", Opened: at(now, 0, 8, 14, 0), Sends: 1, State: "info"},
		{Key: "health-storage", Title: "Homelab: storage needs attention", Prio: "default", Opened: at(now, 3, 7, 30, 41),
			Resolved: res(at(now, 2, 7, 30, 38)), Sends: 1, State: "resolved"},
		{Key: "gatus-immich", Title: "Gatus: Immich is DOWN", Prio: "high", Opened: now.Add(-63 * time.Minute),
			Resolved: res(now.Add(-59 * time.Minute)), Sends: 1, State: "resolved"},
		{Key: "health-tls", Title: "Homelab: tls needs attention", Prio: "default", Opened: at(now, 6, 7, 30, 40),
			Resolved: res(at(now, 5, 4, 0, 12)), Sends: 1, State: "resolved"},
		{Key: "unit-failed-homelab-backup.service", Title: "homelab-backup.service failed on homelab", Prio: "high",
			Opened: at(now, 9, 5, 2, 31), Resolved: res(at(now, 9, 5, 43, 2)), Sends: 1, State: "resolved"},
		{Key: "health-updates", Title: "Homelab: updates needs attention", Prio: "low", Opened: at(now, 12, 7, 30, 44),
			Resolved: res(at(now, 10, 7, 30, 39)), Sends: 1, Suppressed: 1, State: "resolved"},
		{Key: "netprobe-loss", Title: "Network: packet loss 18% to far targets", Prio: "low", Opened: at(now, 13, 21, 4, 0),
			Resolved: res(at(now, 13, 22, 31, 0)), Sends: 1, State: "resolved"},
		{Key: "health-memory", Title: "Homelab: memory needs attention", Prio: "default", Opened: at(now, 17, 7, 30, 42),
			Resolved: res(at(now, 16, 7, 30, 40)), Sends: 1, State: "resolved"},
	}
	for d := 1; d < 14; d++ {
		if d%3 == 0 {
			in = append(in, snapshot.Incident{Key: "report-daily", Title: "Daily report: 18 services up, nothing changed", Prio: "low",
				Opened: at(now, d, 8, 12, 0), Resolved: res(at(now, d, 8, 12, 0)), Sends: 1, State: "info"})
		}
	}
	if g.Scenario == Attention {
		in = append(in, snapshot.Incident{Key: "health-config-drift", Title: "Homelab: config-drift needs attention", Prio: "low",
			Opened: at(now, 0, 7, 30, 44), Sends: 1, State: "open"})
	}
	if g.Scenario == Incident {
		in = append(in, snapshot.Incident{Key: "gatus-immich-api", Title: "Gatus: Immich is DOWN", Prio: "urgent",
			Opened: now.Add(-2 * time.Minute), Sends: 1, State: "open"})
	}
	sortIncidents(in)
	if at(now, 0, 8, 14, 0).After(now) {
		in = in[1:] // the morning note has not happened yet today
	}
	a := snapshot.Alerts{Incidents: in}
	for _, x := range in {
		if now.Sub(x.Opened) <= 24*time.Hour {
			a.Sent24h += x.Sends
		}
		if now.Sub(x.Opened) <= 7*24*time.Hour {
			a.Sent7d += x.Sends
		}
	}
	return a
}

func sortIncidents(in []snapshot.Incident) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j].Opened.After(in[j-1].Opened); j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

type timerDef struct {
	unit, desc string
	every      time.Duration // periodic, or 0 for a daily/weekly wall-clock time
	hh, mm     int
	weekday    int // -1 = daily
	highlight  bool
}

var timers = []timerDef{
	{"homelab-netprobe.timer", "Network probe: loss and latency to near and far targets", time.Minute, 0, 0, -1, true},
	{"homelab-heartbeat.timer", "Dead-man switch ping, gated on the monitors and the health check", 5 * time.Minute, 0, 0, -1, true},
	{"homelab-snapshot.timer", "Snapshot the app data on the pool", time.Hour, 0, 0, -1, true},
	{"homelab-backup.timer", "Nightly backups (the sets in backups.conf)", 0, 5, 0, -1, true},
	{"homelab-backup-copy.timer", "Copy the newest archives to the second machine", 0, 5, 20, -1, true},
	{"homelab-health.timer", "Daily health check for what the monitors cannot see", 0, 7, 30, -1, true},
	{"homelab-report.timer", "Daily report: what changed since yesterday", 0, 8, 10, -1, true},
	{"homelab-restore-test.timer", "Weekly restore drill: unpack every set into RAM and compare with live", 0, 5, 45, 0, true},
	{"homelab-scrub.timer", "Weekly scrub of the pool", 0, 2, 0, 0, true},
	{"tailscale-cert-renew.timer", "Renew the tailnet TLS certificate", 0, 4, 0, 1, true},
	{"apt-daily.timer", "Daily apt download activities", 0, 6, 12, -1, false},
	{"apt-daily-upgrade.timer", "Daily apt upgrade and clean activities", 0, 6, 40, -1, false},
	{"logrotate.timer", "Daily rotation of log files", 0, 0, 0, -1, false},
	{"man-db.timer", "Daily man-db regeneration", 0, 0, 21, -1, false},
	{"fstrim.timer", "Discard unused blocks once a week", 0, 0, 30, 1, false},
	{"systemd-tmpfiles-clean.timer", "Daily cleanup of temporary directories", 0, 3, 3, -1, false},
	{"fwupd-refresh.timer", "Refresh firmware update metadata", 0, 3, 40, -1, false},
	{"kettle-descale.timer", "Remind the humans to descale the kettle", 0, 9, 0, 6, false},
}

func (g *Generator) timers(now time.Time) []snapshot.Timer {
	var out []snapshot.Timer
	for _, d := range timers {
		var last, next time.Time
		if d.every > 0 {
			step := d.every
			base := now.Truncate(step).Add(7 * time.Second)
			if base.After(now) {
				base = base.Add(-step)
			}
			last, next = base, base.Add(step)
		} else {
			days := 0
			for {
				c := at(now, days, d.hh, d.mm, 0)
				if !c.After(now) && (d.weekday < 0 || int(c.UTC().Weekday()) == d.weekday) {
					last = c
					break
				}
				days++
			}
			if d.weekday < 0 {
				next = last.Add(24 * time.Hour)
			} else {
				next = last.AddDate(0, 0, 7)
			}
		}
		l, n := last, next
		t := snapshot.Timer{Unit: d.unit, Activates: d.unit[:len(d.unit)-len(".timer")] + ".service", Description: d.desc,
			Next: &n, Last: &l, Result: "success", Enabled: "enabled", Highlight: d.highlight}
		if d.unit == "homelab-backup.timer" {
			for i := 0; i < 14; i++ {
				s := last.AddDate(0, 0, -i)
				r := snapshot.Run{Start: s, End: s.Add(time.Duration(140+i%5*7) * time.Second), Result: "success",
					Summary: "10 of 10 sets written, verified and pruned"}
				if i == 9 {
					r.Result, r.Summary = "failed", "[forgejo] required file is missing: app.ini - nothing pruned"
				}
				t.Runs = append(t.Runs, r)
			}
		}
		out = append(out, t)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Next.Before(*out[j-1].Next); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func (g *Generator) drift(now time.Time) snapshot.Drift {
	c := now.Add(-time.Duration(now.Unix()%300) * time.Second)
	d := snapshot.Drift{Checked: &c, Result: "clean", Tracked: 64, Files: []snapshot.DriftFile{}, Disabled: []string{}}
	if g.Scenario == Attention {
		d.Result = "drift"
		d.Files = append(d.Files, snapshot.DriftFile{Path: "/etc/fail2ban/jail.local", State: "differs",
			Note: "maxretry = 3 live, 5 in the repo"})
	}
	return d
}

func (g *Generator) heartbeat(now time.Time) snapshot.Heartbeat {
	last := now.Truncate(5 * time.Minute).Add(7 * time.Second)
	if last.After(now) {
		last = last.Add(-5 * time.Minute)
	}
	return snapshot.Heartbeat{Unit: "homelab-heartbeat.service", Last: &last, OK: true, Pings24h: 288, Runs24h: 288}
}

func (g *Generator) health(now time.Time) snapshot.Health {
	last, _ := lastDaily(now, 7, 30)
	last = last.Add(44 * time.Second)
	h := snapshot.Health{Unit: "homelab-health.service", Last: &last, Result: "all healthy - staying quiet"}
	for _, n := range []string{"backups", "copies", "containers", "memory", "storage", "drives", "snapshots", "units",
		"reboot", "tls", "tailscale", "dns", "updates", "config-drift"} {
		c := snapshot.HealthCategory{Name: n}
		if g.Scenario == Attention && n == "config-drift" {
			c.Open, c.Prio = true, "low"
			t := last
			c.Since = &t
			h.Result = "1 problem(s) found"
		}
		h.Categories = append(h.Categories, c)
	}
	return h
}

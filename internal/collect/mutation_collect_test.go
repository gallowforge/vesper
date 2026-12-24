package collect

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gallowforge/vesper/internal/config"
	"github.com/gallowforge/vesper/internal/snapshot"
)

// TestMain makes the certificate of the test servers one this process
// trusts, before anything reads the system's list: a probe checks the
// certificate it is shown, as it does on a real host.
func TestMain(m *testing.M) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	srv.Close()
	dir, err := os.MkdirTemp("", "vesper-collect-")
	if err != nil {
		panic(err)
	}
	file := filepath.Join(dir, "test-ca.pem")
	if err := os.WriteFile(file, cert, 0o644); err != nil {
		panic(err)
	}
	os.Setenv("SSL_CERT_FILE", file)
	os.Setenv("SSL_CERT_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// ---- Docker ----

// dockerRow is one container the fake Docker API knows.
type dockerRow struct {
	id, name, image, project string
	inspect                  string // the body of /containers/<id>/json; empty: no such container
}

type fakeDocker struct {
	mu       sync.Mutex
	rows     []dockerRow
	status   int // when set, every request is answered with this status and body
	body     string
	requests []string
}

func (d *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = append(d.requests, r.Method+" "+r.URL.RequestURI())
	if d.status != 0 {
		w.WriteHeader(d.status)
		io.WriteString(w, d.body)
		return
	}
	if r.URL.RequestURI() == "/containers/json?all=1" {
		list := []map[string]any{}
		for _, row := range d.rows {
			names := []string{}
			if row.name != "" {
				names = []string{"/" + row.name, "/alias-of-" + row.name}
			}
			list = append(list, map[string]any{"Id": row.id, "Names": names, "Image": row.image,
				"Labels": map[string]string{"com.docker.compose.project": row.project}})
		}
		json.NewEncoder(w).Encode(list)
		return
	}
	for _, row := range d.rows {
		if r.URL.Path == "/containers/"+row.id+"/json" && row.inspect != "" {
			io.WriteString(w, row.inspect)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
	io.WriteString(w, `{"message":"No such container"}`+"\n")
}

func (d *fakeDocker) set(rows ...dockerRow) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rows = rows
}

// serveDocker serves the fake API on a unix socket and returns its path.
func serveDocker(t *testing.T, d *fakeDocker) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// inspectOf is the part of `docker inspect` Vesper reads.
func inspectOf(status string, exit, restarts int, started, finished time.Time, health string, streak int) string {
	h := ""
	if health != "" {
		h = fmt.Sprintf(`,"Health":{"Status":%q,"FailingStreak":%d}`, health, streak)
	}
	return fmt.Sprintf(`{"RestartCount":%d,"State":{"Status":%q,"ExitCode":%d,"StartedAt":%q,"FinishedAt":%q%s}}`,
		restarts, status, exit, stamp(started), stamp(finished), h)
}

func TestDockerList(t *testing.T) {
	started, ended := now.Add(-3*time.Hour), now.Add(-4*time.Hour)
	d := &fakeDocker{rows: []dockerRow{
		{"aaa", "web", "nginx:1", "stack", inspectOf("running", 0, 2, started, time.Time{}, "healthy", 0)},
		{"bbb", "", "busybox", "", inspectOf("exited", 137, 0, started, ended, "", 0)},
		{"ccc", "sick", "app:2", "", inspectOf("running", 0, 0, started, time.Time{}, "unhealthy", 4)},
	}}
	dc := newDocker(serveDocker(t, d))
	got, err := dc.list(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []container{
		{ID: "aaa", Name: "web", Image: "nginx:1", State: "running", Health: "healthy", Restarts: 2, StartedAt: started, Project: "stack", EndedAt: time.Time{}.UTC()},
		{ID: "bbb", Image: "busybox", State: "exited", ExitCode: 137, StartedAt: started, EndedAt: ended},
		{ID: "ccc", Name: "sick", Image: "app:2", State: "running", Health: "unhealthy", Streak: 4, StartedAt: started, EndedAt: time.Time{}.UTC()},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d containers", len(got))
	}
	for i := range want {
		g, w := got[i], want[i]
		if !g.StartedAt.Equal(w.StartedAt) || !g.EndedAt.Equal(w.EndedAt) {
			t.Errorf("%s: started %v, ended %v", w.ID, g.StartedAt, g.EndedAt)
		}
		g.StartedAt, g.EndedAt, w.StartedAt, w.EndedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		if g != w {
			t.Errorf("got  %+v\nwant %+v", g, w)
		}
	}
	wantReq := []string{"GET /containers/json?all=1", "GET /containers/aaa/json", "GET /containers/bbb/json", "GET /containers/ccc/json"}
	if !reflect.DeepEqual(d.requests, wantReq) {
		t.Errorf("Docker is only ever asked to list and to inspect: %q", d.requests)
	}

	// A container that went away between the list and the inspect.
	d.set(dockerRow{id: "ddd", name: "gone"})
	if _, err := dc.list(context.Background()); err == nil || err.Error() != `docker /containers/ddd/json: 404 Not Found {"message":"No such container"}` {
		t.Errorf("an inspect that fails: %v", err)
	}
	d.mu.Lock()
	d.status, d.body = http.StatusInternalServerError, "  "+strings.Repeat("x", 400)
	d.mu.Unlock()
	if _, err := dc.list(context.Background()); err == nil || err.Error() != "docker /containers/json?all=1: 500 Internal Server Error "+strings.Repeat("x", 298) {
		t.Errorf("a list that fails, with 300 bytes of what Docker said: %v", err)
	}
	d.mu.Lock()
	d.status, d.body = http.StatusOK, "not json"
	d.mu.Unlock()
	if _, err := dc.list(context.Background()); err == nil {
		t.Error("an answer that is not JSON is an error")
	}
	if _, err := newDocker(filepath.Join(t.TempDir(), "absent.sock")).list(context.Background()); err == nil {
		t.Error("no socket is an error")
	}
	var nilCtx context.Context
	if err := dc.get(nilCtx, "/containers/json?all=1", nil); err == nil {
		t.Error("a request that cannot be made is an error")
	}
}

const dockerServices = `[host]
mounts =
[homelab]
enabled = false
[service:web]
container = web
group = apps
[service:db]
container = db
[service:gone]
container = gone
[service:loop]
container = loop
[service:sick]
container = sick
[service:bare]
container = bare
`

func rowsByID(rows []snapshot.Service) map[string]snapshot.Service {
	out := map[string]snapshot.Service{}
	for _, r := range rows {
		out[r.ID] = r
	}
	return out
}

func TestServicesFromDocker(t *testing.T) {
	started, ended := now.Add(-3*time.Hour), now.Add(-30*time.Minute)
	d := &fakeDocker{}
	// restart counts of loop, sick and zeta, in that order
	tick := func(loop, sick, zeta int) {
		d.set(
			dockerRow{"z", "zeta", "tool:1", "stack", inspectOf("running", 0, zeta, started, time.Time{}, "", 0)},
			dockerRow{"w", "web", "nginx:1", "", inspectOf("running", 0, 0, started, time.Time{}, "healthy", 0)},
			dockerRow{"d", "db", "pg:16", "", inspectOf("exited", 0, 0, started, ended, "", 0)},
			dockerRow{"a", "alpha", "job:1", "", inspectOf("exited", 0, 0, started, ended, "", 0)},
			dockerRow{"l", "loop", "app:1", "", inspectOf("running", 0, loop, started, time.Time{}, "", 0)},
			dockerRow{"s", "sick", "app:2", "", inspectOf("running", 0, sick, started, time.Time{}, "unhealthy", 3)},
			dockerRow{"b", "bare", "app:3", "", inspectOf("running", 0, 0, time.Time{}, time.Time{}, "", 0)},
			dockerRow{"n", "nostart", "app:4", "", inspectOf("running", 0, 0, time.Time{}, time.Time{}, "", 0)},
		)
	}
	c := newCollector(t, t.TempDir(), "[docker]\nsocket = "+serveDocker(t, d)+"\n"+dockerServices)

	tick(4, 0, 0)
	rows, err := c.readServices(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	// the services of the config in its order, then every other container by name
	if want := []string{"web", "db", "gone", "loop", "sick", "bare", "alpha", "nostart", "zeta"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("rows: %q", ids)
	}
	by := rowsByID(rows)
	check := func(id, state, detail string, since bool) {
		t.Helper()
		r := by[id]
		if r.State != state || r.Detail != detail || (r.Since != nil) != since {
			t.Errorf("%s: %s %q since %v, want %s %q", id, r.State, r.Detail, r.Since, state, detail)
		}
		if since && !r.Since.Equal(started) {
			t.Errorf("%s: since %v", id, r.Since)
		}
		if r.Kind != "container" {
			t.Errorf("%s: kind %q", id, r.Kind)
		}
	}
	check("web", "up", "healthy · up 3h", true)
	check("db", "down", "exited (0) · 30m ago", false) // named in the config, so a stop is a problem; it is not running, so it has no "since"
	check("gone", "down", "container not found", false)
	check("loop", "up", "running · up 3h", true)
	check("sick", "down", "unhealthy · 3 failed checks", true)
	check("bare", "up", "running · up ", false) // Docker gave no start time
	check("alpha", "off", "exited 0 · 30m ago", false)
	check("nostart", "up", "running · up ", false)
	check("zeta", "up", "running · up 3h", true)
	if w := by["web"]; w.Image != "nginx:1" || w.Group != "apps" || w.Title != "web" || w.Beats != "u" {
		t.Errorf("web: %+v", w)
	}
	if z := by["zeta"]; z.Image != "tool:1" || z.Group != "stack" || z.Title != "zeta" || z.Beats != "u" || z.Restarts != 0 {
		t.Errorf("zeta: %+v", z)
	}
	if by["loop"].Restarts != 4 || by["db"].Beats != "x" || by["alpha"].Beats != "o" {
		t.Errorf("loop %d restarts, db %q, alpha %q", by["loop"].Restarts, by["db"].Beats, by["alpha"].Beats)
	}

	// One restart since is not a loop. Two are, for a container that is up.
	tick(5, 2, 1)
	rows, _ = c.readServices(context.Background(), now.Add(time.Minute))
	by = rowsByID(rows)
	check("loop", "up", "running · up 3h", true)
	check("sick", "down", "unhealthy · 3 failed checks", true)
	check("zeta", "up", "running · up 3h", true)
	tick(6, 4, 2)
	rows, _ = c.readServices(context.Background(), now.Add(2*time.Minute))
	by = rowsByID(rows)
	check("loop", "degraded", "running · up 3h · 2 restarts in the last hour", true)
	check("sick", "down", "unhealthy · 3 failed checks", true)
	check("zeta", "degraded", "running · up 3h · 2 restarts in the last hour", true)
	if by["loop"].Beats != "uud" || by["zeta"].Beats != "uud" {
		t.Errorf("beats: loop %q, zeta %q", by["loop"].Beats, by["zeta"].Beats)
	}
}

func TestServicesWhenDockerSaysLittle(t *testing.T) {
	d := &fakeDocker{}
	conf := "[docker]\nsocket = " + serveDocker(t, d) + "\n[host]\nmounts =\n[homelab]\nenabled = false\n[service:web]\ncontainer = web\n"
	c := newCollector(t, t.TempDir(), conf)

	// Docker answers and has no containers at all: that says nothing about this one.
	rows, err := c.readServices(context.Background(), now)
	if err != nil || len(rows) != 1 || rows[0].State != "unknown" || rows[0].Detail != "" || rows[0].Kind != "container" {
		t.Errorf("an empty list: %+v %v", rows, err)
	}
	// Docker cannot be asked.
	d.mu.Lock()
	d.status, d.body = http.StatusForbidden, "denied"
	d.mu.Unlock()
	rows, err = c.readServices(context.Background(), now)
	if err == nil || err.Error() != "docker: docker /containers/json?all=1: 403 Forbidden denied" {
		t.Errorf("the error names Docker: %v", err)
	}
	if len(rows) != 1 || rows[0].State != "unknown" || rows[0].Detail != "" {
		t.Errorf("a container Docker could not be asked about is not known to be down: %+v", rows)
	}
	// Docker is off in the config.
	off := newCollector(t, t.TempDir(), strings.Replace(conf, "[docker]", "[docker]\nenabled = false", 1))
	rows, err = off.readServices(context.Background(), now)
	if err != nil || len(rows) != 1 || rows[0].State != "unknown" || rows[0].Detail != "" {
		t.Errorf("Docker off: %+v %v", rows, err)
	}
	// systemd cannot be asked either: both are named.
	c.Cfg.Services = append(c.Cfg.Services, config.Service{ID: "ssh", Title: "ssh", Unit: "ssh.service"})
	c.Cmd = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no bus") }
	rows, err = c.readServices(context.Background(), now)
	if err == nil || err.Error() != "docker: docker /containers/json?all=1: 403 Forbidden denied; systemctl: no bus" {
		t.Errorf("two sources that failed: %v", err)
	}
	if len(rows) != 2 || rows[1].Kind != "unit" || rows[1].State != "unknown" {
		t.Errorf("rows: %+v", rows)
	}
}

// ---- probes ----

// probeOf probes one target directly.
func probeOf(t *testing.T, target, expect, sni string) snapshot.Probe {
	t.Helper()
	return probe(context.Background(), config.Service{ID: "x", Probe: target, Expect: expect, SNI: sni}, now)
}

func TestProbeHTTPStatus(t *testing.T) {
	var agent, host string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent, host = r.UserAgent(), r.Host
		var code int
		fmt.Sscanf(r.URL.Path, "/status/%d", &code)
		if code >= 300 && code < 400 {
			w.Header().Set("Location", "/status/500")
		}
		w.WriteHeader(code)
		io.WriteString(w, "a body nobody reads")
	}))
	defer srv.Close()
	target := "http://" + srv.Listener.Addr().String()
	cases := []struct {
		code   int
		expect string
		ok     bool
	}{
		{200, "", true}, {204, "", true}, {399, "", true}, {302, "", true}, {400, "", false}, {404, "", false}, {500, "", false},
		{401, "200,401", true}, {302, "200,401", false}, {200, "200,401", true},
		{300, "300-302", true}, {302, "300-302", true}, {299, "300-302", false}, {303, "300-302", false},
		{204, "not a range", true}, {404, "not a range", false}, // an expect that cannot be read leaves the default
	}
	for _, tc := range cases {
		p := probeOf(t, fmt.Sprintf("%s/status/%d?token=secret", target, tc.code), tc.expect, "")
		wantErr := ""
		if !tc.ok {
			wantErr = fmt.Sprintf("HTTP %d", tc.code)
		}
		if p.OK != tc.ok || p.Code != tc.code || p.Error != wantErr || p.Target != target || p.CertDays != nil {
			t.Errorf("%d with expect %q: %+v", tc.code, tc.expect, p)
		}
		if p.LatencyMS <= 0 || p.LatencyMS > 4000 {
			t.Errorf("%d: latency %v ms", tc.code, p.LatencyMS)
		}
	}
	if agent != "vesper-probe" || host != srv.Listener.Addr().String() {
		t.Errorf("the request: agent %q, host %q", agent, host)
	}
	if p := probeOf(t, "http://127.0.0.1:1 /", "", ""); p.OK || p.Error == "" || p.Code != 0 {
		t.Errorf("an address that is none: %+v", p)
	}
}

func TestProbeLatencyAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(60 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	p := probeOf(t, srv.URL, "", "")
	if !p.OK || p.LatencyMS < 60 || p.LatencyMS > 4000 {
		t.Errorf("a server that takes 60 ms: %+v", p)
	}
	// The caller's time is nearly up; the probe's own limit is five seconds.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	p = probe(ctx, config.Service{ID: "x", Probe: srv.URL}, now)
	if p.OK || p.Error != "timeout" || p.LatencyMS > 4000 {
		t.Errorf("no answer in time: %+v", p)
	}
}

func TestProbeTLS(t *testing.T) {
	var host string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { host = r.Host }))
	defer srv.Close()
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	addr := srv.Listener.Addr().String()
	expires := srv.Certificate().NotAfter
	day := 24 * time.Hour

	p := probe(context.Background(), config.Service{ID: "x", Probe: "https://" + addr + "/health"}, expires.Add(-30*day-time.Hour))
	if !p.OK || p.Code != 200 || p.CertDays == nil || *p.CertDays != 30 || p.Target != "https://"+addr {
		t.Errorf("thirty days and an hour before the certificate ends: %+v", p)
	}
	if host != addr {
		t.Errorf("the host asked for: %q", host)
	}
	// The name to ask for, when the address is not the name on the certificate.
	p = probe(context.Background(), config.Service{ID: "x", Probe: "https://" + addr, SNI: "example.com"}, expires.Add(-2*day+time.Hour))
	if !p.OK || p.CertDays == nil || *p.CertDays != 1 || host != "example.com" {
		t.Errorf("with a server name: %+v, host %q", p, host)
	}
	p = probe(context.Background(), config.Service{ID: "x", Probe: "https://" + addr, SNI: "other.test"}, now)
	if p.OK || !strings.HasPrefix(p.Error, "certificate") || p.CertDays != nil {
		t.Errorf("a certificate for another name: %+v", p)
	}
}

// dnsServer answers A queries for one name with 127.0.0.1 and says of every
// other name that it does not exist.
func dnsServer(t *testing.T, name string) string {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			q := buf[:n]
			if n < 12 {
				continue
			}
			// the question: labels up to a zero byte, then type and class
			end, asked := 12, ""
			for end < n && q[end] != 0 {
				l := int(q[end])
				if end+1+l > n {
					break
				}
				asked += string(q[end+1:end+1+l]) + "."
				end += 1 + l
			}
			if end+5 > n {
				continue
			}
			qtype := int(q[end+1])<<8 | int(q[end+2])
			question := q[12 : end+5]
			known := strings.EqualFold(strings.TrimSuffix(asked, "."), name)
			reply := []byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}
			if !known {
				reply[3] = 0x83 // no such name
			}
			reply = append(reply, question...)
			if known && qtype == 1 {
				reply[7] = 1
				reply = append(reply, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
			}
			conn.WriteTo(reply, from)
		}
	}()
	return conn.LocalAddr().String()
}

func TestProbeDNSAndTCP(t *testing.T) {
	server := dnsServer(t, "service.test")
	p := probeOf(t, "dns://"+server+"/service.test", "", "")
	if !p.OK || p.Error != "" || p.Target != "dns "+server || p.Code != 0 {
		t.Errorf("a name the server knows: %+v", p)
	}
	p = probeOf(t, "dns://"+server+"/missing.test", "", "")
	if p.OK || p.Error != "no such host" {
		t.Errorf("a name it does not know: %+v", p)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	p = probeOf(t, "tcp://"+addr, "", "")
	if !p.OK || p.Target != "tcp://"+addr || p.LatencyMS <= 0 || p.LatencyMS > 4000 {
		t.Errorf("an open port: %+v", p)
	}
	l.Close()
	p = probeOf(t, "tcp://"+addr, "", "")
	if p.OK || p.Error != "connection refused" {
		t.Errorf("a closed port: %+v", p)
	}
	p = probeOf(t, "gopher://"+addr, "", "")
	if p.OK || p.Error != `unknown probe scheme "gopher"` {
		t.Errorf("a scheme Vesper does not speak: %+v", p)
	}
}

type slowErr struct{ slow bool }

func (e slowErr) Error() string   { return "the far end said nothing useful" }
func (e slowErr) Timeout() bool   { return e.slow }
func (e slowErr) Temporary() bool { return false }

func TestProbeErrorText(t *testing.T) {
	for in, want := range map[string]string{
		"dns://127.0.0.1:53/name.test":        "dns 127.0.0.1:53",
		"https://host.test/path?token=secret": "https://host.test",
		"http://host.test:8080":               "http://host.test:8080",
		"tcp://host.test:22":                  "tcp://host.test:22",
	} {
		if got := displayTarget(in); got != want {
			t.Errorf("displayTarget(%q) = %q, want %q", in, got, want)
		}
	}
	ninety := strings.Repeat("e", 90)
	cases := []struct {
		err  error
		want string
	}{
		{slowErr{true}, "timeout"},
		{slowErr{false}, "the far end said nothing useful"},
		{fmt.Errorf("get: %w", context.DeadlineExceeded), "timeout"},
		{errors.New("dial tcp 10.0.0.1:443: connect: connection refused"), "connection refused"},
		{errors.New("lookup x.test: no such host"), "no such host"},
		{errors.New(`tls: failed to verify certificate: x509: certificate has expired`), "certificate: x509: certificate has expired"},
		{errors.New("read tcp: connection reset by peer"), "reset by peer"},
		{errors.New("read udp 127.0.0.1:53: i/o timeout"), "i/o timeout"},
		{errors.New("no answer"), "no answer"},
		{errors.New("HTTP 503" + ninety), "HTTP 503" + ninety}, // a known reason is kept whole, wherever it starts
		{errors.New(ninety), ninety},
		{errors.New(ninety + "f"), ninety},
	}
	for _, tc := range cases {
		if got := probeErr(tc.err); got != tc.want {
			t.Errorf("probeErr(%q) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

var latency = regexp.MustCompile(`\d+ ms`)

func TestServicesWithProbes(t *testing.T) {
	var mu sync.Mutex
	status := 200
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.WriteHeader(status)
	})
	plain := httptest.NewServer(handler)
	defer plain.Close()
	secure := httptest.NewTLSServer(handler)
	defer secure.Close()
	pa, sa := plain.Listener.Addr().String(), secure.Listener.Addr().String()
	c := newCollector(t, t.TempDir(), `[docker]
enabled = false
[host]
mounts =
[homelab]
enabled = false
[service:site]
probe = http://`+pa+`/health
[service:ssh]
unit = ssh.service
probe = http://`+pa+`/
[service:tls]
probe = https://`+sa+`/
[service:failed]
unit = failed.service
probe = https://`+sa+`/
`)
	c.Cfg.History = 3
	c.Cmd = (&fakeSystemd{units: map[string]string{
		"ssh.service":    "LoadState=loaded\nActiveState=active\nSubState=running",
		"failed.service": "LoadState=loaded\nActiveState=failed\nSubState=failed\nResult=exit-code",
	}}).cmd
	c.lat["site"] = []float64{7, 8, 9}
	expires := secure.Certificate().NotAfter
	read := func(at time.Time) map[string]snapshot.Service {
		t.Helper()
		rows, err := c.readServices(context.Background(), at)
		if err != nil || len(rows) != 4 {
			t.Fatalf("%v %+v", err, rows)
		}
		return rowsByID(rows)
	}
	shape := func(s string) string { return latency.ReplaceAllString(s, "N ms") }

	// the certificate has fourteen days left: not yet worth a word
	by := read(expires.Add(-14*24*time.Hour - time.Hour))
	if r := by["site"]; r.Kind != "probe" || r.State != "up" || shape(r.Detail) != "http://"+pa+" · N ms" || r.Probe == nil || !r.Probe.OK {
		t.Errorf("site: %+v", r)
	}
	if l := by["site"].Probe.Latencies; len(l) != 3 || l[0] != 8 || l[1] != 9 || l[2] <= 0 || l[2] != round1(by["site"].Probe.LatencyMS) {
		t.Errorf("the newest three latencies, the last one this probe's: %v", l)
	}
	if r := by["ssh"]; r.Kind != "unit" || r.State != "up" || shape(r.Detail) != "running · N ms" {
		t.Errorf("ssh: %+v", r)
	}
	if r := by["tls"]; r.State != "up" || shape(r.Detail) != "https://"+sa+" · N ms" || r.Probe.CertDays == nil || *r.Probe.CertDays != 14 {
		t.Errorf("tls with fourteen days left: %+v %+v", r, r.Probe)
	}
	if r := by["failed"]; r.State != "down" || shape(r.Detail) != "failed (exit-code) · N ms" {
		t.Errorf("failed: %+v", r)
	}

	// thirteen days left: said on a service that is up, and only there
	by = read(expires.Add(-13*24*time.Hour - time.Hour))
	if r := by["tls"]; r.State != "degraded" || shape(r.Detail) != "https://"+sa+" · N ms · certificate expires in 13 days" {
		t.Errorf("tls with thirteen days left: %+v", r)
	}
	if r := by["failed"]; r.State != "down" || shape(r.Detail) != "failed (exit-code) · N ms" {
		t.Errorf("a unit that is down stays down: %+v", r)
	}

	mu.Lock()
	status = 500
	mu.Unlock()
	by = read(expires.Add(-13*24*time.Hour - time.Hour))
	if r := by["site"]; r.State != "down" || r.Detail != "http://"+pa+" HTTP 500" || r.Probe.OK {
		t.Errorf("site failing: %+v", r)
	}
	if l := by["site"].Probe.Latencies; len(l) != 3 || l[2] != -1 || l[1] <= 0 {
		t.Errorf("a failed probe is marked -1 in the history: %v", l)
	}
	if r := by["ssh"]; r.State != "down" || r.Detail != "running · http://"+pa+" HTTP 500" {
		t.Errorf("a unit that runs and does not answer is down: %+v", r)
	}
	if r := by["tls"]; r.State != "down" || r.Detail != "https://"+sa+" HTTP 500" {
		t.Errorf("a failing probe is not also told about its certificate: %+v", r)
	}
	if got := c.lat["tls"]; len(got) != 3 || got[2] != -1 {
		t.Errorf("the history the next tick starts from: %v", got)
	}
}

// ---- timers ----

func TestTimerRows(t *testing.T) {
	us := func(d time.Duration) int64 { return now.Add(d).UnixMicro() }
	type lt struct {
		Unit      string `json:"unit"`
		Activates string `json:"activates"`
		Next      *int64 `json:"next"`
		Last      *int64 `json:"last"`
	}
	p := func(v int64) *int64 { return &v }
	list := []lt{
		{"a-none.timer", "a-none.service", nil, nil},
		{"a-late.timer", "a-late.service", p(us(3 * time.Hour)), p(us(-time.Hour))},
		{"hidden.timer", "hidden.service", p(us(time.Minute)), nil},
		{"a-soon.timer", "a-soon.service", p(us(time.Hour)), nil},
		{"hl-x.timer", "hl-x.service", p(us(2 * time.Hour)), p(us(-2 * time.Hour))},
		{"a-orphan.timer", "", nil, p(0)},
		{"b.timer", "b.service", p(us(90 * time.Minute)), p(us(-time.Minute))},
		{"a-odd.timer", "a-odd.service", p(us(4 * time.Hour)), p(us(-time.Minute))},
		{"a-start.timer", "a-start.service", p(us(5 * time.Hour)), p(us(-time.Minute))},
		{"a-done.timer", "a-done.service", p(us(6 * time.Hour)), p(us(-time.Minute))},
	}
	b, _ := json.Marshal(list)
	sd := &fakeSystemd{timers: string(b), delay: 40 * time.Millisecond, units: map[string]string{
		"a-none.timer":    "UnitFileState=enabled\nDescription=Timer text",
		"a-none.service":  "ActiveState=inactive\nSubState=dead\nResult=success",
		"a-late.timer":    "UnitFileState=disabled\nDescription=Timer text",
		"a-late.service":  "Description=Late job\nActiveState=inactive\nSubState=dead\nResult=success",
		"a-soon.service":  "Description=Soon job\nActiveState=inactive\nSubState=dead\nResult=exit-code",
		"hl-x.timer":      "UnitFileState=enabled",
		"hl-x.service":    "Description=Highlighted\nActiveState=active\nSubState=running\nResult=success",
		"a-orphan.timer":  "UnitFileState=enabled\nDescription=Left behind",
		"b.service":       "ActiveState=active\nSubState=exited\nResult=success",
		"a-odd.service":   "ActiveState=inactive\nSubState=running",
		"a-start.service": "ActiveState=activating\nSubState=start\nResult=success",
		"a-done.service":  "ActiveState=inactive\nSubState=dead",
		"hidden.service":  "Description=Not shown",
	}}
	c := newCollector(t, procOf(t, 2, 8, "6.12.0", "Some Linux"), "[docker]\nenabled = false\n[host]\nmounts =\n[homelab]\nenabled = false\n[service:ssh]\nunit = ssh.service\n[timers]\nshow = a-* b.timer\nhighlight = hl-*\n")
	c.Cmd = sd.cmd
	s := c.Collect(context.Background())

	type row struct {
		unit, activates, description, result, enabled string
		highlight, next, last                         bool
	}
	var got []row
	for _, tm := range s.Timers {
		got = append(got, row{tm.Unit, tm.Activates, tm.Description, tm.Result, tm.Enabled, tm.Highlight, tm.Next != nil, tm.Last != nil})
	}
	want := []row{ // by the next run, soonest first; a timer with none comes last, in the order systemd listed it
		{"a-soon.timer", "a-soon.service", "Soon job", "failed", "", false, true, false},
		{"b.timer", "b.service", "", "success", "", false, true, true},
		{"hl-x.timer", "hl-x.service", "Highlighted", "running", "enabled", true, true, true},
		{"a-late.timer", "a-late.service", "Late job", "success", "disabled", false, true, true},
		{"a-odd.timer", "a-odd.service", "", "", "", false, true, true},
		{"a-start.timer", "a-start.service", "", "running", "", false, true, true},
		{"a-done.timer", "a-done.service", "", "", "", false, true, true},
		{"a-none.timer", "a-none.service", "Timer text", "", "enabled", false, false, false}, // it never ran, so "success" would be a claim
		{"a-orphan.timer", "", "Left behind", "", "enabled", false, false, false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("timers:\n got  %+v\n want %+v", got, want)
	}
	if len(s.Timers) > 3 && (!s.Timers[3].Next.Equal(now.Add(3*time.Hour)) || !s.Timers[3].Last.Equal(now.Add(-time.Hour))) {
		t.Errorf("times: %v %v", s.Timers[3].Next, s.Timers[3].Last)
	}
	// one question for all of them, and never an empty name in it
	asked := sd.called("systemctl show --timestamp=unix -p Id,Description")
	if len(asked) != 1 || strings.Contains(asked[0], "hidden") || strings.Contains(asked[0], "  ") || strings.HasSuffix(asked[0], " ") ||
		!strings.HasSuffix(asked[0], "-- a-none.timer a-none.service a-late.timer a-late.service a-soon.timer a-soon.service hl-x.timer hl-x.service a-orphan.timer b.timer b.service a-odd.timer a-odd.service a-start.timer a-start.service a-done.timer a-done.service") {
		t.Errorf("asked: %q", asked)
	}
	for _, src := range s.Sources {
		if src.Name == "timers" && (!src.OK || src.DurationMS < 40 || src.DurationMS > 20000 || !src.At.Equal(now)) {
			t.Errorf("the timers took at least the 40 ms systemd took: %+v", src)
		}
	}

	sd.timers = "not json"
	s = c.Collect(context.Background())
	for _, src := range s.Sources {
		if src.Name == "timers" && (src.OK || !strings.HasPrefix(src.Error, "list-timers json: ")) {
			t.Errorf("a list that is not JSON: %+v", src)
		}
	}
	if s.Timers == nil || len(s.Timers) != 0 {
		t.Errorf("no timers is an empty list, never null: %#v", s.Timers)
	}
}

// ---- the tick ----

func TestNewStartsFromTheLastSnapshot(t *testing.T) {
	cfg, err := config.FromINI(mustINI(t, oneService))
	if err != nil {
		t.Fatal(err)
	}
	cfg.StatePath = filepath.Join(t.TempDir(), "state.json")
	samples := []snapshot.Sample{{T: now.Add(-time.Minute), CPU: 3, Mem: 40}}
	prev := &snapshot.Snapshot{Schema: snapshot.Schema, Generated: now, Host: snapshot.Host{History: samples}, Services: []snapshot.Service{
		{ID: "ssh", Beats: "uux", Day: "ux"},
		{ID: "site", Beats: "ud", Day: "d", Probe: &snapshot.Probe{Latencies: []float64{4, -1, 6}}},
	}}
	if err := snapshot.Write(cfg.StatePath, prev); err != nil {
		t.Fatal(err)
	}
	c := New(cfg)
	if !reflect.DeepEqual(c.beats, map[string]string{"ssh": "uux", "site": "ud"}) {
		t.Errorf("beats: %v", c.beats)
	}
	if !reflect.DeepEqual(c.lat, map[string][]float64{"site": {4, -1, 6}}) {
		t.Errorf("latencies: %v", c.lat)
	}
	if !reflect.DeepEqual(c.hostHist, samples) {
		t.Errorf("host history: %v", c.hostHist)
	}
	if got := c.day["ssh"].mark(now, 'u'); got != "ux" {
		t.Errorf("the day line goes on where it stopped: %q", got)
	}
	if c.docker != nil {
		t.Error("Docker is off in this config")
	}
	cfg.Docker.Enabled = true
	cfg.StatePath = filepath.Join(t.TempDir(), "absent.json")
	if c := New(cfg); c.docker == nil || len(c.beats) != 0 || c.hostHist != nil {
		t.Errorf("no snapshot to start from: %+v", c.beats)
	}
}

func TestRunWritesEveryTick(t *testing.T) {
	c := newCollector(t, procOf(t, 2, 8, "6.12.0", "Some Linux"), oneService+"[homelab]\nenabled = false\n")
	c.Cfg.StatePath = filepath.Join(t.TempDir(), "made", "by", "run", "state.json")
	c.Cfg.Interval = 5 * time.Millisecond
	var mu sync.Mutex
	ticks := 0
	c.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		ticks++
		return now.Add(time.Duration(ticks) * time.Minute)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s, err := snapshot.Read(c.Cfg.StatePath)
		if err == nil && s.Generated.After(now.Add(2*time.Minute)) {
			break // the first tick wrote, and so did a later one
		}
		if time.Now().After(deadline) {
			t.Fatalf("no snapshot of a later tick: %v", err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run ends without an error when it is told to stop: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(c.Cfg.StatePath), ".state-*")); len(left) != 0 {
		t.Errorf("half-written files left behind: %v", left)
	}
}

func TestRunWhenItCannotWrite(t *testing.T) {
	// told to stop before the first tick: nothing is written
	c := newCollector(t, procOf(t, 2, 8, "6.12.0", "Some Linux"), oneService+"[homelab]\nenabled = false\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Run(ctx); err != nil {
		t.Errorf("stopped at once: %v", err)
	}
	if _, err := os.Stat(c.Cfg.StatePath); !os.IsNotExist(err) {
		t.Errorf("a tick cut short is not written: %v", err)
	}

	// the folder for the snapshot cannot be made
	file := filepath.Join(t.TempDir(), "a-file")
	os.WriteFile(file, nil, 0o644)
	c.Cfg.StatePath = filepath.Join(file, "sub", "state.json")
	if err := c.Run(context.Background()); err == nil {
		t.Error("Run says so when it cannot make the folder for its snapshot")
	}

	// the snapshot cannot be put in place: said once, and Run goes on
	c = newCollector(t, procOf(t, 2, 8, "6.12.0", "Some Linux"), oneService+"[homelab]\nenabled = false\n")
	if err := os.MkdirAll(filepath.Join(c.Cfg.StatePath, "in-the-way"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.Cfg.Interval = 2 * time.Millisecond
	var buf bytes.Buffer
	c.Log = log.New(&buf, "", 0)
	ctx, cancel = context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := c.Run(ctx); err != nil {
		t.Errorf("Run: %v", err)
	}
	if want := "write: " + c.Cfg.StatePath + ": file exists\n"; buf.String() != want {
		t.Errorf("a write that keeps failing is logged once, got %d lines:\n%.400s", strings.Count(buf.String(), "\n"), buf.String())
	}
}

func TestMaintenanceFlag(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	host := &bareHost{loaded: map[string]bool{"ssh.service": true}}
	if s := collectOn(t, root, host, oneService); s.Maintenance != nil {
		t.Errorf("no flag file: %+v", s.Maintenance)
	}
	write(t, root, "run/homelab/maintenance", "", 0o644)
	at := time.Date(2026, 3, 9, 22, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(root, "run/homelab/maintenance"), at, at); err != nil {
		t.Fatal(err)
	}
	if s := collectOn(t, root, host, oneService); s.Maintenance == nil || !s.Maintenance.Since.Equal(at) {
		t.Errorf("the flag file's time is when maintenance began: %+v", s.Maintenance)
	}
	if s := collectOn(t, root, host, oneService+"[homelab]\nenabled = false\n"); s.Maintenance != nil {
		t.Errorf("with [homelab] off the flag is not looked at: %+v", s.Maintenance)
	}
}

// ---- the slow sources ----

const slowConf = oneService + `[homelab]
backup_unit = bk.service
drill_unit = drill.service
health_unit = health.service
heartbeat_unit = hb.service
notify_tag = note
notify_state = /var/notify
[timers]
history = other.service
`

func ended(at time.Time, unit string, n int) string {
	return entry(at, unit, fmt.Sprint(unit, n), unit+": Deactivated successfully.", true)
}

func TestJournalWindows(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	os.MkdirAll(filepath.Join(root, "var/notify"), 0o755)
	day := 24 * time.Hour
	for _, tc := range []struct {
		conf  string
		drill time.Duration
		other time.Duration
	}{
		{slowConf, 60 * day, 30 * day},                       // a drill runs rarely: sixty days at least
		{slowConf + "history_days = 7\n", 60 * day, 7 * day}, //
		{slowConf + "history_days = 90\n", 90 * day, 90 * day},
	} {
		c := newCollector(t, root, tc.conf)
		jl := &fakeLog{}
		c.Journal = jl.run
		c.Collect(context.Background())
		for match, want := range map[string]time.Duration{
			"-u bk.service": tc.other, "-u other.service": tc.other, "-u health.service": tc.other,
			"-u drill.service": tc.drill, "-u hb.service": 26 * time.Hour, "SYSLOG_IDENTIFIER=note": 30 * day,
		} {
			if got := now.Sub(jl.since(t, match)); got != want {
				t.Errorf("%s is read back %v, want %v", match, got, want)
			}
		}
		if jl.count() != 6 {
			t.Errorf("six reads, got %d", jl.count())
		}
	}
}

func TestRunsKept(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	os.MkdirAll(filepath.Join(root, "var/notify"), 0o755)
	jl := &fakeLog{units: map[string][]string{}, delay: 10 * time.Millisecond}
	for i := 45; i >= 1; i-- {
		jl.units["other.service"] = append(jl.units["other.service"], ended(now.Add(-time.Duration(i)*time.Hour), "other.service", i))
	}
	for i := 50; i >= 1; i-- {
		jl.units["hb.service"] = append(jl.units["hb.service"], ended(now.Add(-time.Duration(i)*10*time.Minute), "hb.service", i))
	}
	for i := 40; i >= 1; i-- {
		jl.units["bk.service"] = append(jl.units["bk.service"], ended(now.Add(-time.Duration(i)*time.Hour), "bk.service", i))
	}
	sent := func(ago time.Duration, key string) string {
		return entry(now.Add(-ago), "", "", `sent prio=default key=`+key+` title="Something" http=200 attempts=1`, false)
	}
	week := 7 * 24 * time.Hour
	jl.notify = []string{
		sent(week+time.Second, "a"), sent(week, "b"), sent(24*time.Hour+time.Second, "c"), sent(24*time.Hour, "d"),
		entry(now.Add(-time.Hour), "", "", `resolved key=d prio=default title="Fine again" http=200 attempts=1`, false),
	}
	c := newCollector(t, root, slowConf)
	c.Journal = jl.run
	s := c.Collect(context.Background())

	if n := len(c.slow.runs["other.service"]); n != 40 {
		t.Errorf("forty runs are kept of a unit's forty-five, got %d", n)
	}
	if first := c.slow.runs["other.service"][0]; !first.Start.Equal(now.Add(-time.Hour)) {
		t.Errorf("the newest forty: the first is from %v", first.Start)
	}
	if n := len(c.slow.runs["bk.service"]); n != 40 || len(s.Backups.Runs) != 40 {
		t.Errorf("exactly forty are all kept: %d, %d on the page", n, len(s.Backups.Runs))
	}
	if n := len(c.slow.runs["hb.service"]); n != 50 || s.Heartbeat.Runs24h != 50 || s.Heartbeat.Pings24h != 50 {
		t.Errorf("every heartbeat of the day counts: %d runs, %+v", n, s.Heartbeat)
	}
	if s.Alerts.Sent24h != 1 || s.Alerts.Sent7d != 3 {
		t.Errorf("sent in a day %d and in a week %d, want 1 and 3: the limits are part of the day and of the week", s.Alerts.Sent24h, s.Alerts.Sent7d)
	}
	for _, src := range s.Sources {
		if src.Name == "journal" && (!src.OK || src.DurationMS < 50 || src.DurationMS > 20000 || !src.At.Equal(now)) {
			t.Errorf("five reads of 10 ms each: %+v", src)
		}
	}
}

func TestSlowSourcesAreReadWhenDue(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	os.MkdirAll(filepath.Join(root, "var/notify"), 0o755)
	c := newCollector(t, root, slowConf)
	jl := &fakeLog{}
	c.Journal = jl.run
	at := now
	c.Now = func() time.Time { return at }
	c.Collect(context.Background())
	first := jl.count()
	if first == 0 {
		t.Fatal("the first tick reads the journal")
	}
	at = now.Add(c.Cfg.SlowInterval - time.Second)
	s := c.Collect(context.Background())
	if jl.count() != first {
		t.Errorf("a second short of the slow interval nothing is read again: %d reads, then %d", first, jl.count())
	}
	for _, src := range s.Sources {
		if src.Name == "journal" && !src.At.Equal(now) {
			t.Errorf("the page says when the journal was last read: %v", src.At)
		}
	}
	at = now.Add(c.Cfg.SlowInterval)
	c.Collect(context.Background())
	if jl.count() != 2*first {
		t.Errorf("at the slow interval everything is read again: %d reads, then %d", first, jl.count())
	}
}

func TestWhichUnitsAreAskedAbout(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")

	// A unit the config names is expected, and systemd is not asked whether it exists.
	c := newCollector(t, root, oneService+"[homelab]\nbackup_unit = my-backup.service\n")
	sd, jl := &fakeSystemd{}, &fakeLog{}
	c.Cmd, c.Journal = sd.cmd, jl.run
	s := c.Collect(context.Background())
	asked := sd.called("systemctl show --timestamp=unix -p Id,LoadState")
	if want := []string{"systemctl show --timestamp=unix -p Id,LoadState -- homelab-health.service homelab-heartbeat.service homelab-restore-test.service"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked: %q", asked)
	}
	if len(jl.calls) != 1 || !strings.HasSuffix(jl.calls[0], " -u my-backup.service") || s.Backups.Off {
		t.Errorf("only the named unit's runs are read: %q", jl.calls)
	}

	// Nothing named and nothing there: nothing is read.
	c = newCollector(t, root, oneService)
	sd, jl = &fakeSystemd{}, &fakeLog{}
	c.Cmd, c.Journal = sd.cmd, jl.run
	c.Collect(context.Background())
	if jl.count() != 0 {
		t.Errorf("a bare host: %q", jl.calls)
	}

	// [timers] history names a unit of the defaults: it is read because it is named, there or not.
	c = newCollector(t, root, oneService+"[timers]\nhistory = homelab-backup.service other.service\n")
	sd, jl = &fakeSystemd{}, &fakeLog{}
	c.Cmd, c.Journal = sd.cmd, jl.run
	c.Collect(context.Background())
	if len(jl.calls) != 2 || !strings.HasSuffix(jl.calls[0], " -u homelab-backup.service") || !strings.HasSuffix(jl.calls[1], " -u other.service") {
		t.Errorf("history names two units: %q", jl.calls)
	}
}

func TestRunbookFiles(t *testing.T) {
	root := procOf(t, 2, 8, "6.12.0", "Some Linux")
	write(t, root, "etc/vesper/restore.md", "# Restore\n", 0o644)
	conf := oneService + `[homelab]
enabled = false
[runbook:restore]
title = Restore a backup
file = /etc/vesper/restore.md
match = backup* drill
[runbook:wiki]
url = https://wiki.example/dns
[runbook:gone]
file = /etc/vesper/gone.md
`
	c := newCollector(t, root, conf)
	s := c.Collect(context.Background())
	want := []snapshot.Runbook{
		{ID: "restore", Title: "Restore a backup", Local: true, Bytes: 10, Match: []string{"backup*", "drill"}},
		{ID: "wiki", Title: "wiki", URL: "https://wiki.example/dns"},
	}
	if !reflect.DeepEqual(s.Runbooks, want) {
		t.Errorf("runbooks:\n got  %+v\n want %+v", s.Runbooks, want)
	}
	for _, src := range s.Sources {
		if src.Name == "runbooks" && (src.OK || src.Error != "gone: no such file or directory") {
			t.Errorf("a runbook that cannot be read is named: %+v", src)
		}
	}
	dst := filepath.Join(c.Cfg.RunbookDir, "restore.md")
	if b, err := os.ReadFile(dst); err != nil || string(b) != "# Restore\n" {
		t.Fatalf("the copy the web process serves: %q %v", b, err)
	}
	before, _ := os.Stat(dst)
	if _, err := c.syncRunbooks(); err == nil {
		t.Error("the missing file is still missing")
	}
	after, _ := os.Stat(dst)
	if !os.SameFile(before, after) {
		t.Error("a runbook that did not change is not written again")
	}
	write(t, root, "etc/vesper/restore.md", "# Restore, better\n", 0o644)
	rbs, _ := c.syncRunbooks()
	if b, _ := os.ReadFile(dst); string(b) != "# Restore, better\n" || len(rbs) != 2 || rbs[0].Bytes != 18 {
		t.Errorf("a runbook that changed is copied again: %q %+v", b, rbs)
	}

	// No runbooks: no folder is made for them.
	c = newCollector(t, root, oneService+"[homelab]\nenabled = false\n")
	s = c.Collect(context.Background())
	if _, err := os.Stat(c.Cfg.RunbookDir); !os.IsNotExist(err) {
		t.Errorf("nothing to serve, and still a folder: %v", err)
	}
	if s.Runbooks == nil || len(s.Runbooks) != 0 {
		t.Errorf("no runbooks is an empty list, never null: %#v", s.Runbooks)
	}

	// The folder cannot be made.
	c = newCollector(t, root, conf)
	file := filepath.Join(t.TempDir(), "a-file")
	os.WriteFile(file, nil, 0o644)
	c.Cfg.RunbookDir = filepath.Join(file, "runbooks")
	if rbs, err := c.syncRunbooks(); err == nil || rbs != nil {
		t.Errorf("no folder, no runbooks: %+v %v", rbs, err)
	}
}

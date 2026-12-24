package web

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests in this file pin the edges a mutation run found unpinned.
// docs/mutation-testing.md has the run.

// quickHash is a password hash with few rounds, so a test that logs in does
// not spend its time in PBKDF2.
func quickHash(t *testing.T, pw string, iter int, salt []byte) string {
	t.Helper()
	key, err := pbkdf2.Key(sha256.New, pw, salt, iter, keyLen)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", hashPrefix, iter, enc.EncodeToString(salt), enc.EncodeToString(key))
}

var salt16 = []byte("0123456789abcdef")

func TestPasswordLength(t *testing.T) {
	if _, err := HashPassword("eleven chars"[:11]); err == nil {
		t.Error("11 characters are too few")
	}
	h, err := HashPassword("twelve chars")
	if err != nil || !CheckPassword(h, "twelve chars") {
		t.Errorf("12 characters are enough: %v", err)
	}
}

func TestCheckPasswordReadsTheHashStrictly(t *testing.T) {
	const pw = "a password for the tests"
	good := quickHash(t, pw, 10_000, salt16)
	if !CheckPassword(good, pw) || !CheckPassword("\n  "+good+"\n", pw) {
		t.Fatal("10,000 rounds is the fewest a hash may have, and space around a hash is ignored")
	}
	if CheckPassword(good, pw+" ") || CheckPassword(good, "") {
		t.Error("another password")
	}
	parts := strings.Split(good, "$")
	refused := map[string]string{
		"9,999 rounds":           quickHash(t, pw, 9_999, salt16),
		"more than 10 million":   strings.Join([]string{parts[0], "10000001", parts[2], parts[3]}, "$"),
		"rounds not a number":    strings.Join([]string{parts[0], "10000x", parts[2], parts[3]}, "$"),
		"another scheme":         strings.Join([]string{"pbkdf2-sha1", parts[1], parts[2], parts[3]}, "$"),
		"a fifth part":           good + "$extra",
		"three parts":            strings.Join(parts[:3], "$"),
		"no key":                 strings.Join([]string{parts[0], parts[1], parts[2], ""}, "$"),
		"a key that is not text": good + "!",
		"empty":                  "",
	}
	for name, h := range refused {
		if CheckPassword(h, pw) {
			t.Errorf("%s: accepted", name)
		}
	}
	// A salt that is not base64 is refused even where its readable start is the real salt.
	zeros := quickHash(t, pw, 10_000, []byte{0, 0, 0})
	p := strings.Split(zeros, "$")
	if p[2] != "AAAA" {
		t.Fatalf("salt of three zero bytes: %q", p[2])
	}
	if !CheckPassword(zeros, pw) || CheckPassword(strings.Join([]string{p[0], p[1], "AAAA!", p[3]}, "$"), pw) {
		t.Error("a malformed salt")
	}
}

func TestSessionEndsAtItsExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := newSessions("hash", "machine", time.Hour)
	tok := s.issue(now)
	if want := strconv.FormatInt(now.Add(time.Hour).Unix(), 10); !strings.HasPrefix(tok, want+".") {
		t.Errorf("the token starts with its expiry %s: %s", want, tok)
	}
	if !s.valid(tok, now.Add(time.Hour-time.Second)) || s.valid(tok, now.Add(time.Hour)) {
		t.Error("valid until the second before its expiry, and not at it")
	}
	if s.valid("soon."+s.sign("soon"), now) || s.valid(tok[:strings.Index(tok, ".")], now) {
		t.Error("an expiry that is not a number, or no signature")
	}
	if newSessions("hash", "other machine", time.Hour).valid(tok, now) {
		t.Error("another machine's key")
	}
}

func TestLimiterForgetsAfterAnHour(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := newLimiter()
	for i := 0; i < 4; i++ {
		l.fail("a", now)
	}
	l.fail("a", now.Add(time.Hour)) // exactly an hour later still counts as the fifth
	if ok, wait := l.allow("a", now.Add(time.Hour)); ok || wait != time.Second {
		t.Errorf("the fifth failure within the hour: allowed %v, wait %v", ok, wait)
	}
	l = newLimiter()
	for i := 0; i < 4; i++ {
		l.fail("a", now)
	}
	l.fail("a", now.Add(time.Hour+1))
	if ok, _ := l.allow("a", now.Add(time.Hour+1)); !ok {
		t.Error("after more than an hour the count starts again")
	}
}

func TestLimiterWaitsGrow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := newLimiter()
	var waits []time.Duration
	for i := 1; i <= 15; i++ {
		l.fail("a", now)
		_, wait := l.allow("a", now)
		waits = append(waits, wait/time.Second)
	}
	want := []time.Duration{0, 0, 0, 0, 1, 2, 4, 8, 16, 32, 64, 128, 256, 256, 256}
	if fmt.Sprint(waits) != fmt.Sprint(want) {
		t.Errorf("waits in seconds:\n got  %v\n want %v", waits, want)
	}
	// A client serving its wait is counted once in the total, not once per try.
	if len(l.global) != 5 {
		t.Errorf("failures counted in the total: %d", len(l.global))
	}
	// The total looks one minute back.
	if ok, _ := l.allow("b", now.Add(time.Minute)); !ok || len(l.global) != 0 {
		t.Errorf("a minute later the total is empty: %d", len(l.global))
	}
	g := newLimiter()
	for i := 0; i < 30; i++ {
		g.fail(strconv.Itoa(i), now.Add(time.Duration(i)*time.Second))
	}
	if ok, wait := g.allow("fresh", now.Add(30*time.Second)); ok || wait != 30*time.Second {
		t.Errorf("30 failures in a minute: allowed %v, wait %v until the oldest is a minute old", ok, wait)
	}
	if ok, _ := g.allow("fresh", now.Add(time.Minute)); !ok {
		t.Error("29 failures in the last minute stop nobody")
	}
}

// The limiter's memory is bounded: past 10,000 clients, those idle for more
// than an hour are dropped.
func TestLimiterDropsIdleClients(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	fill := func(old int) *limiter {
		l := newLimiter()
		for i := 0; i < old; i++ {
			l.fail("old-"+strconv.Itoa(i), now)
		}
		l.fail("edge", now.Add(time.Hour))
		return l
	}
	l := fill(9_998)
	l.fail("new", now.Add(2*time.Hour))
	if len(l.clients) != 10_000 {
		t.Errorf("at 10,000 clients nothing is dropped: %d", len(l.clients))
	}
	l = fill(9_999)
	l.fail("new", now.Add(2*time.Hour))
	if len(l.clients) != 2 || l.clients["edge"] == nil || l.clients["new"] == nil {
		t.Errorf("at 10,001 the idle ones go, and one idle for exactly an hour stays: %d left", len(l.clients))
	}
}

func quietServer(t *testing.T, opt Options) (*Server, *Store) {
	t.Helper()
	st := NewStore()
	st.Set([]byte(`{"schema":2}`), time.Unix(1_800_000_000, 0))
	s, err := New(st, opt)
	if err != nil {
		t.Fatal(err)
	}
	return s, st
}

func TestLoginCookieAndBackOff(t *testing.T) {
	const pw = "a password for the tests"
	now := time.Unix(1_800_000_000, 0)
	var logged bytes.Buffer
	opt := Options{AuthMode: "password", Username: "owner", PasswordHash: quickHash(t, pw, 10_000, salt16),
		Now: func() time.Time { return now }, Log: log.New(&logged, "", 0)}
	s, _ := quietServer(t, opt)
	json := map[string]string{"Content-Type": "application/json"}
	right := `{"username":"owner","password":"` + pw + `"}`

	r := do(s, "POST", "/api/login", right, json)
	c := r.Result().Cookies()
	if r.Code != 204 || len(c) != 1 || c[0].Name != cookieName || c[0].Path != "/" || c[0].Secure {
		t.Fatalf("login: %d %+v", r.Code, c)
	}
	year := 365 * 24 * time.Hour
	if c[0].MaxAge != int(year.Seconds()) || !strings.HasPrefix(c[0].Value, strconv.FormatInt(now.Add(year).Unix(), 10)+".") {
		t.Errorf("with no session length set, a session lasts 365 days: %+v", c[0])
	}
	if r.Header().Get("Cache-Control") != "no-store" {
		t.Error("a login answer is never stored")
	}

	opt.SessionTTL = 2 * time.Hour
	short, _ := quietServer(t, opt)
	if c := do(short, "POST", "/api/login", right, json).Result().Cookies(); len(c) != 1 || c[0].MaxAge != 7200 {
		t.Errorf("a session length that is set: %+v", c)
	}

	for i := 0; i < 5; i++ {
		if r := do(s, "POST", "/api/login", `{"username":"owner","password":"not the password"}`, json); r.Code != 401 {
			t.Fatalf("wrong password %d: %d", i, r.Code)
		}
	}
	if got := strings.Count(logged.String(), "login failed from 192.0.2.1\n"); got != 5 {
		t.Errorf("each failure is logged with the client's address: %q", logged.String())
	}
	r = do(s, "POST", "/api/login", right, json)
	if r.Code != 429 || r.Header().Get("Retry-After") != "2" || !strings.Contains(r.Body.String(), `"retry_after":2`) {
		t.Errorf("a wait of one second is announced as two: %d %q %s", r.Code, r.Header().Get("Retry-After"), r.Body)
	}
}

func TestClientAddress(t *testing.T) {
	trusting, _ := quietServer(t, Options{AuthMode: "none", TrustProxy: true})
	direct, _ := quietServer(t, Options{AuthMode: "none"})
	req := func(remote, xff string) *http.Request {
		r := httptest.NewRequest("POST", "/api/login", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	cases := []struct {
		s           *Server
		remote, xff string
		want        string
	}{
		{trusting, "192.0.2.1:1234", "", "192.0.2.1"},
		{trusting, "192.0.2.1:1234", "198.51.100.7", "198.51.100.7"},
		{trusting, "192.0.2.1:1234", "203.0.113.9, 198.51.100.7 ", "198.51.100.7"},
		{direct, "192.0.2.1:1234", "198.51.100.7", "192.0.2.1"},
		{direct, "[2001:db8::1]:443", "", "2001:db8::1"},
		{direct, "@", "", "@"},
		{trusting, "@", "", "@"},
	}
	for _, c := range cases {
		if got := c.s.client(req(c.remote, c.xff)); got != c.want {
			t.Errorf("remote %q, forwarded for %q: got %q, want %q", c.remote, c.xff, got, c.want)
		}
	}
}

func TestSecureCookieDecision(t *testing.T) {
	req := func(https bool, proto string) *http.Request {
		r := httptest.NewRequest("POST", "/api/login", nil)
		if https {
			r.TLS = &tls.ConnectionState{}
		}
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return r
	}
	cases := []struct {
		mode  string
		trust bool
		https bool
		proto string
		want  bool
	}{
		{"auto", false, false, "", false},
		{"auto", false, true, "", true},
		{"auto", false, false, "https", false},
		{"auto", true, false, "https", true},
		{"auto", true, false, "http", false},
		{"auto", true, false, "", false},
		{"auto", true, true, "http", true},
		{"", false, true, "", true},
		{"always", false, false, "", true},
		{"never", true, true, "https", false},
	}
	for _, c := range cases {
		s, _ := quietServer(t, Options{AuthMode: "none", CookieSecure: c.mode, TrustProxy: c.trust})
		if got := s.secure(req(c.https, c.proto)); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

func TestSameOrigin(t *testing.T) {
	trusting, _ := quietServer(t, Options{AuthMode: "none", TrustProxy: true})
	direct, _ := quietServer(t, Options{AuthMode: "none"})
	cases := []struct {
		s                     *Server
		ctype, origin, fwHost string
		want                  bool
	}{
		{direct, "application/json", "", "", true},
		{direct, "application/json; charset=utf-8", "", "", true},
		{direct, "text/plain", "", "", false},
		{direct, "", "https://example.com", "", false},
		{direct, "application/json", "https://example.com", "", true},
		{direct, "application/json", "http://EXAMPLE.com", "", true},
		{direct, "application/json", "example.com", "", false},
		{direct, "application/json", "https://other.example", "", false},
		{direct, "application/json", "https://dash.example.test", "dash.example.test", false},
		{trusting, "application/json", "https://dash.example.test", "dash.example.test", true},
		{trusting, "application/json", "https://example.com", "dash.example.test", false},
		{trusting, "application/json", "https://example.com", "", true},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/api/logout", nil) // its Host is example.com
		for k, v := range map[string]string{"Content-Type": c.ctype, "Origin": c.origin, "X-Forwarded-Host": c.fwHost} {
			if v != "" {
				r.Header.Set(k, v)
			}
		}
		if got := c.s.sameOrigin(r); got != c.want {
			t.Errorf("type %q, origin %q, forwarded host %q: got %v", c.ctype, c.origin, c.fwHost, got)
		}
	}
}

func TestLogoutClearsTheCookie(t *testing.T) {
	s, _ := quietServer(t, Options{AuthMode: "none", CookieSecure: "always"})
	r := do(s, "POST", "/api/logout", "", map[string]string{"Content-Type": "application/json"})
	c := r.Result().Cookies()
	if r.Code != 204 || len(c) != 1 {
		t.Fatalf("logout: %d %+v", r.Code, c)
	}
	if c[0].Name != cookieName || c[0].Value != "" || c[0].MaxAge != -1 || c[0].Path != "/" || !c[0].HttpOnly || !c[0].Secure || c[0].SameSite != http.SameSiteStrictMode {
		t.Errorf("the cookie is told to go: %+v", c[0])
	}
	r = do(s, "POST", "/api/logout", "", map[string]string{"Content-Type": "application/json", "Origin": "https://evil.example"})
	if r.Code != 403 || len(r.Result().Cookies()) != 0 {
		t.Errorf("a logout from another site: %d", r.Code)
	}
}

func TestStreamLimit(t *testing.T) {
	s, st := quietServer(t, Options{AuthMode: "none", MaxStreams: 1})
	ts := httptest.NewServer(s)
	defer ts.Close()
	// Every stream is hung up when the test ends, however it ends, so that
	// closing the server never waits for one.
	var hangUps []context.CancelFunc
	defer func() {
		for _, hangUp := range hangUps {
			hangUp()
		}
	}()
	open := func() (*http.Response, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		hangUps = append(hangUps, cancel)
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res, cancel
	}
	first, hangUp := open()
	if first.StatusCode != 200 {
		t.Fatalf("with a limit of one, the first stream opens: %d", first.StatusCode)
	}
	waitFor(t, func() bool { return s.streams.Load() == 1 && st.Subscribers() == 1 })

	second, cancel := open()
	if second.StatusCode != 503 {
		t.Fatalf("a second stream: %d", second.StatusCode)
	}
	body, _ := io.ReadAll(second.Body)
	second.Body.Close()
	cancel()
	if string(body) != "too many open streams\n" {
		t.Errorf("a second stream is told why: %q", body)
	}
	// the refused one is not counted
	waitFor(t, func() bool { return s.streams.Load() == 1 })

	hangUp()
	first.Body.Close()
	waitFor(t, func() bool { return s.streams.Load() == 0 && st.Subscribers() == 0 })

	third, hangUp := open()
	if third.StatusCode != 200 {
		t.Errorf("once the first is gone, the next one opens: %d", third.StatusCode)
	}
	hangUp()
	third.Body.Close()
	waitFor(t, func() bool { return s.streams.Load() == 0 })
}

func TestRunbookNamesWithTwoDots(t *testing.T) {
	s, _, dir := newServer(t, "none")
	if err := os.WriteFile(filepath.Join(dir, "a..b.md"), []byte("there"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := do(s, "GET", "/api/runbooks/a..b", "", nil); r.Code != 404 {
		t.Errorf("a name with two dots is refused even when such a file is there: %d", r.Code)
	}
	if r := do(s, "GET", "/api/runbooks/restore", "", nil); r.Header().Get("Content-Type") != "text/markdown; charset=utf-8" || r.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("a runbook's headers: %v", r.Header())
	}
}

// Every path the interface routes by itself gets the page; a file that is not
// there is not found.
func TestPagesAndFiles(t *testing.T) {
	s, _, _ := newServer(t, "none")
	for _, p := range []string{"/", "/index.html", "/backups", "/services/vault", "/timers/"} {
		r := do(s, "GET", p, "", nil)
		if r.Code != 200 || !strings.Contains(r.Body.String(), "<title>Vesper</title>") ||
			r.Header().Get("Content-Type") != "text/html; charset=utf-8" || r.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: %d %q %q", p, r.Code, r.Header().Get("Content-Type"), r.Header().Get("Cache-Control"))
		}
	}
	if r := do(s, "GET", "/missing.js", "", nil); r.Code != 404 {
		t.Errorf("a file that is not there: %d", r.Code)
	}
	if r := do(s, "GET", "/api", "", nil); r.Code != 404 || !strings.Contains(r.Body.String(), "no such API route") {
		t.Errorf("/api: %d %s", r.Code, r.Body)
	}
}

func TestHealthz(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	s, st := quietServer(t, Options{AuthMode: "none", Now: func() time.Time { return at.Add(90 * time.Second) }})
	if r := do(s, "GET", "/healthz", "", nil); r.Code != 200 || r.Body.String() != "ok 90s\n" || r.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("healthz says how old the snapshot is: %d %q", r.Code, r.Body)
	}
	_ = st
	empty, err := New(NewStore(), Options{AuthMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if r := do(empty, "GET", "/healthz", "", nil); r.Code != 503 {
		t.Errorf("no snapshot yet: %d", r.Code)
	}
	if r := do(empty, "GET", "/api/state", "", nil); r.Code != 503 || r.Header().Get("ETag") != "" {
		t.Errorf("state with no snapshot yet: %d", r.Code)
	}
}

func TestWatchFileReloadsOnSizeOrTime(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	st := NewStore()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// the file is not there yet
	go st.WatchFile(ctx, p, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	if b, _, _ := st.Get(); len(b) != 0 {
		t.Fatalf("nothing to read yet: %q", b)
	}
	stamp := time.Unix(1_800_000_000, 0)
	put := func(body string, at time.Time) {
		t.Helper()
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(tmp, at, at); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
	}
	has := func(want string) func() bool {
		return func() bool {
			b, _, at := st.Get()
			return string(b) == want && (want == "" || at.Equal(stamp) || at.Equal(stamp.Add(time.Hour)))
		}
	}
	put(`{"v":1}`, stamp)
	waitFor(t, has(`{"v":1}`))
	// the same time, another size
	put(`{"v":22}`, stamp)
	waitFor(t, has(`{"v":22}`))
	// the same size, another time
	put(`{"v":33}`, stamp.Add(time.Hour))
	waitFor(t, has(`{"v":33}`))
	// a file caught empty is not a document: the last one stays
	put("", stamp.Add(2*time.Hour))
	time.Sleep(80 * time.Millisecond)
	if b, _, _ := st.Get(); string(b) != `{"v":33}` {
		t.Errorf("an empty file replaced the document: %q", b)
	}
	put(`{"v":4}`, stamp.Add(time.Hour))
	waitFor(t, has(`{"v":4}`))
}

// Socket activation, the way systemd does it: the socket is file descriptor 3
// of a process whose own PID is in LISTEN_PID. The test starts itself again
// through a shell that sets LISTEN_PID and then becomes the test binary.
func TestSystemdSocketActivation(t *testing.T) {
	if want := os.Getenv("VESPER_SOCKET_HELPER"); want != "" {
		socketHelper(want)
		return
	}
	const none = "listen = systemd, but no socket was passed (start it through vesper-web.socket)"
	const count = "LISTEN_FDS is not a positive number"
	// In this process LISTEN_FDS is never a number, so no case goes on to take
	// a socket that was not passed.
	for _, c := range []struct{ pid, want string }{
		{"", none},
		{"soon", none},
		{"1", none},
		{strconv.Itoa(os.Getpid()), count},
	} {
		t.Setenv("LISTEN_PID", c.pid)
		t.Setenv("LISTEN_FDS", "some")
		if l, err := Listen("systemd"); err == nil || err.Error() != c.want {
			if l != nil {
				l.Close()
			}
			t.Errorf("LISTEN_PID=%q: %v, want %q", c.pid, err, c.want)
		}
	}

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh to start the helper with")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	f, err := l.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	run := func(fds string) string {
		cmd := exec.Command(sh, "-c", `LISTEN_PID=$$ exec "$0" -test.run='^TestSystemdSocketActivation$'`, os.Args[0])
		cmd.Env = append(os.Environ(), "VESPER_SOCKET_HELPER="+l.Addr().String(), "LISTEN_FDS="+fds, "LISTEN_FDNAMES=web")
		cmd.ExtraFiles = []*os.File{f}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("helper with LISTEN_FDS=%s: %v\n%s", fds, err, out)
		}
		return string(out)
	}
	if out := run("1"); !strings.Contains(out, "helper: listening on "+l.Addr().String()+", environment cleared, connection accepted") {
		t.Errorf("one socket passed:\n%s", out)
	}
	if out := run("2"); !strings.Contains(out, "helper: listening on "+l.Addr().String()) {
		t.Errorf("of two sockets passed the first is taken:\n%s", out)
	}
	for _, fds := range []string{"0", "-1", "one"} {
		if out := run(fds); !strings.Contains(out, "helper: "+count) {
			t.Errorf("LISTEN_FDS=%s:\n%s", fds, out)
		}
	}
}

func socketHelper(want string) {
	l, err := Listen("systemd")
	if err != nil {
		fmt.Println("helper:", err)
		return
	}
	defer l.Close()
	msg := "helper: listening on " + l.Addr().String()
	cleared := true
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		if _, set := os.LookupEnv(k); set {
			cleared = false
		}
	}
	if cleared {
		msg += ", environment cleared"
	}
	done := make(chan bool, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Close()
		}
		done <- err == nil
	}()
	if c, err := net.DialTimeout("tcp", want, 5*time.Second); err == nil {
		c.Close()
		select {
		case ok := <-done:
			if ok {
				msg += ", connection accepted"
			}
		case <-time.After(5 * time.Second):
		}
	}
	fmt.Println(msg)
}

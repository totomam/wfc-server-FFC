package editor

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"wwfc/ffcedit"
	"wwfc/ffcedit/ffcetest"
	"wwfc/ffctable"

	"golang.org/x/crypto/argon2"
)

const testPW = "correct horse battery staple"

// cheapHash: a valid PHC string with tiny parameters so tests stay fast.
func cheapHash(pw string) string {
	salt := []byte("0123456789abcdef")
	k := argon2.IDKey([]byte(pw), salt, 1, 64, 1, 32)
	return fmt.Sprintf("$argon2id$v=19$m=64,t=1,p=1$%s$%s", b64.EncodeToString(salt), b64.EncodeToString(k))
}

type env struct {
	t      *testing.T
	s      *Server
	ts     *httptest.Server
	c      *http.Client
	csrf   string
	dir    string
	catDir string
	boot   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), catDir: t.TempDir(), boot: t.TempDir()}
	sum, err := ffcetest.WritePackage(e.boot, "VDEE", "", []byte("synthetic table"))
	if err != nil {
		t.Fatal(err)
	}
	e.writeCatalog("VDEE.base.json", sum)
	s, err := New(Options{CatalogDir: e.catDir, BootDir: e.boot, Dir: e.dir, PasswordHash: cheapHash(testPW),
		Idle: 15 * time.Minute, MaxAge: 8 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	e.ts = httptest.NewUnstartedServer(s.Handler())
	e.ts.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	e.ts.StartTLS()
	t.Cleanup(e.ts.Close)
	e.c = e.ts.Client()
	e.c.Jar, _ = cookiejar.New(nil)
	return e
}

func (e *env) writeCatalog(name, sha string) {
	var m map[string]any
	_ = json.Unmarshal(ffcetest.CatalogJSON(200), &m)
	m["table"].(map[string]any)["sha256"] = sha
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(e.catDir, name), b, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// do sends a request; post bodies are JSON with a same-origin Origin and the CSRF token unless overridden.
func (e *env) do(method, path string, body any, hdr map[string]string) (int, map[string]any, http.Header) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", e.ts.URL)
		req.Header.Set("X-CSRF-Token", e.csrf)
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	res, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out, res.Header
}

func (e *env) login() {
	e.t.Helper()
	code, out, _ := e.do("POST", "/ed/login", map[string]string{"password": testPW}, nil)
	if code != 200 {
		e.t.Fatal("login", code, out)
	}
	e.csrf = out["csrf"].(string)
}

func TestTLS13Only(t *testing.T) {
	e := newEnv(t)
	if TLSConfig(tls.Certificate{}).MinVersion != tls.VersionTLS13 {
		t.Fatal("TLSConfig min version")
	}
	old := e.c.Transport.(*http.Transport).TLSClientConfig.Clone()
	old.MaxVersion = tls.VersionTLS12
	c12 := &http.Client{Transport: &http.Transport{TLSClientConfig: old}}
	if _, err := c12.Get(e.ts.URL + "/"); err == nil {
		t.Fatal("TLS 1.2 accepted")
	}
	if code, _, _ := e.do("GET", "/", nil, nil); code != 200 {
		t.Fatal(code)
	}
	hs := NewHTTPServer(":0", nil, nil)
	if hs.ReadHeaderTimeout == 0 || hs.ReadTimeout == 0 || hs.WriteTimeout == 0 || hs.IdleTimeout == 0 || hs.MaxHeaderBytes == 0 {
		t.Fatal("timeouts")
	}
}

func TestPageHeaders(t *testing.T) {
	e := newEnv(t)
	res, err := e.c.Get(e.ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	csp := res.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'nonce-", "connect-src 'self'", "img-src 'self' data:",
		"frame-ancestors 'none'", "base-uri 'none'", "form-action 'self'"} {
		if !strings.Contains(csp, want) {
			t.Error("CSP lacks", want, csp)
		}
	}
	nonce := strings.TrimSuffix(strings.SplitN(strings.SplitN(csp, "'nonce-", 2)[1], "'", 2)[0], "'")
	if !bytes.Contains(body, []byte(`<script nonce="`+nonce+`">`)) || bytes.Contains(body, []byte("{{NONCE}}")) {
		t.Fatal("nonce not in page")
	}
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store"} {
		if res.Header.Get(k) != v {
			t.Error(k, res.Header.Get(k))
		}
	}
	if !strings.HasPrefix(res.Header.Get("Strict-Transport-Security"), "max-age=") {
		t.Error("HSTS")
	}
	if bytes.Contains(body, []byte("src=\"http")) || bytes.Contains(body, []byte("<link")) {
		t.Error("external resource in the page")
	}
}

func TestRoutesAndPaths(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/api/ffc/admin/table", "/api/groups", "/index.html", "/ed/nope"} {
		if code, _, _ := e.do("GET", p, nil, nil); code != 404 {
			t.Error(p, code)
		}
	}
	if code, _, _ := e.do("GET", "/ed/data", nil, nil); code != 401 {
		t.Fatal("data without login", code)
	}
	e.login()
	for q, want := range map[string]int{"?mode=../x": 400, "?mode=a/b": 400, "?mode=red": 404, "?mode=default": 200, "": 200} {
		if code, out, _ := e.do("GET", "/ed/data"+q, nil, nil); code != want {
			t.Error(q, code, out)
		}
	}
	if code, _, _ := e.do("POST", "/ed/rollback", map[string]string{"mode": "default", "entry": "../../VDEE.base.json", "lock": "none"}, nil); code != 404 {
		t.Error("rollback traversal", code)
	}
	big := map[string]string{"mode": strings.Repeat("a", 300<<10)}
	if code, _, _ := e.do("POST", "/ed/draft", big, nil); code != 413 {
		t.Error("body limit", code)
	}
	if code, _, _ := e.do("PUT", "/ed/draft", nil, nil); code != 405 {
		t.Error("PUT", code)
	}
}

func TestLoginSessionCSRFOrigin(t *testing.T) {
	e := newEnv(t)
	if code, _, _ := e.do("POST", "/ed/login", map[string]string{"password": "wrong password here!!"}, nil); code != 401 {
		t.Fatal("wrong password", code)
	}
	code, out, hdr := e.do("POST", "/ed/login", map[string]string{"password": testPW}, nil)
	if code != 200 {
		t.Fatal(code, out)
	}
	sc := hdr.Get("Set-Cookie")
	for _, want := range []string{"__Host-ffced=", "Path=/", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !strings.Contains(sc, want) {
			t.Error("cookie lacks", want, sc)
		}
	}
	if strings.Contains(sc, "Domain=") {
		t.Error("__Host- cookie with Domain")
	}
	e.csrf = out["csrf"].(string)
	if code, out, _ := e.do("GET", "/ed/session", nil, nil); code != 200 || out["csrf"] != e.csrf {
		t.Fatal("session", code, out)
	}
	draft := map[string]any{"mode": "default", "rows": []any{}}
	cases := map[string]map[string]string{
		"no csrf":        {"X-CSRF-Token": ""},
		"wrong csrf":     {"X-CSRF-Token": strings.Repeat("0", 64)},
		"other origin":   {"Origin": "https://evil.example"},
		"http origin":    {"Origin": strings.Replace(e.ts.URL, "https", "http", 1)},
		"no origin/sfs":  {"Origin": ""},
		"cross-site sfs": {"Origin": "", "Sec-Fetch-Site": "cross-site"},
		"text/plain":     {"Content-Type": "text/plain"},
	}
	for name, h := range cases {
		if code, _, _ := e.do("POST", "/ed/draft", draft, h); code < 400 {
			t.Error(name, code)
		}
	}
	if code, _, _ := e.do("POST", "/ed/draft", draft, map[string]string{"Origin": "", "Sec-Fetch-Site": "same-origin"}); code != 200 {
		t.Error("sec-fetch-site same-origin", code)
	}
	if code, _, _ := e.do("POST", "/ed/draft", draft, nil); code != 200 {
		t.Error("good post", code)
	}
	if code, _, _ := e.do("POST", "/ed/logout", map[string]any{}, nil); code != 200 {
		t.Fatal("logout", code)
	}
	if code, _, _ := e.do("GET", "/ed/session", nil, nil); code != 401 {
		t.Fatal("after logout", code)
	}
}

// failAt / allowedAt drive the limiter the way handleLogin does (reserve, then settle the slot).
func failAt(l *limiter, ip string, now time.Time) string {
	key, _, ok := l.reserve(ip, now)
	if !ok {
		return "refused"
	}
	if l.fail(key, now) {
		return "locked"
	}
	return ""
}

func allowedAt(l *limiter, ip string, now time.Time) bool {
	key, _, ok := l.reserve(ip, now)
	if ok {
		l.cancel(key)
	}
	return ok
}

func TestLimiter(t *testing.T) {
	l := newLimiter()
	t0 := time.Unix(1_000_000, 0)
	for i := 0; i < 4; i++ {
		if failAt(l, "1.1.1.1", t0.Add(time.Duration(i)*time.Minute)) != "" {
			t.Fatal("early lock")
		}
	}
	if !allowedAt(l, "1.1.1.1", t0.Add(5*time.Minute)) {
		t.Fatal("locked after 4")
	}
	// the 5th failure 16 min after the first: the first left the 15 min window, no lock yet
	if failAt(l, "1.1.1.1", t0.Add(16*time.Minute)) != "" {
		t.Fatal("window")
	}
	// window at 17 min: failures at 3, 16 and these three = 5
	failAt(l, "1.1.1.1", t0.Add(17*time.Minute))
	failAt(l, "1.1.1.1", t0.Add(17*time.Minute))
	if failAt(l, "1.1.1.1", t0.Add(17*time.Minute)) != "locked" {
		t.Fatal("5 in 15 min must lock the IP")
	}
	if allowedAt(l, "1.1.1.1", t0.Add(17*time.Minute+59*time.Minute)) || !allowedAt(l, "2.2.2.2", t0.Add(18*time.Minute)) {
		t.Fatal("ip lock scope")
	}
	if !allowedAt(l, "1.1.1.1", t0.Add(17*time.Minute+time.Hour)) {
		t.Fatal("ip lock must end after 1 h")
	}
}

func TestLimitKey(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.3.4":                 "1.2.3.4",
		"::ffff:1.2.3.4":          "1.2.3.4",
		"::ffff:102:304":          "1.2.3.4",
		"2001:db8:1:2:aaaa::1":    "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:1:2:3": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":         "2001:db8:1:3::/64",
		"fe80::1%eth0":            "fe80::/64",
		"not an address":          "not an address",
	} {
		if got := limitKey(in); got != want {
			t.Error(in, got, want)
		}
	}
}

// TestLimiterIPv6Slash64: addresses of one /64 share a lock, the next /64 does not; mapped IPv4 = its IPv4.
func TestLimiterIPv6Slash64(t *testing.T) {
	l := newLimiter()
	t0 := time.Unix(1_000_000, 0)
	for i := 0; i < keyFailMax; i++ {
		got := failAt(l, fmt.Sprintf("2001:db8:5:6::%x", i+1), t0)
		if (i == keyFailMax-1) != (got == "locked") {
			t.Fatal(i, got)
		}
	}
	if allowedAt(l, "2001:db8:5:6:ffff::9", t0.Add(time.Minute)) {
		t.Fatal("same /64 must be locked")
	}
	if !allowedAt(l, "2001:db8:5:7::1", t0.Add(time.Minute)) {
		t.Fatal("another /64 must not be locked")
	}
	m := newLimiter()
	for i := 0; i < keyFailMax; i++ {
		ip := "9.8.7.6"
		if i%2 == 1 {
			ip = "::ffff:9.8.7.6"
		}
		failAt(m, ip, t0)
	}
	if allowedAt(m, "9.8.7.6", t0) || allowedAt(m, "::ffff:9.8.7.6", t0) || !allowedAt(m, "9.8.7.7", t0) {
		t.Fatal("mapped IPv4 must share the IPv4 key")
	}
}

func TestGlobalDelay(t *testing.T) {
	want := map[int]time.Duration{0: 0, 19: 0, 20: 250 * time.Millisecond, 21: 500 * time.Millisecond,
		22: time.Second, 24: 4 * time.Second, 25: 8 * time.Second, 26: 10 * time.Second, 27: 10 * time.Second,
		90: 10 * time.Second, 1 << 30: 10 * time.Second}
	for f, d := range want {
		if globalDelay(f) != d {
			t.Error(f, globalDelay(f), d)
		}
	}
	// many failures from many addresses: no denial, only a growing (capped) delay
	l := newLimiter()
	t0 := time.Unix(1_000_000, 0)
	var last time.Duration
	for i := 0; i < 200; i++ {
		key, d, ok := l.reserve(fmt.Sprintf("10.0.%d.%d", i/250, i%250), t0.Add(time.Duration(i)*time.Second))
		if !ok {
			t.Fatal("global denial at", i)
		}
		if d < last || d > slowMax || (i < slowAfter) != (d == 0) {
			t.Fatal(i, d, last)
		}
		last = d
		l.fail(key, t0.Add(time.Duration(i)*time.Second))
	}
	if last != slowMax || len(l.all) != 200 {
		t.Fatal(last, len(l.all))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, time.Hour) || !sleepCtx(context.Background(), time.Millisecond) {
		t.Fatal("sleepCtx")
	}
	// an hour later the failures left the window
	if _, d, _ := l.reserve("10.9.9.9", t0.Add(200*time.Second+time.Hour)); d != 0 {
		t.Fatal("delay after the window", d)
	}
}

// TestLimiterReservesBeforeVerify: parallel wrong guesses against a fresh limiter: at most keyFailMax reach the
// password check, the rest are refused before it (the slot is reserved under the limiter mutex).
func TestLimiterReservesBeforeVerify(t *testing.T) {
	l := newLimiter()
	now := time.Unix(1_000_000, 0)
	var wg sync.WaitGroup
	var reached, refused atomic.Int32
	start := make(chan struct{})
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			key, _, ok := l.reserve("1.1.1.1", now)
			if !ok {
				refused.Add(1)
				return
			}
			reached.Add(1)
			time.Sleep(5 * time.Millisecond) // the "argon2" run
			l.fail(key, now)
		}()
	}
	close(start)
	wg.Wait()
	if reached.Load() != keyFailMax || refused.Load() != 50-keyFailMax {
		t.Fatal("reached", reached.Load(), "refused", refused.Load())
	}
	if allowedAt(l, "1.1.1.1", now.Add(time.Minute)) {
		t.Fatal("the key must be locked")
	}
	// a success refunds its slot
	m := newLimiter()
	for i := 0; i < 10; i++ {
		key, _, ok := m.reserve("2.2.2.2", now)
		if !ok {
			t.Fatal("refused after refunds", i)
		}
		m.success(key)
	}
	if len(m.pending) != 0 || m.allPending != 0 {
		t.Fatal("pending not refunded", m.pending, m.allPending)
	}
}

// TestGlobalSlowdownOverHTTP: after many failures from other addresses the owner still logs in, after the delay;
// the delay runs without the limiter mutex (another key reserves meanwhile).
func TestGlobalSlowdownOverHTTP(t *testing.T) {
	e := newEnv(t)
	t0 := time.Unix(1_000_000, 0)
	for i := 0; i < slowAfter+3; i++ {
		failAt(e.s.lim, fmt.Sprintf("10.1.0.%d", i), t0)
	}
	e.s.opt.Now = func() time.Time { return t0.Add(time.Minute) }
	var waited []time.Duration
	e.s.wait = func(_ context.Context, d time.Duration) bool {
		waited = append(waited, d)
		if !allowedAt(e.s.lim, "10.2.0.1", t0.Add(time.Minute)) { // the mutex is free during the wait
			t.Error("limiter blocked during the delay")
		}
		return true
	}
	e.login()
	if len(waited) != 1 || waited[0] != 2*time.Second {
		t.Fatal("waited", waited)
	}
}

// TestLoginParallelOverHTTP: the same with real requests: at most ipFailMax wrong passwords reach the hash check.
func TestLoginParallelOverHTTP(t *testing.T) {
	e := newEnv(t)
	var calls atomic.Int32
	inner := e.s.verify
	e.s.verify = func(pw string) bool {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		return inner(pw)
	}
	var wg sync.WaitGroup
	var c401, c429 atomic.Int32
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, _, _ := e.do("POST", "/ed/login", map[string]string{"password": fmt.Sprint("wrong", i)}, nil)
			switch code {
			case 401:
				c401.Add(1)
			case 429:
				c429.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if calls.Load() > keyFailMax || c401.Load() != calls.Load() || c401.Load()+c429.Load() != 30 {
		t.Fatal("verify calls", calls.Load(), "401", c401.Load(), "429", c429.Load())
	}
}

func TestLockoutOverHTTP(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 5; i++ {
		if code, _, _ := e.do("POST", "/ed/login", map[string]string{"password": fmt.Sprint("nope", i)}, nil); code != 401 {
			t.Fatal(i, code)
		}
	}
	if code, _, _ := e.do("POST", "/ed/login", map[string]string{"password": testPW}, nil); code != 429 {
		t.Fatal("locked IP must not log in", code)
	}
	b, _ := os.ReadFile(filepath.Join(e.dir, "audit.log"))
	if bytes.Count(b, []byte(`"login_failed"`)) != 5 || !bytes.Contains(b, []byte(`"login_lockout"`)) || bytes.Contains(b, []byte("nope")) {
		t.Fatal(string(b))
	}
}

func TestSessionExpiry(t *testing.T) {
	s := newSessions(15*time.Minute, 8*time.Hour)
	t0 := time.Unix(2_000_000, 0)
	id, csrf := s.create("1.2.3.4", t0)
	if len(id) != 64 || len(csrf) != 64 || id == csrf {
		t.Fatal("ids")
	}
	if s.get(id, t0.Add(14*time.Minute)) == nil {
		t.Fatal("idle 14 min")
	}
	// kept alive by activity, but the absolute limit ends it
	now := t0
	for i := 0; i < 8*4-1; i++ {
		now = now.Add(15*time.Minute - time.Second)
		if s.get(id, now) == nil {
			t.Fatal("expired early at", now.Sub(t0))
		}
	}
	if s.get(id, t0.Add(8*time.Hour)) != nil {
		t.Fatal("absolute expiry")
	}
	id2, _ := s.create("1.2.3.4", t0)
	if s.get(id2, t0.Add(15*time.Minute)) != nil {
		t.Fatal("idle expiry")
	}
	if s.get("short", t0) != nil {
		t.Fatal("bad id")
	}
}

func liveFile(e *env) []byte {
	b, _ := os.ReadFile(filepath.Join(e.dir, "VDEE.ffco"))
	return b
}

func TestPublishRollbackRemove(t *testing.T) {
	e := newEnv(t)
	oldDir := ffctable.Dir
	ffctable.Dir = t.TempDir() // the live dir must stay untouched: the editor writes to its own dir
	defer func() { ffctable.Dir = oldDir }()
	e.login()
	code, d, _ := e.do("GET", "/ed/data?mode=default", nil, nil)
	if code != 200 || d["publish"].(map[string]any)["enabled"] != true || d["live"].(map[string]any)["lock"] != "none" {
		t.Fatal(code, d["publish"], d["live"])
	}
	row := func(id, field, v int) map[string]int {
		return map[string]int{"file": 0, "id": id, "field": field, "value": v}
	}
	// a draft the console would refuse: problems listed per row, publish refused
	code, out, _ := e.do("POST", "/ed/draft", map[string]any{"mode": "default", "rows": []any{row(1, 0x01, 9), row(1, 0x34, 5)}}, nil)
	if code != 200 || len(out["problems"].([]any)) != 1 || len(out["diff"].([]any)) != 2 {
		t.Fatal(code, out)
	}
	if p := out["problems"].([]any)[0].(map[string]any); p["field"].(float64) != 0x34 || !strings.Contains(p["reason"].(string), "enemy support") {
		t.Fatal(p)
	}
	if code, out, _ := e.do("POST", "/ed/publish", map[string]string{"mode": "default", "lock": "none"}, nil); code != 400 {
		t.Fatal("refused draft published", code, out)
	}
	// a good draft (duplicate rows collapse, last wins)
	code, out, _ = e.do("POST", "/ed/draft", map[string]any{"mode": "default", "rows": []any{row(2, 0x02, 1), row(1, 0x01, 8), row(1, 0x01, 9)}}, nil)
	if code != 200 || len(out["problems"].([]any)) != 0 || len(out["rows"].([]any)) != 2 {
		t.Fatal(code, out)
	}
	if code, out, _ := e.do("POST", "/ed/publish", map[string]string{"mode": "default", "lock": "none"}, nil); code != 200 || out["serial"].(float64) != 1 {
		t.Fatal("publish", code, out)
	}
	first := liveFile(e)
	rows, serial, crc1, rerr := ffcedit.ParseFFCO(first)
	if rerr != nil || serial != 1 || len(rows) != 2 || rows[0].ID != 1 || rows[0].Value != 9 || rows[1].ID != 2 {
		t.Fatal(rows, serial, rerr)
	}
	// stale lock
	if code, _, _ := e.do("POST", "/ed/publish", map[string]string{"mode": "default", "lock": "none"}, nil); code != 409 {
		t.Fatal("stale lock", code)
	}
	lock := fmt.Sprintf("%08x-1", crc1)
	_, _, _ = e.do("POST", "/ed/draft", map[string]any{"mode": "default", "rows": []any{row(3, 0x01, 50)}}, nil)
	if code, out, _ := e.do("POST", "/ed/publish", map[string]string{"mode": "default", "lock": lock}, nil); code != 200 || out["serial"].(float64) != 2 {
		t.Fatal("publish 2", code, out)
	}
	_, d, _ = e.do("GET", "/ed/data", nil, nil)
	hist := d["history"].([]any)
	if len(hist) != 2 {
		t.Fatal(hist)
	}
	oldest := hist[1].(map[string]any)
	if oldest["serial"].(float64) != 1 || !strings.Contains(oldest["summary"].(string), "2 rows") {
		t.Fatal(oldest)
	}
	lock = d["live"].(map[string]any)["lock"].(string)
	code, out, _ = e.do("POST", "/ed/rollback", map[string]string{"mode": "default", "entry": oldest["name"].(string), "lock": lock}, nil)
	if code != 200 || out["serial"].(float64) != 3 || out["crc"] != fmt.Sprintf("%08x", crc1) {
		t.Fatal("rollback", code, out)
	}
	if b := liveFile(e); !bytes.Equal(b[16:], first[16:]) || bytes.Equal(b[8:12], first[8:12]) {
		t.Fatal("rollback must keep the rows and take a new serial")
	}
	_, d, _ = e.do("GET", "/ed/data", nil, nil)
	lock = d["live"].(map[string]any)["lock"].(string)
	if code, out, _ := e.do("POST", "/ed/remove", map[string]string{"mode": "default", "lock": lock}, nil); code != 200 {
		t.Fatal("remove", code, out)
	}
	if liveFile(e) != nil {
		t.Fatal("still live")
	}
	h, _ := ffctable.History(e.dir, "VDEE", "")
	if len(h) != 4 || !h[0].Removed {
		t.Fatalf("%+v", h)
	}
	if code, _, _ := e.do("POST", "/ed/rollback", map[string]string{"mode": "default", "entry": h[0].Name, "lock": "none"}, nil); code != 400 {
		t.Fatal("rollback to a removal", code)
	}
	if e2, _ := os.ReadDir(ffctable.Dir); len(e2) != 0 {
		t.Fatal("live dir written")
	}
	// audit: every action, changed rows, no secrets
	st, err := os.Stat(filepath.Join(e.dir, "audit.log"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("audit mode", err)
	}
	b, _ := os.ReadFile(filepath.Join(e.dir, "audit.log"))
	var actions []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var a auditEntry
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, a.Action)
		if a.Action == "publish" && *a.NewSerial == 1 && (len(a.Rows) != 2 || a.Rows[0].Field != 1 || *a.Rows[0].New != 9) {
			t.Fatalf("publish rows %+v", a.Rows)
		}
	}
	if strings.Join(actions, ",") != "login,publish,publish,rollback,remove" {
		t.Fatal(actions)
	}
	for _, secret := range []string{testPW, e.csrf, cheapHash(testPW), "__Host-ffced"} {
		if bytes.Contains(b, []byte(secret)) {
			t.Fatal("audit log holds a secret")
		}
	}
	for _, c := range e.c.Jar.Cookies(mustURL(e.ts.URL)) {
		if bytes.Contains(b, []byte(c.Value)) {
			t.Fatal("audit log holds the session cookie")
		}
	}
	if st, err := os.Stat(filepath.Join(e.dir, "drafts", "VDEE.draft.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("draft file", err)
	}
}

func TestOtherPackageDisablesPublish(t *testing.T) {
	e := newEnv(t)
	e.writeCatalog("VDEE.base.json", strings.Repeat("0", 64))
	e.writeCatalog("VDEE.blue.base.json", strings.Repeat("0", 64))
	e.login()
	_, d, _ := e.do("GET", "/ed/data", nil, nil)
	p := d["publish"].(map[string]any)
	if p["enabled"] != false || !strings.Contains(p["reason"].(string), "catalog is for another package") {
		t.Fatal(p)
	}
	_, d, _ = e.do("GET", "/ed/data?mode=blue", nil, nil)
	if p := d["publish"].(map[string]any); p["enabled"] != false || !strings.Contains(p["reason"].(string), "no package manifest") {
		t.Fatal(p)
	}
	_, _, _ = e.do("POST", "/ed/draft", map[string]any{"mode": "default", "rows": []any{map[string]int{"file": 0, "id": 1, "field": 1, "value": 3}}}, nil)
	if code, out, _ := e.do("POST", "/ed/publish", map[string]string{"mode": "default", "lock": "none"}, nil); code != 409 {
		t.Fatal(code, out)
	}
	if _, s, _ := e.do("GET", "/ed/session", nil, nil); fmt.Sprint(s["modes"]) != "[default blue]" {
		t.Fatal(s["modes"])
	}
}

func TestPasswd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "passwd.hash")
	feed := func(lines ...string) func(string) (string, error) {
		return func(string) (string, error) {
			if len(lines) == 0 {
				return "", io.EOF
			}
			l := lines[0]
			lines = lines[1:]
			return l, nil
		}
	}
	var out bytes.Buffer
	if passwdRun(path, feed(testPW, testPW+"x"), &out) != 1 || passwdRun(path, feed("short", "short"), &out) != 1 ||
		passwdRun(path, feed(testPW), &out) != 2 || passwdRun("", feed(), &out) != 2 {
		t.Fatal(out.String())
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("written on refusal")
	}
	if passwdRun(path, feed(testPW, testPW), &out) != 0 {
		t.Fatal(out.String())
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatal(string(b))
	}
	h, err := parseHash(string(b))
	if err != nil || !h.verify(testPW) || h.verify(testPW+"!") {
		t.Fatal("verify", err)
	}
	if strings.Contains(out.String(), testPW) {
		t.Fatal("password echoed")
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=99999999,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", "$argon2id$v=19$m=65536,t=3,p=2$!!$aGFzaA"} {
		if _, err := parseHash(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
	if _, err := New(Options{PasswordHash: "nope", Idle: time.Minute, MaxAge: time.Hour}); err == nil {
		t.Fatal("New with a bad hash")
	}
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// TestParseHashBounds: a tampered hash file can't ask for more than 256 MiB, t / p over 16 or 0, or odd lengths.
func TestParseHashBounds(t *testing.T) {
	salt16, salt4, salt80 := b64.EncodeToString(make([]byte, 16)), b64.EncodeToString(make([]byte, 4)), b64.EncodeToString(make([]byte, 80))
	key32, key8, key80 := b64.EncodeToString(make([]byte, 32)), b64.EncodeToString(make([]byte, 8)), b64.EncodeToString(make([]byte, 80))
	ph := func(params, salt, key string) string { return "$argon2id$v=19$" + params + "$" + salt + "$" + key }
	good := []string{
		ph("m=65536,t=3,p=2", salt16, key32),
		ph("m=262144,t=16,p=16", salt16, key32),
		ph("m=8,t=1,p=1", b64.EncodeToString(make([]byte, 8)), b64.EncodeToString(make([]byte, 16))),
		ph("t=3,p=2,m=65536", b64.EncodeToString(make([]byte, 64)), b64.EncodeToString(make([]byte, 64))),
	}
	for _, s := range good {
		if _, err := parseHash(s); err != nil {
			t.Error("refused", s, err)
		}
	}
	bad := []string{
		ph("m=262145,t=3,p=2", salt16, key32),
		ph("m=1048576,t=3,p=2", salt16, key32),
		ph("m=4294967295,t=3,p=2", salt16, key32),
		ph("m=65536,t=17,p=2", salt16, key32),
		ph("m=65536,t=0,p=2", salt16, key32),
		ph("m=65536,t=3,p=0", salt16, key32),
		ph("m=65536,t=3,p=17", salt16, key32),
		ph("m=65536,t=3,p=255", salt16, key32),
		ph("m=65536,t=3,p=256", salt16, key32),
		ph("m=8,t=3,p=2", salt16, key32),
		ph("m=65536,t=3", salt16, key32),
		ph("m=65536,t=3,p=2,p=2", salt16, key32),
		ph("m=65536,t=3,t=1,p=2", salt16, key32),
		ph("m=65536,t=3,p=2,x=1", salt16, key32),
		ph("m=65536,t=3,p=2", salt4, key32),
		ph("m=65536,t=3,p=2", salt80, key32),
		ph("m=65536,t=3,p=2", salt16, key8),
		ph("m=65536,t=3,p=2", salt16, key80),
		ph("m=65536,t=3,p=2", strings.Repeat("A", 1<<20), key32),
	}
	for _, s := range bad {
		if _, err := parseHash(s); err == nil {
			t.Error("accepted", s[:min(len(s), 80)])
		}
	}
}

// TestPublishHistoryFailure: when the history copy can't be written, publish / remove still change the live file,
// the reply carries a warning and the audit entries say history_ok false with the reason.
func TestPublishHistoryFailure(t *testing.T) {
	e := newEnv(t)
	if err := os.WriteFile(filepath.Join(e.dir, "history"), []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.login()
	row := map[string]int{"file": 0, "id": 2, "field": 0x02, "value": 1}
	if code, out, _ := e.do("POST", "/ed/draft", map[string]any{"mode": "default", "rows": []any{row}}, nil); code != 200 {
		t.Fatal(code, out)
	}
	code, out, _ := e.do("POST", "/ed/publish", map[string]string{"mode": "default", "lock": "none"}, nil)
	if code != 200 || out["serial"].(float64) != 1 || !strings.Contains(fmt.Sprint(out["warning"]), "history copy was not") || liveFile(e) == nil {
		t.Fatal("publish", code, out)
	}
	_, d, _ := e.do("GET", "/ed/data", nil, nil)
	lock := d["live"].(map[string]any)["lock"].(string)
	if code, out, _ := e.do("POST", "/ed/remove", map[string]string{"mode": "default", "lock": lock}, nil); code != 200 || out["warning"] == nil || liveFile(e) != nil {
		t.Fatal("remove", code, out)
	}
	b, _ := os.ReadFile(filepath.Join(e.dir, "audit.log"))
	var n int
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var a map[string]any
		_ = json.Unmarshal(line, &a)
		if a["action"] == "publish" || a["action"] == "remove" {
			n++
			if a["history_ok"] != false || a["history"] == "" || strings.Contains(fmt.Sprint(a["history"]), e.dir) {
				t.Fatal(string(line))
			}
		}
	}
	if n != 2 {
		t.Fatal(string(b))
	}
}

// TestCorruptDraft: a corrupt draft file shows the real parse error (no path) and the page still loads; publish
// names the error instead of "no saved draft"; saving a draft replaces the file.
func TestCorruptDraft(t *testing.T) {
	e := newEnv(t)
	e.login()
	p := filepath.Join(e.dir, "drafts", "VDEE.draft.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"mode":"default","rows":[{"file":0,`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, d, _ := e.do("GET", "/ed/data", nil, nil)
	msg := fmt.Sprint(d["draft"].(map[string]any)["error"])
	if code != 200 || !strings.Contains(msg, "corrupt") || !strings.Contains(msg, "unexpected end of JSON input") || strings.Contains(msg, e.dir) {
		t.Fatal(code, msg)
	}
	code, out, _ := e.do("POST", "/ed/publish", map[string]string{"mode": "default", "lock": "none"}, nil)
	if code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "unexpected end of JSON input") {
		t.Fatal(code, out)
	}
	row := map[string]int{"file": 0, "id": 2, "field": 0x02, "value": 1}
	if code, out, _ := e.do("POST", "/ed/draft", map[string]any{"mode": "default", "rows": []any{row}}, nil); code != 200 {
		t.Fatal(code, out)
	}
	if _, d, _ := e.do("GET", "/ed/data", nil, nil); d["draft"].(map[string]any)["error"] != "" {
		t.Fatal(d["draft"])
	}
	if !strings.Contains(pageHTML, "same rows, new serial") {
		t.Fatal("rollback wording")
	}
}

// TestCheckFile: the start-up check: unreadable = error (with the run-as hint for the hash), group / other
// readable private files = warning, a public certificate = fine.
func TestCheckFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w, err := checkFile("password hash", p, true); err != nil || len(w) != 0 {
		t.Fatal(w, err)
	}
	_ = os.Chmod(p, 0o644)
	if w, err := checkFile("TLS key", p, true); err != nil || len(w) != 1 || !strings.Contains(w[0], "group / others") {
		t.Fatal(w, err)
	}
	if w, err := checkFile("TLS certificate", p, false); err != nil || len(w) != 0 {
		t.Fatal(w, err)
	}
	if _, err := checkFile("password hash", filepath.Join(dir, "missing"), true); err == nil || !strings.Contains(err.Error(), "not readable") {
		t.Fatal(err)
	}
	if _, err := checkFile("TLS key", dir, true); err == nil {
		t.Fatal("directory accepted")
	}
	if os.Getuid() == 0 { // as root: a file of another user is flagged
		_ = os.Chmod(p, 0o600)
		if err := os.Chown(p, 4321, 4321); err == nil {
			if w, err := checkFile("password hash", p, true); err != nil || len(w) != 1 || !strings.Contains(w[0], "uid 4321") {
				t.Fatal(w, err)
			}
		}
	} else { // root reads anything
		_ = os.Chmod(p, 0o000)
		if _, err := checkFile("password hash", p, true); err == nil || !strings.Contains(err.Error(), "sudo -u wwfc") {
			t.Fatal(err)
		}
	}
}

// Review of 6f3e3bb: the prune loop in fail compacted other keys' slices in place, so the map kept the old length over
// a rewritten backing array (duplicates). Exact sequence: A fails at t0, t0+1s, t0+14.5min; B fails at t0+15min.
func TestLimiterPruneKeepsOtherKeysExact(t *testing.T) {
	l := newLimiter()
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	fail := func(ip string, at time.Time) bool {
		k, _, ok := l.reserve(ip, at)
		if !ok {
			t.Fatalf("reserve %s at %v refused", ip, at.Sub(t0))
		}
		return l.fail(k, at)
	}
	a, b := "198.51.100.7", "203.0.113.9"
	fail(a, t0)
	fail(a, t0.Add(time.Second))
	fail(a, t0.Add(14*time.Minute+30*time.Second))
	fail(b, t0.Add(15*time.Minute))
	ka := limitKey(a)
	l.mu.Lock()
	got := append([]time.Time(nil), l.fails[ka]...)
	l.mu.Unlock()
	want := []time.Time{t0, t0.Add(time.Second), t0.Add(14*time.Minute + 30*time.Second)}
	if len(got) != len(want) {
		t.Fatalf("A's stored failures = %v, want %v", got, want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Fatalf("A's stored failure %d = %v, want %v (duplicates from in-place compaction?)", i, got[i], want[i])
		}
	}
	// at t0+15m+2s only t0+14.5min is still inside the window: three more failures make 4 real ones -> no lock
	for i := 2; i <= 4; i++ {
		if fail(a, t0.Add(15*time.Minute+time.Duration(i)*time.Second)) {
			t.Fatalf("A locked after %d failures inside the window (fewer than %d)", i, keyFailMax)
		}
	}
	if k, _, ok := l.reserve(a, t0.Add(15*time.Minute+5*time.Second)); !ok {
		t.Fatal("A refused with 4 real failures in the window")
	} else {
		l.cancel(k)
	}
	if !fail(a, t0.Add(15*time.Minute+6*time.Second)) {
		t.Fatal("the 5th real failure inside the window must lock A")
	}
}

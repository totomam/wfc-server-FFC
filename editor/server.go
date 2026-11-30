// Package editor serves the owner's balance editor: one self-contained page on its own HTTPS listener (TLS 1.3,
// password login, server-side sessions, CSRF tokens) that edits a draft of the live balance overlay (FFCO v1),
// shows what changes for players, and publishes / rolls back / removes overlays after the console-exact check of
// package ffcedit. It never serves the game API (/api/*): its mux holds only the routes below.
//
//	GET  /                 the page (shell; data needs a session)
//	POST /ed/login         {"password"}            -> {"csrf"} + cookie __Host-ffced
//	POST /ed/logout
//	GET  /ed/session       -> {"csrf", "modes", ...} while logged in
//	GET  /ed/data?mode=M   catalog, live overlay, draft (+ problems, diff), history
//	POST /ed/draft         {"mode", "rows"}        save the draft -> problems + diff
//	POST /ed/publish       {"mode", "lock"}        draft -> live (new serial)
//	POST /ed/rollback      {"mode", "entry", "lock"} history entry -> live (new serial, same rows)
//	POST /ed/remove        {"mode", "lock"}        no overlay (base values)
//
// Every POST needs the session's X-CSRF-Token (login excepted) and a same-origin Origin / Sec-Fetch-Site.
package editor

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
	"wwfc/common"
	"wwfc/connlimit"
	"wwfc/ffcboot"
	"wwfc/ffcedit"
	"wwfc/ffctable"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

const (
	cookieName  = "__Host-ffced"
	bodyMax     = 256 << 10
	maxPassword = 1024
	game        = "VDEE"
)

// Options configure a Server (StartServer fills them from config.xml).
type Options struct {
	CatalogDir   string
	BootDir      string // stage-0 package dir (manifests + parts); "" = ffcboot.Dir
	Dir          string // overlays + history + drafts + audit.log; "" = ffctable.Dir (live)
	PasswordHash string // argon2id PHC string
	Idle, MaxAge time.Duration
	Now          func() time.Time
}

// Server is the editor's handler state.
type Server struct {
	opt      Options
	hash     *argonHash
	catalogs ffcedit.Loader
	sess     *sessions
	lim      *limiter
	audit    *auditLog
	mu       sync.Mutex    // publish / rollback / remove / draft writes
	loginSem chan struct{} // bounds concurrent argon2 runs (64 MiB each)
	verify   func(pw string) bool
	wait     func(ctx context.Context, d time.Duration) bool // the global login delay; false = request gone
}

// New checks the options and returns a Server.
func New(opt Options) (*Server, error) {
	h, err := parseHash(opt.PasswordHash)
	if err != nil {
		return nil, err
	}
	if opt.Idle <= 0 || opt.MaxAge <= 0 {
		return nil, errors.New("session timeouts must be > 0")
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	s := &Server{opt: opt, hash: h, sess: newSessions(opt.Idle, opt.MaxAge), lim: newLimiter(), loginSem: make(chan struct{}, 2)}
	s.audit = &auditLog{dir: s.dir}
	s.verify = h.verify
	s.wait = sleepCtx
	return s, nil
}

// sleepCtx waits d (no lock held, nothing else blocked) or until ctx ends; false when ctx ended first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *Server) dir() string {
	if s.opt.Dir != "" {
		return s.opt.Dir
	}
	return ffctable.Dir
}

func (s *Server) bootDir() string {
	if s.opt.BootDir != "" {
		return s.opt.BootDir
	}
	return ffcboot.Dir
}

// TLSConfig is the listener's TLS configuration: TLS 1.3 only.
func TLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
}

// NewHTTPServer wraps the handler with the editor's timeouts and limits.
func NewHTTPServer(addr string, h http.Handler, tc *tls.Config) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		TLSConfig:         tc,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

var (
	srvMu   sync.Mutex
	running *http.Server
)

// runAsHint tells how to create the hash file so the service can read it.
const runAsHint = "run wwfc -editor-passwd as the service user, e.g. sudo -u wwfc /path/wwfc -editor-passwd /opt/wfc/editor/passwd.hash"

// checkFile is the start-up check of a file the editor needs: an error (fatal) when this process can't read it,
// warnings when a private file (password hash, TLS key) is readable by group / others or owned by another user.
func checkFile(what, path string, private bool) (warns []string, err error) {
	f, err := os.Open(path)
	if err != nil {
		var pe *os.PathError
		reason := err.Error()
		if errors.As(err, &pe) {
			reason = pe.Err.Error()
		}
		msg := fmt.Sprintf("%s %s is not readable by this process (uid %d): %s", what, path, os.Getuid(), reason)
		if errors.Is(err, os.ErrPermission) && what == "password hash" {
			msg += "; " + runAsHint
		}
		return nil, errors.New(msg)
	}
	st, err := f.Stat()
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %v", what, path, err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%s %s is a directory", what, path)
	}
	if private && st.Mode().Perm()&0o077 != 0 {
		warns = append(warns, fmt.Sprintf("%s %s is readable by group / others (mode %04o): chmod 600 it", what, path, st.Mode().Perm()))
	}
	if uid, ok := fileUID(st); ok && private && uid != os.Getuid() {
		warns = append(warns, fmt.Sprintf("%s %s is owned by uid %d, the service runs as uid %d: chown it to the service user", what, path, uid, os.Getuid()))
	}
	return warns, nil
}

// StartServer starts the editor listener when <balanceEditor><enabled> is true. It refuses to start (error log)
// without a certificate, key or password hash. It never blocks.
func StartServer(_ bool) {
	cfg := common.GetConfig().BalanceEditor
	if !cfg.Enabled {
		return
	}
	fail := func(msg ...any) { logging.Error("EDITOR", append([]any{"balance editor not started:"}, msg...)...) }
	if cfg.CertPath == "" || cfg.KeyPath == "" {
		fail("certPath and keyPath are required")
		return
	}
	for _, f := range []struct {
		what, path string
		private    bool
	}{{"password hash", cfg.PasswordHashPath, true}, {"TLS certificate", cfg.CertPath, false}, {"TLS key", cfg.KeyPath, true}} {
		warns, err := checkFile(f.what, f.path, f.private)
		for _, w := range warns {
			logging.Warn("EDITOR", w)
		}
		if err != nil {
			fail(err)
			return
		}
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertPath, cfg.KeyPath)
	if err != nil {
		fail("certificate:", err)
		return
	}
	hb, err := os.ReadFile(cfg.PasswordHashPath)
	if err != nil {
		fail("password hash file unreadable (create it as the service user: sudo -u <service user> /path/wwfc -editor-passwd", cfg.PasswordHashPath+")")
		return
	}
	s, err := New(Options{CatalogDir: cfg.CatalogDir, Dir: cfg.Dir, PasswordHash: string(hb),
		Idle: time.Duration(cfg.IdleMinutes) * time.Minute, MaxAge: time.Duration(cfg.MaxHours) * time.Hour})
	if err != nil {
		fail(err)
		return
	}
	addr := net.JoinHostPort(cfg.Address, strconv.Itoa(cfg.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fail("listen", addr, err)
		return
	}
	ln = connlimit.NewListener(ln, cfg.MaxConns, cfg.MaxConnsPerIP) // over a cap: closed at once (see connlimit.Listener)
	srv := NewHTTPServer(addr, s.Handler(), TLSConfig(cert))
	srvMu.Lock()
	running = srv
	srvMu.Unlock()
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logging.Error("EDITOR", "serve:", err)
		}
	}()
	where := "live table dir"
	if cfg.Dir != "" {
		where = cfg.Dir
	}
	logging.Notice("EDITOR", "Balance editor on", aurora.BrightCyan("https://"+addr), "writes to", aurora.Cyan(where),
		"max connections", aurora.Cyan(cfg.MaxConns), "per IP / IPv6 /64", aurora.Cyan(cfg.MaxConnsPerIP))
}

// Shutdown stops the editor listener.
func Shutdown() {
	srvMu.Lock()
	srv := running
	running = nil
	srvMu.Unlock()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

// ---- HTTP plumbing ----

// Handler returns the editor's handler (security headers, body limit, POST checks, routes).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handlePage)
	mux.HandleFunc("/ed/login", s.handleLogin)
	mux.HandleFunc("/ed/logout", s.handleLogout)
	mux.HandleFunc("/ed/session", s.handleSession)
	mux.HandleFunc("/ed/data", s.handleData)
	mux.HandleFunc("/ed/draft", s.handleDraft)
	mux.HandleFunc("/ed/publish", s.handlePublish)
	mux.HandleFunc("/ed/rollback", s.handleRollback)
	mux.HandleFunc("/ed/remove", s.handleRemove)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		r.Body = http.MaxBytesReader(w, r.Body, bodyMax)
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		case http.MethodPost:
			if !sameOrigin(r) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request refused"})
				return
			}
			if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
				writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "JSON only"})
				return
			}
		default:
			h.Set("Allow", "GET, HEAD, POST")
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// sameOrigin: Origin (when sent) must be this host over https, Sec-Fetch-Site (when sent) must be same-origin, and
// at least one of them must be sent.
func sameOrigin(r *http.Request) bool {
	o, sfs := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
	if o == "" && sfs == "" {
		return false
	}
	if o != "" && o != "https://"+r.Host {
		return false
	}
	return sfs == "" || sfs == "same-origin"
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		code, b = http.StatusInternalServerError, []byte(`{"error":"encode"}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

func errJSON(w http.ResponseWriter, code int, f string, a ...any) {
	writeJSON(w, code, map[string]string{"error": fmt.Sprintf(f, a...)})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			errJSON(w, http.StatusRequestEntityTooLarge, "request too large")
		} else {
			errJSON(w, http.StatusBadRequest, "bad JSON")
		}
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		errJSON(w, http.StatusBadRequest, "bad JSON")
		return false
	}
	return true
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func onlyMethod(w http.ResponseWriter, r *http.Request, m string) bool {
	if r.Method == m || (m == http.MethodGet && r.Method == http.MethodHead) {
		return true
	}
	w.Header().Set("Allow", m)
	errJSON(w, http.StatusMethodNotAllowed, "method")
	return false
}

// authed returns the request's session (and, for POST, checks the CSRF token); it answers 401 / 403 itself.
func (s *Server) authed(w http.ResponseWriter, r *http.Request) (*session, string) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		errJSON(w, http.StatusUnauthorized, "login required")
		return nil, ""
	}
	v := s.sess.get(c.Value, s.opt.Now())
	if v == nil {
		errJSON(w, http.StatusUnauthorized, "login required")
		return nil, ""
	}
	if r.Method == http.MethodPost && !csrfOK(v, r.Header.Get("X-CSRF-Token")) {
		errJSON(w, http.StatusForbidden, "bad CSRF token")
		return nil, ""
	}
	return v, c.Value
}

func setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode})
}

// ---- login / logout / session ----

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodPost) {
		return
	}
	ip := clientIP(r)
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	// The failure slot is reserved before argon2 runs and refunded on success: parallel guesses can't all pass.
	key, delay, allowed := s.lim.reserve(ip, s.opt.Now())
	if !allowed {
		errJSON(w, http.StatusTooManyRequests, "too many failed logins from your network: locked, try again later")
		return
	}
	if delay > 0 && !s.wait(r.Context(), delay) {
		s.lim.cancel(key)
		return
	}
	ok := false
	if len(req.Password) <= maxPassword {
		select {
		case s.loginSem <- struct{}{}:
		case <-r.Context().Done():
			s.lim.cancel(key)
			return
		}
		ok = s.verify(req.Password)
		<-s.loginSem
	}
	now := s.opt.Now()
	if !ok {
		locked := s.lim.fail(key, now)
		_ = s.audit.write(auditEntry{Time: now, IP: ip, Action: "login_failed"})
		logging.Warn("EDITOR", "login failed from", aurora.Cyan(ip))
		if locked {
			_ = s.audit.write(auditEntry{Time: now, IP: ip, Action: "login_lockout", Note: "key " + key})
			logging.Warn("EDITOR", "login locked for", aurora.Cyan(key), "after failures from", aurora.Cyan(ip))
		}
		errJSON(w, http.StatusUnauthorized, "wrong password")
		return
	}
	s.lim.success(key)
	id, csrf := s.sess.create(ip, now)
	setCookie(w, id, int(s.opt.MaxAge/time.Second))
	_ = s.audit.write(auditEntry{Time: now, IP: ip, Action: "login"})
	logging.Notice("EDITOR", "login from", aurora.Cyan(ip))
	writeJSON(w, http.StatusOK, map[string]string{"csrf": csrf})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodPost) {
		return
	}
	_, id := s.authed(w, r)
	if id == "" {
		return
	}
	s.sess.remove(id)
	setCookie(w, "", -1)
	_ = s.audit.write(auditEntry{Time: s.opt.Now(), IP: clientIP(r), Action: "logout"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodGet) {
		return
	}
	v, _ := s.authed(w, r)
	if v == nil {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"csrf":      v.csrf,
		"modes":     ffcedit.CatalogModes(s.opt.CatalogDir, game),
		"live_dir":  s.opt.Dir == "" || s.opt.Dir == ffctable.Dir,
		"idle_min":  int(s.opt.Idle / time.Minute),
		"max_hours": int(s.opt.MaxAge / time.Hour),
	})
}

package editor

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"sync"
	"time"
)

// ---- login rate limit + lockout ----

const (
	ipFailMax     = 5                // failures per IP ...
	ipFailWindow  = 15 * time.Minute // ... within this window
	ipLockFor     = time.Hour        // lock that IP this long
	allFailMax    = 20               // failures from everyone ...
	allFailWindow = time.Hour        // ... within this window
	allLockFor    = time.Hour        // lock the login for everyone this long
)

type limiter struct {
	mu      sync.Mutex
	fails   map[string][]time.Time // per IP, inside ipFailWindow
	all     []time.Time            // everyone, inside allFailWindow
	ipLock  map[string]time.Time   // IP -> locked until
	allLock time.Time              // everyone locked until
}

func newLimiter() *limiter {
	return &limiter{fails: map[string][]time.Time{}, ipLock: map[string]time.Time{}}
}

// allowed: false while the IP or the whole login is locked.
func (l *limiter) allowed(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !now.Before(l.allLock) && !now.Before(l.ipLock[ip])
}

// fail records a failed login; it returns "ip" / "global" when this failure starts a lockout, else "".
func (l *limiter) fail(ip string, now time.Time) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	keep := func(ts []time.Time, win time.Duration) []time.Time {
		out := ts[:0]
		for _, t := range ts {
			if now.Sub(t) < win {
				out = append(out, t)
			}
		}
		return out
	}
	l.fails[ip] = append(keep(l.fails[ip], ipFailWindow), now)
	l.all = append(keep(l.all, allFailWindow), now)
	for k, until := range l.ipLock { // drop expired locks (bounded memory)
		if !now.Before(until) {
			delete(l.ipLock, k)
		}
	}
	for k, ts := range l.fails {
		if k != ip && len(keep(ts, ipFailWindow)) == 0 {
			delete(l.fails, k)
		}
	}
	what := ""
	if len(l.fails[ip]) >= ipFailMax {
		l.ipLock[ip] = now.Add(ipLockFor)
		delete(l.fails, ip)
		what = "ip"
	}
	if len(l.all) >= allFailMax {
		l.allLock = now.Add(allLockFor)
		l.all = nil
		what = "global"
	}
	return what
}

// success clears the IP's failure count.
func (l *limiter) success(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, ip)
}

// ---- sessions ----

type session struct {
	csrf    string
	ip      string
	created time.Time
	seen    time.Time
}

type sessions struct {
	mu      sync.Mutex
	m       map[string]*session
	idle    time.Duration
	maxAge  time.Duration
	maxSize int
}

func newSessions(idle, maxAge time.Duration) *sessions {
	return &sessions{m: map[string]*session{}, idle: idle, maxAge: maxAge, maxSize: 64}
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}

// create returns a new session id (32 random bytes, hex) and its CSRF token.
func (s *sessions) create(ip string, now time.Time) (id, csrf string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc(now)
	for len(s.m) >= s.maxSize { // one owner: drop the oldest session rather than grow
		var oldest string
		for k, v := range s.m {
			if oldest == "" || v.created.Before(s.m[oldest].created) {
				oldest = k
			}
		}
		delete(s.m, oldest)
	}
	id, csrf = randHex(32), randHex(32)
	s.m[id] = &session{csrf: csrf, ip: ip, created: now, seen: now}
	return id, csrf
}

func (s *sessions) expired(v *session, now time.Time) bool {
	return now.Sub(v.seen) >= s.idle || now.Sub(v.created) >= s.maxAge
}

func (s *sessions) gc(now time.Time) {
	for k, v := range s.m {
		if s.expired(v, now) {
			delete(s.m, k)
		}
	}
}

// get returns the live session for id (refreshing its idle timer), nil when unknown or expired.
func (s *sessions) get(id string, now time.Time) *session {
	if len(id) != 64 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.m[id]
	if v == nil {
		return nil
	}
	if s.expired(v, now) {
		delete(s.m, id)
		return nil
	}
	v.seen = now
	c := *v
	return &c
}

func (s *sessions) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
}

func csrfOK(v *session, token string) bool {
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(v.csrf)) == 1
}

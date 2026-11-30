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
	mu         sync.Mutex
	fails      map[string][]time.Time // per IP, inside ipFailWindow
	pending    map[string]int         // per IP: reserved failure slots of attempts still being verified
	all        []time.Time            // everyone, inside allFailWindow
	allPending int                    // everyone: reserved failure slots in flight
	ipLock     map[string]time.Time   // IP -> locked until
	allLock    time.Time              // everyone locked until
}

func newLimiter() *limiter {
	return &limiter{fails: map[string][]time.Time{}, pending: map[string]int{}, ipLock: map[string]time.Time{}}
}

func keepWithin(ts []time.Time, now time.Time, win time.Duration) []time.Time {
	out := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < win {
			out = append(out, t)
		}
	}
	return out
}

// reserve is called before a password is verified. Under the limiter mutex it counts the attempt as a failure in
// advance (a reserved slot): it refuses (false) while the IP or the whole login is locked, or when the recorded
// failures plus the attempts still in flight already reach a limit, so parallel guesses cannot all pass the check
// before the first one is counted. On true the caller must settle the slot exactly once: fail, success or cancel.
func (l *limiter) reserve(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.allLock) || now.Before(l.ipLock[ip]) {
		return false
	}
	l.fails[ip] = keepWithin(l.fails[ip], now, ipFailWindow)
	l.all = keepWithin(l.all, now, allFailWindow)
	if len(l.fails[ip])+l.pending[ip] >= ipFailMax || len(l.all)+l.allPending >= allFailMax {
		return false
	}
	l.pending[ip]++
	l.allPending++
	return true
}

// release drops one reserved slot. Caller holds l.mu.
func (l *limiter) release(ip string) {
	if l.pending[ip] > 0 {
		l.pending[ip]--
		l.allPending--
	}
	if l.pending[ip] == 0 {
		delete(l.pending, ip)
	}
}

// fail turns a reserved slot into a recorded failure; it returns "ip" / "global" when this failure starts a
// lockout, else "".
func (l *limiter) fail(ip string, now time.Time) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release(ip)
	l.fails[ip] = append(keepWithin(l.fails[ip], now, ipFailWindow), now)
	l.all = append(keepWithin(l.all, now, allFailWindow), now)
	for k, until := range l.ipLock { // drop expired locks (bounded memory)
		if !now.Before(until) {
			delete(l.ipLock, k)
		}
	}
	for k, ts := range l.fails {
		if k != ip && len(keepWithin(ts, now, ipFailWindow)) == 0 {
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

// success refunds the reserved slot and clears the IP's failure count.
func (l *limiter) success(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release(ip)
	delete(l.fails, ip)
}

// cancel refunds the reserved slot of an attempt that was never verified (client gone).
func (l *limiter) cancel(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release(ip)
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

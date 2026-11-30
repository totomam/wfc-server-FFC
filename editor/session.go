package editor

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/netip"
	"sync"
	"time"
)

// ---- login rate limit + lockout ----
//
// Failures are counted per key: an IPv4 address, or the /64 of an IPv6 address (one subscriber usually gets a
// whole /64, so per-address counting would be trivial to dodge; IPv4-mapped IPv6 counts as its IPv4 address).
// keyFailMax failures of one key within keyFailWindow lock that key for keyLockFor. There is no global denial, so
// an attacker spread over many addresses can't lock the owner out: once slowAfter failures from everyone are
// recorded within slowWindow, every login attempt (right or wrong) first waits globalDelay before its password is
// checked, which caps the guessing rate without refusing a correct password.

const (
	keyFailMax    = 5                // failures per key ...
	keyFailWindow = 15 * time.Minute // ... within this window
	keyLockFor    = time.Hour        // lock that key this long
	slowAfter     = 20               // failures from everyone ...
	slowWindow    = time.Hour        // ... within this window slow every login down
	slowBase      = 250 * time.Millisecond
	slowMax       = 10 * time.Second
	allKeep       = 1024 // global failure times kept (the delay is at slowMax long before this)
)

// limitKey is the lockout key of a client address: IPv4 (incl. IPv4-mapped IPv6) as is, IPv6 as its /64.
func limitKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.WithZone("").Unmap()
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// globalDelay is the wait before a password check when f failures (plus attempts in flight) from everyone fall in
// slowWindow: 0 below slowAfter, else min(2^k * slowBase, slowMax) with k = f - slowAfter.
func globalDelay(f int) time.Duration {
	if f < slowAfter {
		return 0
	}
	k := f - slowAfter
	if k >= 6 { // 250 ms << 6 = 16 s, already over the cap (and no shift overflow)
		return slowMax
	}
	return min(slowBase<<k, slowMax)
}

type limiter struct {
	mu         sync.Mutex
	fails      map[string][]time.Time // per key, inside keyFailWindow
	pending    map[string]int         // per key: reserved failure slots of attempts still being verified
	all        []time.Time            // everyone, inside slowWindow (at most allKeep)
	allPending int                    // everyone: reserved failure slots in flight
	locks      map[string]time.Time   // key -> locked until
}

func newLimiter() *limiter {
	return &limiter{fails: map[string][]time.Time{}, pending: map[string]int{}, locks: map[string]time.Time{}}
}

// keepWithin returns the timestamps younger than win in a NEW slice: compacting in place (ts[:0]) would rewrite the
// backing array that the map still holds with its old length, giving another key duplicate entries (review 6f3e3bb).
func keepWithin(ts []time.Time, now time.Time, win time.Duration) []time.Time {
	var out []time.Time
	for _, t := range ts {
		if now.Sub(t) < win {
			out = append(out, t)
		}
	}
	return out
}

// reserve is called before a password is verified. Under the limiter mutex it counts the attempt as a failure in
// advance (a reserved slot): it refuses (ok false) while the client's key is locked or when the key's recorded
// failures plus its attempts still in flight already reach keyFailMax, so parallel guesses cannot all pass the
// check before the first one is counted. It also returns the global delay to wait (without holding any lock)
// before verifying. On ok the caller must settle the slot exactly once: fail, success or cancel with key.
func (l *limiter) reserve(ip string, now time.Time) (key string, delay time.Duration, ok bool) {
	key = limitKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.locks[key]) {
		return key, 0, false
	}
	l.fails[key] = keepWithin(l.fails[key], now, keyFailWindow)
	if len(l.fails[key]) == 0 {
		delete(l.fails, key)
	}
	if len(l.fails[key])+l.pending[key] >= keyFailMax {
		return key, 0, false
	}
	l.all = keepWithin(l.all, now, slowWindow)
	delay = globalDelay(len(l.all) + l.allPending)
	l.pending[key]++
	l.allPending++
	return key, delay, true
}

// release drops one reserved slot. Caller holds l.mu.
func (l *limiter) release(key string) {
	if l.pending[key] > 0 {
		l.pending[key]--
		l.allPending--
	}
	if l.pending[key] == 0 {
		delete(l.pending, key)
	}
}

// fail turns a reserved slot into a recorded failure; it returns true when this failure locks the key.
func (l *limiter) fail(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release(key)
	l.fails[key] = append(keepWithin(l.fails[key], now, keyFailWindow), now)
	l.all = append(keepWithin(l.all, now, slowWindow), now)
	if len(l.all) > allKeep {
		l.all = append(l.all[:0], l.all[len(l.all)-allKeep:]...)
	}
	for k, until := range l.locks { // drop expired locks (bounded memory)
		if !now.Before(until) {
			delete(l.locks, k)
		}
	}
	for k, ts := range l.fails { // prune other keys: count only, delete when nothing is left (never rewrite in place)
		if k == key {
			continue
		}
		live := 0
		for _, t := range ts {
			if now.Sub(t) < keyFailWindow {
				live++
			}
		}
		if live == 0 {
			delete(l.fails, k)
		}
	}
	if len(l.fails[key]) >= keyFailMax {
		l.locks[key] = now.Add(keyLockFor)
		delete(l.fails, key)
		return true
	}
	return false
}

// success refunds the reserved slot and clears the key's failure count.
func (l *limiter) success(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release(key)
	delete(l.fails, key)
}

// cancel refunds the reserved slot of an attempt that was never verified (client gone).
func (l *limiter) cancel(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release(key)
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

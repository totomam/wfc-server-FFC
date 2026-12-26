package nas

import (
	"crypto/rand"
	"strings"
	"sync"
	"time"

	"wwfc/ffclimit"
)

// SSL session resumption for the DS exploit TLS path (SSLv3, RFC 6101 section 5.5 "abbreviated handshake").
//
// The DS SSL client (CPS, ov000 find_session_from_IP / cache_session / rcv_server_hello) keeps up to 4 sessions,
// one per server IP:port. When the server sends a non-empty 32-byte session ID in its ServerHello, the DS stores
// it with the master secret and offers it in its next ClientHello to the same address. If the server echoes the
// same ID, both sides skip the certificate + RSA key exchange (about 0.9 s of DS CPU each) and derive new keys
// from the cached master secret and the two new randoms.
//
// The cache lives in memory only (nothing survives a restart), is keyed by the random session ID alone, holds
// at most dsSessionMax entries and forgets an entry dsSessionTTL after the full handshake that created it.
// Session IDs and master secrets are never logged.

const (
	dsSessionIDLen    = 32
	dsSessionMaxPerIP = 32
	dsSessionMax      = 1024
	dsSessionTTL      = 12 * time.Hour // batch 146: was 10 minutes. A console forgets its session about 2 minutes after its last use
)

type dsSession struct {
	masterSecret [48]byte
	version      uint16
	cipherSuite  uint16
	created      time.Time
	ip           string // of the console, for its share of the cache
}

type dsSessionCache struct {
	mu      sync.Mutex
	max     int
	ttl     time.Duration
	now     func() time.Time
	entries map[[dsSessionIDLen]byte]*dsSession
}

func newDSSessionCache(max int, ttl time.Duration) *dsSessionCache {
	return &dsSessionCache{max: max, ttl: ttl, now: time.Now, entries: make(map[[dsSessionIDLen]byte]*dsSession)}
}

var dsSessions = newDSSessionCache(dsSessionMax, dsSessionTTL)

// newDSSessionID returns a fresh random session ID (crypto/rand).
func newDSSessionID() (id [dsSessionIDLen]byte, err error) {
	_, err = rand.Read(id[:])
	return
}

func (s *dsSession) wipe() {
	for i := range s.masterSecret {
		s.masterSecret[i] = 0
	}
}

// put stores a session after a verified full handshake. When the cache is full it drops expired entries
// first, then the oldest one. One address holds at most dsSessionMaxPerIP (its own oldest goes first), so it cannot push
// out the sessions of everybody else.
func (c *dsSessionCache) put(ip string, id [dsSessionIDLen]byte, masterSecret []byte, version, cipherSuite uint16) {
	if len(masterSecret) != 48 || c.max <= 0 {
		return
	}
	e := &dsSession{version: version, cipherSuite: cipherSuite, ip: ip}
	copy(e.masterSecret[:], masterSecret)

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	e.created = now
	if old, ok := c.entries[id]; ok {
		old.wipe()
		delete(c.entries, id)
	}
	var ownOldestK [dsSessionIDLen]byte
	var ownOldest *dsSession
	own := 0
	for k, v := range c.entries {
		if ip != "" && v.ip == ip {
			if own++; ownOldest == nil || v.created.Before(ownOldest.created) {
				ownOldestK, ownOldest = k, v
			}
		}
	}
	if own >= dsSessionMaxPerIP {
		ownOldest.wipe()
		delete(c.entries, ownOldestK)
	}
	if len(c.entries) >= c.max {
		for k, v := range c.entries {
			if now.Sub(v.created) >= c.ttl {
				v.wipe()
				delete(c.entries, k)
			}
		}
	}
	for len(c.entries) >= c.max {
		var oldestK [dsSessionIDLen]byte
		var oldest *dsSession
		for k, v := range c.entries {
			if oldest == nil || v.created.Before(oldest.created) {
				oldestK, oldest = k, v
			}
		}
		oldest.wipe()
		delete(c.entries, oldestK)
	}
	c.entries[id] = e
}

// get returns a copy of the master secret for a live session that matches the offered version and one of
// the offered cipher suites; ok is false on a miss, an expired entry or a mismatch (= do a full handshake).
func (c *dsSessionCache) get(id []byte, version uint16, offered []uint16) (masterSecret [48]byte, cipherSuite uint16, ok bool) {
	if len(id) != dsSessionIDLen {
		return
	}
	var k [dsSessionIDLen]byte
	copy(k[:], id)

	c.mu.Lock()
	defer c.mu.Unlock()
	e, found := c.entries[k]
	if !found {
		return
	}
	if c.now().Sub(e.created) >= c.ttl {
		e.wipe()
		delete(c.entries, k)
		return
	}
	if e.version != version {
		return
	}
	for _, cs := range offered {
		if cs == e.cipherSuite {
			return e.masterSecret, e.cipherSuite, true
		}
	}
	return
}

// drop forgets a session (a resumed handshake that failed its Finished check).
func (c *dsSessionCache) drop(id []byte) {
	if len(id) != dsSessionIDLen {
		return
	}
	var k [dsSessionIDLen]byte
	copy(k[:], id)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[k]; ok {
		e.wipe()
		delete(c.entries, k)
	}
}

// offerState says in a few words what a ClientHello offered, for the log (never the ID itself). Call it before get,
// which forgets an expired entry.
func (c *dsSessionCache) offerState(id []byte) string {
	if len(id) != dsSessionIDLen {
		return "no earlier session offered"
	}
	var k [dsSessionIDLen]byte
	copy(k[:], id)
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok {
		return "offered a session the server does not have"
	}
	age := c.now().Sub(e.created).Round(time.Second)
	if age >= c.ttl {
		return "offered an expired session, age " + age.String()
	}
	return "offered a known session, age " + age.String()
}

func (c *dsSessionCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// dsClientIP is the console's address in a handshake's module name ("NAS-TLS:ip:port").
func dsClientIP(moduleName string) string {
	return ffclimit.IPOf(strings.TrimPrefix(moduleName, "NAS-TLS:"))
}

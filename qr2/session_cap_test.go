package qr2

import (
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/sleep"
)

func cleanupSessionsByIP(t *testing.T, ip string) {
	t.Helper()
	t.Cleanup(func() {
		mutex.Lock()
		delete(sessionsByIP, ip)
		mutex.Unlock()
	})
}

// TestSetSessionDataCapsPerIP (code audit of release 2dcfbc3, tier 1 item 6): setSessionData refuses to create
// a new session once a client IP already has maxSessionsPerIP of them - each from a different source port, so
// the existing per-(IP,port) session map alone wouldn't catch this (an attacker spamming heartbeats from many
// ephemeral ports could otherwise create unbounded session objects for one IP).
func TestSetSessionDataCapsPerIP(t *testing.T) {
	const ip = "203.0.113.50"
	cleanupSessionsByIP(t, ip)

	var created []uint64
	t.Cleanup(func() {
		mutex.Lock()
		for _, addr := range created {
			removeSession(addr, false)
		}
		mutex.Unlock()
	})

	for i := 0; i < maxSessionsPerIP; i++ {
		addr := &net.UDPAddr{IP: net.ParseIP(ip), Port: 20000 + i}
		_, ok := setSessionData("TEST", addr, uint32(i), map[string]string{"gamename": "mariokartwii"})
		if !ok {
			t.Fatalf("expected session %d to be created (limit %d)", i+1, maxSessionsPerIP)
		}
		created = append(created, makeLookupAddr(addr.String()))
	}

	mutex.Lock()
	gotCount := sessionsByIP[ip]
	mutex.Unlock()
	if gotCount != maxSessionsPerIP {
		t.Fatalf("expected sessionsByIP[%q] = %d, got %d", ip, maxSessionsPerIP, gotCount)
	}

	// One more, from yet another port on the same IP: refused.
	overAddr := &net.UDPAddr{IP: net.ParseIP(ip), Port: 29999}
	if _, ok := setSessionData("TEST", overAddr, 9999, map[string]string{"gamename": "mariokartwii"}); ok {
		t.Fatalf("expected the %dth session from %s to be refused", maxSessionsPerIP+1, ip)
	}

	// A different IP is unaffected.
	otherAddr := &net.UDPAddr{IP: net.ParseIP("203.0.113.51"), Port: 20000}
	cleanupSessionsByIP(t, "203.0.113.51")
	if _, ok := setSessionData("TEST", otherAddr, 1, map[string]string{"gamename": "mariokartwii"}); !ok {
		t.Fatal("expected a different IP to be unaffected by another IP's cap")
	}
	mutex.Lock()
	removeSession(makeLookupAddr(otherAddr.String()), false)
	mutex.Unlock()

	// Freeing one slot (removeSession decrements sessionsByIP) makes room for exactly one more.
	mutex.Lock()
	removeSession(created[0], false)
	created = created[1:]
	mutex.Unlock()

	freedAddr := &net.UDPAddr{IP: net.ParseIP(ip), Port: 29998}
	if _, ok := setSessionData("TEST", freedAddr, 8888, map[string]string{"gamename": "mariokartwii"}); !ok {
		t.Fatal("expected a session to be allowed again after one was removed")
	}
	created = append(created, makeLookupAddr(freedAddr.String()))
}

// TestGetSessionServersReapsUnauthenticatedSooner (code audit of release 2dcfbc3, tier 1 item 6): a session
// that never completed the QR2 challenge must be reaped a couple of minutes after going quiet, not the full
// hour an authenticated session gets (which might just be between matches, not gone).
func TestGetSessionServersReapsUnauthenticatedSooner(t *testing.T) {
	now := time.Now().UTC().Unix()

	cases := []struct {
		name          string
		authenticated bool
		staleSeconds  int64
		wantRemoved   bool
	}{
		{"unauthenticated, 3 minutes stale: reaped", false, 3 * 60, true},
		{"unauthenticated, 90 seconds stale: not yet reaped", false, 90, false},
		{"authenticated, 3 minutes stale: not reaped (gets the full hour)", true, 3 * 60, false},
		{"authenticated, 61 minutes stale: reaped", true, 61 * 60, true},
	}

	mutex.Lock()
	addrs := map[string]uint64{}
	for i, c := range cases {
		addr := uint64(0x7f000001_0000) + uint64(i) // distinct, won't collide with any real session key
		sessions[addr] = &Session{
			Authenticated:   c.authenticated,
			LastKeepAlive:   now - c.staleSeconds,
			Data:            map[string]string{},
			Addr:            net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 40000 + i},
			messageAckWaker: &sleep.Waker{}, // removeSession asserts this unconditionally when reaping
			messageAckKey:   &atomic.Uint64{},
		}
		addrs[c.name] = addr
	}
	mutex.Unlock()
	t.Cleanup(func() {
		mutex.Lock()
		for _, addr := range addrs {
			delete(sessions, addr)
		}
		mutex.Unlock()
	})

	GetSessionServers()

	mutex.Lock()
	defer mutex.Unlock()
	for _, c := range cases {
		addr := addrs[c.name]
		_, stillExists := sessions[addr]
		if c.wantRemoved && stillExists {
			t.Errorf("%s: expected the session to be removed, but it still exists", c.name)
		}
		if !c.wantRemoved && !stillExists {
			t.Errorf("%s: expected the session to still exist, but it was removed", c.name)
		}
	}
}

// TestLoadSessionsRebuildsSessionsByIP (review of 975a919): sessions restored from state/qr2_sessions.gob must
// count toward their IP's cap exactly like sessions created by setSessionData, and removing them must bring the
// count back to zero (not negative).
func TestLoadSessionsRebuildsSessionsByIP(t *testing.T) {
	const ip = "203.0.113.51"
	const n = 3
	cleanupSessionsByIP(t, ip)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("state", 0755); err != nil {
		t.Fatal(err)
	}

	mutex.Lock()
	defer mutex.Unlock()
	savedSessions, savedBySearch := sessions, sessionBySearchID
	t.Cleanup(func() { sessions, sessionBySearchID = savedSessions, savedBySearch })

	sessions = map[uint64]*Session{}
	sessionBySearchID = map[uint64]*Session{}
	var lookups []uint64
	for i := 0; i < n; i++ {
		addr := net.UDPAddr{IP: net.ParseIP(ip), Port: 21000 + i}
		lookup := makeLookupAddr(addr.String())
		sessions[lookup] = &Session{SessionID: uint32(i), Addr: addr, SearchID: uint64(5000 + i), Data: map[string]string{}}
		lookups = append(lookups, lookup)
	}
	if err := saveSessions(); err != nil {
		t.Fatal(err)
	}

	sessions = map[uint64]*Session{}
	sessionBySearchID = map[uint64]*Session{}
	delete(sessionsByIP, ip)
	if err := loadSessions(); err != nil {
		t.Fatal(err)
	}
	if got := sessionsByIP[ip]; got != n {
		t.Fatalf("after loadSessions: sessionsByIP[%q] = %d, want %d", ip, got, n)
	}

	for _, lookup := range lookups {
		removeSession(lookup, false)
	}
	if got, ok := sessionsByIP[ip]; ok {
		t.Fatalf("after removing every restored session: sessionsByIP[%q] = %d, want no entry", ip, got)
	}
}

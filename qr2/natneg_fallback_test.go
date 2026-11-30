package qr2

import (
	"net"
	"testing"
	"time"
)

// newTestSession returns a minimal *Session with the given IP, inserted
// into the package-level sessions map under a throwaway key. The caller
// must register a cleanup to remove it.
func newTestSession(t *testing.T, ip string) *Session {
	t.Helper()

	session := &Session{
		Addr: net.UDPAddr{IP: net.ParseIP(ip), Port: 12345},
		Data: map[string]string{},
	}

	mutex.Lock()
	key := uint64(len(sessions)) + 1
	for sessions[key] != nil {
		key++
	}
	sessions[key] = session
	mutex.Unlock()

	t.Cleanup(func() {
		mutex.Lock()
		delete(sessions, key)
		mutex.Unlock()
	})

	return session
}

// putInGroupAsGuest makes guest a non-host member of host's group.
func putInGroupAsGuest(guest, host *Session) {
	group := host.groupPointer
	if group == nil {
		group = &Group{server: host, players: map[*Session]bool{host: true}}
		host.groupPointer = group
	}
	group.players[guest] = true
	guest.groupPointer = group
}

func TestFindGuestSessionByIP_Found(t *testing.T) {
	host := newTestSession(t, "203.0.113.1")
	guest := newTestSession(t, "203.0.113.2")
	putInGroupAsGuest(guest, host)

	found := findGuestSessionByIP(net.ParseIP("203.0.113.2"))
	if found != guest {
		t.Fatalf("expected to find the guest session, got %v", found)
	}
}

func TestFindGuestSessionByIP_NotFoundYet(t *testing.T) {
	// No session at all exists for this IP.
	found := findGuestSessionByIP(net.ParseIP("203.0.113.99"))
	if found != nil {
		t.Fatalf("expected no match, got %v", found)
	}
}

func TestFindGuestSessionByIP_Stale(t *testing.T) {
	// A session exists for this IP, but it isn't (or isn't any longer) in a
	// group - e.g. it already left, or never joined one. Should not match.
	newTestSession(t, "203.0.113.3")

	found := findGuestSessionByIP(net.ParseIP("203.0.113.3"))
	if found != nil {
		t.Fatalf("expected no match for a session with no group, got %v", found)
	}
}

func TestFindGuestSessionByIP_HostItselfExcluded(t *testing.T) {
	host := newTestSession(t, "203.0.113.4")
	guest := newTestSession(t, "203.0.113.5")
	putInGroupAsGuest(guest, host)

	// Looking up the host's own IP must not return the host itself.
	found := findGuestSessionByIP(net.ParseIP("203.0.113.4"))
	if found != nil {
		t.Fatalf("expected no match for a group's own host, got %v", found)
	}
}

func TestFindGuestSessionByIP_Ambiguous(t *testing.T) {
	host1 := newTestSession(t, "203.0.113.6")
	host2 := newTestSession(t, "203.0.113.8")
	guest1 := newTestSession(t, "203.0.113.7")
	guest2 := newTestSession(t, "203.0.113.7") // same IP as guest1, different session/group

	putInGroupAsGuest(guest1, host1)
	putInGroupAsGuest(guest2, host2)

	found := findGuestSessionByIP(net.ParseIP("203.0.113.7"))
	if found != nil {
		t.Fatalf("expected no match for an ambiguous IP (two candidate guests), got %v", found)
	}
}

func TestNatnegCookieFallback_SkipsIfRealMessageArrivedFirst(t *testing.T) {
	const cookie = 0xdeadbeef
	markNatnegCookieSent(cookie)
	t.Cleanup(func() {
		sentNatnegCookiesMutex.Lock()
		delete(sentNatnegCookies, cookie)
		sentNatnegCookiesMutex.Unlock()
	})

	start := time.Now()
	NatnegCookieFallback(cookie, "203.0.113.50:27901")
	elapsed := time.Since(start)

	// The retry loop sleeps in natnegFallbackRetryInterval-sized steps; a
	// near-instant return proves this hit the already-sent skip at entry
	// rather than looping at all.
	if elapsed > 50*time.Millisecond {
		t.Fatalf("expected an immediate skip when the real message already arrived, took %v", elapsed)
	}
}

func TestNatnegCookieFallback_GivesUpWhenGuestNeverFound(t *testing.T) {
	// Shrink the retry cadence so this test doesn't take 3 real seconds.
	origInterval, origDuration := natnegFallbackRetryInterval, natnegFallbackRetryDuration
	natnegFallbackRetryInterval = 5 * time.Millisecond
	natnegFallbackRetryDuration = 20 * time.Millisecond
	t.Cleanup(func() {
		natnegFallbackRetryInterval = origInterval
		natnegFallbackRetryDuration = origDuration
	})

	const cookie = 0xfeedface
	t.Cleanup(func() {
		sentNatnegCookiesMutex.Lock()
		delete(sentNatnegCookies, cookie)
		sentNatnegCookiesMutex.Unlock()
	})

	start := time.Now()
	// No session exists for this IP, so the lookup never succeeds and this
	// should give up once natnegFallbackRetryDuration has elapsed.
	NatnegCookieFallback(cookie, "203.0.113.123:27901")
	elapsed := time.Since(start)

	if elapsed < natnegFallbackRetryDuration {
		t.Fatalf("expected to retry for at least %v before giving up, took %v", natnegFallbackRetryDuration, elapsed)
	}

	if natnegCookieAlreadySent(cookie) {
		t.Fatalf("expected the cookie to remain unsent after giving up")
	}
}

func TestPushNatnegCookieFallback_SkipsUnauthenticatedHost(t *testing.T) {
	// A guest is found, but its group's host session isn't QR2-authenticated
	// yet: the push must not be attempted (and must not panic trying to
	// reach the real send transport, which isn't set up in this test).
	host := newTestSession(t, "203.0.113.210")
	guest := newTestSession(t, "203.0.113.211")
	putInGroupAsGuest(guest, host)

	host.Authenticated = false

	const cookie = 0x55667788
	t.Cleanup(func() {
		sentNatnegCookiesMutex.Lock()
		delete(sentNatnegCookies, cookie)
		sentNatnegCookiesMutex.Unlock()
	})

	pushNatnegCookieFallback(cookie, guest, time.Now())

	if natnegCookieAlreadySent(cookie) {
		t.Fatalf("expected no push (and no cookie-sent marking) for an unauthenticated host")
	}
}

func TestPushNatnegCookieFallback_SkipsHostWithoutDeviceAuth(t *testing.T) {
	host := newTestSession(t, "203.0.113.212")
	guest := newTestSession(t, "203.0.113.213")
	putInGroupAsGuest(guest, host)

	host.Authenticated = true
	host.Data["dwc_pid"] = "12345"
	host.login = &LoginInfo{ProfileID: 12345, DeviceAuthenticated: false}

	const cookie = 0x99aabbcc
	t.Cleanup(func() {
		sentNatnegCookiesMutex.Lock()
		delete(sentNatnegCookies, cookie)
		sentNatnegCookiesMutex.Unlock()
	})

	pushNatnegCookieFallback(cookie, guest, time.Now())

	if natnegCookieAlreadySent(cookie) {
		t.Fatalf("expected no push (and no cookie-sent marking) for a host that isn't device-authenticated")
	}
}

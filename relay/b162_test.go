package relay

import (
	"net"
	"testing"
	"time"

	"wwfc/relay/xplay"
)

// The relay connects out to the address it knows for the player who is missing, whoever pinged first.
func TestB162KnownAddressFirst(t *testing.T) {
	a := func(ip byte, port int) *net.UDPAddr { return &net.UDPAddr{IP: net.IPv4(10, 0, 0, ip), Port: port} }
	p := &pair{ipA: net.IPv4(10, 0, 0, 1), ipB: net.IPv4(10, 0, 0, 2)}
	as := []*net.UDPAddr{a(9, 1), a(2, 2)}
	if got := knownFirst(as, p, 1); got[0] != as[1] || got[1] != as[0] || len(got) != 2 {
		t.Errorf("player 1: %v", got)
	}
	if got := knownFirst(as, p, 0); got[0] != as[0] || len(got) != 2 {
		t.Errorf("nobody at the known address: %v", got)
	}
	if got := knownFirst(as, &pair{}, 1); got[0] != as[0] || len(got) != 2 {
		t.Errorf("address not known: %v", got)
	}
}

func pingFirst(t *testing.T, c *simConsole, cookie uint32) {
	t.Helper()
	_, _ = c.conn.Write(natPing(3, cookie, 0))
	c.waitFor(t, "ping reply", func(d []byte) bool { return isNatneg(d) })
}

// After a match that was up has ended, a new connection does not get into it, and the match is finished and remembered as heard.
func TestB162EndedMatchTakesNoNewConnection(t *testing.T) {
	r := liveRelay(t)
	const cookie = 0x162
	r.ExpectPairCookie(cookie, 100, xplay.US, 200, xplay.US)
	a, b := dialConsole(t, r.LocalAddr(), 100, 1), dialConsole(t, r.LocalAddr(), 200, 2)
	defer a.conn.Close()
	defer b.conn.Close()
	for _, c := range []*simConsole{a, b} {
		pingFirst(t, c, cookie)
	}
	a.handshake()
	b.handshake()
	a.sendApp(gm(0x100b9, 1))
	b.recvApp()
	b.sendApp(gm(0x100b6, 0))
	a.recvApp()
	r.mu.Lock()
	p := r.pairs[100]
	var out []outPacket
	p.links[0].closedWhy(&out, "close")
	late := newLink(r, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: a.conn.LocalAddr().(*net.UDPAddr).Port}, "late")
	late.bindToPair(100)
	bound := late.bound
	r.mu.Unlock()
	if bound {
		t.Fatal("a new connection got into the ended match")
	}
	waitFor(t, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return !r.active[p] })
	if !r.Heard(cookie) {
		t.Error("a match that ended a moment ago counts as never heard from")
	}
	r.mu.Lock()
	r.heardDone[cookie] = time.Now().Add(-2 * heardKeep)
	r.mu.Unlock()
	if r.Heard(cookie) {
		t.Error("remembered for too long")
	}
}

// A match that never was up can still be joined after a failed first try.
func TestB162FailedFirstTryMayRepeat(t *testing.T) {
	r := liveRelay(t)
	r.ExpectPairCookie(0x163, 100, xplay.US, 200, xplay.US)
	a := dialConsole(t, r.LocalAddr(), 100, 1)
	defer a.conn.Close()
	pingFirst(t, a, 0x163)
	a.handshake()
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []outPacket
	p := r.pairs[100]
	p.links[0].closedWhy(&out, "close")
	again := newLink(r, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: a.conn.LocalAddr().(*net.UDPAddr).Port}, "again")
	again.bindToPair(100)
	if !again.bound {
		t.Fatal("the second try is refused")
	}
}

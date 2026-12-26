package relay

import (
	"net"
	"testing"
	"time"

	"wwfc/relay/xplay"
)

// The relay does not connect out for a match that has ended.
func TestB164NoDialAfterTheEnd(t *testing.T) {
	r := liveRelay(t)
	r.ExpectPairCookie(0x164, 100, xplay.US, 200, xplay.US)
	a := dialConsole(t, r.LocalAddr(), 100, 1)
	defer a.conn.Close()
	pingFirst(t, a, 0x164)
	a.handshake()
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.pairs[100]
	r.pingAddrs[0x164] = append(r.pingAddrs[0x164], &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9})
	var out []outPacket
	later := time.Now().Add(time.Minute)
	p.dialed, p.over = false, true
	r.maybeDial(p, later, &out)
	if p.dialed {
		t.Fatal("it connects out although the match has ended")
	}
	p.over = false
	r.maybeDial(p, later, &out)
	if !p.dialed {
		t.Fatal("it does not connect out for a running match: this test proves nothing")
	}
}

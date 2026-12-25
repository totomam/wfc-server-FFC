package qr2

import (
	"net"
	"testing"
)

// Batch 151: while a console's new session has not answered its challenge, its self-lookup waits, although the old session is
// still there; it does not wait for a session that is gone.
func TestSelfLookupWaitsForTheNewSession(t *testing.T) {
	const pid = 7401
	v := session97("127.0.0.1", 40151, "7401", 1)
	drop97(t, v)
	state := func(step string, want bool) {
		t.Helper()
		if has, auth := SessionAuthState(pid); !has || auth != want {
			t.Fatalf("%s: session %v, authenticated %v, want %v", step, has, auth, want)
		}
	}
	open := func(port int) *Session {
		t.Helper()
		from := net.UDPAddr{IP: net.ParseIP("127.0.0.1").To4(), Port: port}
		pkt := append([]byte{3, 9, 9, 9, 9}, []byte("gamename\x00dental2ds\x00dwc_pid\x007401\x00publicip\x000\x00")...)
		buf := make([]byte, 1024)
		copy(buf, pkt)
		waitGroup.Add(1)
		handleConnection(udp97(t), from, buf, len(pkt))
		mutex.Lock()
		defer mutex.Unlock()
		return sessions[makeLookupAddr(from.String())]
	}
	state("old session only", true)
	n := open(50151)
	state("new session, no answer yet", false)
	mutex.Lock()
	removeSession(makeLookupAddr(n.Addr.String()), false)
	mutex.Unlock()
	state("new session gone", true)
	n = open(50152)
	state("another new session", false)
	mutex.Lock()
	n.Authenticated = true
	n.claimProfile("TEST")
	mutex.Unlock()
	drop97(t, n)
	state("new session has answered", true)
	if n.login.claim != nil {
		t.Fatal("the claim was kept")
	}
}

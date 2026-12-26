package qr2

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func hb167(sid byte, kv string) []byte { return append([]byte{3, 0, 0, 0, sid}, kv...) }

func feed167(c net.PacketConn, from net.UDPAddr, pkt []byte) {
	buf := make([]byte, 1024)
	copy(buf, pkt)
	waitGroup.Add(1)
	handleConnection(c, from, buf, len(pkt))
}

func at167(ip string, p int) net.UDPAddr { return net.UDPAddr{IP: net.ParseIP(ip).To4(), Port: p} }

func session167(a net.UDPAddr) *Session {
	mutex.Lock()
	defer mutex.Unlock()
	return sessions[makeLookupAddr(a.String())]
}

func clean167(a net.UDPAddr) {
	mutex.Lock()
	removeSession(makeLookupAddr(a.String()), false)
	mutex.Unlock()
}

// Nobody is disconnected by a packet from a session that has proven nothing.
func TestB167NoKickBeforeProof(t *testing.T) {
	old := gpErrorCallback
	defer func() { gpErrorCallback = old }()
	kicked := 0
	gpErrorCallback = func(uint32, string) { kicked++ }
	v := session97("127.0.0.1", 41001, "8001", 1)
	drop97(t, v)
	a := at167("127.0.9.9", 5555)
	defer clean167(a)
	feed167(udp97(t), a, hb167(9, "gamename\x00mariokartwii\x00rk\x00vs\x00ev\x000\x00dwc_pid\x008001\x00"))
	if kicked != 0 {
		t.Error("kicked")
	}
}

// Without a key there is no proof, and a session keeps its game.
func TestB167GameNeedsKey(t *testing.T) {
	oldKey, oldEnforced := gameSecretKey, challengeEnforced
	defer func() { gameSecretKey, challengeEnforced = oldKey, oldEnforced }()
	gameSecretKey = func(n string) string { return map[string]string{"dental2ds": "NQP31X"}[n] }
	challengeEnforced = true
	v := session97("127.0.0.1", 41011, "8011", 1)
	drop97(t, v)
	f := at167("127.0.0.1", 41999)
	defer clean167(f)
	c := udp97(t)
	feed167(c, f, hb167(9, "gamename\x00nosuchgame\x00dwc_pid\x008011\x00"))
	time.Sleep(20 * time.Millisecond)
	feed167(c, f, []byte{1, 0, 0, 0, 9, 'x', 0})
	if s := session167(f); s != nil && s.Authenticated {
		t.Error("authenticated")
	}
	if session167(v.Addr) != v {
		t.Error("the real session is gone")
	}
	mutex.Lock()
	v.Data["gamename"] = "dental2ds"
	mutex.Unlock()
	feed167(c, v.Addr, hb167(1, "gamename\x00othergame\x00"))
	mutex.Lock()
	defer mutex.Unlock()
	if v.Data["gamename"] != "dental2ds" {
		t.Error("the game changed")
	}
}

// A packet with another session ID changes nothing.
func TestB167SessionID(t *testing.T) {
	v := session97("127.0.0.1", 41021, "8021", 77)
	drop97(t, v)
	c := udp97(t)
	feed167(c, v.Addr, []byte{8, 1, 2, 3, 4})
	if v.SessionID != 77 {
		t.Error("changed by a keepalive")
	}
	feed167(c, v.Addr, hb167(200, "statechanged\x002\x00"))
	if session167(v.Addr) == nil {
		t.Error("closed by another session ID")
	}
	feed167(c, v.Addr, hb167(77, "statechanged\x002\x00"))
	if session167(v.Addr) != nil {
		t.Error("its own shutdown is ignored")
	}
}

func TestB167SessionCap(t *testing.T) {
	old := maxSessions
	defer func() { maxSessions = old }()
	v := session97("127.0.0.1", 41031, "8031", 1)
	drop97(t, v)
	mutex.Lock()
	maxSessions = len(sessions) + 5
	limit := maxSessions
	mutex.Unlock()
	c := udp97(t)
	for i := range 50 {
		a := at167(fmt.Sprintf("127.1.0.%d", i+1), 5000)
		defer clean167(a)
		feed167(c, a, hb167(1, "gamename\x00x\x00"))
	}
	mutex.Lock()
	n := len(sessions)
	mutex.Unlock()
	if n > limit || session167(v.Addr) != v {
		t.Errorf("%d sessions, limit %d, proven one kept: %v", n, limit, session167(v.Addr) == v)
	}
}

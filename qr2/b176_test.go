package qr2

import (
	"net"
	"sync"
	"testing"
	"time"

	"wwfc/common"
)

type sent176 struct {
	net.PacketConn
	mu sync.Mutex
	p  [][]byte
}

func (c *sent176) WriteTo(p []byte, _ net.Addr) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.p = append(c.p, append([]byte{}, p...))
	return len(p), nil
}

func (c *sent176) count(typ, id byte) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.p {
		if p[2] == typ && p[6] == id {
			n++
		}
	}
	return n
}

// A new session ID at the address of a running session takes over only with the answer to its challenge.
func TestNewSessionIDNeedsProof(t *testing.T) {
	oldKey, oldRetry := gameSecretKey, nextRetry
	defer func() { gameSecretKey, nextRetry = oldKey, oldRetry }()
	gameSecretKey = func(string) string { return "NQP31X" }
	nextRetry = 10 * time.Millisecond
	v := session97("127.0.0.1", 41761, "8761", 1)
	drop97(t, v)
	v.Challenge = "abcdef007F0000010000"
	c := &sent176{}
	hb := "gamename\x00dental2ds\x00dwc_pid\x008761\x00dwc_mtype\x003\x00publicip\x001\x00\x00"
	state := func() (uint32, string) {
		mutex.Lock()
		defer mutex.Unlock()
		return v.SessionID, v.Data["dwc_mtype"]
	}
	feed167(c, v.Addr, hb167(2, hb))
	if id, m := state(); id != 1 || m != "0" {
		t.Fatal("taken over without proof:", id, m)
	}
	time.Sleep(100 * time.Millisecond)
	if n := c.count(ChallengeRequest, 2); n != 1+nextRetries {
		t.Errorf("%d challenges, want %d", n, 1+nextRetries)
	}
	feed167(c, v.Addr, hb167(2, "statechanged\x002\x00\x00"))
	feed167(c, v.Addr, append([]byte{ChallengeRequest, 0, 0, 0, 2}, "wrong\x00"...))
	feed167(c, v.Addr, append([]byte{ChallengeRequest, 0, 0, 0, 3}, "wrong\x00"...))
	if id, _ := state(); id != 1 || session167(v.Addr) != v {
		t.Fatal("changed by a wrong answer or a goodbye")
	}
	feed167(c, v.Addr, append([]byte{ChallengeRequest, 0, 0, 0, 2}, gsChallengeResponse("NQP31X", v.Challenge)+"\x00"...))
	if id, m := state(); id != 2 || m != "3" || session167(v.Addr) != v || !v.Authenticated {
		t.Fatal("not taken over:", id, m)
	}
	if c.count(ClientRegisteredReply, 2) != 1 {
		t.Error("no registered reply")
	}
	feed167(c, v.Addr, hb167(2, "statechanged\x002\x00\x00"))
	if session167(v.Addr) != nil {
		t.Error("its goodbye is ignored")
	}
}

// A session at the login's address is not replaced from a neighbouring address; one elsewhere is, and so is a silent one.
func TestNeighbourDoesNotReplace(t *testing.T) {
	oldMode := ipCheckMode
	ipCheckMode = IPCheckEnforce
	defer func() { ipCheckMode = oldMode }()
	v := session97("192.0.2.1", 41762, "8762", 1)
	drop97(t, v)
	claim := func() bool {
		s := &Session{Addr: at167("192.0.2.9", 5000), Data: map[string]string{"gamename": "dental2ds"}}
		mutex.Lock()
		defer mutex.Unlock()
		ok := s.setProfileID("T", "8762", "192.0.2.9")
		v.login.claim = nil
		return ok
	}
	if claim() {
		t.Error("claimed")
	}
	v.LastKeepAlive -= 100
	if !claim() {
		t.Error("a silent session still blocks")
	}
	v.LastKeepAlive += 100
	v.login.GPPublicIP = "192.0.2.5:1"
	if !claim() {
		t.Error("a session at another address blocks")
	}
}

// A RESV_OK the server does not take is not passed on; other answers and other games are as before.
func TestResvOKNotTakenIsNotPassedOn(t *testing.T) {
	a, b := session97("192.0.2.1", 41763, "8763", 1), session97("198.51.100.1", 41764, "8764", 1)
	drop97(t, a, b)
	send := func(cmd byte) bool {
		msg := make([]byte, 0x20)
		msg[8] = cmd
		_, _, _, refused := processClientMessage("T", a, b, msg, false, common.MatchCommandData{Version: 90, ResvOK: &common.MatchCommandDataResvOK{}})
		return refused
	}
	if !send(common.MatchResvOK) {
		t.Error("no reservation: passed on")
	}
	if send(common.MatchResvWait) || send(common.MatchResvDeny) {
		t.Error("WAIT or DENY stopped")
	}
	b.ReservationID = a.SearchID
	b.Reservation = common.MatchCommandData{Version: 11, Reservation: &common.MatchCommandDataReservation{}}
	if !send(common.MatchResvOK) {
		t.Error("another version: passed on")
	}
	b.Reservation.Version = 90
	if send(common.MatchResvOK) {
		t.Error("a good RESV_OK stopped")
	}
	b.ReservationID = 0
	a.Data["gamename"] = "mariokartwii"
	b.groupPointer = nil
	if send(common.MatchResvOK) {
		t.Error("another game changed")
	}
}

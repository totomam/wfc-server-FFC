package natneg

import (
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

// capConn records the address each CONNECT carries, keyed by the client it was sent to.
type capConn struct {
	fakeConn
	mu  sync.Mutex
	got map[string]string // destination NegotiateIP -> "a.b.c.d:port" carried in the CONNECT
}

func (c *capConn) WriteTo(p []byte, a net.Addr) (int, error) {
	if len(p) >= 18 && p[7] == NNConnectRequest {
		c.mu.Lock()
		if c.got == nil {
			c.got = map[string]string{}
		}
		c.got[a.String()] = fmt.Sprintf("%d.%d.%d.%d:%d", p[12], p[13], p[14], p[15], int(p[16])<<8|int(p[17]))
		c.mu.Unlock()
	}
	return len(p), nil
}

type homePeer struct{ pub, local, pid string }

// Carrier-NAT lookalike: same public IP and private addresses in the same /24. The server cannot tell this from
// one home, so it must behave exactly like a real same-home pair (that is the point of trying local only once).
var lookalike = [2]homePeer{
	{"203.0.113.5:50000", "192.168.1.10:3000", "1001"},
	{"203.0.113.5:50001", "192.168.1.11:3000", "1002"},
}

func setupSameHome(t *testing.T, shadow, local bool, pids map[string]string) {
	t.Helper()
	oldCfg, oldPid, oldConn := sameHomeConfig, profileIDOf, natnegConn
	t.Cleanup(func() {
		sameHomeConfig, profileIDOf, natnegConn = oldCfg, oldPid, oldConn
		localTried, shadowSeen = pairMemory{}, pairMemory{}
	})
	localTried, shadowSeen = pairMemory{}, pairMemory{}
	sameHomeConfig = func() (bool, bool) { return shadow, local }
	profileIDOf = func(addr string) (string, bool) { p, ok := pids[addr]; return p, ok }
}

func pidsOf(peers [2]homePeer) map[string]string {
	return map[string]string{peers[0].pub: peers[0].pid, peers[1].pub: peers[1].pid}
}

// runAttempt runs one NATNEG session (cookie) for the two peers and returns what each was told in CONNECT.
func runAttempt(t *testing.T, cookie uint32, peers [2]homePeer) (to0, to1 string, s *NATNEGSession) {
	t.Helper()
	cc := &capConn{}
	natnegConn = cc
	s = &NATNEGSession{Open: true, Version: 3, Cookie: cookie, Clients: map[byte]*NATNEGClient{}}
	for i := byte(0); i < 2; i++ {
		s.Clients[i] = &NATNEGClient{Cookie: cookie, Index: i, ConnectingIndex: i, Result: map[byte]byte{},
			NegotiateIP: fmt.Sprintf("127.0.0.1:%d", 10000+int(i)), ServerIP: peers[i].pub, LocalIP: peers[i].local}
	}
	s.mutex.Lock()
	s.sendConnectRequests("test")
	s.mutex.Unlock()
	time.Sleep(50 * time.Millisecond)
	mutex.Lock()
	s.Open = false
	mutex.Unlock()
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return cc.got["127.0.0.1:10000"], cc.got["127.0.0.1:10001"], s
}

func TestSameHomeLookalikeWithoutKeyIsPublic(t *testing.T) {
	setupSameHome(t, false, false, pidsOf(lookalike))
	to0, to1, s := runAttempt(t, 0x5001, lookalike)
	if to0 != lookalike[1].pub || to1 != lookalike[0].pub {
		t.Fatalf("keys off: got %q / %q, want the public addresses", to0, to1)
	}
	if len(s.sameHome) != 0 {
		t.Fatal("keys off: nothing should be recorded")
	}
}

func TestSameHomeShadowIsPublic(t *testing.T) {
	setupSameHome(t, true, false, pidsOf(lookalike))
	for i, cookie := range []uint32{0x5101, 0x5102} {
		to0, to1, s := runAttempt(t, cookie, lookalike)
		if to0 != lookalike[1].pub || to1 != lookalike[0].pub {
			t.Fatalf("shadow attempt %d: got %q / %q, want the public addresses", i, to0, to1)
		}
		att := s.sameHome[indexPair(0, 1)]
		if att == nil || !att.shadow || att.useLocal || att.first != (i == 0) {
			t.Fatalf("shadow attempt %d: decision %+v", i, att)
		}
	}
	// Shadow never consumes the real key's memory.
	if !localTried.markFirst(pairKey("1001", "1002"), time.Now()) {
		t.Fatal("shadow marked the local-mode memory")
	}
}

// With the key: local once, then public - and the memory is per pair of profiles, so a new cookie (the game's
// next negotiation) and swapped client indexes still get the public address.
func TestSameHomeLocalOnceThenPublicAcrossCookies(t *testing.T) {
	setupSameHome(t, true, true, pidsOf(lookalike))
	to0, to1, _ := runAttempt(t, 0x5201, lookalike)
	if to0 != lookalike[1].local || to1 != lookalike[0].local {
		t.Fatalf("first attempt: got %q / %q, want the local addresses", to0, to1)
	}
	swapped := [2]homePeer{lookalike[1], lookalike[0]}
	for i, c := range []struct {
		cookie uint32
		peers  [2]homePeer
	}{{0x5202, lookalike}, {0x5203, swapped}} {
		to0, to1, _ := runAttempt(t, c.cookie, c.peers)
		if to0 != c.peers[1].pub || to1 != c.peers[0].pub {
			t.Fatalf("retry %d (new cookie): got %q / %q, want the public addresses", i, to0, to1)
		}
	}
}

func TestSameHomeNotCandidate(t *testing.T) {
	cases := map[string][2]homePeer{
		"different public IP": {{"203.0.113.5:50000", "192.168.1.10:3000", "1"}, {"203.0.113.6:50000", "192.168.1.11:3000", "2"}},
		"different /24":       {{"203.0.113.5:50000", "192.168.0.10:3000", "1"}, {"203.0.113.5:50001", "192.168.1.11:3000", "2"}},
		"same private addr":   {{"203.0.113.5:50000", "192.168.1.10:3000", "1"}, {"203.0.113.5:50001", "192.168.1.10:3000", "2"}},
		"not private":         {{"203.0.113.5:50000", "100.64.1.10:3000", "1"}, {"203.0.113.5:50001", "100.64.1.11:3000", "2"}},
		"no local port":       {{"203.0.113.5:50000", "", "1"}, {"203.0.113.5:50001", "192.168.1.11:3000", "2"}},
		"same profile":        {{"203.0.113.5:50000", "192.168.1.10:3000", "1"}, {"203.0.113.5:50001", "192.168.1.11:3000", "1"}},
	}
	for name, peers := range cases {
		t.Run(name, func(t *testing.T) {
			setupSameHome(t, true, true, pidsOf(peers))
			to0, to1, _ := runAttempt(t, 0x5301, peers)
			if to0 != peers[1].pub || to1 != peers[0].pub {
				t.Fatalf("got %q / %q, want the public addresses", to0, to1)
			}
		})
	}
	t.Run("unknown profile", func(t *testing.T) {
		setupSameHome(t, true, true, map[string]string{lookalike[0].pub: "1001"})
		if to0, to1, _ := runAttempt(t, 0x5302, lookalike); to0 != lookalike[1].pub || to1 != lookalike[0].pub {
			t.Fatalf("got %q / %q, want the public addresses", to0, to1)
		}
	})
}

// The outcome is logged (and the decision dropped) once both sides have reported.
func TestSameHomeOutcomeOnReport(t *testing.T) {
	setupSameHome(t, true, false, pidsOf(lookalike))
	_, _, s := runAttempt(t, 0x5401, lookalike)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for i := byte(0); i < 2; i++ {
		s.Clients[i].ConnectingIndex = 1 - i
	}
	report := func(idx byte) {
		s.handleReport(fakeConn{}, testAddr, []byte{0, idx, 0, 0, 0, 0, 0, 0, 0}, "test", 3)
	}
	report(0)
	if s.sameHome[indexPair(0, 1)] == nil {
		t.Fatal("decision dropped after one report")
	}
	report(1)
	if s.sameHome[indexPair(0, 1)] != nil {
		t.Fatal("decision not consumed after both reports")
	}
}

func TestPairMemoryFullFallsBackToPublic(t *testing.T) {
	var m pairMemory
	now := time.Now()
	for i := 0; i < sameHomeMemoryMax; i++ {
		m.markFirst(fmt.Sprint(i), now)
	}
	if m.markFirst("new", now) {
		t.Fatal("full memory must not hand out the local address")
	}
	if !m.markFirst("later", now.Add(sameHomeMemoryTTL)) {
		t.Fatal("expired entries should be dropped to make room")
	}
}

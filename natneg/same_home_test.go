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

// setupSameHome wires every existing test's candidate pair as dwc_mtype "0" on both sides (Battle with Anyone):
// these tests are about the candidate/pair-memory logic, not the match-type gate, so they keep testing exactly
// what they tested before the gate existed. Tests for the gate itself use setupSameHomeMtypes directly.
func setupSameHome(t *testing.T, shadow, local bool, pids map[string]string) {
	setupSameHomeMtypes(t, shadow, local, pids, nil)
}

// setupSameHomeMtypes is setupSameHome with an explicit per-address dwc_mtype map (addr -> mtype). mtypes == nil
// means "every address is mtype 0" (Battle with Anyone); an address missing from a non-nil map reports ok = false
// (match type never seen), matching how qr2.MatchTypeByAddr behaves for a session with no dwc_mtype yet.
func setupSameHomeMtypes(t *testing.T, shadow, local bool, pids, mtypes map[string]string) {
	t.Helper()
	oldCfg, oldPid, oldMtype, oldConn, oldNow := sameHomeConfig, profileIDOf, matchTypeOf, natnegConn, sameHomeNow
	t.Cleanup(func() {
		sameHomeConfig, profileIDOf, matchTypeOf, natnegConn, sameHomeNow = oldCfg, oldPid, oldMtype, oldConn, oldNow
		localTried, shadowSeen = pairMemory{}, pairMemory{}
	})
	localTried, shadowSeen = pairMemory{}, pairMemory{}
	sameHomeConfig = func() (bool, bool) { return shadow, local }
	profileIDOf = func(addr string) (string, bool) { p, ok := pids[addr]; return p, ok }
	matchTypeOf = func(addr string) (string, bool) {
		if mtypes == nil {
			return "0", true
		}
		m, ok := mtypes[addr]
		return m, ok
	}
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
	// Shadow never touches the real key's memory.
	if len(localTried.m) != 0 {
		t.Fatal("shadow marked the local-mode memory")
	}
}

// reportBoth feeds both sides' NATNEG REPORT for the pair (result 1 = success).
func reportBoth(s *NATNEGSession, result byte) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for i := byte(0); i < 2; i++ {
		s.Clients[i].ConnectingIndex = 1 - i
	}
	for i := byte(0); i < 2; i++ {
		s.handleReport(fakeConn{}, clientAddr(s, i), []byte{0, i, result, 0, 0, 0, 0, 0, 0}, "test", 3)
	}
}

func wantAddrs(t *testing.T, what string, to0, to1 string, peers [2]homePeer, local bool) {
	t.Helper()
	w0, w1 := peers[1].pub, peers[0].pub
	if local {
		w0, w1 = peers[1].local, peers[0].local
	}
	if to0 != w0 || to1 != w1 {
		t.Fatalf("%s: got %q / %q, want %q / %q", what, to0, to1, w0, w1)
	}
}

var swapped = [2]homePeer{lookalike[1], lookalike[0]}

// With the key, the pair memory follows the outcome. A local success keeps the pair on local (new cookies, swapped
// client indexes).
func TestSameHomeLocalSuccessKeepsLocal(t *testing.T) {
	setupSameHome(t, false, true, pidsOf(lookalike))
	for i, c := range []struct {
		cookie uint32
		peers  [2]homePeer
	}{{0x5201, lookalike}, {0x5202, lookalike}, {0x5203, swapped}} {
		to0, to1, s := runAttempt(t, c.cookie, c.peers)
		wantAddrs(t, fmt.Sprint("attempt ", i), to0, to1, c.peers, true)
		reportBoth(s, 1)
	}
}

// Carrier-NAT lookalike with the key: local once; it fails, so every later attempt for the pair is public, under a
// new cookie and with swapped indexes too, until the TTL ends.
func TestSameHomeLocalFailureThenPublicAcrossCookies(t *testing.T) {
	setupSameHome(t, false, true, pidsOf(lookalike))
	to0, to1, s := runAttempt(t, 0x5211, lookalike)
	wantAddrs(t, "first attempt", to0, to1, lookalike, true)
	reportBoth(s, 3) // ping timeout
	for i, c := range []struct {
		cookie uint32
		peers  [2]homePeer
	}{{0x5212, lookalike}, {0x5213, swapped}} {
		to0, to1, s := runAttempt(t, c.cookie, c.peers)
		wantAddrs(t, fmt.Sprint("retry ", i), to0, to1, c.peers, false)
		reportBoth(s, 1) // a public success does not bring local back
	}
	later := time.Now().Add(sameHomeMemoryTTL + time.Minute)
	sameHomeNow = func() time.Time { return later }
	to0, to1, _ = runAttempt(t, 0x5214, lookalike)
	wantAddrs(t, "after the TTL", to0, to1, lookalike, true)
}

// A local attempt that never reports counts as tried: the next attempt is public.
func TestSameHomeLocalNoReportThenPublic(t *testing.T) {
	setupSameHome(t, false, true, pidsOf(lookalike))
	to0, to1, _ := runAttempt(t, 0x5221, lookalike)
	wantAddrs(t, "first attempt", to0, to1, lookalike, true)
	for i, cookie := range []uint32{0x5222, 0x5223} {
		to0, to1, _ := runAttempt(t, cookie, lookalike)
		wantAddrs(t, fmt.Sprint("retry ", i), to0, to1, lookalike, false)
	}
}

func TestSameHomeNotCandidate(t *testing.T) {
	cases := map[string][2]homePeer{
		"different public IP": {{"203.0.113.5:50000", "192.168.1.10:3000", "1"}, {"203.0.113.6:50000", "192.168.1.11:3000", "2"}},
		"different /24":       {{"203.0.113.5:50000", "192.168.0.10:3000", "1"}, {"203.0.113.5:50001", "192.168.1.11:3000", "2"}},
		"same private addr":   {{"203.0.113.5:50000", "192.168.1.10:3000", "1"}, {"203.0.113.5:50001", "192.168.1.10:3000", "2"}},
		"same private IP":     {{"203.0.113.5:50000", "192.168.1.10:3000", "1"}, {"203.0.113.5:50001", "192.168.1.10:3001", "2"}},
		"two melonDS slirp":   {{"203.0.113.5:50000", "10.0.2.15:3000", "1"}, {"203.0.113.5:50001", "10.0.2.15:3001", "2"}},
		"10.0.2.0/24":         {{"203.0.113.5:50000", "10.0.2.15:3000", "1"}, {"203.0.113.5:50001", "10.0.2.16:3000", "2"}},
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
		s.handleReport(fakeConn{}, clientAddr(s, idx), []byte{0, idx, 0, 0, 0, 0, 0, 0, 0}, "test", 3)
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
	m.mu.Lock()
	for i := 0; i < sameHomeMemoryMax; i++ {
		m.setLocked(fmt.Sprint(i), pairLocalWorks, now)
	}
	m.mu.Unlock()
	if local, _ := m.startAttempt("new", now); local {
		t.Fatal("full memory must not hand out the local address")
	}
	if local, _ := m.startAttempt("0", now); !local {
		t.Fatal("a pair already in the memory keeps its state")
	}
	if local, _ := m.startAttempt("later", now.Add(sameHomeMemoryTTL)); !local {
		t.Fatal("expired entries should be dropped to make room")
	}
}

// Many negotiations for one fresh pair at the same instant: exactly one gets local (one decision each, in order).
func TestPairMemoryConcurrentStartOneLocal(t *testing.T) {
	var m pairMemory
	now := time.Now()
	var wg sync.WaitGroup
	var mu sync.Mutex
	locals := 0
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if local, _ := m.startAttempt("a:b", now); local {
				mu.Lock()
				locals++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if locals != 1 {
		t.Fatalf("%d concurrent attempts got local, want 1", locals)
	}
}

// A stale report cannot overwrite a newer decision.
func TestPairMemoryStaleReportIgnored(t *testing.T) {
	var m pairMemory
	now := time.Now()
	_, t1 := m.startAttempt("a:b", now) // local, pending
	if !m.finishLocal("a:b", t1, true, now) {
		t.Fatal("current report not applied")
	}
	_, t2 := m.startAttempt("a:b", now) // local works -> local again, pending (token t2)
	if m.finishLocal("a:b", t1, false, now) {
		t.Fatal("stale report (older token) applied")
	}
	if local, _ := m.startAttempt("a:b", now); local {
		t.Fatal("attempt t2 never reported: the next attempt must be public")
	}
	if m.finishLocal("a:b", t2, true, now) {
		t.Fatal("report of t2 applied after a newer decision (public-only)")
	}
	if local, _ := m.startAttempt("a:b", now); local {
		t.Fatal("public-only must stand")
	}
	if m.finishLocal("a:b", 0, true, now) {
		t.Fatal("token 0 (a public attempt) must never change the memory")
	}
}

// A friend match (dwc_mtype 2 host / 3 guest) is same-home-shaped but must stay on stock (public) addresses:
// the guest side never retries, so a false-positive local attempt would be a final, unrecoverable failure
// instead of the stock behaviour that would have worked.
func TestSameHomeFriendMatchExcluded(t *testing.T) {
	mtypes := map[string]string{lookalike[0].pub: "2", lookalike[1].pub: "3"}
	setupSameHomeMtypes(t, true, true, pidsOf(lookalike), mtypes)
	to0, to1, s := runAttempt(t, 0x5501, lookalike)
	if to0 != lookalike[1].pub || to1 != lookalike[0].pub {
		t.Fatalf("friend match: got %q / %q, want the public addresses", to0, to1)
	}
	if len(s.sameHome) != 0 {
		t.Fatal("friend match: nothing should be recorded, even in shadow mode")
	}
	if len(localTried.m) != 0 || len(shadowSeen.m) != 0 {
		t.Fatal("friend match: neither pair-memory map should learn about this pair")
	}
}

// Battle with Anyone's other retrying match type (1, DWC_ConnectToFriendsAsync per the decomp answer) is treated
// the same as 0.
func TestSameHomeMatchTypeOneIncluded(t *testing.T) {
	mtypes := map[string]string{lookalike[0].pub: "1", lookalike[1].pub: "1"}
	setupSameHomeMtypes(t, false, true, pidsOf(lookalike), mtypes)
	to0, to1, _ := runAttempt(t, 0x5502, lookalike)
	wantAddrs(t, "mtype 1", to0, to1, lookalike, true)
}

// A session whose match type was never seen (ok = false, e.g. a heartbeat hasn't arrived yet) is excluded, same
// as a friend match: unconfirmed is not "confirmed Battle with Anyone".
func TestSameHomeUnknownMatchTypeExcluded(t *testing.T) {
	mtypes := map[string]string{lookalike[0].pub: "0"} // lookalike[1] missing: ok = false
	setupSameHomeMtypes(t, true, true, pidsOf(lookalike), mtypes)
	to0, to1, s := runAttempt(t, 0x5503, lookalike)
	if to0 != lookalike[1].pub || to1 != lookalike[0].pub {
		t.Fatalf("unknown match type: got %q / %q, want the public addresses", to0, to1)
	}
	if len(s.sameHome) != 0 {
		t.Fatal("unknown match type: nothing should be recorded")
	}
}

func TestSubnet24(t *testing.T) {
	if got := subnet24("192.168.1.10:3000"); got != "192.168.1.0/24" {
		t.Fatal(got)
	}
	if got := subnet24(""); got != "?" {
		t.Fatal(got)
	}
}

package natneg

import (
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"
	"wwfc/ffcmatch"
	"wwfc/logging"
	"wwfc/qr2"

	"github.com/logrusorgru/aurora/v3"
)

// Same-home NATNEG (ops 2026-12-04, error 80430/86420 between two consoles on one home network).
//
// Stock behaviour: CONNECT always carries the peer's public address. Two DSes behind the same home router then
// have to reach each other through the router's own public address (hairpin NAT), which many home routers don't
// do, so NATNEG fails. The game reports each console's own private address in INIT (NATNEGClient.LocalIP), and
// the decomp shows the game takes whatever address CONNECT carries and pings it, with no range check
// (ffc-decomp src/ov001/ProcessConnectPacket.c).
//
// A pair is a candidate only when all of these hold:
//   - both consoles connect from the same public IP;
//   - both reported a private (RFC 1918) address with a port, in the same /24, and not 10.0.2.0/24 (emulator
//     user-mode networking: every melonDS slirp instance is 10.0.2.15);
//   - the two private IPs are different (two consoles, not one console seen twice or two emulators);
//   - both have a QR2 session, so the pair of profiles is known.
// The /24 check guards against carrier NAT (one public IP shared by different homes): two homes on one carrier
// NAT rarely also share a private /24. Some will (192.168.0.x / 192.168.1.x are common defaults), so the memory
// below decides from the outcome.
//
// Pair memory (per pair of profiles, not per cookie: a game retry is a new negotiation with a new cookie):
//   - no state: the next attempt uses local;
//   - local attempt succeeded: the pair keeps local;
//   - local attempt failed, or never reported: the pair uses public for sameHomeMemoryTTL.
//
// Battle with Anyone only (2026-12-05, decomp DWCi_NNCompletedCallback / DWCi_ProcessNNFailure, read against
// FFC-DECOMP's decompiled DWC/GameSpy source): whether a failed negotiation gets a new one depends on dwc_mtype.
// Anybody (0, and 1 per decomp - nas/dls_result.go already treats 0/1 as "ranked"/Battle with Anyone) retries:
// the joining side searches and reserves again, a new negotiation with a new cookie, up to 5 failures before the
// player sees an error. A friend match (2/3, "private") does not: the host (2) never errors and just keeps
// waiting, but the guest (3) sees the error on the FIRST failure, with no second attempt. A same-home candidate
// is sometimes a false positive (two homes sharing one carrier-NAT public IP that also happen to share a private
// /24, see the candidate checks above) - its first attempt always tries local (startAttempt: no state -> local),
// which fails for a false positive. For Anybody that costs one transparent retry (pair memory has already
// recorded "public" by the time the client tries again). For a friend match it is instead the player's one and
// only attempt, turned from a stock success (public would have worked; the pair isn't really on one LAN) into a
// hard, final failure. So both same-home features below are gated to confirmed dwc_mtype 0/1 on both sides;
// anything else (2/3, or a session whose match type we never saw) is left on stock behaviour.
//
// Shadow mode's "first false" lines show live retries of a candidate pair.
//
// Keys (ffc_match.json, both default off):
//   natneg_same_home_shadow: log candidates and how the real (public) attempt ended; changes nothing.
//   natneg_same_home_local:  use local per the pair memory above (wins over shadow when both are on).

// sameHomeMemoryTTL: how long a pair's state is kept. A pair whose local attempt failed (or never reported)
// uses the public address for this long; a pair whose local attempt succeeded keeps local, and every further
// local success restarts the clock. Memory is in process only: a backend restart forgets (one more local try).
var sameHomeMemoryTTL = 24 * time.Hour

// sameHomeMemoryMax bounds the memory; when full (after dropping expired entries) a new pair gets the public
// address, the safe default.
const sameHomeMemoryMax = 20000

type pairState byte

const (
	pairLocalPending pairState = iota + 1 // local attempt started, no outcome yet: counts as tried (public next)
	pairLocalWorks                        // local attempt succeeded: keep local
	pairPublicOnly                        // local attempt failed (or never reported): public until the TTL ends
)

type pairEntry struct {
	state pairState
	at    time.Time
	token uint64 // the attempt that set this state (see startAttempt / finishLocal)
}

// pairMemory: every read-decide-write runs under one lock, so two negotiations for the same pair at the same
// instant get one decision each, in order (ops review of 03d1e8f).
type pairMemory struct {
	mu   sync.Mutex
	m    map[string]pairEntry
	next uint64 // last token handed out
}

// getLocked returns the pair's live state (0 = none or expired). m.mu held.
func (m *pairMemory) getLocked(pair string, now time.Time) (pairEntry, pairState) {
	e, ok := m.m[pair]
	if !ok || now.Sub(e.at) >= sameHomeMemoryTTL {
		return e, 0
	}
	return e, e.state
}

// setLocked stores the pair's state under a new token; for a new pair it returns 0 (and stores nothing) when the
// memory is full. m.mu held.
func (m *pairMemory) setLocked(pair string, st pairState, now time.Time) uint64 {
	if m.m == nil {
		m.m = map[string]pairEntry{}
	}
	if _, ok := m.m[pair]; !ok && len(m.m) >= sameHomeMemoryMax {
		for k, e := range m.m {
			if now.Sub(e.at) >= sameHomeMemoryTTL {
				delete(m.m, k)
			}
		}
		if len(m.m) >= sameHomeMemoryMax {
			return 0
		}
	}
	m.next++
	m.m[pair] = pairEntry{st, now, m.next}
	return m.next
}

// startAttempt decides one attempt for pair and records it, atomically. useLocal = send the local addresses;
// token identifies this attempt for finishLocal (0 when public).
//
//	none/expired -> local, recorded as pending;
//	pending (the last local attempt never reported) -> public, recorded as public-only;
//	local works -> local, pending again until this attempt reports;
//	public-only -> public.
func (m *pairMemory) startAttempt(pair string, now time.Time) (useLocal bool, token uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch _, st := m.getLocked(pair, now); st {
	case 0, pairLocalWorks:
		token = m.setLocked(pair, pairLocalPending, now)
		return token != 0, token
	case pairLocalPending:
		m.setLocked(pair, pairPublicOnly, now)
	}
	return false, 0
}

// finishLocal records the outcome of the local attempt token. A stale report - any decision for the pair made
// after this attempt started, or the entry expired/evicted - changes nothing, so it can never overwrite a newer
// decision. Reports whether it was applied.
func (m *pairMemory) finishLocal(pair string, token uint64, success bool, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.m[pair]
	if token == 0 || !ok || e.token != token || e.state != pairLocalPending {
		return false
	}
	st := pairPublicOnly
	if success {
		st = pairLocalWorks
	}
	m.setLocked(pair, st, now)
	return true
}

// seenRecently reports whether pair was seen within the TTL, and records it (shadow mode's "first" flag),
// atomically.
func (m *pairMemory) seenRecently(pair string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, st := m.getLocked(pair, now)
	m.setLocked(pair, pairLocalPending, now)
	return st != 0
}

var (
	localTried  pairMemory // natneg_same_home_local: per-pair state, see startAttempt
	shadowSeen  pairMemory // natneg_same_home_shadow: pairs already logged, for the "first" flag
	sameHomeNow = time.Now

	// Seams for tests.
	sameHomeConfig = func() (shadow, local bool) {
		c := ffcmatch.GetConfig()
		return c.NatnegSameHomeShadow, c.NatnegSameHomeLocal
	}
	profileIDOf = qr2.ProfileIDByAddr
	matchTypeOf = qr2.MatchTypeByAddr
)

// anybodyMatchType reports whether mtype is Battle with Anyone (0) or DWC_ConnectToFriendsAsync (1) - the two
// dwc_mtype values that retry a failed NATNEG negotiation per the decomp answer above. 2 (friend host) and 3
// (friend guest) do not, and are excluded from both same-home features regardless of ok.
func anybodyMatchType(mtype string, ok bool) bool {
	return ok && (mtype == "0" || mtype == "1")
}

// sameHomeAttempt is what the server decided for one pair in one session; the report handler logs the outcome.
type sameHomeAttempt struct {
	pair     string
	useLocal bool   // CONNECT carried the local addresses
	token    uint64 // pair memory token of this local attempt
	shadow   bool   // shadow only: CONNECT carried the public addresses
	first    bool   // shadow: first attempt for this pair within the TTL
}

func privateIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 10 || (ip4[0] == 172 && ip4[1]&0xf0 == 16) || (ip4[0] == 192 && ip4[1] == 168)
}

// splitIPv4 parses "a.b.c.d:port" into an IPv4 address and a non-zero port.
func splitIPv4(s string) (net.IP, bool) {
	if !isValidIPv4Port(s) {
		return nil, false
	}
	host, port, _ := net.SplitHostPort(s)
	if p, err := strconv.Atoi(port); err != nil || p == 0 {
		return nil, false
	}
	return net.ParseIP(host).To4(), true
}

// sameHomeCandidate applies the address checks above (no profile lookup).
func sameHomeCandidate(a, b *NATNEGClient) bool {
	pubA, okA := splitIPv4(a.ServerIP)
	pubB, okB := splitIPv4(b.ServerIP)
	if !okA || !okB || !pubA.Equal(pubB) {
		return false
	}
	locA, okA := splitIPv4(a.LocalIP)
	locB, okB := splitIPv4(b.LocalIP)
	if !okA || !okB || !privateIPv4(locA) || !privateIPv4(locB) {
		return false
	}
	if locA[0] != locB[0] || locA[1] != locB[1] || locA[2] != locB[2] {
		return false // different /24: treat as two homes behind carrier NAT
	}
	if locA[0] == 10 && locA[1] == 0 && locA[2] == 2 {
		return false // 10.0.2.0/24: emulator user-mode networking (melonDS slirp gives every instance 10.0.2.15)
	}
	return !locA.Equal(locB) // same private IP = not two consoles on one LAN (or two emulators)
}

// subnet24 returns "a.b.c.0/24" for a reported "a.b.c.d:port" (logs carry the /24 only, like other NATNEG lines
// carry no private address).
func subnet24(local string) string {
	ip, ok := splitIPv4(local)
	if !ok {
		return "?"
	}
	return fmt.Sprintf("%d.%d.%d.0/24", ip[0], ip[1], ip[2])
}

func pairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + ":" + b
}

// decideSameHome runs once per pair exchange in sendConnectRequests (session.mutex held). It returns nil for an
// ordinary pair; otherwise the decision, which is also stored on the session for the report handler.
func (session *NATNEGSession) decideSameHome(moduleName string, a, b *NATNEGClient) *sameHomeAttempt {
	shadow, local := sameHomeConfig()
	if !shadow && !local {
		return nil
	}
	if !sameHomeCandidate(a, b) {
		return nil
	}
	pidA, okA := profileIDOf(a.ServerIP)
	pidB, okB := profileIDOf(b.ServerIP)
	if !okA || !okB || pidA == pidB {
		return nil
	}
	mtypeA, mtypeOkA := matchTypeOf(a.ServerIP)
	mtypeB, mtypeOkB := matchTypeOf(b.ServerIP)
	if !anybodyMatchType(mtypeA, mtypeOkA) || !anybodyMatchType(mtypeB, mtypeOkB) {
		return nil // friend match (2/3), or match type unknown: stock behaviour, no retry safety net
	}
	att := &sameHomeAttempt{pair: pairKey(pidA, pidB)}
	now := sameHomeNow()
	if local {
		att.useLocal, att.token = localTried.startAttempt(att.pair, now)
		if att.useLocal {
			logging.Notice(moduleName, "NATNEG same-home: using local addresses for pair", aurora.Cyan(att.pair),
				"subnet", aurora.Cyan(subnet24(a.LocalIP)))
		} else {
			logging.Notice(moduleName, "NATNEG same-home: using public for pair", aurora.Cyan(att.pair),
				"(local failed or never reported)")
		}
	} else {
		att.shadow = true
		att.first = !shadowSeen.seenRecently(att.pair, now)
		logging.Notice(moduleName, "NATNEG same-home candidate: would use local", "pair", aurora.Cyan(att.pair),
			"first", aurora.Cyan(att.first), "subnet", aurora.Cyan(subnet24(a.LocalIP)))
	}
	if session.sameHome == nil {
		session.sameHome = map[[2]byte]*sameHomeAttempt{}
	}
	session.sameHome[indexPair(a.Index, b.Index)] = att
	return att
}

func indexPair(a, b byte) [2]byte {
	if a > b {
		a, b = b, a
	}
	return [2]byte{a, b}
}

// logSameHomeOutcome is called from handleReport once both sides of a pair have reported (session.mutex held).
// result is the pair's combined NATNEG report result (1 = success).
func (session *NATNEGSession) logSameHomeOutcome(moduleName string, a, b byte, result byte) {
	att := session.sameHome[indexPair(a, b)]
	if att == nil {
		return
	}
	delete(session.sameHome, indexPair(a, b))
	outcome := "failed"
	if result == 1 {
		outcome = "succeeded"
	}
	switch {
	case att.shadow:
		logging.Notice(moduleName, "NATNEG same-home candidate outcome: public attempt", aurora.Cyan(outcome),
			"result", aurora.Cyan(result), "pair", aurora.Cyan(att.pair), "first", aurora.Cyan(att.first))
	case att.useLocal:
		if !localTried.finishLocal(att.pair, att.token, result == 1, sameHomeNow()) {
			outcome += " (stale: a newer decision for the pair stands)"
		}
		logging.Notice(moduleName, "NATNEG same-home outcome: local attempt", aurora.Cyan(outcome),
			"result", aurora.Cyan(result), "pair", aurora.Cyan(att.pair))
	default:
		logging.Notice(moduleName, "NATNEG same-home outcome: public retry", aurora.Cyan(outcome),
			"result", aurora.Cyan(result), "pair", aurora.Cyan(att.pair))
	}
}

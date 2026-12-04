package natneg

import (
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
//   - both reported a private (RFC 1918) address with a port, in the same /24;
//   - the two private addresses are different (two consoles, not one console seen twice);
//   - both have a QR2 session, so the pair of profiles is known.
// The /24 check guards against carrier NAT (one public IP shared by different homes): two homes on one carrier
// NAT rarely also share a private /24. Some will (192.168.0.x / 192.168.1.x are common defaults), which is why the
// local address is tried only once per pair.
//
// Decomp (same file set): a CONNECT to an address that never answers ends that negotiation as a ping timeout,
// which the game does not retry within the negotiation; random and friend matches start a new negotiation (new
// cookie) after a failure, joining a hosted game does not. So the memory is per pair of profiles, not per cookie:
// once the local address has been tried for a pair, every later attempt for that pair uses the public address.
//
// Keys (ffc_match.json, both default off):
//   natneg_same_home_shadow: log candidates and how the real (public) attempt ended; changes nothing.
//   natneg_same_home_local:  use the local address once per pair (wins over shadow when both are on).

// sameHomeMemoryTTL: how long "local already tried" is remembered for a pair. Long enough to cover every retry
// of one match session and the rest of the evening; a pair seen again after that gets one more local attempt.
// Memory is in process only: a backend restart also forgets.
var sameHomeMemoryTTL = 24 * time.Hour

// sameHomeMemoryMax bounds the memory; when full (after dropping expired entries) no new pair gets the local
// address, so the safe default (public) applies.
const sameHomeMemoryMax = 20000

type pairMemory struct {
	mu sync.Mutex
	at map[string]time.Time
}

// markFirst records pair and reports whether this is its first attempt within the TTL. When the memory is full
// it records nothing and returns false.
func (m *pairMemory) markFirst(pair string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.at == nil {
		m.at = map[string]time.Time{}
	}
	if t, ok := m.at[pair]; ok && now.Sub(t) < sameHomeMemoryTTL {
		return false
	}
	if len(m.at) >= sameHomeMemoryMax {
		for k, t := range m.at {
			if now.Sub(t) >= sameHomeMemoryTTL {
				delete(m.at, k)
			}
		}
		if len(m.at) >= sameHomeMemoryMax {
			return false
		}
	}
	m.at[pair] = now
	return true
}

var (
	localTried  pairMemory // pairs that already got the local address (natneg_same_home_local)
	shadowSeen  pairMemory // pairs already logged as a first candidate (natneg_same_home_shadow)
	sameHomeNow = time.Now

	// Seams for tests.
	sameHomeConfig = func() (shadow, local bool) {
		c := ffcmatch.GetConfig()
		return c.NatnegSameHomeShadow, c.NatnegSameHomeLocal
	}
	profileIDOf = qr2.ProfileIDByAddr
)

// sameHomeAttempt is what the server decided for one pair in one session; the report handler logs the outcome.
type sameHomeAttempt struct {
	pair     string
	useLocal bool // CONNECT carried the local addresses
	shadow   bool // shadow only: CONNECT carried the public addresses
	first    bool // first attempt for this pair (the one local mode would use)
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
	return a.LocalIP != b.LocalIP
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
	att := &sameHomeAttempt{pair: pairKey(pidA, pidB)}
	now := sameHomeNow()
	if local {
		att.useLocal = localTried.markFirst(att.pair, now)
		att.first = att.useLocal
		if att.useLocal {
			logging.Notice(moduleName, "NATNEG same-home: using local addresses for pair", aurora.Cyan(att.pair),
				aurora.BrightCyan(a.LocalIP), aurora.BrightCyan(b.LocalIP))
		} else {
			logging.Notice(moduleName, "NATNEG same-home: local already tried for pair", aurora.Cyan(att.pair), "- using public")
		}
	} else {
		att.shadow = true
		att.first = shadowSeen.markFirst(att.pair, now)
		logging.Notice(moduleName, "NATNEG same-home candidate: would use local", "pair", aurora.Cyan(att.pair),
			"first", aurora.Cyan(att.first), aurora.BrightCyan(a.LocalIP), aurora.BrightCyan(b.LocalIP))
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
		logging.Notice(moduleName, "NATNEG same-home outcome: local attempt", aurora.Cyan(outcome),
			"result", aurora.Cyan(result), "pair", aurora.Cyan(att.pair))
	default:
		logging.Notice(moduleName, "NATNEG same-home outcome: public retry", aurora.Cyan(outcome),
			"result", aurora.Cyan(result), "pair", aurora.Cyan(att.pair))
	}
}

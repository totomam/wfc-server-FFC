package relay

import (
	"sync"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"
)

// Batch 79 (owner 2026-12-19: "have it be automatic and be as fast as possible so they can immediately retry and
// connect"): per-pair fallback to direct. When a relayed same-region match fails, that pair's next attempt goes
// straight to the other console, so a retry connects. A failure is marked as soon as it is known:
//   - natneg: a console reports NN_REPORT result != 1 for a relayed session (about 6 s in), natneg/report.go;
//   - relay: natneg succeeded but the two GT2 links are not both up within fallbackGTWait (tick).
// The mark lasts fallbackFor, then that pair is relayed again. Cross-region pairs never fall back: direct, they
// crash. Kept at package level so natneg can read it whatever relay instance is running.

var (
	fallbackFor    = 30 * time.Minute
	fallbackGTWait = 12 * time.Second // DWC drops a connection after 20 s with nothing received
	fallbackMax    = 4096
	fallbackSettle = 5 * time.Second
)

var (
	fallbackMu    sync.Mutex
	fallbackUntil = map[[2]uint32]time.Time{}
	fallbackWhy   = map[[2]uint32]string{} // batch 89: the why of the pair's mark, for its next battle record (FallbackWhy)
)

func pairKey(a, b uint32) [2]uint32 {
	if a > b {
		a, b = b, a
	}
	return [2]uint32{a, b}
}

// MarkDirect sends this pair's next same-region attempts direct for fallbackFor. why is logged (no addresses).
func MarkDirect(a, b uint32, why string) {
	if a == 0 || b == 0 || a == b {
		return
	}
	now := time.Now()
	fallbackMu.Lock()
	k := pairKey(a, b)
	_, already := fallbackUntil[k]
	if len(fallbackUntil) >= fallbackMax {
		for key, until := range fallbackUntil {
			if now.After(until) {
				delete(fallbackUntil, key)
				delete(fallbackWhy, key)
			}
		}
	}
	if len(fallbackUntil) < fallbackMax || already {
		fallbackUntil[k] = now.Add(fallbackFor)
		fallbackWhy[k] = why
	}
	fallbackMu.Unlock()
	if !already {
		logging.Notice("RELAY", "fallback: the next attempt for this pair goes direct:", why)
	}
}

// failureCounts (batch 92, relay_fallback) reports whether a failed relayed match may send players direct: heard is
// whether the relay received anything from either console of that match.
func failureCounts(heard bool) bool {
	switch ffcmatch.GetConfig().RelayFallbackMode() {
	case ffcmatch.RelayFallbackOff:
		return false
	case ffcmatch.RelayFallbackServer:
		return !heard
	}
	return true
}

// ReportFailed is natneg's report of a relayed session that failed for a console (batch 79; batch 92: only a mark when
// relay_fallback allows it).
//
// Batch 96: with "server" the question is asked fallbackSettle after the report, when the other console's own pings have
// had time to arrive.
func ReportFailed(cookie, a, b uint32, why string) {
	if ffcmatch.GetConfig().RelayFallbackMode() == ffcmatch.RelayFallbackServer {
		time.AfterFunc(fallbackSettle, func() { reportFailed(cookie, a, b, why) })
		return
	}
	reportFailed(cookie, a, b, why)
}

func reportFailed(cookie, a, b uint32, why string) {
	heard := false
	if r := Default(); r != nil {
		heard = r.Heard(cookie)
	}
	if !failureCounts(heard) {
		logging.Notice("RELAY", "a relayed match failed, the pair stays on the relay (relay_fallback):", why)
		return
	}
	MarkDirect(a, b, why)
}

// Heard reports whether the relay received anything from a console of the natneg session cookie.
func (r *Relay) Heard(cookie uint32) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pingAddrs[cookie]) > 0 {
		return true
	}
	for _, p := range r.pairs {
		if p.hasCookie && p.cookie == cookie && r.heardPair(p) {
			return true
		}
	}
	at, ok := r.heardDone[cookie]
	return ok && time.Since(at) < heardKeep
}

// heardKeep: how long Heard remembers a match that has already ended (batch 162; a failure report can come after its end).
const heardKeep = time.Minute

// noteHeard remembers p, which is about to be removed. Under the relay lock.
func (r *Relay) noteHeard(p *pair, now time.Time) {
	for c, at := range r.heardDone {
		if now.Sub(at) >= heardKeep {
			delete(r.heardDone, c)
		}
	}
	if p.hasCookie && (r.heardPair(p) || p.rec != nil && p.rec.connected) {
		r.heardDone[p.cookie] = now
	}
}

// heardPair is Heard for a registered match. Under the relay lock.
func (r *Relay) heardPair(p *pair) bool {
	return p.links[0] != nil || p.links[1] != nil || !p.firstAccept.IsZero() || p.hasCookie && len(r.pingAddrs[p.cookie]) > 0
}

// DirectFallback reports whether this pair is marked to go direct now.
func DirectFallback(a, b uint32) bool {
	if ffcmatch.GetConfig().RelayFallbackMode() == ffcmatch.RelayFallbackOff {
		return false // switched off live: marks made before no longer count
	}
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	until, ok := fallbackUntil[pairKey(a, b)]
	if ok && time.Now().After(until) {
		delete(fallbackUntil, pairKey(a, b))
		delete(fallbackWhy, pairKey(a, b))
		return false
	}
	return ok
}

// FallbackWhy (batch 89): why this pair was last marked to go direct ("" if it is not marked). No addresses.
func FallbackWhy(a, b uint32) string {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	if _, ok := fallbackUntil[pairKey(a, b)]; !ok {
		return ""
	}
	return fallbackWhy[pairKey(a, b)]
}

// checkGTUp marks a same-region pair for fallback when natneg handed both consoles the relay but the GT2
// connection is not up on both links within fallbackGTWait. Called from tick under the relay lock.
func (r *Relay) checkGTUp(p *pair, now time.Time) {
	if p.fellBack || p.regA != p.regB || p.superseded || p.bot != nil || now.Sub(p.created) < fallbackGTWait {
		return
	}
	if p.links[0] != nil && p.links[0].accepted && p.links[1] != nil && p.links[1].accepted {
		return
	}
	if p.rec != nil && p.rec.legs[0].msgsIn > 0 && p.rec.legs[1].msgsIn > 0 {
		return // it did connect (links may since have closed)
	}
	p.fellBack = true
	if !failureCounts(r.heardPair(p)) {
		logging.Notice("RELAY", "a relayed match did not connect in time, the pair stays on the relay (relay_fallback)")
		return
	}
	go MarkDirect(p.pidA, p.pidB, "relay connection not up in time")
}

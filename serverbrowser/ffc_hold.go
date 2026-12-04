package serverbrowser

import (
	"sync"
	"sync/atomic"
	"time"
	"wwfc/ffchold"
	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Battle with Anyone long-poll (s213 ops item 2b, IDEAS.md M1).
//
// The DS only acts on a complete server list. After an empty one it asks again 4 s later, then every 12 s
// (DWCi_MatchProcess.c:70-76); the list itself times out after 30 s (DWCi_SBUpdateAsync.c:130). So instead of
// answering "nobody" at once, an empty dental2ds Battle with Anyone answer is held while the server re-checks for
// a compatible host every holdPoll, and is sent as soon as one appears or when the cap (hold_empty_ms in
// ffc_match.json, default 8 s) runs out.
//
// Why 8 s: it covers the stock 4 s re-query gap twice over, so a host that registers within 8 s of the query is
// listed at once instead of at the 4 s / 16 s re-query; and it leaves 22 s of the client's 30 s list timeout for
// DNS, the TCP connect and network delay, so a held answer can never turn into a client-side timeout. Values
// above holdMaxCap are clamped. Each held query costs one goroutine (the per-connection RPC already waiting) and a
// session-list scan every holdPoll.
//
// Pair guard: two searchers that are both held would see each other in the same poll and reserve each other at
// the same instant (a crossed reservation, both get refused). The guard serialises answers: once A has been listed
// host B, B's answers leave A out for pairGuard, so only A reserves.
// Note: the guard runs on every dental2ds Battle with Anyone answer while hold_empty_ms > 0, not only on held
// ones: a non-held answer that would list A to B within pairGuard of B being listed to A also leaves A out (B
// then sees one host fewer for up to 3 s, or an empty list that is itself held). hold_empty_ms 0 = no guard.

var (
	holdPoll   = 250 * time.Millisecond
	holdMaxCap = 20 * time.Second
	pairGuard  = 3 * time.Second

	heldNow atomic.Int64 // answers held right now (see hold_max_concurrent)

	pairMu   sync.Mutex
	pairSeen = map[[2]string]time.Time{} // {listed host, searcher} -> when
)

// ffcSearch answers a dental2ds server-list query: filter, Battle with Anyone tuning, pair guard, and the hold.
func ffcSearch(moduleName string, filter string) []map[string]string {
	pid, anybody := ffcmatch.SearcherPid(filter)
	hold, limit := time.Duration(0), 0
	if anybody {
		c := ffcmatch.GetConfig()
		hold, limit = min(time.Duration(c.HoldEmptyMs)*time.Millisecond, holdMaxCap), c.HoldLimit()
	}

	search := func() []map[string]string {
		all := sessionServers()
		servers := filterServers(moduleName, all, ffcmatch.GameName, filter)
		servers = ffcTune(moduleName, all, servers, filter)
		if hold > 0 { // also non-held answers: see the Pair guard note above
			servers = guardPairs(pid, servers)
		}
		return servers
	}

	servers := search()
	if len(servers) != 0 || hold <= 0 {
		return servers
	}
	// Backend shutdown / reload: answer at once (ffchold.Stop releases holds already in progress too).
	if !ffchold.Begin() {
		return servers
	}
	defer ffchold.End()
	// Global cap on concurrently held answers (hold_max_concurrent): beyond it, answer empty at once (stock).
	if n := heldNow.Add(1); n > int64(limit) {
		heldNow.Add(-1)
		logging.Warn(moduleName, "FFC hold:", aurora.Cyan(pid), "not held,", aurora.Cyan(n-1), "answers already held (limit", aurora.Cyan(limit), ")")
		return servers
	}
	defer heldNow.Add(-1)

	start := time.Now()
	timer := time.NewTimer(hold)
	defer timer.Stop()
	ticker := time.NewTicker(holdPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if servers = search(); len(servers) != 0 {
				logging.Notice(moduleName, "FFC hold:", aurora.Cyan(pid), "answered after", aurora.Cyan(time.Since(start).Round(time.Millisecond).String()),
					"with", aurora.BrightCyan(len(servers)), "hosts")
				return servers
			}
			continue
		case <-timer.C:
		case <-ffchold.Stopping():
		}
		logging.Info(moduleName, "FFC hold:", aurora.Cyan(pid), "still empty after", aurora.Cyan(time.Since(start).Round(time.Millisecond).String()))
		return servers
	}
}

// guardPairs drops hosts that were themselves just answered with this searcher (see Pair guard above) and records
// the hosts this searcher is now being given.
func guardPairs(me string, servers []map[string]string) []map[string]string {
	if me == "" || len(servers) == 0 {
		return servers
	}
	now := time.Now()
	pairMu.Lock()
	defer pairMu.Unlock()
	var out []map[string]string
	for _, s := range servers {
		if at, ok := pairSeen[[2]string{me, s["dwc_pid"]}]; ok && now.Sub(at) < pairGuard {
			continue
		}
		out = append(out, s)
	}
	for _, s := range out {
		pairSeen[[2]string{s["dwc_pid"], me}] = now
	}
	if len(pairSeen) > 10000 {
		for k, at := range pairSeen {
			if now.Sub(at) >= pairGuard {
				delete(pairSeen, k)
			}
		}
	}
	return out
}

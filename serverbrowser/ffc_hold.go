package serverbrowser

import (
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"wwfc/ffchold"
	"wwfc/ffcmatch"
	"wwfc/logging"
	"wwfc/qr2"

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

// Async hold (MATCH_TEST.md bugs B and C). A server-browser connection's packets are handled one at a time, and
// the frontend forwards the next one only after the previous one returned. A hold that slept inside the request
// therefore also held back the next request on that connection: a DS reserved while its own query was held sends
// its RESV_OK on that same connection, and it was read only when the hold ended (up to the 3 s pair guard /
// 8 s cap on the bench). Now the held query runs in its own goroutine (startHeld) and the connection keeps being
// read. Writes stay ordered: any later packet on the connection first releases the held query and waits until
// its answer has been sent (releaseConn). A searcher that stops searching is released at once: when the server
// relays a reservation to or from it (qr2 match-command hook, releasePid), or when its own QR2 session shows it is
// hosting / full (checked every poll).

// heldQuery is one held Battle with Anyone answer.
type heldQuery struct {
	moduleName string
	pid        string
	search     func() []map[string]string
	hold       time.Duration
	release    chan struct{}
	relOnce    sync.Once
	done       chan struct{}
	reason     atomic.Value // string: why it was released early
}

// Release ends the hold at its next check; the answer is searched once more and sent.
func (h *heldQuery) Release(reason string) {
	h.relOnce.Do(func() {
		h.reason.Store(reason)
		close(h.release)
	})
}

var (
	heldMu     sync.Mutex
	heldByConn = map[uint64]*heldQuery{}
	heldByPid  = map[string]map[*heldQuery]struct{}{} // a profile can have more than one SB connection

	// releaseWaitMax bounds how long a new request waits for the released answer to be sent. It is above the
	// frontend's SendPacket write timeout (5 s, main.go sendPacketWriteTimeout): a released answer stuck in a
	// stalled write is either sent or its connection closed before the next answer may go, so answers on one
	// connection stay in request order even under write stalls.
	releaseWaitMax = 6 * time.Second
)

// ffcSearch answers a dental2ds server-list query synchronously (used by tests; the server uses ffcPrepare +
// startHeld).
func ffcSearch(moduleName string, filter string) []map[string]string {
	servers, h := ffcPrepare(moduleName, filter)
	if h == nil {
		return servers
	}
	defer h.finish()
	return h.wait()
}

// searcherFits (batch 169): the search comes from the network of the profile it names. Tests replace it.
var searcherFits = qr2.FromProfileNetwork

// ffcPrepareFor is ffcPrepare for a request from address. A search in somebody else's name is answered at once and leaves
// no trace: no hold, pair guard, search timer or battle bot.
func ffcPrepareFor(moduleName, address, filter string) ([]map[string]string, *heldQuery) {
	if pid, anybody := ffcmatch.SearcherPid(filter); anybody && !searcherFits(address, pid) {
		return filterServers(moduleName, sessionServers(), ffcmatch.GameName, filter), nil
	}
	return ffcPrepare(moduleName, filter)
}

// ffcPrepare runs the dental2ds search (filter, Battle with Anyone tuning, pair guard). It returns a heldQuery
// when the answer is empty and should be held (hold_empty_ms > 0, under hold_max_concurrent, no shutdown in
// progress); the caller must then call wait and finish.
func ffcPrepare(moduleName string, filter string) ([]map[string]string, *heldQuery) {
	pid, anybody := ffcmatch.SearcherPid(filter)
	hold, limit := time.Duration(0), 0
	if anybody {
		c := ffcmatch.GetConfig()
		hold, limit = min(time.Duration(c.HoldEmptyMs)*time.Millisecond, holdMaxCap), c.HoldLimit()
	}

	search := func() []map[string]string {
		all := sessionServers()
		servers := filterServers(moduleName, all, ffcmatch.GameName, filter)
		raw := len(servers)
		servers = ffcTune(moduleName, all, servers, filter)
		if anybody && raw == 0 {
			botAnyone(pid) // batch 84: nobody for this searcher at all: the battle bot may join it (qr2/battlebot_anyone.go)
		}
		if hold > 0 { // also non-held answers: see the Pair guard note above
			servers = guardPairs(pid, servers)
		}
		return servers
	}

	servers := search()
	if len(servers) != 0 || hold <= 0 {
		return servers, nil
	}
	// Backend shutdown / reload: answer at once (ffchold.Stop releases holds already in progress too).
	if !ffchold.Begin() {
		return servers, nil
	}
	// Global cap on concurrently held answers (hold_max_concurrent): beyond it, answer empty at once (stock).
	if n := heldNow.Add(1); n > int64(limit) {
		heldNow.Add(-1)
		ffchold.End()
		logging.Warn(moduleName, "FFC hold:", aurora.Cyan(pid), "not held,", aurora.Cyan(n-1), "answers already held (limit", aurora.Cyan(limit), ")")
		return servers, nil
	}
	return servers, &heldQuery{moduleName: moduleName, pid: pid, search: search, hold: hold,
		release: make(chan struct{}), done: make(chan struct{})}
}

// hosting reports whether the searcher's own QR2 session shows it is no longer just searching: a host state
// other than 0 / 2 (the two states a Battle with Anyone searcher advertises) or a full session.
func (h *heldQuery) hosting() bool {
	pid, ok := qr2.ParseProfileID(h.pid)
	if !ok {
		return false
	}
	data, ok := sessionDataByPID(pid)
	if !ok {
		return false
	}
	if st, ok := data["dwc_hoststate"]; ok && st != "0" && st != "2" {
		return true
	}
	np, err1 := strconv.Atoi(data["numplayers"])
	mp, err2 := strconv.Atoi(data["maxplayers"])
	return err1 == nil && err2 == nil && mp > 0 && np >= mp
}

// wait re-checks every holdPoll until a host qualifies, the cap runs out, the query is released, or the backend
// shuts down, and returns the answer to send.
func (h *heldQuery) wait() []map[string]string {
	start := time.Now()
	timer := time.NewTimer(h.hold)
	defer timer.Stop()
	ticker := time.NewTicker(holdPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if servers := h.search(); len(servers) != 0 {
				logging.Notice(h.moduleName, "FFC hold:", aurora.Cyan(h.pid), "answered after", aurora.Cyan(time.Since(start).Round(time.Millisecond).String()),
					"with", aurora.BrightCyan(len(servers)), "hosts")
				return servers
			}
			if h.hosting() {
				h.Release("searcher is hosting")
			}
			continue
		case <-h.release:
			servers := h.search()
			reason, _ := h.reason.Load().(string)
			logging.Info(h.moduleName, "FFC hold:", aurora.Cyan(h.pid), "released after", aurora.Cyan(time.Since(start).Round(time.Millisecond).String()),
				"("+reason+") with", aurora.BrightCyan(len(servers)), "hosts")
			return servers
		case <-timer.C:
		case <-ffchold.Stopping():
		}
		logging.Info(h.moduleName, "FFC hold:", aurora.Cyan(h.pid), "still empty after", aurora.Cyan(time.Since(start).Round(time.Millisecond).String()))
		return []map[string]string{}
	}
}

// finish releases the hold's slots. Called after the answer has been sent.
func (h *heldQuery) finish() {
	heldNow.Add(-1)
	ffchold.End()
	close(h.done)
}

// startHeld runs a held query for connection conn in its own goroutine; send writes the answer.
func startHeld(conn uint64, h *heldQuery, send func([]map[string]string)) {
	heldMu.Lock()
	if old := heldByConn[conn]; old != nil {
		old.Release("newer query") // not expected: releaseConn runs before every packet
	}
	heldByConn[conn] = h
	if h.pid != "" {
		if heldByPid[h.pid] == nil {
			heldByPid[h.pid] = map[*heldQuery]struct{}{}
		}
		heldByPid[h.pid][h] = struct{}{}
	}
	heldMu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				logging.Error(h.moduleName, "FFC hold: recovered from panic:", r)
			}
			heldMu.Lock()
			if heldByConn[conn] == h {
				delete(heldByConn, conn)
			}
			if set := heldByPid[h.pid]; set != nil {
				delete(set, h)
				if len(set) == 0 {
					delete(heldByPid, h.pid)
				}
			}
			heldMu.Unlock()
			h.finish()
		}()
		send(h.wait())
	}()
}

// releaseConn releases the query held for connection conn, if any. With wait, it returns only after the held
// answer has been sent (bounded by releaseWaitMax), so answers on one connection stay in request order.
func releaseConn(conn uint64, wait bool, reason string) {
	heldMu.Lock()
	h := heldByConn[conn]
	heldMu.Unlock()
	if h == nil {
		return
	}
	h.Release(reason)
	if !wait {
		return
	}
	select {
	case <-h.done:
	case <-time.After(releaseWaitMax):
		logging.Warn(h.moduleName, "FFC hold:", aurora.Cyan(h.pid), "released answer not sent within", aurora.Cyan(releaseWaitMax.String()))
	}
}

// releasePid releases every query held for searcher pid (it was just reserved or reserved someone), on all of
// its server-browser connections.
func releasePid(pid string, reason string) {
	heldMu.Lock()
	hs := make([]*heldQuery, 0, len(heldByPid[pid]))
	for h := range heldByPid[pid] {
		hs = append(hs, h)
	}
	heldMu.Unlock()
	for _, h := range hs {
		h.Release(reason)
	}
}

// botAnyone is qr2.MaybeBotAnyone (tests replace it).
var botAnyone = qr2.MaybeBotAnyone

func init() {
	qr2.SetMatchCommandHook(func(pid string, cmd byte) {
		releasePid(pid, "match command "+strconv.Itoa(int(cmd)))
	})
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

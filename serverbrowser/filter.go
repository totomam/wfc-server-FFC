package serverbrowser

import (
	"fmt"
	"strconv"
	"time"
	"wwfc/battlebot"
	"wwfc/ffchold"
	"wwfc/ffcmatch"
	"wwfc/filter"
	"wwfc/logging"
	"wwfc/qr2"

	"github.com/logrusorgru/aurora/v3"
)

// DWC makes requests in the following formats:
// Matching ver 03: dwc_mver = %d and dwc_pid != %u and maxplayers = %d and numplayers < %d and dwc_mtype = %d and dwc_hoststate = %u and dwc_suspend = %u and (%s)
// Matching ver 90: dwc_mver = %d and dwc_pid != %u and maxplayers = %d and numplayers < %d and dwc_mtype = %d and dwc_mresv != dwc_pid and (%s)
// ...OR
// Self Lookup: dwc_pid = %u

// Example: dwc_mver = 90 and dwc_pid != 43 and maxplayers = 11 and numplayers < 11 and dwc_mtype = 0 and dwc_hoststate = 2 and dwc_suspend = 0 and (rk = 'vs' and ev >= 4250 and ev <= 5750 and p = 0)

func filterServers(moduleName string, servers []map[string]string, queryGame string, expression string) []map[string]string {
	// Matchmaking search
	tree, err := filter.Parse(expression)
	if err != nil {
		logging.Error(moduleName, "Error parsing filter:", err.Error())
		return []map[string]string{}
	}

	var filtered []map[string]string
	playing := battlebot.PlayingWithBot() // batch 158: a player in a battle with the bot is not offered to others

	for _, server := range servers {
		if server["gamename"] != queryGame {
			continue
		}

		if id, ok := qr2.ParseProfileID(server["dwc_pid"]); ok && playing[id] {
			continue
		}

		if server["+deviceauth"] != "1" {
			continue
		}

		if server["dwc_mver"] == "90" && (server["dwc_hoststate"] != "0" && server["dwc_hoststate"] != "2") {
			continue
		}

		ret, err := safeEval(tree, publicFields(server), queryGame)
		if err != nil {
			logging.Error(moduleName, "Error evaluating filter:", err.Error())
			return []map[string]string{}
		}

		if ret != 0 {
			filtered = append(filtered, server)
		}
	}

	if len(filtered) != 0 {
		logging.Info(moduleName, "Matched", aurora.BrightCyan(len(filtered)), "servers")
	}

	return filtered
}

func filterSelfLookup(moduleName string, servers []map[string]string, queryGame string, dwcPid string, publicIP string) []map[string]string {
	return selfLookupPass(moduleName, servers, queryGame, dwcPid, publicIP, true)
}

// selfLookupPass is filterSelfLookup; with logResult false it logs nothing (lookupWithWait's re-read after the
// auth wait: the first pass already logged the lookup).
func selfLookupPass(moduleName string, servers []map[string]string, queryGame string, dwcPid string, publicIP string, logResult bool) []map[string]string {
	// Resolve straight through the login session first: it exists as soon
	// as the profile's first QR2 heartbeat is processed, well before that
	// session finishes QR2 challenge authentication. Falling through to the
	// Authenticated-only server list below meant this lookup could sit
	// blocked for the whole challenge window.
	if pid, err := strconv.ParseUint(dwcPid, 10, 32); err == nil {
		if data, ok := sessionDataByPID(uint32(pid)); ok && data["gamename"] == queryGame {
			if logResult {
				logging.Info(moduleName, "Lookup", aurora.Cyan(dwcPid), "ok (via login session)")
			}
			return []map[string]string{data}
		}
	}

	var filtered []map[string]string

	// Search for where the profile ID matches
	for _, server := range servers {
		if server["gamename"] != queryGame {
			continue
		}

		if server["dwc_pid"] == dwcPid {
			// May not be a self lookup, some games search for friends like this
			if logResult {
				logging.Info(moduleName, "Lookup", aurora.Cyan(dwcPid), "ok")
			}
			return []map[string]string{server}
		}

		// Alternatively, if the server hasn't set its dwc_pid field yet, we return servers matching the request's public IP.
		// If multiple servers exist with the same public IP then the client will use the one with the matching port.
		// This is a bit of a hack to speed up server creation.
		if _, ok := server["dwc_pid"]; !ok && server["publicip"] == publicIP {
			// Create a copy of the map with some values changed
			newServer := map[string]string{}
			for k, v := range server {
				newServer[k] = v
			}
			newServer["dwc_pid"] = dwcPid
			newServer["dwc_mtype"] = "0"
			newServer["dwc_mver"] = "0"
			filtered = append(filtered, newServer)
		}
	}

	if len(filtered) == 0 {
		return []map[string]string{}
	}

	if logResult {
		logging.Info(moduleName, "Self lookup for", aurora.Cyan(dwcPid), "matched", aurora.BrightCyan(len(filtered)), "servers via public IP")
	}
	return filtered
}

// self_lookup_wait_ms (ffc_match.json, default 0 = stock) bounds how long a "dwc_pid = X" lookup waits for X's
// entry to appear (or to become complete, e.g. the profile's first heartbeat still being processed) instead of
// answering an empty list. An empty answer costs the client a fixed 12 s before it asks again (DWCi_SBCallback /
// DWCi_MatchProcess, IDEAS.md M2); the host's own heartbeat normally lands a few ms before its lookup, so a short
// wait (suggested 150 ms) closes that race. selfLookupWaitMax clamps the key.
var (
	selfLookupWaitMax = time.Second
	selfLookupPoll    = 25 * time.Millisecond

	// self_lookup_auth_wait_ms (default 0 = stock): see lookupWithWait. authWaitMax clamps the key.
	authWaitMax  = 2 * time.Second
	authWaitPoll = 10 * time.Millisecond

	// qr2 accessors (replaced in tests)
	sessionServers   = qr2.GetSessionServers
	sessionDataByPID = qr2.GetSessionDataByProfileID
	noteSelfLookup   = qr2.NoteSelfLookupFrom
	sessionAuthState = qr2.SessionAuthState
)

// selfLookupWaitGames: games whose "dwc_pid = X" lookups get lookupWithWait (empty-answer wait + self-lookup
// tracking for the RESERVATION hold). The live-log evidence is FFC's; other games keep the stock single pass.
var selfLookupWaitGames = map[string]bool{"dental2ds": true}

// answerSelfLookup answers a "dwc_pid = X" lookup: lookupWithWait for selfLookupWaitGames when one of the
// friend-match keys in ffc_match.json is on, stock otherwise (all keys off = stock).
func answerSelfLookup(moduleName string, queryGame string, dwcPid string, publicIP string) []map[string]string {
	if selfLookupWaitGames[queryGame] {
		if c := ffcmatch.GetConfig(); c.FriendKeysOn() {
			return lookupWithWait(moduleName, queryGame, dwcPid, publicIP, min(time.Duration(c.SelfLookupWaitMs)*time.Millisecond, selfLookupWaitMax),
				min(time.Duration(c.SelfLookupAuthWaitMs)*time.Millisecond, authWaitMax))
		}
	}
	servers := filterSelfLookup(moduleName, sessionServers(), queryGame, dwcPid, publicIP)
	if len(servers) == 0 {
		logging.Error(moduleName, "Could not find server with dwc_pid", aurora.Cyan(dwcPid))
	}
	return servers
}

// lookupWithWait runs filterSelfLookup, retrying every selfLookupPoll for up to wait (0 = one pass) while the
// answer is empty.
//
// Host self-lookup (MATCH_TEST.md bug A): when the entry found is the caller's own (caller public IP = entry), the
// answer is held for up to authWait (0 = stock) until the caller's QR2 session has answered the QR2 challenge.
// Before that the DS does not know its own public address yet (DWCi_QR2PublicAddrCallback has not run), so it
// cannot recognise its own entry, asks again 4 s later, and answers every RESERVATION meanwhile with RESV_WAIT
// (the guest then retries 12 s later). On the bench the "via login session" answer beat the challenge reply by
// 18 ms in 8/8 runs.
// A non-empty answer is offered to qr2.NoteSelfLookupFrom, which records it as the host's self-lookup
// only when the caller can only be the host itself; GPCM uses that to time a guest's RESERVATION.
func lookupWithWait(moduleName string, queryGame string, dwcPid string, publicIP string, wait, authWait time.Duration) []map[string]string {
	start := time.Now()
	for {
		servers := filterSelfLookup(moduleName, sessionServers(), queryGame, dwcPid, publicIP)
		if len(servers) != 0 {
			if waited := time.Since(start); waited >= selfLookupPoll {
				logging.Notice(moduleName, "Lookup", aurora.Cyan(dwcPid), "answered after waiting", aurora.Cyan(waited.Round(time.Millisecond).String()))
			}
			if s := servers[0]; authWait > 0 && (s["publicip"] == publicIP || s["+gppublicip"] == publicIP) {
				if pid, ok := qr2.ParseProfileID(dwcPid); ok && waitAuthenticated(moduleName, pid, authWait) {
					// Re-read: the entry may have changed while waiting
					if fresh := selfLookupPass(moduleName, sessionServers(), queryGame, dwcPid, publicIP, false); len(fresh) != 0 {
						servers = fresh
					}
				}
			}
			if pid, ok := qr2.ParseProfileID(dwcPid); ok {
				noteSelfLookup(pid, publicIP) // keyed on pid's own identity, see qr2.NoteSelfLookupFrom
			}
			return servers
		}
		waited := time.Since(start)
		if waited >= wait {
			logging.Error(moduleName, "Could not find server with dwc_pid", aurora.Cyan(dwcPid), "after", aurora.Cyan(waited.Round(time.Millisecond).String()))
			return servers
		}
		time.Sleep(min(selfLookupPoll, wait-waited))
	}
}

// waitAuthenticated waits up to maxWait for pid's QR2 session to be authenticated (see lookupWithWait). It
// returns whether it waited at all. Ends early when pid has no QR2 session or on backend shutdown.
func waitAuthenticated(moduleName string, pid uint32, maxWait time.Duration) bool {
	if has, auth := sessionAuthState(pid); !has || auth {
		return false
	}
	if !ffchold.Begin() {
		return false
	}
	defer ffchold.End()
	start := time.Now()
	stopping := ffchold.Stopping()
	for {
		has, auth := sessionAuthState(pid)
		waited := time.Since(start)
		if auth {
			logging.Notice(moduleName, "Self lookup", aurora.Cyan(pid), "answered after the QR2 challenge,", aurora.Cyan(waited.Round(time.Millisecond).String()))
			return true
		}
		if !has || waited >= maxWait {
			logging.Warn(moduleName, "Self lookup", aurora.Cyan(pid), "answered before the QR2 challenge after", aurora.Cyan(waited.Round(time.Millisecond).String()))
			return true
		}
		t := time.NewTimer(min(authWaitPoll, maxWait-waited))
		select {
		case <-t.C:
		case <-stopping:
			t.Stop()
			return true
		}
	}
}

// safeEval is a second guard around filter.Eval: a panic in the evaluator
// must only fail this query, never the whole server.
func safeEval(tree *filter.TreeNode, server map[string]string, queryGame string) (ret int64, err error) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			err = fmt.Errorf("filter eval panic: %v", r)
		}
	}()
	return filter.Eval(tree, server, queryGame)
}

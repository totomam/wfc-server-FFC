package qr2

import "time"

// First leaver of a 2-player match group (ffc-decomp s137-online, NET-35 follow-up). FFC posts no battle-end when the
// other console drops mid-battle, so the remaining console sends no result report and the pair gets no match_results
// row: the NET-35 forfeit (a lone report older than the timeout = loss for the non-reporter) had nothing to act on.
// The server sees who left the group first; nas (OnFirstLeave) turns that into a lone row for the player who stayed
// when no report of the pair arrives (nas/dls_abandon.go).

// OnFirstLeave is called (in its own goroutine, qr2 mutex not held) when a player leaves a group of exactly two
// players of game "dental2ds": leaver left first, stayer is still in the group, since = the group's creation time.
var OnFirstLeave func(leaver, stayer uint32, since time.Time)

// firstLeaveGames: the games whose 2-player groups report a first leaver (FFC only).
var firstLeaveGames = map[string]bool{"dental2ds": true}

// noteFirstLeave: s is about to leave g. abandonEligible is false for a removal that isn't really the player
// leaving a match - a QR2 challenge timeout (the session may never have finished authenticating at all) or a
// session replacement (the same profile reconnecting, evicting its own old session) - as opposed to an explicit
// logout, status update, or the group simply running out of other members. Expects the qr2 mutex to be locked.
func noteFirstLeave(s *Session, g *Group, abandonEligible bool) {
	if OnFirstLeave == nil || g == nil || !abandonEligible || !firstLeaveGames[g.GameName] || len(g.players) != 2 {
		return
	}
	var stayerSession *Session
	for p := range g.players {
		if p != s {
			stayerSession = p
		}
	}
	leaver := pidOf(s)
	stayer := pidOf(stayerSession)
	if leaver == 0 || stayer == 0 || leaver == stayer {
		return
	}
	if !natnegSucceededBetween(stayerSession, s) {
		// They were grouped but never actually connected - e.g. the cookie
		// push that starts NATNEG never reached the host - so there's no
		// real battle to have been abandoned.
		return
	}
	go OnFirstLeave(leaver, stayer, g.CreateTime)
}

// natnegSucceededBetween reports whether a's own record of connecting to b
// (set by ProcessNATNEGReport or processTellAddr) shows a confirmed success.
func natnegSucceededBetween(a, b *Session) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Data["+conn_"+b.Data["+joinindex"]] == "2"
}

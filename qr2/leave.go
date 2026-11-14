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

// noteFirstLeave: s is about to leave g. Expects the qr2 mutex to be locked.
func noteFirstLeave(s *Session, g *Group) {
	if OnFirstLeave == nil || g == nil || !firstLeaveGames[g.GameName] || len(g.players) != 2 {
		return
	}
	var stayer uint32
	for p := range g.players {
		if p != s {
			stayer = pidOf(p)
		}
	}
	leaver := pidOf(s)
	if leaver == 0 || stayer == 0 || leaver == stayer {
		return
	}
	go OnFirstLeave(leaver, stayer, g.CreateTime)
}

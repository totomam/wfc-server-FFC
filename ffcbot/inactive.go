package main

import (
	"fmt"
	"time"
)

// Leaderboard inactivity (batch 14, owner): a player with no rated session in the last leaderboard_inactive_days
// (default 30) is left off /leaderboard and the weekly post. Nothing is deleted: the rating stays, /profile still
// shows it (marked inactive), and the next rated session puts the player back on the board.
//
// The optional rating decay of batch 14 was removed in batch 16 (owner; it was pending and off): ratings never
// change without a session.

// Inactive: the player has rated sessions, but none within window of now.
func Inactive(p *PlayerRating, now time.Time, window time.Duration) bool {
	return p != nil && p.Rated > 0 && now.Sub(p.LastRatedAt) > window
}

// InactiveText: the /profile note for an inactive player ("" when active).
func InactiveText(p *PlayerRating, now time.Time, window time.Duration) string {
	if !Inactive(p, now, window) {
		return ""
	}
	days := int(window / (24 * time.Hour))
	return fmt.Sprintf("Inactive: no match that counted for rating in %d days, so not on the leaderboard; the next one brings them back.", days)
}

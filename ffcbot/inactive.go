package main

import (
	"fmt"
	"time"
)

// Leaderboard inactivity (batch 14, owner): a player with no rated session in the last leaderboard_inactive_days
// (default 30) is left off /leaderboard and the weekly post. Nothing is deleted: the rating stays, /profile still
// shows it (marked inactive), and the next rated session puts the player back on the board.
//
// Optional slow decay (rating_decay, OFF by default): past the inactive window, a rating above Floor loses PerWeek
// points for every full week without a rated session, never going under Floor. It is part of the replay (elo.go
// ReplayRules): the loss is taken just before the player's next rated session, so ratings stay a pure function of
// the sessions and the config. /profile shows what the rating would be if they played now.

// DecayRule is the configured decay (config_batch14.go Decay).
type DecayRule struct {
	Enabled bool
	PerWeek float64
	Floor   float64
	After   time.Duration // the inactive window: no decay before it
}

const week = 7 * 24 * time.Hour

// Apply: the rating after the decay for the gap from last (the player's last rated session) to at.
func (d DecayRule) Apply(r float64, last, at time.Time) float64 {
	if !d.Enabled || last.IsZero() || r <= d.Floor || d.PerWeek <= 0 {
		return r
	}
	gap := at.Sub(last) - d.After
	if gap < week {
		return r
	}
	r -= float64(gap/week) * d.PerWeek
	if r < d.Floor {
		r = d.Floor
	}
	return r
}

// Inactive: the player has rated sessions, but none within window of now.
func Inactive(p *PlayerRating, now time.Time, window time.Duration) bool {
	return p != nil && p.Rated > 0 && now.Sub(p.LastRatedAt) > window
}

// InactiveText: the /profile note for an inactive player ("" when active).
func InactiveText(p *PlayerRating, now time.Time, window time.Duration, decay DecayRule) string {
	if !Inactive(p, now, window) {
		return ""
	}
	days := int(window / (24 * time.Hour))
	t := fmt.Sprintf("Inactive: no rated session in %d days, so not on the leaderboard; the next rated session brings them back.", days)
	if decay.Enabled {
		if now := Shown(decay.Apply(p.Rating, p.LastRatedAt, now)); now != Shown(p.Rating) {
			t += fmt.Sprintf(" Rating after inactivity decay: %d.", now)
		}
	}
	return t
}

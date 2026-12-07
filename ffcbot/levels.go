package main

import (
	"sort"
)

// Levels (owner decisions 2026-12-07; curve and role steps chosen by ops 2026-12-06, documented in README.md):
//   - playtime XP: 1 XP per minute of ACTIVE playtime (the server already leaves idle menu time out), at most
//     XPPerDayCap (240 = 4 hours) per day. A "day" is one of the game server's ffc_playtime_daily rows: the server day
//     (06:00 America/New_York) from the server batch that moves playtime days; rows written before it are UTC days;
//   - match XP: XPPerRatedSession per RATED session (a rated drawn session counts). Unrated sessions (over a daily
//     cap, voided, expired, didn't finish) give none, so match XP has the same daily limits as rating (3 rated
//     sessions per pair, 20 per player per server day), and a void takes the XP back on the next replay;
//   - level n needs 50*n*(n-1) XP in total: level 2 at 100, 3 at 300, 4 at 600, 5 at 1000, 10 at 4500, 20 at 19000.
//
// Level roles: the bot creates "FFC Level 5", "FFC Level 10", ... (LevelRoleSteps) below its own role and gives each
// linked member only the highest step reached.
const (
	XPPerRatedSession = 20
	XPPerDayCap       = 240
	MaxLevel          = 100
	RolePrefix        = "FFC Level "
	SecondsPerXP      = 60
)

// TotalXP: playtime XP (per-day capped) + match XP from rated sessions (PlayerRating.Rated; nil = none).
func TotalXP(days map[string]int64, p *PlayerRating) int {
	xp := PlayXP(days)
	if p != nil {
		xp += XPPerRatedSession * p.Rated
	}
	return xp
}

var LevelRoleSteps = []int{5, 10, 15, 20, 30, 40, 50}

// PlayXP from per-day active seconds.
func PlayXP(days map[string]int64) int {
	xp := 0
	for _, s := range days {
		d := int(s / SecondsPerXP)
		if d > XPPerDayCap {
			d = XPPerDayCap
		}
		if d > 0 {
			xp += d
		}
	}
	return xp
}

func XPForLevel(n int) int { return 50 * n * (n - 1) }

// LevelFor total XP (level 1 at 0 XP).
func LevelFor(xp int) int {
	n := 1
	for n < MaxLevel && xp >= XPForLevel(n+1) {
		n++
	}
	return n
}

// RoleStep: the highest LevelRoleSteps value <= level, 0 when below the first.
func RoleStep(level int) int {
	steps := append([]int(nil), LevelRoleSteps...)
	sort.Ints(steps)
	best := 0
	for _, s := range steps {
		if level >= s {
			best = s
		}
	}
	return best
}

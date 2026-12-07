package main

import (
	"sort"
)

// Levels (owner: levels from playtime + matches; numbers chosen by ops 2026-12-06, documented in README.md):
//   - 1 XP per minute of ACTIVE playtime (the server already leaves idle menu time out), at most XPPerDayCap per day
//     from playtime, so leaving a game connected all day earns no more than two hours of play. A "day" is one of the
//     game server's ffc_playtime_daily rows: the server day (06:00 America/New_York) from the server batch that
//     moves playtime days; rows written before it are UTC days;
//   - 20 XP per confirmed battle: every battle (win, loss or draw) in a final session score, rated or not (the
//     pair/day rating cap does not cut XP); "didn't finish" gives none;
//   - level n needs 50*n*(n-1) XP in total: level 2 at 100, 3 at 300, 4 at 600, 5 at 1000, 10 at 4500, 20 at 19000.
//
// Level roles: the bot creates "FFC Level 5", "FFC Level 10", ... (LevelRoleSteps) below its own role and gives each
// linked member only the highest step reached.
const (
	XPPerBattle  = 20
	XPPerDayCap  = 120
	MaxLevel     = 100
	RolePrefix   = "FFC Level "
	SecondsPerXP = 60
)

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

package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Session scores (owner decision 2026-12-07). The game server only sees when two friends connect and when they
// leave; every rematch in between happens console to console. So one post covers a whole SESSION, and each player
// reports its score: my wins, their wins, draws.
//
// A claim is stored in the session's A/B frame (A = host, B = guest), whoever reported it:
//   - "dnf"            didn't finish: no result, no rating change
//   - "s<a>-<b>-<d>"   A won a battles, B won b, d were draws (canonical: no leading zeros), e.g. "s3-2-1"
// Two claims agree exactly when their strings are equal.

// MaxPerField is the largest number accepted in each box of the score form.
const MaxPerField = 20

// Score is a session result in the A/B frame.
type Score struct{ A, B, D int }

// Total battles in the session.
func (s Score) Total() int { return s.A + s.B + s.D }

// Claim is the canonical claim string for s.
func (s Score) Claim() string { return fmt.Sprintf("s%d-%d-%d", s.A, s.B, s.D) }

// ParseClaim reads a claim string. ok=false for "", "dnf" and anything malformed.
func ParseClaim(c string) (Score, bool) {
	rest, found := strings.CutPrefix(c, "s")
	if !found {
		return Score{}, false
	}
	parts := strings.Split(rest, "-")
	if len(parts) != 3 {
		return Score{}, false
	}
	var v [3]int
	for k, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > MaxPerField || strconv.Itoa(n) != p {
			return Score{}, false
		}
		v[k] = n
	}
	s := Score{v[0], v[1], v[2]}
	if s.Total() == 0 {
		return Score{}, false
	}
	return s, true
}

// ScoreClaim turns what a player typed (their own wins, the opponent's wins, draws) into a claim in the A/B frame.
// side is ClaimA or ClaimB: which player submitted the form.
func ScoreClaim(side string, mine, theirs, draws int) string {
	if side == ClaimB {
		mine, theirs = theirs, mine
	}
	return Score{A: mine, B: theirs, D: draws}.Claim()
}

// ParseScoreForm validates the three boxes of the score form. Each box: empty = 0, otherwise a whole number
// 0..MaxPerField (surrounding spaces ignored). At least one battle in total. msg is the player-facing error.
func ParseScoreForm(mine, theirs, draws string) (m, t, d int, msg string) {
	var v [3]int
	names := [3]string{"My wins", "Their wins", "Draws"}
	for k, raw := range [3]string{mine, theirs, draws} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > MaxPerField {
			return 0, 0, 0, fmt.Sprintf("**%s** must be a whole number from 0 to %d.", names[k], MaxPerField)
		}
		v[k] = n
	}
	if v[0]+v[1]+v[2] == 0 {
		return 0, 0, 0, "That adds up to 0 battles. If you didn't finish a battle, press **Didn't finish** instead."
	}
	return v[0], v[1], v[2], ""
}

// Battle results inside a session, for the Elo replay.
const (
	BattleA    = "a" // A won
	BattleB    = "b" // B won
	BattleDraw = "d" // draw
)

// Battles expands a session score into a fixed battle order. The server can't see the order the battles were
// played in, so the bot uses a neutral one: it cycles A-win, B-win, draw, taking one of each that is left, until all
// are used. 3-2-1 -> a b d a b a; 2-0-0 -> a a; 1-1-2 -> a b d d. Deterministic, so a replay always gives the
// same ratings.
func Battles(s Score) []string {
	left := [3]int{s.A, s.B, s.D}
	kinds := [3]string{BattleA, BattleB, BattleDraw}
	out := make([]string, 0, s.Total())
	for len(out) < s.Total() {
		for k := range kinds {
			if left[k] > 0 {
				out = append(out, kinds[k])
				left[k]--
			}
		}
	}
	return out
}

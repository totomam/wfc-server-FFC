package main

import (
	"math/rand"
	"testing"
)

// Edge cases of the tournament formats (batch 14): double elimination, Swiss, round robin.

// ---------------------------------------------------------------- double elimination

// Losers-bracket drop-ins avoid early rematches: over many random brackets, no losers-bracket set is a rematch
// before the round where one can't be avoided any more (the first drop-in round never; 32 players not before LB
// round 5, 64 not before round 7; the old fixed reverse order allowed them from round 4).
func TestDoubleElimDropInsAvoidEarlyRematches(t *testing.T) {
	first := map[int]int{5: 3, 8: 3, 9: 4, 12: 4, 16: 4, 17: 5, 24: 5, 32: 5, 64: 7}
	for n, minRound := range first {
		for trial := 0; trial < 200; trial++ {
			ms := NewDoubleElim(n, false)
			rnd := rand.New(rand.NewSource(int64(trial)))
			met := map[string]bool{}
			playDE(t, ms, players(n), nil, func(m *TMatch) string {
				if m.Bracket == BracketLosers && met[pairKey(m.A, m.B)] && m.Round < minRound {
					t.Fatalf("n=%d trial %d: rematch %s vs %s in losers round %d", n, trial, m.A, m.B, m.Round)
				}
				met[pairKey(m.A, m.B)] = true
				if rnd.Intn(2) == 0 {
					return m.A
				}
				return m.B
			})
		}
	}
	// Deterministic: the same field size always builds the same bracket.
	a, b := NewDoubleElim(32, true), NewDoubleElim(32, true)
	for k := range a {
		if a[k].SrcA != b[k].SrcA || a[k].SrcB != b[k].SrcB {
			t.Fatal("bracket shape differs between builds", k)
		}
	}
}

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

// checkDEInvariants: nothing is playable against a bye or an unknown slot, nobody plays themself, a decided set has
// a winner, a real player is never beaten by a bye, and no bye reaches the grand final.
func checkDEInvariants(t *testing.T, n int, ms []*TMatch) {
	t.Helper()
	for _, m := range ms {
		switch m.State {
		case TMPlayable:
			if m.A == "" || m.B == "" || m.A == ByeID || m.B == ByeID || m.A == m.B {
				t.Fatalf("n=%d: playable match %d is %q vs %q", n, m.Key, m.A, m.B)
			}
		case TMDone:
			if m.Winner == "" || (m.Winner == ByeID && (m.A != ByeID || m.B != ByeID)) {
				t.Fatalf("n=%d: match %d (%q vs %q) decided for %q", n, m.Key, m.A, m.B, m.Winner)
			}
		}
		if (m.Bracket == BracketFinal || m.Bracket == BracketReset) && (m.A == ByeID || m.B == ByeID) {
			t.Fatalf("n=%d: a bye reached the %s", n, RoundLabel(m))
		}
	}
}

// Field sizes that aren't a power of two: byes are only decided automatically (never a playable set, never a
// "win" over a real player), each player gets at most one free losers round, every set ends decided, and the
// field plays exactly 2n-2 sets (2n-1 with a played reset).
func TestDoubleElimFieldSizes(t *testing.T) {
	for _, n := range []int{2, 3, 5, 6, 7, 9, 12, 17} {
		for trial := 0; trial < 50; trial++ {
			reset := trial%2 == 1
			ms := NewDoubleElim(n, reset)
			rnd := rand.New(rand.NewSource(int64(trial)))
			played := playDE(t, ms, players(n), nil, func(m *TMatch) string {
				checkDEInvariants(t, n, ms)
				if rnd.Intn(2) == 0 {
					return m.A
				}
				return m.B
			})
			checkDEInvariants(t, n, ms)
			free := map[string]int{}
			resetPlayed := false
			for _, m := range ms {
				if m.State != TMDone {
					t.Fatalf("n=%d: match %d still %s", n, m.Key, m.State)
				}
				if m.Bracket == BracketLosers && m.DecidedBy == "bye" && m.Winner != ByeID {
					free[m.Winner]++
				}
				if m.Bracket == BracketReset && !m.NotNeeded {
					resetPlayed = true
				}
			}
			for id, c := range free {
				if c > 1 {
					t.Fatalf("n=%d: %s got %d free losers rounds", n, id, c)
				}
			}
			want := 2*n - 2
			if resetPlayed {
				want++
			}
			if played != want {
				t.Fatalf("n=%d reset=%v: %d sets played, want %d", n, reset, played, want)
			}
			if DoubleElimChampion(ms) == "" || DoubleElimChampion(ms) == ByeID {
				t.Fatalf("n=%d: champion %q", n, DoubleElimChampion(ms))
			}
		}
	}
}

// The reset is played only when the losers-bracket player (B) wins the first grand final; the champion (who gets
// the FFC Champion role) is then the reset's winner, whoever it is.
func TestDoubleElimResetAndChampion(t *testing.T) {
	for _, c := range []struct{ gfB, resetB, resetPlayed bool }{{false, false, false}, {true, false, true}, {true, true, true}} {
		ms := NewDoubleElim(4, true)
		var gfA, gfB, want string
		playDE(t, ms, players(4), nil, func(m *TMatch) string {
			switch m.Bracket {
			case BracketFinal:
				gfA, gfB, want = m.A, m.B, m.A
				if c.gfB {
					want = m.B
				}
				return want
			case BracketReset:
				if pairKey(m.A, m.B) != pairKey(gfA, gfB) {
					t.Fatalf("reset is %s vs %s, the grand final was %s vs %s", m.A, m.B, gfA, gfB)
				}
				want = m.A
				if c.resetB {
					want = m.B
				}
				return want
			}
			return m.A
		})
		rs := ms[len(ms)-1]
		if rs.NotNeeded == c.resetPlayed {
			t.Fatalf("%+v: reset not_needed=%v", c, rs.NotNeeded)
		}
		if got := DoubleElimChampion(ms); got != want {
			t.Fatalf("%+v: champion %s, want %s (the last set's winner)", c, got, want)
		}
	}
	// Champion is unknown while the reset is still to be played.
	ms := NewDoubleElim(2, true)
	ResolveDoubleElim(ms, players(2), nil)
	SetResult(ms[0], 1, 0, "play")
	ResolveDoubleElim(ms, players(2), nil)
	SetResult(ms[1], 0, 1, "play") // the losers-bracket player wins the grand final
	ResolveDoubleElim(ms, players(2), nil)
	if ms[2].State != TMPlayable || DoubleElimChampion(ms) != "" {
		t.Fatal("reset must be played before there's a champion", ms[2].State, DoubleElimChampion(ms))
	}
}

// A drop (or a mod's forfeit) in a later round: the opponent advances at once, the dropped player loses every later
// set, nothing is left empty or playable against them, and the bracket still finishes. Also both players of a set
// dropped.
func TestDoubleElimLateDrop(t *testing.T) {
	for _, n := range []int{5, 8, 12} {
		seeds := players(n)
		ms := NewDoubleElim(n, true)
		dropped := map[string]bool{}
		step, both, open := 0, false, map[int]bool{}
		playDE(t, ms, seeds, dropped, func(m *TMatch) string {
			step++
			if step == n/2+1 { // a winners round 2 set: its A drops instead of playing
				dropped[m.A] = true
				for _, x := range ms {
					if x.State != TMDone {
						open[x.Key] = true
					}
				}
				ResolveDoubleElim(ms, seeds, dropped)
				if m.State != TMDone || m.Winner != m.B || !m.Forfeit {
					t.Fatalf("n=%d: drop didn't advance the opponent: %+v", n, m)
				}
				checkDEInvariants(t, n, ms)
				return "" // already decided
			}
			if m.Bracket == BracketLosers && !both {
				both = true
				dropped[m.A], dropped[m.B] = true, true
				ResolveDoubleElim(ms, seeds, dropped)
				checkDEInvariants(t, n, ms)
				return ""
			}
			return m.A
		})
		checkDEInvariants(t, n, ms)
		champ := DoubleElimChampion(ms)
		if champ == "" || dropped[champ] {
			for _, m := range ms {
				t.Logf("%d %s%d %s vs %s -> %s %s", m.Key, m.Bracket, m.Round, m.A, m.B, m.Winner, m.DecidedBy)
			}
			t.Fatalf("n=%d: champion %q (dropped %v)", n, champ, dropped)
		}
		for _, m := range ms {
			if m.State != TMDone {
				t.Fatalf("n=%d: match %d left %s", n, m.Key, m.State)
			}
			if open[m.Key] && dropped[m.Winner] && !dropped[m.Loser] && m.Loser != ByeID {
				t.Fatalf("n=%d: dropped %s won match %d", n, m.Winner, m.Key)
			}
		}
	}
}

// Correcting a set after later sets were played is blocked; through byes and unneeded resets it cascades and the
// bracket re-resolves with the new result.
func TestDoubleElimCorrectionAfterLaterSets(t *testing.T) {
	seeds := players(5) // p01 has a winners round-1 bye
	ms := NewDoubleElim(5, false)
	ResolveDoubleElim(ms, seeds, nil)
	var w1 *TMatch // p04 vs p05
	for _, m := range ms {
		if m.Bracket == BracketWinners && m.Round == 1 && m.State == TMPlayable {
			w1 = m
		}
	}
	SetResult(w1, 2, 0, "play")
	ResolveDoubleElim(ms, seeds, nil)
	// The loser's losers round-1 set was a bye win: it re-resolves, nothing blocks.
	if ok, bl := CanRollback(ms, w1.Key, false, nil); !ok {
		t.Fatal("only byes downstream", bl)
	}
	var w2 *TMatch // p01 vs the winner
	for _, m := range ms {
		if m.Bracket == BracketWinners && m.Round == 2 && (m.A == w1.Winner || m.B == w1.Winner) {
			w2 = m
		}
	}
	SetResult(w2, 2, 1, "play")
	ResolveDoubleElim(ms, seeds, nil)
	if ok, bl := CanRollback(ms, w1.Key, false, nil); ok || len(bl) != 1 || bl[0] != w2.Key {
		t.Fatal("a played later set must block", ok, bl)
	}
	// Corrected newest first: w2 then w1; the bracket follows the new w1 winner.
	Rollback(ms, w2.Key)
	Reopen(w2)
	if ok, _ := CanRollback(ms, w1.Key, false, nil); !ok {
		t.Fatal("w2 is open again")
	}
	Rollback(ms, w1.Key)
	SetResult(w1, 0, 2, "mod:x")
	ResolveDoubleElim(ms, seeds, nil)
	if w2.State != TMPlayable || (w2.A != w1.Winner && w2.B != w1.Winner) {
		t.Fatalf("w2 after the correction: %+v", w2)
	}
}

// A later set decided only because a player dropped is re-resolved by a correction, not a blocker: the mods
// could otherwise never correct the earlier set (a forfeit can't be reopened).
func TestDoubleElimCorrectionThroughDropForfeit(t *testing.T) {
	seeds := players(4)
	ms := NewDoubleElim(4, false)
	ResolveDoubleElim(ms, seeds, nil)
	w1a, w1b := ms[0], ms[1] // p01 vs p04, p02 vs p03
	SetResult(w1a, 2, 0, "play")
	SetResult(w1b, 2, 0, "play")
	dropped := map[string]bool{"p01": true}
	ResolveDoubleElim(ms, seeds, dropped) // the WB final p01 vs p02: p02 by forfeit
	wf := ms[2]
	if wf.State != TMDone || wf.Winner != "p02" || wf.DecidedBy != "forfeit" {
		t.Fatalf("%+v", wf)
	}
	if ok, bl := CanRollback(ms, w1a.Key, false, nil); !ok {
		t.Fatal("a drop forfeit downstream blocked the correction", bl)
	}
	Rollback(ms, w1a.Key)
	SetResult(w1a, 0, 2, "mod:x") // p04 really won
	ResolveDoubleElim(ms, seeds, dropped)
	if wf.State != TMPlayable || wf.A != "p04" || wf.B != "p02" {
		t.Fatalf("WB final after the correction: %+v", wf)
	}
	// A forfeit by deadline or no-show is a decision of its own: it still blocks.
	SetResult(wf, 0, 0, "deadline")
	wf.Forfeit = true
	if ok, _ := CanRollback(ms, w1a.Key, false, nil); ok {
		t.Fatal("a deadline forfeit downstream must block")
	}
}

// A mod's set result must be a score a best-of set can end on: the winner has exactly the wins needed, the loser
// fewer (2–2 or 3–0 in a Bo3, 2–0 in a Bo1, 4–1 in a Bo5 are refused).
func TestValidSetScore(t *testing.T) {
	for _, c := range []struct {
		bo, a, b int
		ok       bool
	}{
		{1, 1, 0, true}, {1, 0, 1, true}, {1, 2, 0, false}, {1, 1, 1, false}, {1, 0, 0, false},
		{3, 2, 0, true}, {3, 2, 1, true}, {3, 1, 2, true}, {3, 2, 2, false}, {3, 3, 0, false}, {3, 1, 0, false}, {3, 0, 3, false},
		{5, 3, 0, true}, {5, 3, 2, true}, {5, 2, 3, true}, {5, 4, 1, false}, {5, 3, 3, false}, {5, 2, 1, false},
	} {
		if got := ValidSetScore(c.bo, c.a, c.b); got != c.ok {
			t.Errorf("Bo%d %d–%d: %v, want %v", c.bo, c.a, c.b, got, c.ok)
		}
	}
	// A mod's result on a forfeited set replaces the forfeit (the bracket no longer says "forfeit").
	m := &TMatch{A: "a", B: "b", State: TMDone, Winner: "a", Loser: "b", Forfeit: true, DecidedBy: "deadline"}
	SetResult(m, 1, 2, "mod:x")
	if m.Forfeit || m.Winner != "b" || m.DecidedBy != "mod:x" {
		t.Fatalf("%+v", m)
	}
}

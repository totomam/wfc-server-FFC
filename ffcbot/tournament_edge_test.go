package main

import (
	"math/rand"
	"sort"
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

// ---------------------------------------------------------------- Swiss

func swissField(n int) []TPlayer {
	var ps []TPlayer
	for i, id := range players(n) {
		ps = append(ps, TPlayer{ID: id, Seed: i + 1, Rating: 1500 - float64(i)*10})
	}
	return ps
}

// playRound decides every open set of round r at random.
func playRound(ms []*TMatch, r int, rnd *rand.Rand) {
	for _, m := range ms {
		if m.Round == r && m.State == TMPlayable {
			if rnd.Intn(2) == 0 {
				SetResult(m, 2, 0, "play")
			} else {
				SetResult(m, 0, 2, "play")
			}
		}
	}
}

func standingsOf(ps []TPlayer, ms []*TMatch) []Standing {
	ids := make([]string, 0, len(ps))
	rating := map[string]float64{}
	for _, p := range ps {
		ids = append(ids, p.ID)
		rating[p.ID] = p.Rating
	}
	return SwissStandings(ids, rating, ms)
}

// Odd field: exactly one bye per round, to the lowest-ranked player (points, then Elo) who hasn't had one, and
// never twice to anyone while somebody hasn't had one. Up to n-1 rounds (more than the default).
func TestSwissOddFieldByes(t *testing.T) {
	for _, n := range []int{3, 5, 7, 9} {
		for trial := 0; trial < 20; trial++ {
			ps := swissField(n)
			rnd := rand.New(rand.NewSource(int64(trial)))
			var ms []*TMatch
			byes := map[string]int{}
			for r := 1; r < n; r++ {
				// The expected bye: the last player in pairing order without a bye.
				st := standingsOf(ps, ms)
				sort.SliceStable(st, func(i, j int) bool {
					if st[i].Points != st[j].Points {
						return st[i].Points > st[j].Points
					}
					if st[i].Rating != st[j].Rating {
						return st[i].Rating > st[j].Rating
					}
					return st[i].ID < st[j].ID
				})
				want := ""
				for k := len(st) - 1; k >= 0; k-- {
					if byes[st[k].ID] == 0 {
						want = st[k].ID
						break
					}
				}
				ms = SwissRoundMatches(ms, ps, r)
				got := []string{}
				for _, m := range ms {
					if m.Round == r && m.B == ByeID {
						got = append(got, m.A)
					}
				}
				if len(got) != 1 || got[0] != want {
					t.Fatalf("n=%d trial %d round %d: byes %v, want [%s]", n, trial, r, got, want)
				}
				byes[got[0]]++
				playRound(ms, r, rnd)
			}
			for id, c := range byes {
				if c > 1 {
					t.Fatalf("n=%d: %s got %d byes in %d rounds", n, id, c, n-1)
				}
			}
		}
	}
}

// Late rounds where no rematch-free pairing exists: everyone is still paired (a rematch), never an extra bye.
func TestSwissUnavoidableRematch(t *testing.T) {
	st := []Standing{
		{ID: "a", Points: 3, Opponents: []string{"b", "c", "d"}},
		{ID: "b", Points: 2, Opponents: []string{"a"}},
		{ID: "c", Points: 1, Opponents: []string{"a"}},
		{ID: "d", Points: 0, Opponents: []string{"a"}},
	}
	active := map[string]bool{"a": true, "b": true, "c": true, "d": true}
	pairs := SwissPair(st, active)
	if len(pairs) != 2 {
		t.Fatal(pairs)
	}
	rematches := 0
	for _, p := range pairs {
		if p[1] == ByeID {
			t.Fatal("extra bye", pairs)
		}
		if p[0] == "a" || p[1] == "a" {
			rematches++
		}
	}
	if rematches != 1 {
		t.Fatal("exactly one rematch (a's)", pairs)
	}
	// A 4-player Swiss run past n-1 rounds: round 4 has only rematches, still 2 sets and no bye.
	ps := swissField(4)
	rnd := rand.New(rand.NewSource(1))
	var ms []*TMatch
	for r := 1; r <= 4; r++ {
		ms = SwissRoundMatches(ms, ps, r)
		playRound(ms, r, rnd)
	}
	n := 0
	for _, m := range ms {
		if m.Round == 4 {
			n++
			if m.B == ByeID {
				t.Fatal("bye in an even field")
			}
		}
	}
	if n != 2 {
		t.Fatal(n)
	}
}

// A mid-round drop: the dropped player's open set goes to the opponent (forfeit) and the round completes; a drop
// that leaves an odd field gives exactly one bye next round, to an active player, and the dropped player isn't
// paired again.
func TestSwissMidRoundDrop(t *testing.T) {
	ps := swissField(6)
	ms := SwissRoundMatches(nil, ps, 1)
	var target *TMatch
	for _, m := range ms {
		if m.State == TMPlayable && target == nil {
			target = m
		} else {
			SetResult(m, 2, 1, "play")
		}
	}
	gone := target.A
	for k := range ps {
		if ps[k].ID == gone {
			ps[k].Dropped = true
		}
	}
	ForfeitDropped(ms, map[string]bool{gone: true})
	if target.State != TMDone || target.Winner != target.B || !target.Forfeit || !roundDone(ms, 1) {
		t.Fatalf("%+v", target)
	}
	ms = SwissRoundMatches(ms, ps, 2)
	byes, seen := 0, map[string]bool{}
	for _, m := range ms {
		if m.Round != 2 {
			continue
		}
		for _, id := range []string{m.A, m.B} {
			if id == gone {
				t.Fatal("dropped player paired", m)
			}
			if id != ByeID && seen[id] {
				t.Fatal("paired twice", id)
			}
			seen[id] = true
		}
		if m.B == ByeID {
			byes++
		}
	}
	if byes != 1 || len(seen) != 6 { // 5 players + the bye marker
		t.Fatal(byes, seen)
	}
}

// Tiebreaks with a dropped opponent and a bye: Buchholz is a plain sum of the opponents' points (byes add nothing,
// a dropped opponent's points still count); no percentages, so no division and no floor needed.
func TestSwissTiebreakDroppedAndBye(t *testing.T) {
	ms := []*TMatch{
		{Bracket: BracketSwiss, Round: 1, A: "a", B: "x", State: TMDone, Winner: "a", Loser: "x"},
		{Bracket: BracketSwiss, Round: 1, A: "b", B: ByeID, State: TMDone, Winner: "b", Loser: ByeID, DecidedBy: "bye"},
		{Bracket: BracketSwiss, Round: 1, A: "c", B: "d", State: TMDone, Winner: "c", Loser: "d"},
		// x dropped after round 1: forfeits round 2.
		{Bracket: BracketSwiss, Round: 2, A: "x", B: "b", State: TMDone, Winner: "b", Loser: "x", Forfeit: true, DecidedBy: "forfeit"},
		{Bracket: BracketSwiss, Round: 2, A: "a", B: "c", State: TMDone, Winner: "a", Loser: "c"},
		{Bracket: BracketSwiss, Round: 2, A: "d", B: ByeID, State: TMDone, Winner: "d", Loser: ByeID, DecidedBy: "bye"},
	}
	st := SwissStandings([]string{"a", "b", "c", "d", "x"}, nil, ms)
	got := map[string]Standing{}
	for _, s := range st {
		got[s.ID] = s
	}
	// a: 2 points, opponents x(0) c(1) = 1. b: 2, opponents x(0) = 0 (bye adds nothing). c: 1, a(2) d(1) = 3.
	// d: 1, c(1) = 1. x: 0, a(2) b(2) = 4.
	for id, want := range map[string][2]int{"a": {2, 1}, "b": {2, 0}, "c": {1, 3}, "d": {1, 1}, "x": {0, 4}} {
		if got[id].Points != want[0] || got[id].Buchholz != want[1] {
			t.Errorf("%s: %d points, Buchholz %d; want %v", id, got[id].Points, got[id].Buchholz, want)
		}
	}
	if st[0].ID != "a" || st[1].ID != "b" || st[2].ID != "c" || st[3].ID != "d" || st[4].ID != "x" {
		t.Fatalf("%+v", st)
	}
}

// Everyone tied on points, Buchholz and Elo: the order falls back to the Discord id, and the same state (in any
// input order) gives the same standings and the same pairings.
func TestSwissDeterministic(t *testing.T) {
	ids := players(9)
	st := SwissStandings(ids, nil, nil)
	for k, s := range st {
		if s.ID != ids[k] {
			t.Fatalf("tied order %d: %s", k, s.ID)
		}
	}
	ps := swissField(9)
	rnd := rand.New(rand.NewSource(3))
	var ms []*TMatch
	for r := 1; r <= 3; r++ {
		ms = SwissRoundMatches(ms, ps, r)
		playRound(ms, r, rnd)
	}
	want := SwissRoundMatches(ms, ps, 4)
	for trial := 0; trial < 20; trial++ {
		shuf := append([]*TMatch(nil), ms...)
		rnd.Shuffle(len(shuf), func(i, j int) { shuf[i], shuf[j] = shuf[j], shuf[i] })
		pshuf := append([]TPlayer(nil), ps...)
		rnd.Shuffle(len(pshuf), func(i, j int) { pshuf[i], pshuf[j] = pshuf[j], pshuf[i] })
		got := SwissRoundMatches(shuf, pshuf, 4)
		for k := len(ms); k < len(want); k++ {
			if got[k].A != want[k].A || got[k].B != want[k].B {
				t.Fatalf("trial %d: round 4 set %d is %s vs %s, want %s vs %s", trial, k, got[k].A, got[k].B, want[k].A, want[k].B)
			}
		}
	}
}

// A player who dropped in the last round can still top the standings (points and Buchholz), but the champion (and
// the FFC Champion role) goes to the best player still in; only when everyone dropped does the top line win.
func TestSwissChampionNotDropped(t *testing.T) {
	ms := []*TMatch{
		{Bracket: BracketSwiss, Round: 1, A: "a", B: "b", State: TMDone, Winner: "a", Loser: "b"},
		{Bracket: BracketSwiss, Round: 1, A: "c", B: "d", State: TMDone, Winner: "c", Loser: "d"},
		{Bracket: BracketSwiss, Round: 2, A: "a", B: "c", State: TMDone, Winner: "a", Loser: "c"},
		{Bracket: BracketSwiss, Round: 2, A: "b", B: "d", State: TMDone, Winner: "b", Loser: "d"},
		// a drops before round 3 and forfeits; c wins too.
		{Bracket: BracketSwiss, Round: 3, A: "a", B: "b", State: TMDone, Winner: "b", Loser: "a", Forfeit: true, DecidedBy: "forfeit"},
		{Bracket: BracketSwiss, Round: 3, A: "c", B: "d", State: TMDone, Winner: "c", Loser: "d"},
	}
	st := SwissStandings([]string{"a", "b", "c", "d"}, nil, ms)
	// a: 2 points, Buchholz b(2)+c(2)+b(2) = 6; b: 2, a(2)+d(0)+a(2) = 4; c: 2, d(0)+a(2)+d(0) = 2.
	if st[0].ID != "a" || st[1].ID != "b" {
		t.Fatalf("setup: %+v", st)
	}
	if got := SwissChampion(st, map[string]bool{"a": true}); got != "b" {
		t.Fatal("champion", got)
	}
	if got := SwissChampion(st, map[string]bool{"a": true, "b": true, "c": true, "d": true}); got != "a" {
		t.Fatal("all dropped", got)
	}
	if SwissChampion(nil, nil) != "" {
		t.Fatal("empty")
	}
}

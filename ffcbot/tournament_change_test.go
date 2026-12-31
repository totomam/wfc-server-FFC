package main

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// Batch 198: every result, player and seed can change at any time; the rest of the bracket follows. Each format with 2, 3, 5,
// 6 and 8 players.

var fields198 = []int{2, 3, 5, 6, 8}

// rules198: other rules than the usual ones; each198 goes through them, one per seed.
var rules198 = []TRules{{}, {OneFinal: true}, {FinalBestOf: 5, Ties: TiesBattles}, {OneFinal: true, FinalBestOf: 1, Ties: TiesOpponents}, {Ties: TiesRating}}

var now198 TRules // the rules start198 uses

// score198: aw–bw as a score that set m can end on.
func score198(s *TState, m *TMatch, aw, bw int) (int, int) {
	n := Need(s.T.bo(m))
	if aw > bw {
		return n, min(bw, n-1)
	}
	return min(aw, n-1), n
}

func start198(format string, n int) TState {
	s := TState{T: Tournament{ID: 7, GuildID: testOff, Name: "Cup", Format: format, BestOf: 3, State: TStateRunning, Round: 1, SwissRounds: SwissRounds(n), Rules: now198}}
	for k, id := range players(n) {
		s.Ps = append(s.Ps, TPlayer{ID: id, Seed: k + 1, Rating: 1200 - float64(k)})
	}
	switch format {
	case FormatDoubleElim:
		s.Ms = NewDoubleElim(n, true)
	case FormatSwiss:
		s.Ms = SwissRoundMatches(nil, s.Ps, 1)
	default:
		s.Ms = NewRoundRobin(seedList(s.Ps))
	}
	return s.forward()
}

// forward: the tournament goes on by itself, as advance does; a champion ends it.
func (s TState) forward() TState {
	s = s.clone()
	s.Ms, s.Champ = Settle(&s.T, s.Ps, s.Ms, false)
	if s.Champ != "" {
		s.T.State, s.T.Champion = TStateFinished, s.Champ
	} else {
		s.T.State, s.T.Champion = TStateRunning, ""
	}
	return s
}

// play198 plays every open set (in a random order) until there is a champion.
func play198(t *testing.T, s TState, rnd *rand.Rand) TState {
	t.Helper()
	for n := 0; s.Champ == ""; n++ {
		var open []int
		for _, m := range s.Ms {
			if m.State == TMPlayable {
				open = append(open, m.Key)
			}
		}
		if len(open) == 0 || n > 300 {
			t.Fatalf("%s, %d players: nothing to play and no champion\n%s", s.T.Format, len(s.Ps), dump198(s))
		}
		m := s.Ms[open[rnd.Intn(len(open))]]
		m.SessionID = int64(100 + n)
		if rnd.Intn(2) == 0 {
			aw, bw := score198(&s, m, 2, rnd.Intn(2))
			SetResult(m, aw, bw, "play")
		} else {
			aw, bw := score198(&s, m, rnd.Intn(2), 2)
			SetResult(m, aw, bw, "play")
		}
		s = s.forward()
	}
	return s
}

func dump198(s TState) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s round %d of %d champion %q\n", s.T.Format, s.T.State, s.T.Round, s.T.SwissRounds, s.Champ)
	for _, m := range s.Ms {
		fmt.Fprintf(&sb, "#%d %s%d %s-%s %s w=%s %d:%d %s notneeded=%v past=%d\n", m.Key, m.Bracket, m.Round, m.A, m.B, m.State, m.Winner, m.AWins, m.BWins, m.DecidedBy, m.NotNeeded, len(m.History))
	}
	return sb.String()
}

// check198: the state holds together: players come from the sets before, nobody plays after two losses, a pair plays once a round
// robin, and working it out again changes nothing.
func check198(t *testing.T, what string, s TState) {
	t.Helper()
	fail := func(msg string) { t.Helper(); t.Fatalf("%s: %s\n%s", what, msg, dump198(s)) }
	again := s.forward()
	if !reflect.DeepEqual(again.Ms, s.clone().Ms) || again.Champ != s.Champ || again.T.Round != s.T.Round {
		fail("not settled; it becomes\n" + dump198(again))
	}
	perRound, losses, met := map[string]int{}, map[string]int{}, map[string]int{}
	for _, m := range s.Ms {
		if m.Key >= len(s.Ms) || s.Ms[m.Key] != m {
			fail("keys")
		}
		if s.T.Format == FormatDoubleElim && !m.NotNeeded {
			if a, b := slot(s.Ms, m.SrcA, seedList(s.Ps)), slot(s.Ms, m.SrcB, seedList(s.Ps)); a != m.A || b != m.B {
				fail(fmt.Sprintf("set %d has %s-%s, its sources say %s-%s", m.Key, m.A, m.B, a, b))
			}
		}
		if m.NotNeeded || m.A == "" || m.B == "" || m.A == ByeID || m.B == ByeID {
			continue
		}
		if m.State == TMDone && m.Winner != m.A && m.Winner != m.B {
			fail("a winner who didn't play")
		}
		if m.State == TMDone {
			losses[m.Loser]++
		}
		met[pairKey(m.A, m.B)]++
		if s.T.Format == FormatSwiss {
			perRound[fmt.Sprint(m.Round, m.A)]++
			perRound[fmt.Sprint(m.Round, m.B)]++
		}
	}
	for k, n := range perRound {
		if n > 1 {
			fail("two sets in one round: " + k)
		}
	}
	for id, n := range losses {
		if s.T.Format == FormatDoubleElim && (n > 2 || n == 2 && id == s.Champ) {
			fail(fmt.Sprintf("%s lost %d times", id, n))
		}
	}
	if s.T.Format == FormatRoundRobin {
		for k, n := range met {
			if n != 1 {
				fail(fmt.Sprintf("%s plays %d times", k, n))
			}
		}
	}
	if s.T.Format == FormatDoubleElim && s.Champ != "" {
		for _, p := range s.Ps {
			gf := false // the one grand final can be somebody's first loss
			for _, m := range s.Ms {
				gf = gf || s.T.Rules.OneFinal && m.Bracket == BracketFinal && m.Loser == p.ID
			}
			if p.ID != s.Champ && !p.Dropped && losses[p.ID] != 2 && !gf {
				fail(fmt.Sprintf("%s is out after %d losses", p.ID, losses[p.ID]))
			}
		}
	}
}

// results198: what counts of a state: who won what in every set with players.
func results198(s TState) string {
	var out []string
	for _, m := range s.Ms {
		if m.NotNeeded || m.A == "" || m.B == "" {
			continue
		}
		c := *m
		if c.A > c.B {
			c.swap()
		}
		out = append(out, fmt.Sprintf("%d:%s-%s %s %d-%d %s %v", c.Key, c.A, c.B, c.Winner, c.AWins, c.BWins, c.DecidedBy, c.SessionID))
	}
	sort.Strings(out)
	return fmt.Sprintf("%s round %d\n%s", s.Champ, s.T.Round, strings.Join(out, "\n"))
}

func plan198(t *testing.T, s TState, op TOp) TState {
	t.Helper()
	was := dump198(s)
	c, msg := PlanChange(s, t0, op)
	if msg != "" {
		t.Fatal(msg, "\n", was)
	}
	if dump198(s) != was {
		t.Fatal("planning changed the tournament itself")
	}
	if c.Champ != "" {
		c.T.State, c.T.Champion = TStateFinished, c.Champ
	}
	return c
}

func each198(t *testing.T, f func(t *testing.T, format string, n int, rnd *rand.Rand)) {
	for _, format := range []string{FormatDoubleElim, FormatSwiss, FormatRoundRobin} {
		for _, n := range fields198 {
			t.Run(fmt.Sprintf("%s/%d", format, n), func(t *testing.T) {
				defer func() { now198 = TRules{} }()
				for seed := int64(1); seed <= 5; seed++ {
					now198 = rules198[seed-1]
					f(t, format, n, rand.New(rand.NewSource(seed)))
				}
			})
		}
	}
}

// Any set corrected after the end, the first round included: sets with the same two players keep their result, the bracket can be
// played to a champion, and putting the result back at once restores everything.
func TestCorrectAnySetAfterTheEnd(t *testing.T) {
	each198(t, func(t *testing.T, format string, n int, rnd *rand.Rand) {
		end := play198(t, start198(format, n), rnd)
		check198(t, "played", end)
		for _, m := range end.Ms {
			if _, msg := setAt(&end, m.Key); msg != "" {
				continue
			}
			aw, bw := 0, 2
			if m.Winner == m.B {
				aw, bw = 2, 0
			}
			aw, bw = score198(&end, m, aw, bw)
			fixed := plan198(t, end, opResult(m.Key, aw, bw, "mod:9"))
			what := fmt.Sprintf("set %d corrected", m.Key)
			check198(t, what, fixed)
			if now := fixed.Ms[m.Key]; now.Winner == m.Winner || now.DecidedBy != "mod:9" {
				t.Fatalf("%s: %+v", what, now)
			}
			for k, x := range fixed.Ms {
				if k == m.Key || k >= len(end.Ms) {
					continue
				}
				was := end.Ms[k]
				if x.played() && !sameResult(was, x) {
					t.Fatalf("%s: set %d got a result by itself\n%s", what, k, dump198(fixed))
				}
				if format != FormatDoubleElim && was.played() && !sameResult(was, x) {
					t.Fatalf("%s: set %d was played by the right players, but changed\n%s", what, k, dump198(fixed))
				}
			}
			if format != FormatDoubleElim && fixed.Champ == "" {
				t.Fatalf("%s: every set is played, so there is a champion", what)
			}
			// Back at once: as before. An open set's old result comes back by itself.
			back := plan198(t, fixed, opPut(m.Key, pastOf(m), nil))
			if results198(back) != results198(end) {
				t.Fatalf("%s and put back:\n%s\nwas\n%s", what, results198(back), results198(end))
			}
			if l := PlanLines(end, end, -1, mention); len(l) != 0 {
				t.Fatal(l)
			}
			check198(t, what+" and put back", back)
			// Or played on.
			check198(t, what+" and played on", play198(t, fixed, rnd))
		}
	})
}

// Matches that change while the tournament runs or after its end: one is cancelled and that is undone, it is contested and upheld, and
// the best of is edited in between. Each time everything that was played comes back.
func TestMatchChangesComeBack(t *testing.T) {
	each198(t, func(t *testing.T, format string, n int, rnd *rand.Rand) {
		s := start198(format, n)
		matches := map[int][]*Match{}
		id := int64(0)
		for step := 0; step < 40; step++ {
			for _, bo := range []int{3, 5, 1} {
				c := confOf(&s.T, time.Time{})
				c.BestOf = bo
				x := plan198(t, s, opConf(c, matches))
				check198(t, "best of", x)
				for k, m := range s.Ms {
					if m.played() && !sameResult(m, x.Ms[k]) {
						t.Fatalf("best of %d: set %d changed\n%s", bo, k, dump198(x))
					}
				}
				for k, m := range x.Ms {
					ms := matches[k]
					if !m.played() || len(ms) == 0 {
						continue
					}
					last := ms[len(ms)-1]
					if up := plan198(t, x, opPlayed(k, last.ID, ms)); results198(up) != results198(x) {
						t.Fatalf("best of %d: set %d upheld:\n%s\nwas\n%s", bo, k, results198(up), results198(x))
					}
					was := last.Report
					last.Report.State = StateVoid
					gone := plan198(t, x, opPlayed(k, last.ID, ms))
					check198(t, "cancelled", gone)
					for _, y := range gone.Ms {
						if y.State == TMPlayable && y.AWins+y.BWins > 0 && y.Key != k && !y.PlayableAt.IsZero() {
							t.Fatalf("set %d came back open with its old time", y.Key)
						}
					}
					last.Report = was
					back := plan198(t, gone, opPlayed(k, last.ID, ms))
					if results198(back) != results198(x) {
						t.Fatalf("best of %d: set %d cancelled and undone:\n%s\nwas\n%s", bo, k, results198(back), results198(x))
					}
				}
			}
			if s.Champ != "" {
				return
			}
			var open []*TMatch
			for _, m := range s.Ms {
				if m.State == TMPlayable {
					open = append(open, m)
				}
			}
			m := open[rnd.Intn(len(open))] // one battle, or the whole set in one match
			aw, bw := score198(&s, m, 2*rnd.Intn(2), 1)
			if rnd.Intn(3) == 0 {
				aw, bw = 1, 0
			}
			id++
			matches[m.Key] = append(matches[m.Key], &Match{ID: id, A: m.A, B: m.B, StartedAt: t0, Report: Report{State: StateFinal, Outcome: sc(aw, bw, 0)}})
			m.SessionID = id
			m.count(s.T.bo(m), matches[m.Key], t0, 0)
			s = s.forward()
		}
	})
}

// The same while it runs, at every point: corrected, played again, cancelled out by a mod.
func TestChangeWhileItRuns(t *testing.T) {
	each198(t, func(t *testing.T, format string, n int, rnd *rand.Rand) {
		s := start198(format, n)
		for step := 0; s.Champ == "" && step < 40; step++ {
			check198(t, "running", s)
			for _, m := range s.Ms {
				if !m.played() {
					continue
				}
				aw, bw := 1, 2
				if m.Winner == m.B {
					aw, bw = 2, 1
				}
				aw, bw = score198(&s, m, aw, bw)
				fixed := plan198(t, s, opResult(m.Key, aw, bw, "mod:9"))
				check198(t, "corrected", fixed)
				if back := plan198(t, fixed, opPut(m.Key, pastOf(m), nil)); results198(back) != results198(s) {
					t.Fatalf("set %d put back:\n%s\nwas\n%s", m.Key, results198(back), results198(s))
				}
				open := plan198(t, s, opReplay(m.Key))
				check198(t, "played again", open)
				if x := open.Ms[m.Key]; x.State != TMPlayable || x.AWins+x.BWins != 0 || !x.CountsFrom.Equal(t0) || open.Champ != "" {
					t.Fatalf("%+v", x)
				}
				if back := plan198(t, open, opPut(m.Key, pastOf(m), nil)); results198(back) != results198(s) {
					t.Fatalf("set %d opened and put back:\n%s\nwas\n%s", m.Key, results198(back), results198(s))
				}
				check198(t, "played on", play198(t, open, rnd))
			}
			var next *TMatch
			for _, m := range s.Ms {
				if m.State == TMPlayable && (next == nil || rnd.Intn(2) == 0) {
					next = m
				}
			}
			next.SessionID = int64(step + 1)
			SetResult(next, 2*rnd.Intn(2), 1, "play")
			if next.AWins == 0 {
				SetResult(next, 0, 2, "play")
			}
			s = s.forward()
		}
	})
}

// A player leaves and comes back, at any time; nothing that was played changes, and coming back at once restores everything.
func TestLeaveAndComeBack(t *testing.T) {
	each198(t, func(t *testing.T, format string, n int, rnd *rand.Rand) {
		s := start198(format, n)
		for step := 0; s.Champ == "" && step < 40; step++ {
			id := s.Ps[rnd.Intn(n)].ID
			out := plan198(t, s, opDrop(id))
			check198(t, id+" left", out)
			back := plan198(t, out, opBack(id))
			check198(t, id+" is back", back)
			if results198(back) != results198(s) {
				t.Fatalf("%s left and came back:\n%s\nwas\n%s", id, results198(back), results198(s))
			}
			if out.Champ == "" {
				check198(t, id+" left, played on", play198(t, out, rnd))
			}
			for _, m := range s.Ms {
				if m.State == TMPlayable {
					m.SessionID = 1
					SetResult(m, 2, 0, "play")
					break
				}
			}
			s = s.forward()
		}
	})
}

// A late entry: they get a set (Swiss: from the next round), the tournament can be played to its end, and taking them off
// again at once restores everything.
func TestAddPlayerAfterTheStart(t *testing.T) {
	each198(t, func(t *testing.T, format string, n int, rnd *rand.Rand) {
		s := start198(format, n)
		for step := 0; step < 40; step++ {
			more := s
			for k := 1; k <= 3; k++ { // three late entries in a row
				id := fmt.Sprintf("late%d", k)
				before := more
				more = plan198(t, more, opAdd(TPlayer{ID: id, Rating: 1000}))
				check198(t, id+" added", more)
				sets := 0
				for _, m := range more.Ms {
					if (m.A == id || m.B == id) && !m.NotNeeded {
						sets++
					}
				}
				if format == FormatDoubleElim && sets == 0 || format == FormatRoundRobin && sets < n {
					t.Fatalf("%s has %d sets\n%s", id, sets, dump198(more))
				}
				gone := plan198(t, more, opUnadd(id))
				check198(t, id+" taken off", gone)
				if p := gone.player(id); p == nil && results198(gone) != results198(before) {
					t.Fatalf("%s added and taken off:\n%s\nwas\n%s", id, results198(gone), results198(before))
				}
			}
			if more.Champ == "" {
				check198(t, "late entries, played on", play198(t, more, rnd))
			}
			if s.Champ != "" {
				break
			}
			for _, m := range s.Ms {
				if m.State == TMPlayable {
					m.SessionID = 1
					SetResult(m, 0, 2, "play")
					break
				}
			}
			s = s.forward()
		}
	})
}

// A late entry into a full bracket: at the start nothing is lost, and everybody can still lose once.
func TestAddToFullBracket(t *testing.T) {
	for _, n := range []int{2, 4, 8} {
		s := start198(FormatDoubleElim, n)
		more := plan198(t, s, opAdd(TPlayer{ID: "late"}))
		if len(more.Ms) != len(s.Ms)+2 || more.player("late").Seed != n+1 {
			t.Fatal(dump198(more))
		}
		w := more.Ms[len(s.Ms)]
		if w.State != TMPlayable || w.A != players(n)[n-1] || w.B != "late" {
			t.Fatal(dump198(more))
		}
		if txt := TournamentText(&more.T, more.Ms, nil, nil); strings.Count(txt, "Winners round 1") != 1 {
			t.Fatal(txt)
		}
		free := plan198(t, start198(FormatDoubleElim, 3), opAdd(TPlayer{ID: "late"})) // a free place is taken first
		if len(free.Ms) != len(start198(FormatDoubleElim, 3).Ms) {
			t.Fatal(dump198(free))
		}
	}
}

func TestSwapSeedsWhileItRuns(t *testing.T) {
	for _, n := range fields198 {
		s := play198(t, start198(FormatDoubleElim, n), rand.New(rand.NewSource(4)))
		x := plan198(t, s, opSwapSeeds("p01", players(n)[n-1]))
		check198(t, "swapped", x)
		if back := plan198(t, x, opSwapSeeds("p01", players(n)[n-1])); results198(back) != results198(s) {
			t.Fatalf("swapped twice:\n%s\nwas\n%s", results198(back), results198(s))
		}
	}
}

// The player from the losers bracket wins the grand final: a second one is played; also in a bracket that started without it.
func TestSecondGrandFinalAlways(t *testing.T) {
	for _, n := range fields198 {
		s := start198(FormatDoubleElim, n)
		s.Ms = AddSecondFinal(NewDoubleElim(n, false)) // as loadT does for a tournament of before
		if len(AddSecondFinal(s.Ms)) != len(s.Ms) {
			t.Fatal("added twice")
		}
		s = s.forward()
		for s.Champ == "" {
			for _, m := range s.Ms {
				if m.State == TMPlayable {
					if m.Bracket == BracketReset {
						SetResult(m, 0, 2, "play")
						s = s.forward()
						if s.Champ != m.B {
							t.Fatal(dump198(s))
						}
						return
					}
					aw := 2
					if m.Bracket == BracketFinal {
						aw = 0
					}
					SetResult(m, aw, 2-aw, "play")
					break
				}
			}
			s = s.forward()
		}
		t.Fatalf("%d players: no second grand final\n%s", n, dump198(s))
	}
}

// Swiss: the set between the tied players, then battles won, then rating.
func TestSwissTies(t *testing.T) {
	set := func(a, b string, aw, bw int) *TMatch {
		m := &TMatch{Bracket: BracketSwiss, Round: 1, A: a, B: b, State: TMPlayable}
		SetResult(m, aw, bw, "play")
		return m
	}
	order := func(ids string, rating map[string]float64, ms ...*TMatch) string {
		out := ""
		for _, s := range SwissStandings(strings.Split(ids, ""), rating, ms) {
			out += s.ID
		}
		return out
	}
	top := map[string]float64{"a": 1000, "b": 1500}
	// a and b have 1 point; a beat b, though b has the rating and the battles.
	if got := order("abcd", top, set("a", "b", 2, 1), set("b", "c", 2, 0), set("d", "a", 2, 0), set("d", "c", 2, 0)); got != "dabc" {
		t.Error("their own set first:", got)
	}
	// They didn't meet: more battles won.
	if got := order("abcd", top, set("a", "c", 2, 1), set("b", "d", 2, 0), set("c", "x", 0, 2), set("a", "x", 1, 2), set("b", "x", 0, 2)); got[:2] != "ab" {
		t.Error("battles won:", got)
	}
	// Level there too: the rating.
	if got := order("abcd", top, set("a", "c", 2, 0), set("b", "d", 2, 0)); got[:2] != "ba" {
		t.Error("rating:", got)
	}
	// Three in a circle: battles won; the two who are still level: their own set.
	if got := order("abc", top, set("a", "b", 2, 1), set("b", "c", 2, 0), set("c", "a", 2, 0)); got != "bca" && got != "bac" {
		t.Error("circle:", got)
	}
}

// What a mod reads before a correction: which sets open again, and that it's a different champion.
func TestPlanLines198(t *testing.T) {
	s := start198(FormatDoubleElim, 4)
	for s.Champ == "" { // the first-listed always wins
		for _, m := range s.Ms {
			if m.State == TMPlayable {
				SetResult(m, 2, 0, "play")
				break
			}
		}
		s = s.forward()
	}
	c := plan198(t, s, opResult(0, 0, 2, "mod:9"))
	name := func(id string) string { return "N" + id }
	lines := PlanLines(s, c, 0, name)
	all := strings.Join(lines, "\n")
	if !strings.Contains(all, "Open again: set 3 (was Np01 2–0 Np02)") || !strings.Contains(all, "Np01 stays the champion until the last set is decided again") {
		t.Fatal(all)
	}
	if planHash(lines) == "0" || planHash(nil) != "0" || planHash(lines) != planHash(PlanLines(s, c, 0, name)) {
		t.Fatal("hash")
	}
	back := PlanLines(c, plan198(t, c, opPut(0, pastOf(s.Ms[0]), nil)), 0, name)
	if !strings.Contains(strings.Join(back, "\n"), "Old results that count again: set 3 (Np01 2–0 Np02)") {
		t.Fatal(back)
	}
	// Swiss: the round that was posted by a wrong result, and wasn't played yet, is paired again; a set that is opened takes it back.
	w := start198(FormatSwiss, 4)
	for _, m := range w.Ms {
		SetResult(m, 2, 0, "play")
	}
	w = w.forward()
	if w.T.Round != 2 {
		t.Fatal(dump198(w))
	}
	if l := PlanLines(w, plan198(t, w, opResult(0, 0, 2, "mod:9")), 0, name); len(l) != 1 || !strings.HasPrefix(l[0], "Round 2 is paired again: other players in set 3") {
		t.Fatal(l)
	}
	open := plan198(t, w, opReplay(0))
	if l := PlanLines(w, open, 0, name); len(l) != 1 || l[0] != "Round 2 is taken back until round 1 is done." || open.T.Round != 1 {
		t.Fatal(l, dump198(open))
	}
	if txt := TournamentText(&open.T, open.Ms, StandingsOf(&open.T, open.Ps, open.Ms), nil); strings.Contains(txt, "Round 2") {
		t.Fatal(txt)
	}
	// Round 2 was played: it stays.
	w.Ms[2].SessionID = 5
	if again := plan198(t, w, opReplay(0)); again.T.Round != 2 || again.Ms[0].State != TMPlayable {
		t.Fatal(dump198(again))
	}
}

// Settings after the start: battles per set, hours, rounds.
func TestSettingsAfterTheStart(t *testing.T) {
	s := start198(FormatSwiss, 4)
	m := s.Ms[0]
	m.AWins, m.SessionID = 1, 9
	ses := map[int][]*Match{0: {{ID: 9, A: m.A, B: m.B, StartedAt: t0, Report: Report{State: StateFinal, Outcome: sc(1, 0, 0)}}}}
	c := confOf(&s.T, time.Time{})
	c.BestOf, c.RoundHours, c.Name, c.Format, c.SwissRounds = 1, 24, "New", FormatRoundRobin, 5
	x := plan198(t, s, opConf(c, ses))
	if x.T.Name != "New" || x.T.Format != FormatSwiss || x.T.SwissRounds != 5 || x.Ms[0].Winner != m.A || x.Ms[0].AWins != 1 || !x.Ms[1].Deadline.Equal(t0.Add(24*time.Hour)) {
		t.Fatal(x.T, dump198(x))
	}
	// One round more after the end: it goes on. Fewer than are posted: they stay.
	end := play198(t, s, rand.New(rand.NewSource(1)))
	c = confOf(&end.T, time.Time{})
	c.SwissRounds = end.T.Round + 1
	if x := plan198(t, end, opConf(c, nil)); x.Champ != "" || x.T.Round != end.T.Round+1 || x.T.State != TStateRunning {
		t.Fatal(dump198(x))
	}
	c.SwissRounds = 1
	if x := plan198(t, end, opConf(c, nil)); x.T.SwissRounds != end.T.Round || x.Champ != end.Champ {
		t.Fatal(dump198(x))
	}
	// An undo puts back only what that edit changed.
	was, then, now := DefaultConf("A"), DefaultConf("A"), DefaultConf("B")
	then.BestOf, now.BestOf = 5, 5
	if got := undoneConf(now, was, then); got.Name != "B" || got.BestOf != 3 {
		t.Fatal(got)
	}
}

// A set counts only the matches of its own two players, from when it was opened to be played again.
func TestSetSessions198(t *testing.T) {
	mk := func(id int64, a, b string, at time.Time) *Match {
		return &Match{ID: id, A: a, B: b, StartedAt: at, Report: Report{State: StateFinal, Outcome: sc(1, 0, 0)}}
	}
	all := []*Match{mk(1, "a", "b", t0), mk(2, "c", "b", t0), mk(3, "b", "a", t0.Add(time.Hour)), {ID: 4, A: "a", B: "b", Report: Report{State: StateVoid}}}
	if ss := setSessions("a", "b", time.Time{}, all); len(ss) != 2 || ss[0].ID != 1 || ss[1].ID != 3 {
		t.Fatal(ss)
	}
	if ss := setSessions("a", "b", t0.Add(time.Minute), all); len(ss) != 1 || ss[0].ID != 3 {
		t.Fatal(ss)
	}
}

// No Ready button and no word of it without a time limit; a manual order of the seeds.
func TestReadyAndSeeds198(t *testing.T) {
	tr := &Tournament{ID: 7, Name: "Cup", BestOf: 3, State: TStateRunning, Format: FormatDoubleElim}
	m := &TMatch{Bracket: BracketWinners, Round: 1, A: "1", B: "2", State: TMPlayable, ReadyA: true}
	if len(PairingButtons(tr, m)) != 0 || strings.Contains(strings.ToLower(PairingText(tr, m, nil)), "ready") {
		t.Error(PairingText(tr, m, nil))
	}
	m.Deadline = time.Now().Add(time.Hour)
	if len(PairingButtons(tr, m)) != 1 || !strings.Contains(PairingText(tr, m, nil), "**Ready**") {
		t.Error("a set with a deadline has Ready")
	}
	ps := SeedPlayers([]TPlayer{{ID: "1", Rating: 900, Seed: 2}, {ID: "2", Rating: 1500}, {ID: "3", Rating: 1000, Seed: 1}, {ID: "4", Rating: 1600}}, "manual", nil)
	if ps[0].ID != "3" || ps[1].ID != "1" || ps[2].ID != "4" || ps[3].ID != "2" || ps[3].Seed != 4 {
		t.Error(ps)
	}
	for _, state := range []string{TStateSignup, TStateRunning} {
		for _, pick := range []string{"", "1"} {
			tr.State, tr.Seeding = state, "manual"
			text, comps := SeedsCard(tr, ps, func(id string) string { return "P" + id }, "9", pick, "")
			b59Plain(t, text)
			b59Rows(t, comps)
			if !strings.Contains(text, "1. P3 · 2. P1 · 3. P4 · 4. P2") {
				t.Error(text)
			}
		}
	}
}

// Every rule can change at any time, also after the end: what was played stays (a second grand final that no longer counts comes back
// with it), the tournament can be played on, and putting the rules back at once restores everything.
func TestRulesChangeAnyTime(t *testing.T) {
	each198(t, func(t *testing.T, format string, n int, rnd *rand.Rand) {
		s := start198(format, n)
		for step := 0; step < 40; step++ {
			for _, rules := range rules198 {
				c := confOf(&s.T, time.Time{})
				was := c
				c.Rules = rules
				x := plan198(t, s, opConf(c, nil))
				check198(t, fmt.Sprintf("rules %+v", rules), x)
				if x.T.Rules != rules {
					t.Fatal(x.T.Rules)
				}
				for k, m := range x.Ms {
					if s.Ms[k].played() && m.Bracket != BracketReset && !sameResult(s.Ms[k], m) {
						t.Fatalf("rules %+v: set %d changed\n%s", rules, k, dump198(x))
					}
				}
				if back := plan198(t, x, opConf(was, nil)); results198(back) != results198(s) {
					t.Fatalf("rules %+v and back:\n%s\nwas\n%s", rules, results198(back), results198(s))
				}
				if x.Champ == "" {
					check198(t, "played on", play198(t, x, rnd))
				}
			}
			if s.Champ != "" {
				return
			}
			for _, m := range s.Ms {
				if m.State == TMPlayable {
					aw, bw := score198(&s, m, 2*rnd.Intn(2), 1)
					m.SessionID = 1
					SetResult(m, aw, bw, "play")
					break
				}
			}
			s = s.forward()
		}
	})
}

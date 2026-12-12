package main

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// Round robin: everyone meets everyone exactly once, nobody plays twice in a round, an odd field gives exactly one
// bye a round and one per player, and the schedule is the same every time.
func TestRoundRobinSchedule(t *testing.T) {
	for n := 2; n <= 12; n++ {
		ids := players(n)
		ms := NewRoundRobin(ids)
		rounds := n - 1
		if n%2 == 1 {
			rounds = n
		}
		if RoundRobinRounds(ms) != rounds {
			t.Fatalf("n=%d: %d rounds", n, RoundRobinRounds(ms))
		}
		met := map[string]int{}
		byes := map[string]int{}
		for r := 1; r <= rounds; r++ {
			seen := map[string]bool{}
			roundByes := 0
			for _, m := range ms {
				if m.Round != r {
					continue
				}
				if m.A == ByeID || m.A == m.B {
					t.Fatalf("n=%d: bad set %+v", n, m)
				}
				for _, id := range []string{m.A, m.B} {
					if id != ByeID && seen[id] {
						t.Fatalf("n=%d round %d: %s plays twice", n, r, id)
					}
					seen[id] = true
				}
				if m.B == ByeID {
					roundByes++
					byes[m.A]++
					if m.State != TMDone || m.Winner != m.A {
						t.Fatalf("bye not decided: %+v", m)
					}
					continue
				}
				met[pairKey(m.A, m.B)]++
				want := TMWaiting
				if r == 1 {
					want = TMPlayable
				}
				if m.State != want {
					t.Fatalf("n=%d round %d: state %s", n, r, m.State)
				}
			}
			if roundByes != n%2 {
				t.Fatalf("n=%d round %d: %d byes", n, r, roundByes)
			}
		}
		if len(met) != n*(n-1)/2 {
			t.Fatalf("n=%d: %d distinct pairs", n, len(met))
		}
		for k, c := range met {
			if c != 1 {
				t.Fatalf("n=%d: %s met %d times", n, k, c)
			}
		}
		for _, id := range ids {
			if byes[id] != n%2 {
				t.Fatalf("n=%d: %s has %d byes", n, id, byes[id])
			}
		}
		again := NewRoundRobin(ids)
		for k := range ms {
			if ms[k].A != again[k].A || ms[k].B != again[k].B || ms[k].Round != again[k].Round {
				t.Fatal("schedule not deterministic")
			}
		}
	}
	if NewRoundRobin(players(1)) != nil {
		t.Fatal("1 player")
	}
}

// Rounds open one at a time; a dropped player forfeits each set as its round opens; a round made only of byes and
// forfeits doesn't stall; the tournament ends after the last round (or with fewer than 2 players left).
func TestRoundRobinAdvanceAndDrops(t *testing.T) {
	ids := players(5)
	ms := NewRoundRobin(ids)
	round, over := AdvanceRoundRobin(ms, 1, nil, 5)
	if round != 1 || over {
		t.Fatal(round, over)
	}
	rnd := rand.New(rand.NewSource(1))
	playRound(ms, 1, rnd)
	round, over = AdvanceRoundRobin(ms, 1, nil, 5)
	if round != 2 || over {
		t.Fatal("round 2 opens", round, over)
	}
	for _, m := range ms {
		if m.Round == 2 && m.B != ByeID && m.State != TMPlayable {
			t.Fatal("round 2 set not playable", m)
		}
		if m.Round == 3 && m.B != ByeID && m.State != TMWaiting {
			t.Fatal("round 3 set opened early", m)
		}
	}
	// Three players drop: rounds of only forfeits and byes run through at once; it stops only for the one set left
	// between the two players still in.
	dropped := map[string]bool{"p01": true, "p02": true, "p03": true}
	stops := 0
	for round, over = AdvanceRoundRobin(ms, 2, dropped, 2); !over; round, over = AdvanceRoundRobin(ms, round, dropped, 2) {
		stops++
		for _, m := range ms {
			if m.State == TMPlayable {
				if pairKey(m.A, m.B) != pairKey("p04", "p05") {
					t.Fatal("stopped for", m.A, m.B)
				}
				SetResult(m, 2, 0, "play")
			}
		}
	}
	if stops > 1 || round != RoundRobinRounds(ms) {
		t.Fatal("should finish", round, stops)
	}
	for _, m := range ms {
		if m.State != TMDone {
			t.Fatal("left open", m)
		}
		if m.Round >= 2 && m.DecidedBy == "forfeit" && dropped[m.Winner] && !dropped[m.Loser] {
			t.Fatal("a dropped player won", m)
		}
	}
	st := RoundRobinStandings(ids, nil, ms)
	if c := SwissChampion(st, dropped); dropped[c] || c == "" {
		t.Fatal("champion", c)
	}
	// One player left: over at once.
	ms = NewRoundRobin(players(4))
	if _, over := AdvanceRoundRobin(ms, 1, map[string]bool{"p01": true, "p02": true, "p03": true}, 1); !over {
		t.Fatal("one player left")
	}
}

// Standings: points, then head-to-head among the tied, then game difference, then Elo, then id.
func TestRoundRobinStandings(t *testing.T) {
	set := func(r int, a, b string, aw, bw int) *TMatch {
		m := &TMatch{Bracket: BracketRoundRobin, Round: r, A: a, B: b}
		SetResult(m, aw, bw, "play")
		return m
	}
	// a, b, c all 2 points; a beat b, b beat c, c beat a (circular: head-to-head 1 each) -> game difference.
	// d: 0 points.
	ms := []*TMatch{
		set(1, "a", "b", 2, 1), set(1, "c", "d", 2, 0),
		set(2, "b", "c", 2, 0), set(2, "a", "d", 2, 0),
		set(3, "c", "a", 2, 1), set(3, "b", "d", 2, 1),
	}
	st := RoundRobinStandings([]string{"a", "b", "c", "d"}, nil, ms)
	// Game difference: a +1-1+2 = 2... a: vs b +1, vs d +2, vs c -1 = +2; b: -1 +2 +1 = +2; c: +2 -2 +1 = +1.
	// a and b tie on game difference too -> id.
	order := []string{}
	for _, s := range st {
		order = append(order, s.ID)
	}
	if strings.Join(order, "") != "abcd" || st[0].GameDiff != 2 || st[2].GameDiff != 1 || st[3].Points != 0 {
		t.Fatalf("%v %+v", order, st)
	}
	// Head-to-head decides a two-way tie before game difference: e beat f 2-1, f has the better game difference.
	ms = []*TMatch{
		set(1, "e", "f", 2, 1), set(1, "g", "h", 2, 0),
		set(2, "e", "g", 0, 2), set(2, "f", "h", 2, 0),
		set(3, "e", "h", 2, 1), set(3, "f", "g", 2, 0),
	}
	st = RoundRobinStandings([]string{"e", "f", "g", "h"}, nil, ms)
	// e: 2 points (beat f, h), f: 2 (beat h, g), g: 2 (beat h, e). Three-way tie: h2h e1 (f), f1 (g), g1 (e) ->
	// game difference: e -1... e: +1 -2 +1 = 0; f: -1 +2 +2 = +3; g: +2 +2 -2 = +2.
	if st[0].ID != "f" || st[1].ID != "g" || st[2].ID != "e" || st[3].ID != "h" {
		t.Fatalf("%+v", st)
	}
	ms = []*TMatch{set(1, "x", "y", 2, 1), set(1, "z", ByeID, 0, 0), set(2, "y", "z", 2, 0), set(2, "x", ByeID, 0, 0),
		set(3, "z", "x", 2, 0), set(3, "y", ByeID, 0, 0)}
	for _, m := range ms {
		if m.B == ByeID {
			m.DecidedBy, m.Winner, m.Loser = "bye", m.A, ByeID
		}
	}
	// x, y, z 1 point each, circular; game difference x -1, y +1, z 0 -> y, z, x. Byes give no points.
	st = RoundRobinStandings([]string{"x", "y", "z"}, nil, ms)
	if st[0].ID != "y" || st[1].ID != "z" || st[2].ID != "x" || st[0].Points != 1 || st[0].Byes != 1 {
		t.Fatalf("%+v", st)
	}
	// Two players tied on everything: head-to-head separates them (w beat v); fully tied without a meeting: Elo,
	// then id.
	ms = []*TMatch{set(1, "w", "v", 2, 1)}
	if st = RoundRobinStandings([]string{"v", "w"}, nil, ms); st[0].ID != "w" {
		t.Fatalf("%+v", st)
	}
	st = RoundRobinStandings([]string{"q", "p", "r"}, map[string]float64{"r": 1100}, nil)
	if st[0].ID != "r" || st[1].ID != "p" || st[2].ID != "q" {
		t.Fatalf("%+v", st)
	}
	// Deterministic in any input order.
	rnd := rand.New(rand.NewSource(9))
	ids := players(7)
	all := NewRoundRobin(ids)
	for _, m := range all {
		if m.State != TMDone {
			SetResult(m, rnd.Intn(3), 2, "play")
		}
	}
	key := func(st []Standing) string {
		out := ""
		for _, s := range st {
			out += fmt.Sprintf("%s:%d:%d:%d ", s.ID, s.Points, s.HeadToHead, s.GameDiff)
		}
		return out
	}
	want := key(RoundRobinStandings(ids, nil, all))
	for k := 0; k < 10; k++ {
		ms := append([]*TMatch(nil), all...)
		rnd.Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
		pl := append([]string(nil), ids...)
		rnd.Shuffle(len(pl), func(i, j int) { pl[i], pl[j] = pl[j], pl[i] })
		if got := key(RoundRobinStandings(pl, nil, ms)); got != want {
			t.Fatalf("order depends on input order:\n%s\n%s", got, want)
		}
	}
}

// The round robin bracket text shows the open rounds and the standings; rounds not open yet are hidden. Corrections
// are never blocked by later rounds.
func TestRoundRobinTextAndCorrections(t *testing.T) {
	ids := players(4)
	ms := NewRoundRobin(ids)
	tr := &Tournament{Name: "League", Format: FormatRoundRobin, BestOf: 3, State: TStateRunning, Round: 1}
	names := map[string]string{"p01": "Ann", "p02": "Bob", "p03": "Cy", "p04": "Di"}
	txt := TournamentText(tr, ms, RoundRobinStandings(ids, nil, ms), names)
	if !strings.Contains(txt, "round robin") || !strings.Contains(txt, "Round 1") || strings.Contains(txt, "Round 2") ||
		!strings.Contains(txt, "round 1 of 3") {
		t.Fatal(txt)
	}
	playRound(ms, 1, rand.New(rand.NewSource(2)))
	AdvanceRoundRobin(ms, 1, nil, 4)
	playRound(ms, 2, rand.New(rand.NewSource(2)))
	if ok, bl := CanRollback(ms, 0, false, func(int) bool { return true }); !ok || len(bl) != 0 {
		t.Fatal("round robin corrections are never blocked", bl)
	}
	if FormatLabel(FormatRoundRobin) != "round robin" {
		t.Fatal(FormatLabel(FormatRoundRobin))
	}
}

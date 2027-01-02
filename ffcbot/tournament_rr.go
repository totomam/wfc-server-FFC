package main

import "sort"

// Round robin (batch 14): everyone plays everyone once. Pure logic like tournament.go.
//
//   - The schedule is fixed at the start by the circle (Berger) method over the seeds: seed 1 stays put, the others
//     rotate one place a round. An odd field gets a bye slot, so each round exactly one player sits out and every
//     player sits out exactly once. A bye gives no points (everyone gets one).
//   - Rounds open one at a time (like Swiss): round r+1's sets become playable when every set of round r is decided.
//     Results never change the schedule, so a decided set can always be corrected while the tournament runs.
//   - Standings: points (1 per set won, a forfeit win too), then head-to-head points among the players tied on
//     points, then game difference (battle wins minus losses over decided sets; a forfeit counts 0–0), then Elo at
//     the start, then the Discord id: always one order.
//   - Pools followed by a double-elimination playoff are not built (they need a second stage the tournament rows
//     don't have).

const (
	FormatRoundRobin  = "round_robin"
	BracketRoundRobin = "RR"
)

// NewRoundRobin: every set of a round robin over ids (in seed order). Round 1 is playable, later rounds wait; byes
// are decided at once.
func NewRoundRobin(ids []string) []*TMatch {
	if len(ids) < 2 {
		return nil
	}
	arr := append([]string(nil), ids...)
	if len(arr)%2 == 1 {
		arr = append(arr, ByeID)
	}
	n := len(arr)
	var ms []*TMatch
	for r := 1; r < n; r++ {
		for i := 0; i < n/2; i++ {
			a, b := arr[i], arr[n-1-i]
			// Seed 1 alternates sides; the bye is always B.
			if i == 0 && r%2 == 0 {
				a, b = b, a
			}
			if a == ByeID {
				a, b = b, a
			}
			m := &TMatch{Key: len(ms), Bracket: BracketRoundRobin, Round: r, A: a, B: b, State: TMWaiting}
			switch {
			case b == ByeID:
				m.State, m.Winner, m.Loser, m.DecidedBy = TMDone, a, ByeID, "bye"
			case r == 1:
				m.State = TMPlayable
			}
			ms = append(ms, m)
		}
		// Rotate everyone but arr[0] one place clockwise.
		last := arr[n-1]
		copy(arr[2:], arr[1:n-1])
		arr[1] = last
	}
	return ms
}

// RoundRobinRounds: the number of rounds in the schedule.
func RoundRobinRounds(ms []*TMatch) int {
	r := 0
	for _, m := range ms {
		if m.Bracket == BracketRoundRobin && m.Round > r && !m.NotNeeded { // not the extra round of somebody who was taken off again
			r = m.Round
		}
	}
	return r
}

// AdvanceRoundRobin settles dropped players' sets and opens the next round(s) while the current one is complete.
// It returns the current round and whether the tournament is over (last round complete, or fewer than 2 players
// still in).
func AdvanceRoundRobin(ms []*TMatch, round int, dropped map[string]bool, active int) (int, bool) {
	for {
		ForfeitDropped(ms, dropped)
		if !roundDone(ms, round) || roundsOpen(ms, round) { // also a set of an earlier round that is played again
			return round, false
		}
		if round >= RoundRobinRounds(ms) || active < 2 {
			// Batch 100: a set of an earlier round can be open again (its match was cancelled).
			for _, m := range ms {
				if m.Bracket == BracketRoundRobin && m.State == TMPlayable {
					return round, false
				}
			}
			return round, true
		}
		round++
		for _, m := range ms {
			if m.Bracket == BracketRoundRobin && m.Round == round && m.State == TMWaiting {
				m.State = TMPlayable
			}
		}
	}
}

// RoundRobinStandings: points, then head-to-head among the players tied on points, then game difference, then rating,
// then seed; ties: another order (TRules).
func RoundRobinStandings(players []string, rating map[string]float64, ms []*TMatch, ties ...string) []Standing {
	ties = append(ties, "")
	st := map[string]*Standing{}
	for k, p := range players {
		st[p] = &Standing{ID: p, Rating: rating[p], Seed: k + 1}
	}
	var decided []*TMatch
	for _, m := range ms {
		if m.Bracket != BracketRoundRobin || m.State != TMDone {
			continue
		}
		if m.B == ByeID {
			if s := st[m.A]; s != nil {
				s.Byes++
			}
			continue
		}
		decided = append(decided, m)
		sa, sb := st[m.A], st[m.B]
		// Batch 52 (bot audit T7): a set decided by forfeit, deadline or no-show counts 0–0, as the rule says (its
		// partial games counted before).
		diff := m.AWins - m.BWins
		if m.Forfeit {
			diff = 0
		}
		if sa != nil {
			sa.Played++
			sa.GameDiff += diff
			sa.Opponents = append(sa.Opponents, m.B)
		}
		if sb != nil {
			sb.Played++
			sb.GameDiff -= diff
			sb.Opponents = append(sb.Opponents, m.A)
		}
		if s := st[m.Winner]; s != nil {
			s.Points++
		}
	}
	// Head-to-head: wins against the players with the same points.
	for _, m := range decided {
		w, l := st[m.Winner], st[m.Loser]
		if w != nil && l != nil && w.Points == l.Points {
			w.HeadToHead++
		}
	}
	out := make([]Standing, 0, len(st))
	for _, s := range st {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Points != b.Points {
			return a.Points > b.Points
		}
		if ties[0] == TiesRating && a.Rating != b.Rating {
			return a.Rating > b.Rating
		}
		if ties[0] == TiesBattles && a.GameDiff != b.GameDiff {
			return a.GameDiff > b.GameDiff
		}
		if a.HeadToHead != b.HeadToHead {
			return a.HeadToHead > b.HeadToHead
		}
		if a.GameDiff != b.GameDiff {
			return a.GameDiff > b.GameDiff
		}
		if a.Rating != b.Rating {
			return a.Rating > b.Rating
		}
		if a.Seed != b.Seed {
			return a.Seed < b.Seed
		}
		return a.ID < b.ID
	})
	return out
}

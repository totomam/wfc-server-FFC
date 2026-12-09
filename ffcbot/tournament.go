package main

import (
	"math"
	"sort"
	"time"
)

// Tournaments (owner decisions 2026-12-09). Pure logic: bracket generation, advancement, Swiss pairing and
// standings, set decisions. No I/O: tournament_store.go persists, tournament_bot.go runs Discord.
//
//   - A tournament belongs to ONE Discord server; only members of it with a linked profile can join.
//   - Formats: double elimination (winners + losers bracket, one grand final; an optional bracket reset is off by
//     default) and Swiss (pair by score then Elo, no rematches, a bye to the lowest-ranked player without one,
//     standings with a Buchholz tiebreak).
//   - Each match is a best-of-1/3/5 SET, decided by the agreed (or mod-resolved) score of a battle session between
//     the two players: first to Need(bo) battle wins. Draws don't count toward wins. A score that doesn't reach the
//     required wins leaves the set open (play on: the next session between them counts, or a mod sets the result).

const (
	FormatDoubleElim = "double_elimination"
	FormatSwiss      = "swiss"

	// Bracket letters of a tournament match.
	BracketWinners = "W"
	BracketLosers  = "L"
	BracketFinal   = "F" // grand final
	BracketReset   = "R" // grand final reset (only with bracket_reset)
	BracketSwiss   = "S"

	// Tournament match states.
	TMWaiting  = "waiting"  // a player slot is not known yet
	TMPlayable = "playable" // both players known: play the set
	TMDone     = "done"     // decided (also byes and an unneeded reset)

	ByeID = "bye" // the slot of a missing player (seed above the field)
)

// Need: battle wins required to take a best-of-bo set (Bo1 1, Bo3 2, Bo5 3).
func Need(bo int) int { return bo/2 + 1 }

// ValidBestOf: 1, 3 or 5.
func ValidBestOf(bo int) bool { return bo == 1 || bo == 3 || bo == 5 }

// DecideSet: who took a best-of-bo set from battle wins aw (player A) and bw (player B). winner is "a", "b", or ""
// when the set is incomplete (neither reached the required wins) or impossible (both did).
func DecideSet(bo, aw, bw int) string {
	n := Need(bo)
	switch {
	case aw >= n && bw < n:
		return ClaimA
	case bw >= n && aw < n:
		return ClaimB
	}
	return ""
}

// Source: where a match slot's player comes from.
type Source struct {
	Kind  string // "seed", "win", "lose", "" (empty)
	Seed  int    // 1-based seed for "seed"
	Match int    // key of the feeding match for "win"/"lose"
}

// TMatch is one tournament match (set). Key is its position in the tournament (stable, 0-based).
type TMatch struct {
	Key            int
	Bracket        string // W, L, F, R, S
	Round          int    // 1-based within its bracket
	SrcA, SrcB     Source // double elimination feeders (Swiss: unused)
	A, B           string // Discord ids, ByeID, or "" (not known yet)
	State          string
	Winner, Loser  string
	AWins, BWins   int
	Forfeit        bool // decided by forfeit/deadline, not by play
	NotNeeded      bool // a bracket reset that wasn't played
	SessionID      int64
	DecidedBy      string // "play", "bye", "forfeit", "mod:<id>", "deadline"
	ReadyA, ReadyB bool

	// Bookkeeping for the Discord side (tournament_bot.go); the pure functions ignore these.
	PlayableAt, Deadline time.Time
	Flagged              bool // deadline passed with no clear forfeit: sent to the mods once
	MsgChannel, MsgID    string
}

func log2ceil(n int) int {
	k := 0
	for 1<<k < n {
		k++
	}
	return k
}

// seedOrder: standard bracket order for a power-of-two field (1, P, P/2+1, P/2, ...), so seeds 1 and 2 can only
// meet in the final.
func seedOrder(p int) []int {
	order := []int{1}
	for len(order) < p {
		n := len(order) * 2
		next := make([]int, 0, n)
		for _, s := range order {
			next = append(next, s, n+1-s)
		}
		order = next
	}
	return order
}

// NewDoubleElim builds every match of a double elimination bracket for n players (seeds 1..n; seeds above n are
// byes). reset adds a bracket reset (played only if the losers-bracket player wins the grand final).
func NewDoubleElim(n int, reset bool) []*TMatch {
	if n < 2 {
		return nil
	}
	k := log2ceil(n)
	p := 1 << k
	var ms []*TMatch
	add := func(br string, round int, a, b Source) int {
		ms = append(ms, &TMatch{Key: len(ms), Bracket: br, Round: round, SrcA: a, SrcB: b, State: TMWaiting})
		return len(ms) - 1
	}
	// Winners bracket.
	wb := make([][]int, k+1)
	order := seedOrder(p)
	for j := 0; j < p/2; j++ {
		wb[1] = append(wb[1], add(BracketWinners, 1, Source{Kind: "seed", Seed: order[2*j]}, Source{Kind: "seed", Seed: order[2*j+1]}))
	}
	for r := 2; r <= k; r++ {
		for j := 0; j < len(wb[r-1])/2; j++ {
			wb[r] = append(wb[r], add(BracketWinners, r, Source{Kind: "win", Match: wb[r-1][2*j]}, Source{Kind: "win", Match: wb[r-1][2*j+1]}))
		}
	}
	// Losers bracket: rounds 1..2(k-1). Odd rounds pair the survivors among themselves (round 1: losers of WB round 1),
	// even rounds bring in the losers of the next WB round (in reverse order, to avoid early rematches).
	var lbPrev []int
	lbRound := 0
	if k >= 2 {
		lbRound = 1
		for j := 0; j < len(wb[1])/2; j++ {
			lbPrev = append(lbPrev, add(BracketLosers, lbRound, Source{Kind: "lose", Match: wb[1][2*j]}, Source{Kind: "lose", Match: wb[1][2*j+1]}))
		}
		for m := 1; m <= k-1; m++ {
			// Even round: LB survivors vs losers of WB round m+1.
			lbRound++
			drop := wb[m+1]
			var cur []int
			for j := range lbPrev {
				cur = append(cur, add(BracketLosers, lbRound, Source{Kind: "win", Match: lbPrev[j]}, Source{Kind: "lose", Match: drop[len(drop)-1-j]}))
			}
			lbPrev = cur
			if m == k-1 {
				break
			}
			// Odd round: pair the survivors.
			lbRound++
			cur = nil
			for j := 0; j < len(lbPrev)/2; j++ {
				cur = append(cur, add(BracketLosers, lbRound, Source{Kind: "win", Match: lbPrev[2*j]}, Source{Kind: "win", Match: lbPrev[2*j+1]}))
			}
			lbPrev = cur
		}
	}
	wbFinal := wb[k][0]
	lbSrc := Source{Kind: "lose", Match: wbFinal} // a 2-player event: the WB final's loser is the LB "champion"
	if len(lbPrev) == 1 {
		lbSrc = Source{Kind: "win", Match: lbPrev[0]}
	}
	gf := add(BracketFinal, 1, Source{Kind: "win", Match: wbFinal}, lbSrc)
	if reset {
		add(BracketReset, 1, Source{Kind: "win", Match: gf}, Source{Kind: "lose", Match: gf})
	}
	return ms
}

// slot resolves a source to a player id ("" = not known yet).
func slot(ms []*TMatch, src Source, seeds []string) string {
	switch src.Kind {
	case "seed":
		if src.Seed >= 1 && src.Seed <= len(seeds) {
			return seeds[src.Seed-1]
		}
		return ByeID
	case "win", "lose":
		f := ms[src.Match]
		if f.State != TMDone {
			return ""
		}
		if src.Kind == "win" {
			return f.Winner
		}
		return f.Loser
	}
	return ""
}

// ResolveDoubleElim fills known slots, settles byes and dropped players, and marks playable matches. seeds[i] is
// seed i+1's Discord id. dropped players lose every remaining match by forfeit. Idempotent.
func ResolveDoubleElim(ms []*TMatch, seeds []string, dropped map[string]bool) {
	for changed := true; changed; {
		changed = false
		for _, m := range ms {
			if m.State == TMDone {
				continue
			}
			a, b := slot(ms, m.SrcA, seeds), slot(ms, m.SrcB, seeds)
			if m.A != a || m.B != b {
				m.A, m.B = a, b
				changed = true
			}
			if a == "" || b == "" {
				if m.State != TMWaiting {
					m.State = TMWaiting
					changed = true
				}
				continue
			}
			if m.Bracket == BracketReset {
				// Played only when the losers-bracket player (B of the grand final) won it.
				gf := ms[m.SrcA.Match]
				if gf.Winner == gf.A || gf.B == ByeID {
					m.State, m.NotNeeded, m.Winner, m.Loser, m.DecidedBy = TMDone, true, gf.Winner, gf.Loser, "not_needed"
					changed = true
					continue
				}
			}
			switch {
			case a == ByeID || b == ByeID:
				w, l := a, b
				if a == ByeID {
					w, l = b, a
				}
				m.State, m.Winner, m.Loser, m.DecidedBy = TMDone, w, l, "bye"
				changed = true
			case dropped[a] || dropped[b]:
				w, l := a, b
				if dropped[a] && !dropped[b] {
					w, l = b, a
				}
				m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, w, l, true, "forfeit"
				changed = true
			case m.State != TMPlayable:
				m.State = TMPlayable
				changed = true
			}
		}
	}
}

// DoubleElimChampion: the winner once the bracket is complete ("" while it isn't).
func DoubleElimChampion(ms []*TMatch) string {
	var gf, reset *TMatch
	for _, m := range ms {
		switch m.Bracket {
		case BracketFinal:
			gf = m
		case BracketReset:
			reset = m
		}
	}
	if gf == nil || gf.State != TMDone {
		return ""
	}
	if reset != nil {
		if reset.State != TMDone {
			return ""
		}
		return reset.Winner
	}
	return gf.Winner
}

// ---------------------------------------------------------------- Swiss

// SwissRounds: the default number of rounds, ceil(log2 n), at least 1.
func SwissRounds(n int) int {
	if n < 2 {
		return 1
	}
	return int(math.Ceil(math.Log2(float64(n))))
}

// Standing is one player's Swiss line.
type Standing struct {
	ID        string
	Points    int // 1 per set won (a bye counts as a win)
	Played    int
	Buchholz  int // sum of the opponents' points (byes excluded)
	Rating    float64
	Byes      int
	Opponents []string
}

// SwissStandings: every player's points, Buchholz and opponents from the decided matches. Sorted: points, Buchholz,
// rating, id.
func SwissStandings(players []string, rating map[string]float64, ms []*TMatch) []Standing {
	st := map[string]*Standing{}
	for _, p := range players {
		st[p] = &Standing{ID: p, Rating: rating[p]}
	}
	for _, m := range ms {
		if m.Bracket != BracketSwiss || m.State != TMDone {
			continue
		}
		if m.B == ByeID {
			if s := st[m.A]; s != nil {
				s.Points++
				s.Byes++
				s.Played++
			}
			continue
		}
		for _, id := range []string{m.A, m.B} {
			if s := st[id]; s != nil {
				s.Played++
			}
		}
		if s := st[m.A]; s != nil {
			s.Opponents = append(s.Opponents, m.B)
		}
		if s := st[m.B]; s != nil {
			s.Opponents = append(s.Opponents, m.A)
		}
		if s := st[m.Winner]; s != nil {
			s.Points++
		}
	}
	out := make([]Standing, 0, len(st))
	for _, s := range st {
		for _, o := range s.Opponents {
			if os := st[o]; os != nil {
				s.Buchholz += os.Points
			}
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Points != b.Points {
			return a.Points > b.Points
		}
		if a.Buchholz != b.Buchholz {
			return a.Buchholz > b.Buchholz
		}
		if a.Rating != b.Rating {
			return a.Rating > b.Rating
		}
		return a.ID < b.ID
	})
	return out
}

// SwissPair: the pairings of the next round for the active (not dropped) players, ordered by score then Elo. No
// rematches when avoidable (backtracking); with an odd count the lowest-ranked player without a bye so far gets
// the bye (returned as the pair {id, ByeID}).
func SwissPair(standings []Standing, active map[string]bool) [][2]string {
	var pool []Standing
	for _, s := range standings {
		if active[s.ID] {
			pool = append(pool, s)
		}
	}
	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].Points != pool[j].Points {
			return pool[i].Points > pool[j].Points
		}
		if pool[i].Rating != pool[j].Rating {
			return pool[i].Rating > pool[j].Rating
		}
		return pool[i].ID < pool[j].ID
	})
	var pairs [][2]string
	if len(pool)%2 == 1 {
		bye := len(pool) - 1
		for i := len(pool) - 1; i >= 0; i-- {
			if pool[i].Byes == 0 {
				bye = i
				break
			}
		}
		pairs = append(pairs, [2]string{pool[bye].ID, ByeID})
		pool = append(pool[:bye:bye], pool[bye+1:]...)
	}
	met := map[string]bool{}
	for _, s := range pool {
		for _, o := range s.Opponents {
			met[pairKey(s.ID, o)] = true
		}
	}
	ids := make([]string, len(pool))
	for i, s := range pool {
		ids[i] = s.ID
	}
	if res, ok := pairRec(ids, met); ok {
		return append(res, pairs...)
	}
	// Everyone has met everyone available: pair in order, rematches allowed.
	for i := 0; i+1 < len(ids); i += 2 {
		pairs = append([][2]string{{ids[i], ids[i+1]}}, pairs...)
	}
	return pairs
}

// pairRec pairs ids[0] with the highest-ranked opponent it hasn't met, recursively (bounded backtracking).
func pairRec(ids []string, met map[string]bool) ([][2]string, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	first := ids[0]
	for j := 1; j < len(ids); j++ {
		if met[pairKey(first, ids[j])] {
			continue
		}
		rest := make([]string, 0, len(ids)-2)
		rest = append(rest, ids[1:j]...)
		rest = append(rest, ids[j+1:]...)
		if sub, ok := pairRec(rest, met); ok {
			return append([][2]string{{first, ids[j]}}, sub...), true
		}
	}
	return nil, false
}

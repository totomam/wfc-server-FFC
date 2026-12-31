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
//   - Each match is a best-of-1/3/5 SET, decided by the agreed (or mod-resolved) scores of the battle sessions between
//     the two players since the set opened (several sessions can count, also one played while an earlier one is
//     still being reported), added up in session order: the set is decided at the first session after which one
//     player has reached Need(bo) wins AND has more wins than the other. The score form can't say in which order the
//     battles were won, so a session that takes both players past Need (a rematch inside a Bo1) goes to whoever won
//     more; an exact tie leaves the set open and is flagged to the tournament's mods. Draws don't count toward wins.
//   - A result change of a decided set (a voided session, a mod's correction) reopens or changes the set and rolls the
//     bracket back only while no later dependent set has been played (CanRollback); otherwise it is flagged to mods.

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

// DecideSet: who took a best-of-bo set from battle wins aw (player A) and bw (player B): the player with MORE wins,
// once that player has at least Need(bo). "" when the set is still open (nobody reached Need, or an exact tie).
func DecideSet(bo, aw, bw int) string {
	n := Need(bo)
	switch {
	case aw > bw && aw >= n:
		return ClaimA
	case bw > aw && bw >= n:
		return ClaimB
	}
	return ""
}

// ValidSetScore: a score a best-of-bo set can end on, for a mod's set result: the winner has exactly Need(bo) wins
// and the loser fewer. (Sets decided by play can end past Need, e.g. 3–2 in a Bo3 from added-up sessions; a mod
// enters the set as it would have ended.)
func ValidSetScore(bo, aw, bw int) bool {
	n := Need(bo)
	return (aw == n && bw < n) || (bw == n && aw < n)
}

// SetTie: both players reached the required wins with the same count: the set can't be decided by play (mods).
func SetTie(bo, aw, bw int) bool { return aw == bw && aw >= Need(bo) }

// SetSession is one final session attached to a set: its side A and its score in the session's A/B frame.
type SetSession struct {
	ID    int64
	A     string
	Score Score
}

// RecomputeSet: the set's battle wins and result from its final sessions in session order (oriented to the set's
// A/B). It stops at the first session that decides the set; later sessions don't count toward it. used = how many
// sessions counted. tie = the added-up score is an exact tie at or past Need (flag to mods).
func RecomputeSet(bo int, setA string, sessions []SetSession) (aw, bw int, winner string, tie bool, used int) {
	for _, ss := range sessions {
		a, b := ss.Score.A, ss.Score.B
		if ss.A != setA {
			a, b = b, a
		}
		aw += a
		bw += b
		used++
		if w := DecideSet(bo, aw, bw); w != "" {
			return aw, bw, w, false, used
		}
	}
	return aw, bw, "", SetTie(bo, aw, bw), used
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
	Forfeit        bool   // decided by forfeit/deadline, not by play
	NotNeeded      bool   // a bracket reset that wasn't played
	SessionID      int64  // the latest session attached to the set (informational)
	DecidedBy      string // "play", "bye", "forfeit", "mod:<id>", "deadline"
	ReadyA, ReadyB bool

	// Bookkeeping for the Discord side (tournament_bot.go); the pure functions ignore these.
	PlayableAt, Deadline   time.Time
	Flagged                bool // deadline passed with no clear forfeit: sent to the mods once
	MsgChannel, MsgID      string
	RemindHalf, RemindHour bool   // deadline reminders shown (half the time left, 1 h left)
	MsgHash                string // what the pairing post shows now (edit only when it changes)
	TieFlagged             bool   // an exact tie was flagged to the mods
	NoShowFlagged          bool   // nobody pressed Ready in the no-show time: flagged to the mods once
	MoreTime               int    // batch 59 (M43): hours a mod added; the no-show rule is off for the set then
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
	// even rounds bring in the losers of the next WB round in the order that avoids early rematches (dropOrder).
	var lbPrev []int
	lbRound := 0
	if k >= 2 {
		// pool: the WB matches whose losers can reach an LB match (byes of WB round 1 bring nobody).
		pool := map[int][]int{}
		for j, w := range wb[1] {
			if order[2*j] <= n && order[2*j+1] <= n {
				pool[w] = []int{w}
			}
		}
		lbRound = 1
		for j := 0; j < len(wb[1])/2; j++ {
			key := add(BracketLosers, lbRound, Source{Kind: "lose", Match: wb[1][2*j]}, Source{Kind: "lose", Match: wb[1][2*j+1]})
			pool[key] = append(append([]int(nil), pool[wb[1][2*j]]...), pool[wb[1][2*j+1]]...)
			lbPrev = append(lbPrev, key)
		}
		for m := 1; m <= k-1; m++ {
			// Even round: LB survivors vs losers of WB round m+1.
			lbRound++
			drop := wb[m+1]
			perm := dropOrder(ms, lbPrev, drop, pool)
			var cur []int
			for j := range lbPrev {
				key := add(BracketLosers, lbRound, Source{Kind: "win", Match: lbPrev[j]}, Source{Kind: "lose", Match: drop[perm[j]]})
				pool[key] = append(append([]int(nil), pool[lbPrev[j]]...), drop[perm[j]])
				cur = append(cur, key)
			}
			lbPrev = cur
			if m == k-1 {
				break
			}
			// Odd round: pair the survivors.
			lbRound++
			cur = nil
			for j := 0; j < len(lbPrev)/2; j++ {
				key := add(BracketLosers, lbRound, Source{Kind: "win", Match: lbPrev[2*j]}, Source{Kind: "win", Match: lbPrev[2*j+1]})
				pool[key] = append(append([]int(nil), pool[lbPrev[2*j]]...), pool[lbPrev[2*j+1]]...)
				cur = append(cur, key)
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

// wbBelow: whether winners-bracket match x feeds match y (directly or through later rounds): the loser of y may be
// the player who won x, so the losers of x and y may have met.
func wbBelow(ms []*TMatch, x, y int) bool {
	for _, src := range []Source{ms[y].SrcA, ms[y].SrcB} {
		if src.Kind == "win" && (src.Match == x || wbBelow(ms, x, src.Match)) {
			return true
		}
	}
	return false
}

// lbConflict: whether a player from LB pool a may already have met one from pool b in the winners bracket.
func lbConflict(ms []*TMatch, a, b []int) bool {
	for _, x := range a {
		for _, y := range b {
			if wbBelow(ms, x, y) || wbBelow(ms, y, x) {
				return true
			}
		}
	}
	return false
}

// dropOrder: which loser of the WB round (drop) meets each LB survivor (lbPrev[j] meets drop[perm[j]]). The
// candidates are j XOR mask (reverse = mask len-1, the classic order, tried first; swapped halves, quarters, ...);
// the one with the fewest possible rematches in this round, then in the next LB round (survivors paired 2j, 2j+1),
// wins. Deterministic. The old fixed reverse order allowed rematches in LB round 4 of 32+ player brackets that a
// half swap avoids.
func dropOrder(ms []*TMatch, lbPrev, drop []int, pool map[int][]int) []int {
	n := len(lbPrev)
	best, bestNow, bestNext := []int(nil), 0, 0
	masks := []int{n - 1}
	for mask := 0; mask < n-1; mask++ {
		masks = append(masks, mask)
	}
	for _, mask := range masks {
		perm := make([]int, n)
		now, next := 0, 0
		merged := make([][]int, n)
		for j := range perm {
			perm[j] = j ^ mask
			if lbConflict(ms, pool[lbPrev[j]], []int{drop[perm[j]]}) {
				now++
			}
			merged[j] = append(append([]int(nil), pool[lbPrev[j]]...), drop[perm[j]])
		}
		for j := 0; j+1 < n; j += 2 {
			if lbConflict(ms, merged[j], merged[j+1]) {
				next++
			}
		}
		if best == nil || now < bestNow || (now == bestNow && next < bestNext) {
			best, bestNow, bestNext = perm, now, next
		}
	}
	return best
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
	Seed      int // place in the list of players (seed order): settles a full tie
	Byes      int
	Opponents []string
	// Round robin only (RoundRobinStandings).
	GameDiff   int // battle wins minus losses over decided sets
	HeadToHead int // set wins against the players with the same points
}

// SwissStandings: every player's points, Buchholz and opponents from the decided matches. Sorted: points, Buchholz,
// rating, seed.
func SwissStandings(players []string, rating map[string]float64, ms []*TMatch) []Standing {
	st := map[string]*Standing{}
	for k, p := range players {
		st[p] = &Standing{ID: p, Rating: rating[p], Seed: k + 1}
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
		if a.Seed != b.Seed {
			return a.Seed < b.Seed
		}
		return a.ID < b.ID
	})
	return out
}

// SwissChampion (Swiss and round robin): the best-placed player who didn't drop (a player who dropped out can still
// top the table on points and Buchholz); the top line when everyone dropped, "" without standings.
func SwissChampion(st []Standing, dropped map[string]bool) string {
	for _, s := range st {
		if !dropped[s.ID] {
			return s.ID
		}
	}
	if len(st) > 0 {
		return st[0].ID
	}
	return ""
}

// ForfeitDropped: dropped players lose their open (playable) Swiss sets by forfeit; when both dropped, A takes it
// (the round still completes).
func ForfeitDropped(ms []*TMatch, dropped map[string]bool) {
	for _, m := range ms {
		if m.State == TMPlayable && (dropped[m.A] || dropped[m.B]) {
			w, l := m.A, m.B
			if dropped[m.A] && !dropped[m.B] {
				w, l = m.B, m.A
			}
			m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, w, l, true, "forfeit"
		}
	}
}

// SwissPair: the pairings of the next round for the active (not dropped) players, ordered by score, rating, then seed. No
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
		if pool[i].Seed != pool[j].Seed {
			return pool[i].Seed < pool[j].Seed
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
	budget := swissPairBudget
	if res, ok := pairRec(ids, met, &budget); ok {
		return append(res, pairs...)
	}
	// No rematch-free pairing found within the budget (or none exists): pair greedily, avoiding rematches where the
	// next players allow it. Never slow, never hangs.
	return append(greedyPair(ids, met), pairs...)
}

// swissPairBudget bounds the backtracking (calls of pairRec) for one round.
const swissPairBudget = 20000

// pairRec pairs ids[0] with the highest-ranked opponent it hasn't met, recursively. It gives up (false) when the
// budget runs out.
func pairRec(ids []string, met map[string]bool, budget *int) ([][2]string, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	if *budget <= 0 {
		return nil, false
	}
	*budget--
	first := ids[0]
	for j := 1; j < len(ids); j++ {
		if met[pairKey(first, ids[j])] {
			continue
		}
		rest := make([]string, 0, len(ids)-2)
		rest = append(rest, ids[1:j]...)
		rest = append(rest, ids[j+1:]...)
		if sub, ok := pairRec(rest, met, budget); ok {
			return append([][2]string{{first, ids[j]}}, sub...), true
		}
		if *budget <= 0 {
			return nil, false
		}
	}
	return nil, false
}

// greedyPair: each remaining top player with the next one they haven't met, else the next one (a rematch).
func greedyPair(ids []string, met map[string]bool) [][2]string {
	rest := append([]string(nil), ids...)
	var out [][2]string
	for len(rest) >= 2 {
		first, pick := rest[0], 1
		for j := 1; j < len(rest); j++ {
			if !met[pairKey(first, rest[j])] {
				pick = j
				break
			}
		}
		out = append(out, [2]string{first, rest[pick]})
		rest = append(append([]string(nil), rest[1:pick]...), rest[pick+1:]...)
	}
	return out
}

// ---------------------------------------------------------------- result changes of decided sets

// Dependents: the keys of the matches fed (win/lose) by match key (double elimination).
func Dependents(ms []*TMatch, key int) []int {
	var out []int
	for _, m := range ms {
		for _, src := range []Source{m.SrcA, m.SrcB} {
			if (src.Kind == "win" || src.Kind == "lose") && src.Match == key {
				out = append(out, m.Key)
				break
			}
		}
	}
	return out
}

// autoDecided: decided without anyone playing (a bye, an unneeded reset, or a forfeit because a player dropped):
// it is simply re-resolved (ResolveDoubleElim decides a dropped player's set again). A forfeit by deadline or no-show
// is a decision of its own and blocks like a played set.
func autoDecided(m *TMatch) bool {
	return m.State == TMDone && (m.DecidedBy == "bye" || m.DecidedBy == "not_needed" || m.NotNeeded || m.DecidedBy == "forfeit")
}

// CanRollback: whether set key's result can change without undoing a set that was already played. hasSessions(k)
// reports battle sessions attached to set k. Double elimination: every set downstream (through byes) must be
// undecided and without sessions. Swiss: only sets of the newest round (no later round paired yet). Round robin:
// always. blockers are the keys that prevent it.
func CanRollback(ms []*TMatch, key int, swiss bool, hasSessions func(int) bool) (ok bool, blockers []int) {
	if ms[key].Bracket == BracketRoundRobin {
		return true, nil // the schedule never depends on results
	}
	if swiss {
		round := ms[key].Round
		for _, m := range ms {
			if m.Bracket == BracketSwiss && m.Round > round {
				blockers = append(blockers, m.Key)
			}
		}
		return len(blockers) == 0, blockers
	}
	seen := map[int]bool{}
	queue := Dependents(ms, key)
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if seen[k] {
			continue
		}
		seen[k] = true
		d := ms[k]
		switch {
		case hasSessions != nil && hasSessions(k):
			blockers = append(blockers, k)
		case autoDecided(d):
			queue = append(queue, Dependents(ms, k)...)
		case d.State == TMDone:
			blockers = append(blockers, k)
		}
	}
	return len(blockers) == 0, blockers
}

// RollbackHelp: why set key's result can't change now (CanRollback refused) and what a mod can do. Cancelling a match
// opens a set decided by play again; nothing opens one decided by a mod, a no-show or the deadline.
func RollbackHelp(ms []*TMatch, key int, swiss bool, hasSessions func(int) bool) string {
	if swiss {
		return "The next round is already posted, so this set's result can't change any more."
	}
	var played, fixed []int
	seen := map[int]bool{}
	for queue := Dependents(ms, key); len(queue) > 0; queue = queue[1:] {
		k := queue[0]
		if seen[k] {
			continue
		}
		seen[k] = true
		queue = append(queue, Dependents(ms, k)...)
		switch d := ms[k]; {
		case d.State == TMDone && d.DecidedBy != "play" && !autoDecided(d):
			fixed = append(fixed, k)
		case d.State == TMDone && !autoDecided(d) || hasSessions != nil && hasSessions(k):
			played = append(played, k)
		}
	}
	if len(fixed) > 0 {
		return "A later set (" + keyList(fixed) + ") was decided by a mod or because time ran out, so this set's result can't change any more."
	}
	return "Later sets were already played: " + keyList(played) + ". Cancel their matches first, the newest first (`/mod match cancel`), then use `/mod tournament set-result` for this set."
}

// PostRef is a pairing post that no longer matches its set.
type PostRef struct{ Channel, ID string }

// Rollback resets every set downstream of key (double elimination; CanRollback must have said ok) so the bracket
// re-resolves from key's new result. It returns the pairing posts of the reset sets (the caller marks them changed;
// new posts are made for the new pairings).
func Rollback(ms []*TMatch, key int) []PostRef {
	var refs []PostRef
	seen := map[int]bool{}
	queue := Dependents(ms, key)
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if seen[k] {
			continue
		}
		seen[k] = true
		d := ms[k]
		if d.MsgID != "" {
			refs = append(refs, PostRef{Channel: d.MsgChannel, ID: d.MsgID})
		}
		wasAuto := autoDecided(d)
		*d = TMatch{Key: d.Key, Bracket: d.Bracket, Round: d.Round, SrcA: d.SrcA, SrcB: d.SrcB, State: TMWaiting}
		if wasAuto {
			queue = append(queue, Dependents(ms, k)...)
		}
	}
	return refs
}

// Reopen makes a decided set playable again (its result was voided). Batch 36 (red team): as a set that just became
// playable: playable from now, a fresh deadline (roundHours, 0 = none), no Ready yet, no reminders or flags shown,
// so the next tick doesn't forfeit it on the old deadline or the old Ready presses.
func Reopen(m *TMatch, now time.Time, roundHours int) {
	m.State, m.Winner, m.Loser, m.DecidedBy, m.Forfeit = TMPlayable, "", "", "", false
	m.AWins, m.BWins = 0, 0
	m.TieFlagged = false
	m.PlayableAt, m.Deadline = now, time.Time{}
	if roundHours > 0 {
		m.Deadline = now.Add(time.Duration(roundHours) * time.Hour)
	}
	m.ReadyA, m.ReadyB = false, false
	m.Flagged, m.NoShowFlagged, m.RemindHalf, m.RemindHour = false, false, false, false
}

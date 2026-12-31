package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"
)

// The bracket follows from the results (batch 198, owner: mods may edit and undo everything in a tournament at any time).
// Pure logic, no I/O. Every change of a tournament is an operation on its state (TState); Settle then works the rest out
// again, so there is nothing a later set could "block":
//
//   - Double elimination: every set takes its players from the sets before it. A set whose two players stay the same keeps
//     its result. A set that gets other players is opened again; its old result goes to its history and comes back by
//     itself when a later correction gives it the same two players again.
//   - Swiss: sets that were played stay, whatever changes before them (they were played by the right players); the points
//     and the champion follow. The newest round is paired again (or taken back, when an earlier set is open again) while
//     nothing in it was played.
//   - Round robin: the schedule doesn't depend on results, only the points do. A round that was opened too early is taken back
//     like in Swiss.
//
// A change is planned on a copy first (PlanChange), so a mod sees what else changes before saying Yes (PlanLines).

// PastResult is a result a set had: in its history (with other players than now) and in the mod log.
type PastResult struct {
	A, B, Winner        string
	AWins, BWins        int
	DecidedBy           string
	Forfeit             bool      `json:",omitempty"`
	SessionID           int64     `json:",omitempty"`
	PlayableAt          time.Time // a restored set keeps the time it opened
	CountsFrom          time.Time
	MsgChannel, MsgID   string `json:",omitempty"`
	ReadyA, ReadyB      bool   `json:",omitempty"`
	MoreTime            int    `json:",omitempty"`
	TieFlagged, Flagged bool   `json:",omitempty"`
	Bo                  int    `json:",omitempty"` // as TMatch.Bo
}

// pastOf: m's result now (Winner "" = open).
func pastOf(m *TMatch) PastResult {
	p := PastResult{A: m.A, B: m.B, AWins: m.AWins, BWins: m.BWins, SessionID: m.SessionID, PlayableAt: m.PlayableAt, CountsFrom: m.CountsFrom,
		MsgChannel: m.MsgChannel, MsgID: m.MsgID, ReadyA: m.ReadyA, ReadyB: m.ReadyB, MoreTime: m.MoreTime, TieFlagged: m.TieFlagged, Flagged: m.Flagged, Bo: m.Bo}
	if m.State == TMDone {
		p.Winner, p.DecidedBy, p.Forfeit = m.Winner, m.DecidedBy, m.Forfeit
	}
	return p
}

// samePair: sets or results of the same two players, in either order.
func samePair(a, b, x, y string) bool { return a == x && b == y || a == y && b == x }

// put gives m the result p (of the same two players, in either order).
func (m *TMatch) put(p PastResult) {
	if m.A != p.A {
		p.A, p.B, p.AWins, p.BWins, p.ReadyA, p.ReadyB = p.B, p.A, p.BWins, p.AWins, p.ReadyB, p.ReadyA
	}
	m.AWins, m.BWins, m.SessionID, m.CountsFrom = p.AWins, p.BWins, p.SessionID, p.CountsFrom
	m.TieFlagged, m.NotNeeded, m.Bo = p.TieFlagged, false, p.Bo
	m.Winner, m.Loser, m.DecidedBy, m.Forfeit = p.Winner, "", p.DecidedBy, p.Forfeit
	m.State = TMPlayable
	if p.Winner != "" {
		m.State, m.Loser = TMDone, m.A
		if p.Winner == m.A {
			m.Loser = m.B
		}
	}
}

// played: m was decided by a battle, a mod, a no-show or the deadline: a result of its own, which only a change of its
// players takes away. Byes, unneeded sets and the forfeits of players who left follow from the bracket.
func (m *TMatch) played() bool { return m.State == TMDone && !autoDecided(m) }

// clear makes m an empty set with the players a and b. Its result (or half a result, or since when its battles count) goes to its
// history.
func (m *TMatch) clear(a, b string) {
	if m.A != "" && m.B != "" && m.A != ByeID && m.B != ByeID && (m.played() || m.State == TMPlayable && (m.AWins+m.BWins > 0 || !m.CountsFrom.IsZero())) {
		var keep []PastResult
		for _, p := range m.History {
			if !samePair(p.A, p.B, m.A, m.B) {
				keep = append(keep, p)
			}
		}
		m.History = append(keep, pastOf(m))
	}
	*m = TMatch{Key: m.Key, Bracket: m.Bracket, Round: m.Round, SrcA: m.SrcA, SrcB: m.SrcB, State: TMWaiting, A: a, B: b, History: m.History}
}

// putBack: m's old result with its players of now, if it has one.
func (m *TMatch) putBack() {
	for k, p := range m.History {
		if samePair(p.A, p.B, m.A, m.B) {
			m.put(p)
			m.MoreTime, m.PlayableAt, m.MsgChannel, m.MsgID = p.MoreTime, p.PlayableAt, p.MsgChannel, p.MsgID // MsgHash is empty: the old post is edited
			if p.Winner == "" {                                                                               // still to be played: its time starts again
				m.PlayableAt = time.Time{}
			}
			m.History = append(append([]PastResult(nil), m.History[:k]...), m.History[k+1:]...)
			return
		}
	}
}

// open makes m playable, as a set that has just got its players (its times start again); nothing when it is open already.
func (m *TMatch) open() {
	if m.State == TMPlayable {
		return
	}
	m.State, m.Winner, m.Loser, m.DecidedBy, m.Forfeit, m.NotNeeded = TMPlayable, "", "", "", false, false
	m.PlayableAt, m.Deadline, m.ReadyA, m.ReadyB = time.Time{}, time.Time{}, false, false
	m.Flagged, m.NoShowFlagged, m.RemindHalf, m.RemindHour = false, false, false, false
}

// swap: the same two players the other way round.
func (m *TMatch) swap() {
	m.A, m.B, m.AWins, m.BWins, m.ReadyA, m.ReadyB = m.B, m.A, m.BWins, m.AWins, m.ReadyB, m.ReadyA
}

// auto decides m without a battle.
func (m *TMatch) auto(w, l, by string) {
	m.State, m.Winner, m.Loser, m.DecidedBy, m.Forfeit, m.NotNeeded = TMDone, w, l, by, by == "forfeit", by == "not_needed"
}

// forfeited decides m when one of its players is out (both: A takes it, so that the bracket goes on).
func (m *TMatch) forfeited(dropped map[string]bool) bool {
	if !dropped[m.A] && !dropped[m.B] {
		return false
	}
	if dropped[m.A] && !dropped[m.B] {
		m.auto(m.B, m.A, "forfeit")
	} else {
		m.auto(m.A, m.B, "forfeit")
	}
	return true
}

// setOrder: the keys so that each set comes after the sets that feed it (a late entry's sets are at the end of ms, but feed
// an early one).
func setOrder(ms []*TMatch) []int {
	out, seen := make([]int, 0, len(ms)), make([]bool, len(ms))
	var visit func(k int)
	visit = func(k int) {
		if seen[k] {
			return
		}
		seen[k] = true
		for _, src := range []Source{ms[k].SrcA, ms[k].SrcB} {
			if (src.Kind == "win" || src.Kind == "lose") && src.Match >= 0 && src.Match < len(ms) {
				visit(src.Match)
			}
		}
		out = append(out, k)
	}
	for k := range ms {
		visit(k)
	}
	return out
}

// settleDE works a double elimination out from its results. restore: a set that gets two players it had before takes
// their old result back (after a correction; never while the bracket is simply played on). oneFinal: the second grand final
// isn't played (TRules).
func settleDE(ms []*TMatch, seeds []string, dropped map[string]bool, restore, oneFinal bool) {
	for _, k := range setOrder(ms) {
		m := ms[k]
		a, b := slot(ms, m.SrcA, seeds), slot(ms, m.SrcB, seeds)
		if m.Bracket == BracketReset && a != "" && b != "" {
			// Played only when the player from the losers bracket (B of the grand final) won it.
			if gf := ms[m.SrcA.Match]; gf.Winner == gf.A || gf.B == ByeID || oneFinal {
				m.clear("", "") // no players: when it is needed again it takes its old result back like any set
				m.auto(gf.Winner, gf.Loser, "not_needed")
				continue
			}
		}
		switch {
		case a == "" || b == "":
			if m.A != a || m.B != b || m.State != TMWaiting {
				m.clear(a, b)
			}
			continue
		case !samePair(m.A, m.B, a, b):
			m.clear(a, b)
			if restore {
				m.putBack()
			}
		case m.A != a:
			m.swap()
		}
		switch {
		case m.played():
		case a == ByeID || b == ByeID:
			w, l := a, b
			if a == ByeID {
				w, l = b, a
			}
			m.auto(w, l, "bye")
			m.NotNeeded = m.SrcA.Extra || m.SrcB.Extra // a late entry was taken back: nothing to show
		case m.forfeited(dropped):
		default:
			m.open()
		}
	}
}

// AddSecondFinal: every double elimination has a second grand final (owner 2026-12-31); one that started without it gets it.
func AddSecondFinal(ms []*TMatch) []*TMatch {
	gf := -1
	for _, m := range ms {
		switch m.Bracket {
		case BracketFinal:
			gf = m.Key
		case BracketReset:
			return ms
		}
	}
	if gf < 0 {
		return ms
	}
	return append(ms, &TMatch{Key: len(ms), Bracket: BracketReset, Round: 1, SrcA: Source{Kind: "win", Match: gf}, SrcB: Source{Kind: "lose", Match: gf}, State: TMWaiting})
}

// seedList: the players by seed ("" = a free place, a bye).
func seedList(ps []TPlayer) []string {
	var out []string
	for _, p := range ps {
		for len(out) < p.Seed {
			out = append(out, "")
		}
		if p.Seed > 0 {
			out[p.Seed-1] = p.ID
		}
	}
	return out
}

func droppedOf(ps []TPlayer) map[string]bool {
	out := map[string]bool{}
	for _, p := range ps {
		if p.Dropped {
			out[p.ID] = true
		}
	}
	return out
}

// StandingsOf: the table of a Swiss or round robin tournament (nil for a bracket).
func StandingsOf(t *Tournament, ps []TPlayer, ms []*TMatch) []Standing {
	ids := make([]string, 0, len(ps))
	rating := map[string]float64{}
	for _, p := range ps {
		ids = append(ids, p.ID)
		rating[p.ID] = p.Rating
	}
	switch t.Format {
	case FormatSwiss:
		return SwissStandings(ids, rating, ms, t.Rules.Ties)
	case FormatRoundRobin:
		return RoundRobinStandings(ids, rating, ms, t.Rules.Ties)
	}
	return nil
}

// roundTouched: something was played in round r of a Swiss or round robin (or is being played).
func roundTouched(ms []*TMatch, r int) bool {
	for _, m := range ms {
		if m.Round == r && !m.NotNeeded && (m.played() || m.SessionID != 0 || m.AWins+m.BWins > 0) {
			return true
		}
	}
	return false
}

// roundsOpen: a set of a round up to r isn't decided.
func roundsOpen(ms []*TMatch, r int) bool {
	for _, m := range ms {
		if m.Round <= r && m.State != TMDone {
			return true
		}
	}
	return false
}

// pairRound: Swiss round r paired from the results before it. Sets of that round that exist already are used again: a pair
// that stays keeps its set (and its post), the others get new players.
func pairRound(ms []*TMatch, ps []TPlayer, r int) []*TMatch {
	var before []*TMatch
	have := map[string]*TMatch{}
	var free []*TMatch
	for _, m := range ms {
		if m.Round < r {
			before = append(before, m)
		} else if m.Round == r {
			if m.A != "" && !m.NotNeeded {
				have[pairKey(m.A, m.B)] = m
			} else {
				free = append(free, m)
			}
		}
	}
	active := map[string]bool{}
	for _, p := range ps {
		active[p.ID] = !p.Dropped
	}
	pairs := SwissPair(StandingsOf(&Tournament{Format: FormatSwiss}, ps, before), active)
	var todo [][2]string
	for _, pr := range pairs {
		if key := pairKey(pr[0], pr[1]); have[key] != nil {
			delete(have, key)
		} else {
			todo = append(todo, pr)
		}
	}
	for _, m := range have {
		free = append(free, m)
	}
	sort.Slice(free, func(i, j int) bool { return free[i].Key < free[j].Key })
	for _, pr := range todo {
		var m *TMatch
		if len(free) > 0 {
			m, free = free[0], free[1:]
		} else {
			m = &TMatch{Key: len(ms), Bracket: BracketSwiss, Round: r}
			ms = append(ms, m)
		}
		m.clear(pr[0], pr[1])
		if pr[1] == ByeID {
			m.auto(pr[0], ByeID, "bye")
		} else {
			m.open()
		}
	}
	for _, m := range free {
		if !m.NotNeeded {
			m.clear("", "")
			m.auto("", "", "not_needed")
		}
	}
	return ms
}

func settleSwiss(t *Tournament, ps []TPlayer, ms []*TMatch, correct bool) []*TMatch {
	dropped := droppedOf(ps)
	if correct {
		for r := t.Round; r >= 1; r-- { // a player who is back plays the sets they lost by leaving, unless later rounds were played
			for _, m := range ms {
				if m.Round == r && m.State == TMDone && m.DecidedBy == "forfeit" && !dropped[m.A] && !dropped[m.B] {
					m.open()
				}
			}
			if roundTouched(ms, r) {
				break
			}
		}
	}
	ForfeitDropped(ms, dropped)
	for correct && t.Round >= 1 && !roundTouched(ms, t.Round) {
		if t.Round > 1 && roundsOpen(ms, t.Round-1) { // posted too early, as it turns out: taken back
			for _, m := range ms {
				if m.Round == t.Round {
					m.clear("", "")
				}
			}
			t.Round--
			continue
		}
		ms = pairRound(ms, ps, t.Round)
		break
	}
	for !roundsOpen(ms, t.Round) && t.Round < t.SwissRounds && activeCount(ps) >= 2 {
		t.Round++
		ms = pairRound(ms, ps, t.Round)
	}
	return ms
}

// Settle works tournament t (running) out from its players and results: who plays which set, the next round, and the champion
// ("" while it goes on). correct: something was changed by hand, so sets may get other players than they had.
func Settle(t *Tournament, ps []TPlayer, ms []*TMatch, correct bool) ([]*TMatch, string) {
	dropped := droppedOf(ps)
	switch t.Format {
	case FormatDoubleElim:
		settleDE(ms, seedList(ps), dropped, correct, t.Rules.OneFinal)
		c := DoubleElimChampion(ms)
		if c == ByeID {
			c = ""
		}
		return ms, c
	case FormatRoundRobin:
		if correct {
			for _, m := range ms {
				if m.State == TMDone && m.DecidedBy == "forfeit" && !dropped[m.A] && !dropped[m.B] {
					m.open()
				}
			}
			t.Round = max(1, min(t.Round, RoundRobinRounds(ms)))
			for t.Round > 1 && roundsOpen(ms, t.Round-1) && !roundTouched(ms, t.Round) { // opened too early, as it turns out
				for _, m := range ms {
					if m.Round == t.Round && m.State == TMPlayable {
						m.clear(m.A, m.B)
					}
				}
				t.Round--
			}
		}
		round, over := AdvanceRoundRobin(ms, t.Round, dropped, activeCount(ps))
		t.Round = round
		if !over {
			return ms, ""
		}
	default:
		ms = settleSwiss(t, ps, ms, correct)
		if roundsOpen(ms, t.Round) {
			return ms, ""
		}
	}
	return ms, SwissChampion(StandingsOf(t, ps, ms), dropped)
}

// ---------------------------------------------------------------- changes

// TState is a whole tournament. Champ is its champion as worked out by PlanChange ("" = it goes on).
type TState struct {
	T     Tournament
	Ps    []TPlayer
	Ms    []*TMatch
	Champ string
}

func (s TState) clone() TState {
	c := TState{T: s.T, Champ: s.Champ, Ps: append([]TPlayer(nil), s.Ps...), Ms: make([]*TMatch, len(s.Ms))}
	for k, m := range s.Ms {
		cp := *m
		cp.History = append([]PastResult(nil), m.History...)
		c.Ms[k] = &cp
	}
	return c
}

func (s *TState) player(id string) *TPlayer {
	for k := range s.Ps {
		if s.Ps[k].ID == id {
			return &s.Ps[k]
		}
	}
	return nil
}

// TOp changes a tournament (its copy); msg != "" = it can't, and why. A returned text never means "too late".
type TOp func(s *TState, now time.Time) (msg string)

// PlanChange: s as it is after op, everything worked out again. A finished tournament is opened again for it, and is
// finished at once when the change leaves nothing to play. s stays as it is.
func PlanChange(s TState, now time.Time, op TOp) (TState, string) {
	c := s.clone()
	if msg := op(&c, now); msg != "" {
		return s, msg
	}
	if c.T.State == TStateFinished {
		c.T.State, c.T.Champion, c.T.FinishedAt = TStateRunning, "", time.Time{}
	}
	if c.T.State == TStateRunning {
		c.Ms, c.Champ = Settle(&c.T, c.Ps, c.Ms, true)
	}
	return c, ""
}

// setAt: set key when its players are known, else why not.
func setAt(s *TState, key int) (*TMatch, string) {
	if key < 0 || key >= len(s.Ms) {
		return nil, fmt.Sprintf("There's no set %d.", key+1)
	}
	m := s.Ms[key]
	if m.NotNeeded || m.A == "" || m.B == "" || m.A == ByeID || m.B == ByeID {
		return nil, fmt.Sprintf("Set %d has no result to set: its players aren't known yet, or one has no opponent.", key+1)
	}
	return m, ""
}

// opResult: a mod's result for set key.
func opResult(key, aw, bw int, by string) TOp {
	return func(s *TState, _ time.Time) string {
		m, msg := setAt(s, key)
		if msg != "" {
			return msg
		}
		if bo := s.T.bo(m); !ValidSetScore(bo, aw, bw) {
			return fmt.Sprintf("That isn't a best of %d result: the winner needs exactly %d wins and the other player fewer.", bo, Need(bo))
		}
		m.NotNeeded = false
		SetResult(m, aw, bw, by)
		return ""
	}
}

// opPlayed: match id of set key has another result than before: the set is worked out from its matches again.
func opPlayed(key int, id int64, sessions []*Match) TOp {
	return func(s *TState, now time.Time) string {
		m, msg := setAt(s, key)
		if msg != "" {
			return msg
		}
		aw, bw, winner, tie, _ := RecomputeSet(s.T.bo(m), m.A, setSessions(m.A, m.B, m.CountsFrom, sessions))
		m.SessionID = id
		if winner != "" {
			SetResult(m, aw, bw, "play")
			return ""
		}
		if m.State == TMDone {
			Reopen(m, now, s.T.RoundHours)
		}
		m.AWins, m.BWins, m.TieFlagged = aw, bw, tie
		return ""
	}
}

// opReplay: set key is played again from the start; battles before now don't count for it.
func opReplay(key int) TOp {
	return func(s *TState, now time.Time) string {
		m, msg := setAt(s, key)
		if msg != "" {
			return msg
		}
		Reopen(m, now, s.T.RoundHours)
		m.SessionID, m.CountsFrom, m.Bo = 0, now, 0
		return ""
	}
}

// opPut: set key goes back to the result p; one that battles decide is counted from them again (ss: its matches), so a match
// that came in since isn't lost.
func opPut(key int, p PastResult, sessions []*Match) TOp {
	return func(s *TState, now time.Time) string {
		m, msg := setAt(s, key)
		if msg != "" {
			return msg
		}
		if !samePair(m.A, m.B, p.A, p.B) {
			return fmt.Sprintf("Set %d has other players now. Correct the earlier set first; the old result then comes back by itself.", key+1)
		}
		if p.Winner == "" {
			Reopen(m, now, s.T.RoundHours)
		}
		m.put(p)
		if p.DecidedBy == "" || p.DecidedBy == "play" {
			for _, x := range sessions {
				if _, counts := sessionResult(x); x.ID == p.SessionID && !counts && m.State == TMDone { // the match that decided it was cancelled since
					Reopen(m, now, s.T.RoundHours)
				}
			}
			m.count(s.T.bo(m), sessions, now, s.T.RoundHours)
		}
		return ""
	}
}

// opDrop: player is out: their open sets are lost.
func opDrop(player string) TOp {
	return func(s *TState, _ time.Time) string {
		p := s.player(player)
		switch {
		case p == nil:
			return mention(player) + " isn't in this tournament."
		case p.Dropped:
			return mention(player) + " is already out of this tournament."
		}
		p.Dropped = true
		return ""
	}
}

// opBack: a player who was out plays on. The sets they lost by leaving are open again.
func opBack(player string) TOp {
	return func(s *TState, _ time.Time) string {
		p := s.player(player)
		switch {
		case p == nil:
			return mention(player) + " isn't in this tournament."
		case !p.Dropped:
			return mention(player) + " is already in this tournament."
		}
		p.Dropped = false
		return ""
	}
}

// opAdd: a player joins after the start. Double elimination: a free place, or an extra set before somebody's first set
// (loser to the losers bracket), wherever the fewest results change. Round robin: the place that was free each round, or an
// extra round against everybody. Swiss: the next round that is paired.
func opAdd(p TPlayer) TOp {
	return func(s *TState, now time.Time) string {
		if s.player(p.ID) != nil {
			return mention(p.ID) + " is already in this tournament."
		}
		last := 0
		for _, x := range s.Ps {
			last = max(last, x.Seed)
		}
		p.Seed, p.Dropped = last+1, false
		if s.T.Format != FormatDoubleElim {
			s.Ps = append(s.Ps, p)
			if s.T.Format == FormatRoundRobin {
				s.addRoundRobin(p.ID)
			}
			return ""
		}
		best, lost := TState{}, -1
		try := func(c TState) {
			probe := c.clone()
			probe.Ms, _ = Settle(&probe.T, probe.Ps, probe.Ms, true)
			n := 0
			for k, m := range s.Ms {
				if m.played() && (!probe.Ms[k].played() || !samePair(m.A, m.B, probe.Ms[k].A, probe.Ms[k].B)) {
					n += 2
				} else if m.State == TMPlayable && (probe.Ms[k].State != TMPlayable || !samePair(m.A, m.B, probe.Ms[k].A, probe.Ms[k].B)) {
					n++ // an open set that gets other players
				}
			}
			if lost < 0 || n < lost {
				best, lost = c, n
			}
		}
		seeds := seedList(s.Ps)
		taken := func(n int) bool { return n >= 1 && n <= len(seeds) && seeds[n-1] != "" }
		var places []Source // from the lowest seed up, so a tie hits the lowest seed
		for _, m := range s.Ms {
			for _, src := range []Source{m.SrcA, m.SrcB} {
				if src.Kind == "seed" {
					places = append(places, src)
				}
			}
		}
		sort.SliceStable(places, func(i, j int) bool { return places[i].Seed > places[j].Seed })
		for _, src := range places {
			if !taken(src.Seed) {
				c := s.clone()
				q := p
				q.Seed = src.Seed
				c.Ps = append(c.Ps, q)
				try(c)
			}
		}
		if lost < 0 { // no free place
			for _, src := range places {
				last = max(last, src.Seed)
			}
			for _, src := range places {
				c := s.clone()
				q := p
				q.Seed = last + 1
				c.Ps = append(c.Ps, q)
				c.extraSet(src.Seed, q.Seed)
				try(c)
			}
		}
		if lost < 0 {
			return "The bracket can't be read, so nobody can be added."
		}
		*s = best
		return ""
	}
}

// extraSet: the player with seed old first plays the late entry with seed late: a set before old's first set. Its loser meets
// the loser of that set for the place in the losers bracket, so everybody still may lose once.
func (s *TState) extraSet(old, late int) {
	for _, m := range s.Ms {
		for _, src := range []*Source{&m.SrcA, &m.SrcB} {
			if src.Kind != "seed" || src.Seed != old {
				continue
			}
			w := &TMatch{Key: len(s.Ms), Bracket: BracketWinners, Round: m.Round, SrcA: Source{Kind: "seed", Seed: old}, SrcB: Source{Kind: "seed", Seed: late, Extra: true}, State: TMWaiting}
			l := &TMatch{Key: len(s.Ms) + 1, Bracket: BracketLosers, Round: 1, SrcA: Source{Kind: "lose", Match: m.Key}, SrcB: Source{Kind: "lose", Match: w.Key, Extra: true}, State: TMWaiting}
			*src = Source{Kind: "win", Match: w.Key}
			for _, x := range s.Ms {
				for _, in := range []*Source{&x.SrcA, &x.SrcB} {
					if in.Kind == "lose" && in.Match == m.Key && x.Bracket != BracketReset {
						*in = Source{Kind: "win", Match: l.Key, Extra: in.Extra}
					}
				}
			}
			s.Ms = append(s.Ms, w, l)
			return
		}
	}
}

// addRoundRobin: id plays everybody who is still in once: in the places that are free, the rest in an extra round.
func (s *TState) addRoundRobin(id string) {
	need := map[string]bool{}
	for _, p := range s.Ps {
		need[p.ID] = p.ID != id && !p.Dropped
	}
	for _, extra := range []bool{false, true} { // the places of an extra round (somebody who was taken off again) last
		for _, m := range s.Ms {
			if m.B == ByeID && m.SrcB.Extra == extra && need[m.A] {
				need[m.A] = false
				m.clear(m.A, id)
				if m.Round <= s.T.Round {
					m.open()
				}
			}
		}
	}
	r := RoundRobinRounds(s.Ms) + 1
	for _, p := range s.Ps {
		if need[p.ID] {
			s.Ms = append(s.Ms, &TMatch{Key: len(s.Ms), Bracket: BracketRoundRobin, Round: r, A: p.ID, B: id, SrcB: Source{Extra: true}, State: TMWaiting})
		}
	}
}

// opUnadd: a player who was added after the start goes again: off the list when they haven't played, else out like anybody else.
func opUnadd(player string) TOp {
	return func(s *TState, now time.Time) string {
		if s.player(player) == nil {
			return mention(player) + " isn't in this tournament."
		}
		for _, m := range s.Ms {
			if (m.A == player || m.B == player) && !m.NotNeeded && (m.played() || m.SessionID != 0 || m.AWins+m.BWins > 0 ||
				m.Bracket == BracketSwiss && (m.Round < s.T.Round || roundTouched(s.Ms, m.Round))) {
				if s.player(player).Dropped {
					return ""
				}
				return opDrop(player)(s, now)
			}
		}
		for _, m := range s.Ms {
			if m.Bracket == BracketRoundRobin && (m.A == player || m.B == player) {
				other := m.A
				if other == player {
					other = m.B
				}
				m.clear(other, ByeID)
				m.auto(other, ByeID, "bye")
				m.NotNeeded = m.SrcB.Extra
			}
		}
		for k := range s.Ps {
			if s.Ps[k].ID == player {
				s.Ps = append(s.Ps[:k:k], s.Ps[k+1:]...)
				break
			}
		}
		return ""
	}
}

// opSwapSeeds: two players change places in the bracket.
func opSwapSeeds(a, b string) TOp {
	return func(s *TState, _ time.Time) string {
		x, y := s.player(a), s.player(b)
		if x == nil || y == nil || a == b {
			return "Pick two players of this tournament."
		}
		x.Seed, y.Seed = y.Seed, x.Seed
		sort.SliceStable(s.Ps, func(i, j int) bool { return s.Ps[i].Seed < s.Ps[j].Seed })
		return ""
	}
}

// opConf: other settings after the start (the format and the sign-up times stay). A new number of battles counts for the sets
// that are open, new hours start now, and a new Ready time is for the sets that open from now on. A second grand final that was
// played goes when there shall be only one, and comes back with it; another order for equal points can change the champion.
func opConf(c TConfSnap, sessions map[int][]*Match) TOp {
	return func(s *TState, now time.Time) string {
		was := s.T
		c.Format, c.Deadline, c.CheckIn, c.Seeding = s.T.Format, s.T.SignupDeadline, s.T.CheckInMinutes, s.T.Seeding
		c.Rules.AutoStart, c.Rules.MaxPlayers = s.T.Rules.AutoStart, s.T.Rules.MaxPlayers
		c.apply(&s.T)
		if s.T.Format == FormatSwiss {
			if s.T.SwissRounds == 0 {
				s.T.SwissRounds = SwissRounds(len(s.Ps))
			}
			s.T.SwissRounds = max(s.T.SwissRounds, s.T.Round) // rounds that were posted stay
		}
		for _, m := range s.Ms {
			if bo := was.ruleBo(m); bo != s.T.ruleBo(m) { // what is decided stays, also when one of its matches is looked at again
				if m.played() && m.Bo == 0 {
					m.Bo = bo
				}
				for k, p := range m.History {
					if p.Winner != "" && p.Bo == 0 {
						m.History[k].Bo = bo
					}
				}
			}
			if m.State != TMPlayable {
				continue
			}
			if s.T.RoundHours != was.RoundHours {
				m.Deadline, m.Flagged, m.RemindHalf, m.RemindHour = time.Time{}, false, false, false
				if s.T.RoundHours > 0 {
					m.Deadline = now.Add(time.Duration(s.T.RoundHours) * time.Hour)
				}
			}
			if n := s.T.NoShowMinutes; n != was.NoShowMinutes {
				switch {
				case m.MoreTime == 0:
					m.MoreTime = -was.NoShowMinutes - 1 // off, and which one it had
				case m.MoreTime == -n-1 && (n == 0 || now.Before(NoShowAt(m, n))): // the same again
					m.MoreTime = 0
				}
			}
			if was.ruleBo(m) != s.T.ruleBo(m) {
				m.Bo = 0
				m.count(s.T.bo(m), sessions[m.Key], now, s.T.RoundHours)
			}
		}
		return ""
	}
}

// sessionResult: the score of a match that counts for its set now (not one that didn't finish).
func sessionResult(m *Match) (Score, bool) {
	out := m.Report.Outcome
	if m.Report.State != StateFinal {
		if !m.Report.Contested() { // batch 177: it counts until a mod decides
			return Score{}, false
		}
		out = m.Report.ClaimA
	}
	return ParseClaim(out)
}

// setSessions: the matches that count for a set of a and b: theirs (the set may have had other players), not from before it
// was opened to be played again.
func setSessions(a, b string, from time.Time, sessions []*Match) []SetSession {
	var out []SetSession
	for _, x := range sessions {
		if !samePair(x.A, x.B, a, b) || !from.IsZero() && x.StartedAt.Before(from) {
			continue
		}
		if sc, ok := sessionResult(x); ok {
			out = append(out, SetSession{ID: x.ID, A: x.A, Score: sc})
		}
	}
	return out
}

// count works open or battle-decided set m out from its matches; without one nothing changes.
func (m *TMatch) count(bo int, sessions []*Match, now time.Time, hours int) {
	ss := setSessions(m.A, m.B, m.CountsFrom, sessions)
	if len(ss) == 0 {
		return
	}
	aw, bw, winner, _, _ := RecomputeSet(bo, m.A, ss)
	switch {
	case winner != "":
		SetResult(m, aw, bw, "play")
		return
	case m.State == TMDone:
		Reopen(m, now, hours)
	}
	m.AWins, m.BWins = aw, bw
}

// ---------------------------------------------------------------- what a change does, in words

// setResultText: "Nate 2–1 Tyra", "Nate vs Tyra (forfeit)", "Nate vs Tyra" (open).
func setResultText(m *TMatch, name func(string) string) string {
	switch {
	case m.State != TMDone:
		s := name(m.A) + " vs " + name(m.B)
		if m.AWins+m.BWins > 0 {
			s += fmt.Sprintf(" (so far %d–%d)", m.AWins, m.BWins)
		}
		return s
	case m.Forfeit:
		return fmt.Sprintf("%s vs %s (%s won, not played)", name(m.A), name(m.B), name(m.Winner))
	}
	return fmt.Sprintf("%s %d–%d %s", name(m.A), m.AWins, m.BWins, name(m.B))
}

func sameResult(x, y *TMatch) bool {
	return x.played() == y.played() && x.Winner == y.Winner && x.Forfeit == y.Forfeit && samePair(x.A, x.B, y.A, y.B) &&
		(x.A == y.A && x.AWins == y.AWins && x.BWins == y.BWins || x.A == y.B && x.AWins == y.BWins && x.BWins == y.AWins)
}

// PlanLines: what a change of before into after does besides set key (-1 = no set was picked): sets that are opened again, old
// results that come back, a Swiss round that is paired again, the champion. Empty = nothing else changes.
func PlanLines(before, after TState, key int, name func(string) string) []string {
	var again, back, moved []string
	for k, m := range after.Ms {
		if k == key || k >= len(before.Ms) {
			continue
		}
		was := before.Ms[k]
		switch {
		case was.played() && !m.played():
			again = append(again, fmt.Sprintf("set %d (was %s)", k+1, setResultText(was, name)))
		case m.played() && !sameResult(was, m):
			back = append(back, fmt.Sprintf("set %d (%s)", k+1, setResultText(m, name)))
		case was.State == TMPlayable && !samePair(was.A, was.B, m.A, m.B):
			moved = append(moved, "set "+fmt.Sprint(k+1))
		case was.State == TMDone && was.DecidedBy == "forfeit" && m.State == TMPlayable:
			again = append(again, fmt.Sprintf("set %d (%s)", k+1, setResultText(m, name)))
		}
	}
	list := func(xs []string) string {
		if len(xs) > 6 {
			xs = append(append([]string(nil), xs[:6]...), fmt.Sprintf("%d more", len(xs)-6))
		}
		return strings.Join(xs, ", ")
	}
	var out []string
	if len(again) > 0 {
		out = append(out, "Open again: "+list(again)+".")
	}
	if len(back) > 0 {
		out = append(out, "Old results that count again: "+list(back)+".")
	}
	if after.T.Round < before.T.Round {
		out = append(out, fmt.Sprintf("Round %d is taken back until round %d is done.", before.T.Round, after.T.Round))
	} else if len(moved) > 0 {
		if after.T.Format == FormatSwiss {
			out = append(out, fmt.Sprintf("Round %d is paired again: other players in %s.", after.T.Round, list(moved)))
		} else {
			out = append(out, "Other players: "+list(moved)+".")
		}
	}
	was := before.T.Champion
	switch {
	case was != "" && after.Champ == "":
		out = append(out, "The tournament goes on: "+name(was)+" stays the champion until the last set is decided again.")
	case was != "" && after.Champ != was:
		out = append(out, "Champion: "+name(after.Champ)+" instead of "+name(was)+".")
	}
	return out
}

// planHash: a prompt's Yes carries it, so a mod never says Yes to something else than they read ("0" = nothing else changes).
func planHash(lines []string) string {
	if len(lines) == 0 {
		return "0"
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.Join(lines, "\n")))
	return fmt.Sprint(h.Sum32())
}

// changedPosts: the set posts of before that no longer belong to their set.
func changedPosts(before, after []*TMatch) []PostRef {
	var out []PostRef
	for k, m := range before {
		if m.MsgID != "" && (k >= len(after) || after[k].MsgID != m.MsgID) {
			out = append(out, PostRef{Channel: m.MsgChannel, ID: m.MsgID})
		}
	}
	return out
}

func historyJSON(h []PastResult) any {
	if len(h) == 0 {
		return nil
	}
	data, err := json.Marshal(h)
	if err != nil {
		return nil
	}
	return string(data)
}

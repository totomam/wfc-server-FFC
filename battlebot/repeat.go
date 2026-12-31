package battlebot

import (
	"math/rand"
	"slices"
	"sync"
	"time"

	"wwfc/ffcmatch"
)

// Batch 194 (owner): the bot does not field the same vivosaur against the same player more than two battles in a row
// (battle_bot_same_vivosaur_max). A vivosaur at the limit rests for one battle: the bot takes a team with three others, and picks its
// three from them. The lists are never saved: a restart forgets them. Where no team has three others, the fewest resting ones play.

const (
	restMemory  = 7 * 24 * time.Hour // a player who was away longer starts anew
	restPlayers = 5000               // the longest unseen go first
	restCost    = 10.0               // per resting vivosaur, in win probability: more than any three can make up for
)

type fieldedList struct {
	threes [][3]int // the newest last
	at     time.Time
}

var (
	fieldedMu sync.Mutex
	fielded   = map[uint32]*fieldedList{}
)

// Fielded keeps the three the bot brought into a battle with host.
func Fielded(host uint32, three [3]int) {
	if Seer(host) {
		return // batch 199: it rests nobody
	}
	n := ffcmatch.GetConfig().BattleBotSameMax()
	fieldedMu.Lock()
	defer fieldedMu.Unlock()
	now := Now()
	if n <= 0 {
		clear(fielded)
		return
	}
	f := fielded[host]
	if f == nil || now.Sub(f.at) > restMemory {
		f = &fieldedList{}
		fielded[host] = f
	}
	f.threes, f.at = append(f.threes, three), now
	if k := len(f.threes) - n; k > 0 {
		f.threes = slices.Clone(f.threes[k:])
	}
	if len(fielded) > restPlayers {
		oldest := host
		for h, g := range fielded {
			if g.at.Before(fielded[oldest].at) {
				oldest = h
			}
		}
		delete(fielded, oldest)
	}
}

// resting are the vivosaurs host has met in each of the last battle_bot_same_vivosaur_max battles.
func resting(host uint32) (rest []int) {
	if Seer(host) {
		return nil
	}
	n := ffcmatch.GetConfig().BattleBotSameMax()
	fieldedMu.Lock()
	defer fieldedMu.Unlock()
	f := fielded[host]
	if f == nil || n <= 0 || len(f.threes) < n || Now().Sub(f.at) > restMemory {
		return nil
	}
	last := f.threes[len(f.threes)-n:]
	for _, r := range last[0] {
		if !slices.ContainsFunc(last, func(t [3]int) bool { return !slices.Contains(t[:], r) }) {
			rest = append(rest, r)
		}
	}
	return rest
}

func restingIn(three [3]int, rest []int) (n int) {
	for _, r := range three {
		if slices.Contains(rest, r) {
			n++
		}
	}
	return n
}

// rested are the teams with the most vivosaurs to field that don't rest, three are enough. With nobody resting: all of them.
func rested(teams []Team, rest []int) []Team {
	if len(rest) == 0 {
		return teams
	}
	var out []Team
	most := 0
	for _, t := range teams {
		n := 3 - restingIn(t.Rows, rest)
		for _, e := range t.Bench {
			if !slices.Contains(rest, e.Row) {
				n++
			}
		}
		if n = min(n, 3); n > most {
			out, most = nil, n
		}
		if n == most {
			out = append(out, t)
		}
	}
	return out
}

// restThree changes the three t fields when some of them rest: the best three of its five without them (bestThree, against teams).
func restThree(t Team, teams []Team, rest []int) Team {
	if restingIn(t.Rows, rest) == 0 || len(t.Bench) != 2 {
		return t
	}
	m, err := LoadTrioModel(ffcmatch.GetConfig().BattleBotCounterPickPath())
	if err != nil {
		m = nil
	}
	var fives [][5]int
	for _, o := range teams {
		if len(o.Bench) == 2 && len(fives) < 25 { // the relay waits for this
			fives = append(fives, fiveOf(o))
		}
	}
	five := fiveOf(t)
	three := bestThree(m, five, fives, rest...)
	kaseki := [5]int{t.Kaseki[0], t.Kaseki[1], t.Kaseki[2], t.Bench[0].Kaseki, t.Bench[1].Kaseki}
	t.Bench = nil // not in place: the pool shares it
	n := 0
	for i, r := range five {
		if slices.Contains(three, r) && n < 3 {
			t.Rows[n], t.Kaseki[n] = r, kaseki[i]
			n++
		} else {
			t.Bench = append(t.Bench, Extra{Row: r, Kaseki: kaseki[i]})
		}
	}
	return t
}

// nextFor is nextTeam for a battle with host.
func nextFor(host uint32, teams []Team, rng *rand.Rand) Team {
	rest := resting(host)
	return restThree(nextTeam(rested(teams, rest), rng), teams, rest)
}

func fiveOf(t Team) [5]int {
	return [5]int{t.Rows[0], t.Rows[1], t.Rows[2], t.Bench[0].Row, t.Bench[1].Row}
}

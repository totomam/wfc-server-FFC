package battlebot

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"wwfc/ffcmatch"
)

// Batch 205 (owner, 2027-01-02): the bot brings a random team of its list every time, whoever it meets, and fields the three of it that do
// best against the opponent's five, in the formation that suits them. Players on the ladder's lower levels (below adaptFrom) meet a bot
// that does not look at their five: it fields its team's usual three in the plain formation.

const adaptFrom = 10

// Adapts reports whether the bot picks and places its three against five, which host has just shown.
func Adapts(host uint32, five [5]int) bool {
	level := levelOr0(host, TierOf(five[:]...))
	return level == 0 || level >= adaptFrom
}

// placement.json: how much better (log odds) a three does when a vivosaur starts alone in the attack zone ("front"), or alone in the
// support zone with the other two attacking ("back"). Learned from simulated battles with random placements (FFC-DECOMP
// docs/sessions/tree01/PLACEMENT.md).
//
//go:embed placement.json
var placementData []byte

var placement = func() (p struct{ Front, Back map[int]float64 }) {
	if err := json.Unmarshal(placementData, &p); err != nil {
		panic("battlebot/placement.json: " + err.Error())
	}
	return p
}()

// Place puts three in order for the best start: formation 0 has the first in the attack zone and two in support, formation 1 the first two in
// the attack zone. Vivosaurs it does not know count as average.
func Place(three [3]int) (order [3]int, formation int) {
	order = three
	best := math.Inf(-1)
	for i, r := range three {
		a, b := three[(i+1)%3], three[(i+2)%3]
		if i == 1 {
			a, b = b, a // the other two stay in their order
		}
		if v := placement.Front[r]; v > best+1e-9 {
			best, order, formation = v, [3]int{r, a, b}, 0
		}
		if v := placement.Back[r]; v > best+1e-9 {
			best, order, formation = v, [3]int{a, b, r}, 1
		}
	}
	return order, formation
}

// Front is t with the three that do best against five in front, placed (Battle with Anyone: there is no pick screen, both sides field
// the first three they show). five is in the order shown. ok = false: t stays as it is.
func Front(host uint32, t Team, extras [2]Extra, five [5]int) (Team, [2]Extra, string, bool) {
	if Seer(host) || !Adapts(host, five) || slices.Contains(five[:3], 0) {
		return t, extras, "", false
	}
	c := ffcmatch.GetConfig()
	m, err := LoadTrioModel(c.BattleBotCounterPickPath())
	if err != nil {
		return t, extras, "", false
	}
	mine := [5]int{t.Rows[0], t.Rows[1], t.Rows[2], extras[0].Row, extras[1].Row}
	kaseki := map[int]int{extras[0].Row: extras[0].Kaseki, extras[1].Row: extras[1].Kaseki}
	for i, r := range t.Rows {
		kaseki[r] = t.Kaseki[i]
	}
	theirs, rest := [3]int(five[:3]), resting(host)
	var three [3]int
	win, top := 0.0, math.Inf(-1)
	for _, a := range trios(mine) {
		p := m.Predict(a, theirs)
		if s := p - costOf(a, c.BattleBotAvoid) - restCost*float64(restingIn(a, rest)); s > top {
			three, win, top = a, p, s
		}
	}
	three, t.Formation = Place(three)
	t.Bench = nil // not in place: the pool shares it
	n := 0
	for _, r := range mine {
		if !slices.Contains(three[:], r) {
			extras[n] = Extra{Row: r, Kaseki: kaseki[r]}
			n++
		}
	}
	for i, r := range three {
		t.Rows[i], t.Kaseki[i] = r, kaseki[r]
	}
	t.Bench = []Extra{extras[0], extras[1]}
	t.Lobby = [5]int{three[0], three[1], three[2], extras[0].Row, extras[1].Row}
	return t, extras, fmt.Sprintf("best three %v, formation %d, vs %v: %.1f%%", three, t.Formation, theirs, 100*win), true
}

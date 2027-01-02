package battlebot

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"slices"

	"wwfc/ffcmatch"
)

// Batch 205 (owner, 2027-01-02): at every level the bot brings a random team of its list, whoever it meets. It then fields the three of it that
// do best against the opponent's five, the best starter in the attack zone. On the ladder's lower levels it does that only now and then
// (adaptPct), else it fields the team's usual three: that keeps the steps between the levels even.

// adaptFull is the first level that always does it.
const adaptFull = 10

// adaptPct is how often, in percent, the bot picks its three against the five it has just seen: 0 at level 1, 10 more a level, always from
// adaptFull on and for players who are not on the ladder (level 0).
func adaptPct(level int) int {
	if level == 0 || level >= adaptFull {
		return 100
	}
	return 10 * (level - 1)
}

// Adapts draws whether the bot picks its three in this battle against five, which host has just shown.
func Adapts(host uint32, five [5]int, rng *rand.Rand) bool {
	return rng.Intn(100) < adaptPct(levelOr0(host, TierOf(five[:]...)))
}

// placement.json: how much better (log odds) a three does when this vivosaur starts in the attack zone and the other two in support. Learned
// from 44,000 simulated battles with random placements (FFC-DECOMP docs/sessions/front223/README.md). Two in the attack zone did worse.
//
//go:embed placement.json
var placementData []byte

var placement = func() (p map[int]float64) {
	if err := json.Unmarshal(placementData, &p); err != nil {
		panic("battlebot/placement.json: " + err.Error())
	}
	return p
}()

// placeMargin: another starter has to be this much better than the first of three.
const placeMargin = 0.2

// Place puts the best starter of three first, when one is clearly better than the one that is. The others keep their order.
func Place(three [3]int) [3]int {
	best := 0
	for i, r := range three {
		if placement[r] > placement[three[best]] {
			best = i
		}
	}
	if placement[three[best]]-placement[three[0]] < placeMargin {
		return three
	}
	out, n := [3]int{three[best]}, 1
	for i, r := range three {
		if i != best {
			out[n] = r
			n++
		}
	}
	return out
}

// Front is t with the three that do best against five in front, placed (Battle with Anyone: there is no pick screen, both sides field
// the first three they show). five is in the order shown. ok = false: t stays as it is.
func Front(host uint32, t Team, extras [2]Extra, five [5]int, rng *rand.Rand) (Team, [2]Extra, string, bool) {
	if !Seer(host) && !Adapts(host, five, rng) || slices.Contains(five[:3], 0) {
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
	var inOrder [3]int
	n := 0
	for _, r := range mine { // the team's order, as in a friend battle's pick
		if slices.Contains(three[:], r) {
			inOrder[n] = r
			n++
		}
	}
	three, t.Formation = Place(inOrder), 0
	t.Bench = nil // not in place: the pool shares it
	n = 0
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
	return t, extras, fmt.Sprintf("best three %v vs %v: %.1f%%", three, theirs, 100*win), true
}

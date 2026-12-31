package main

import (
	"math"
	"strings"
	"testing"
	"time"
)

// Batch 48 (batch48.go): the "same person" list, gains-only scaling, badges, void-pair, and red-team farming
// scenarios (ideas review 8.1).

func TestBatch48SamePerson(t *testing.T) {
	r := DefaultRatingRules(nil)
	r.SamePerson = func(a, b string) bool { return pairKey(a, b) == pairKey("x", "y") }
	r.Allowed = func(a, b string) bool { return true } // the allow-list doesn't lift it
	m1 := r42(1, "x", "y", sc(1, 0, 0), t0, 900)
	m2 := r42(2, "x", "y", sc(1, 0, 0), t0.Add(time.Hour), 900)
	m2.SameOrigin = true
	shown := r42(3, "y", "x", sc(1, 0, 0), t0.Add(2*time.Hour), 900)
	shown.Frozen, shown.FrozenRated = true, true // already shown as rated: stays
	other := r42(4, "x", "z", sc(1, 0, 0), t0.Add(3*time.Hour), 900)
	ps, ds := ReplayRules([]RatedInput{m1, m2, shown, other}, r)
	for _, id := range []int64{1, 2} {
		if ds[id].Rated || ds[id].CapKind != CapSamePerson {
			t.Fatalf("%d: %+v", id, ds[id])
		}
	}
	if !ds[3].Rated || !ds[4].Rated {
		t.Fatal(ds[3], ds[4])
	}
	// Unrated sessions don't make them each other's qualifying opponent (only the frozen one does).
	if ps["x"].Opponents != 2 {
		t.Fatal(ps["x"].Opponents)
	}
	if r.allowed("x", "y") || !r.allowed("x", "z") {
		t.Fatal("same person must beat the allow-list")
	}
	if strings.Contains(CapText(CapSamePerson)+SamePersonNote(), "one player") ||
		!strings.Contains(SamePersonNote(), "Won't be rated") {
		t.Fatal(CapText(CapSamePerson))
	}
}

func TestBatch48Badges(t *testing.T) {
	start := time.Date(2027, 1, 1, 11, 0, 0, 0, time.UTC)
	rules := DefaultRatingRules(nil)
	rules.Allowed = func(a, b string) bool { return pairKey(a, b) == pairKey("sib1", "sib2") }
	// An unallowed same-origin match: no badge at all. An allowed one: badges as usual.
	alt := achM(1, "main", "alt", 1, 0, start, false, 0, 0)
	alt.SameOrigin = true
	sib := achM(2, "sib1", "sib2", 1, 0, start, true, 1016, 984)
	sib.SameOrigin = true
	// An unrated (capped) win: first match yes, streak no.
	var ms []*Match
	ms = append(ms, alt, sib)
	for k := 0; k < 5; k++ {
		ms = append(ms, achM(int64(10+k), "w", "l"+string(rune('a'+k)), 1, 0, start.Add(time.Duration(k+1)*time.Hour), k != 2, 1000, 1000))
	}
	e := ComputeAchievements(AchInputs{Finals: ms, Rules: &rules})
	if len(e["main"]) != 0 || len(e["alt"]) != 0 {
		t.Fatal("same-origin badges", e["main"])
	}
	if _, ok := e["sib1"][BadgeFirstMatch]; !ok {
		t.Fatal("allowed pair: no badge")
	}
	if _, ok := e["w"][BadgeFirstMatch]; !ok {
		t.Fatal("first match")
	}
	if _, ok := e["w"][BadgeStreak5]; ok {
		t.Fatal("an unrated win counted for the streak")
	}
	// The unrated win neither builds nor breaks it: a 5th rated win completes it.
	ms = append(ms, achM(20, "w", "lz", 1, 0, start.Add(9*time.Hour), true, 1000, 1000))
	if _, ok := ComputeAchievements(AchInputs{Finals: ms, Rules: &rules})["w"][BadgeStreak5]; !ok {
		t.Fatal("streak over an unrated win")
	}
	// Same person: no badge.
	rules.SamePerson = func(a, b string) bool { return pairKey(a, b) == pairKey("sib1", "sib2") }
	if _, ok := ComputeAchievements(AchInputs{Finals: ms, Rules: &rules})["sib1"][BadgeFirstMatch]; ok {
		t.Fatal("same person badge")
	}
}

func TestBatch48VoidPairParts(t *testing.T) {
	a, b := "111111111111111111", "222222222222222222"
	comps := voidPairButtons("333333333333333333", a, b, t0)
	id := ""
	for _, c := range comps {
		if row, ok := c.(interface{ MarshalJSON() ([]byte, error) }); ok {
			js, _ := row.MarshalJSON()
			id = string(js)
		}
	}
	if !strings.Contains(id, b17Prefix+"cf:p:333333333333333333:") || len(b17Prefix+"cf:p:333333333333333333:1797000000:0:"+a+"-"+b) > 100 {
		t.Fatal(id)
	}
	kind, mod, _, _, claim, ok := parseCorrection(b17Prefix + "cf:p:333:1797000000:0:" + a + "-" + b)
	if !ok || kind != CorrVoidPair || mod != "333" {
		t.Fatal(kind, mod, ok)
	}
	if pa, pb, ok := parseVoidPairClaim(claim); !ok || pa != a || pb != b {
		t.Fatal(pa, pb)
	}
	for _, bad := range []string{"", "1-1", "1-", "-2", "x-2", "1"} {
		if _, _, ok := parseVoidPairClaim(bad); ok {
			t.Fatal(bad)
		}
	}
	if s := VoidPairPreview(a, b, nil); !strings.Contains(s, "No match") {
		t.Fatal(s)
	}
	if s := VoidPairPreview(a, b, []*Match{{ID: 7}, {ID: 9}}); !strings.Contains(s, "Take out 2 matches") || !strings.Contains(s, "`#7` `#9`") {
		t.Fatal(s)
	}
}

// ---------------------------------------------------------------- red team (ideas 8.1)

// farm: n matches a day between a and b for days, results from pick(day, k) ("a", "b", "d"), with tier.
func farm(from int64, a, b string, days, n int, tier string, pick func(day, k int) string) []RatedInput {
	var in []RatedInput
	id := from
	for d := 0; d < days; d++ {
		for k := 0; k < n; k++ {
			id++
			out := tc(0, 0, 1, tier)
			switch pick(d, k) {
			case "a":
				out = tc(1, 0, 0, tier)
			case "b":
				out = tc(0, 1, 0, tier)
			}
			in = append(in, RatedInput{ID: id, A: a, B: b, Outcome: out, Tier: ClaimTier(out),
				StartedAt: t0.Add(time.Duration(d)*24*time.Hour + time.Duration(k)*15*time.Minute), DurationS: 840})
		}
	}
	return in
}

func TestBatch48RedTeam(t *testing.T) {
	const days = 30
	rated := func(ds map[int64]MatchDelta) int {
		n := 0
		for _, d := range ds {
			if d.Rated {
				n++
			}
		}
		return n
	}
	// 1. One-sided alt, 10 a day for 30 days: at most 5 rated in any 7 days.
	ps, ds := Replay(farm(0, "main", "alt", days, 10, "", func(int, int) string { return "a" }))
	t.Logf("one-sided: %d rated, main %+.0f", rated(ds), ps["main"].Rating-StartRating)
	if rated(ds) > 5*5 {
		t.Fatalf("one-sided: %d rated", rated(ds))
	}
	// 2. Alternating wins: many rated, but no rating moves.
	ps, ds = Replay(farm(0, "main", "alt", days, 10, "", func(_, k int) string {
		if k%2 == 0 {
			return "a"
		}
		return "b"
	}))
	t.Logf("alternating: %d rated, main %+.0f", rated(ds), ps["main"].Rating-StartRating)
	if math.Abs(ps["main"].Rating-StartRating) > 40 {
		t.Fatalf("alternating: main %.0f", ps["main"].Rating)
	}
	// 3. Tier laundering: main wins in S, alt wins with no tier. The S rating can't run away.
	in := farm(0, "main", "alt", days, 10, "S", func(int, int) string { return "a" })
	for k := range in {
		if k%2 == 1 {
			in[k].Outcome = tc(0, 1, 0, "")
			in[k].Tier = ""
		}
	}
	ps, _ = Replay(in)
	s := ps["main"].Tiers["S"]
	t.Logf("tier laundering: main S %+.0f over %d S wins", s.Rating-StartRating, s.Wins)
	if s.Wins > 5*5 {
		t.Fatalf("tier laundering: %d S wins rated", s.Wins)
	}
	// 4. Draws: they always count, but between two accounts they move nothing once level.
	ps, ds = Replay(farm(0, "main", "alt", days, 10, "", func(int, int) string { return "d" }))
	t.Logf("draws: %d rated, main %+.0f", rated(ds), ps["main"].Rating-StartRating)
	if ps["main"].Rating != StartRating {
		t.Fatalf("draws moved rating: %.0f", ps["main"].Rating)
	}
	// 5. Pump a new account by losing on purpose (gains-only scaling): the established main pays whole.
	pump := append(establish("main", 5, 1000, t0.Add(-48*time.Hour)), farm(2000, "main", "alt", 1, 3, "", func(int, int) string { return "b" })...)
	ps, _ = Replay(pump)
	before, _ := Replay(establish("main", 5, 1000, t0.Add(-48*time.Hour)))
	lost, gained := before["main"].Rating-ps["main"].Rating, ps["alt"].Rating-StartRating
	t.Logf("pump: alt %+.0f, main %+.0f", gained, -lost)
	if lost < 0.4*gained {
		t.Fatalf("pump too cheap: alt +%.0f for main -%.0f", gained, lost)
	}
}

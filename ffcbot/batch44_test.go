package main

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

// Batch 44: separate ratings per vivosaur tier plus the combined one (tiers44.go, elo.go, quickreport.go).

// tc: a score claim with a tier.
func tc(a, b, d int, tier string) string { return ClaimWithTier(sc(a, b, d), tier) }

// ri44: one final match for the replay, start minutes after t0, 14 minutes long.
func ri44(id int64, a, b, outcome string, minute int) RatedInput {
	return RatedInput{ID: id, A: a, B: b, Outcome: outcome, StartedAt: t0.Add(time.Duration(minute) * time.Minute), DurationS: 840,
		Tier: ClaimTier(outcome)}
}

func TestBatch44Claims(t *testing.T) {
	if len(FormatTiers) != 8 || strings.Join(FormatTiers, ",") != "S+,S,A,B,C,D,E,F" {
		t.Fatal(FormatTiers)
	}
	for _, c := range []struct {
		claim string
		ok    bool
		tier  string
	}{
		{"s3-1-0/A", true, "A"}, {"s3-1-0/S+", true, "S+"}, {"s3-1-0", true, ""}, {"s3-1-0/Nigo", false, ""},
		{"s3-1-0/D*", false, ""}, {"s3-1-0/", false, ""}, {"s3-1-0/a", false, ""}, {"dnf", false, ""}, {"dnf/A", false, ""},
	} {
		sc, ok := ParseClaim(c.claim)
		if ok != c.ok || ClaimTier(c.claim) != c.tier || (ok && sc != (Score{3, 1, 0})) {
			t.Errorf("%q: %v %v %q", c.claim, sc, ok, ClaimTier(c.claim))
		}
	}
	if ClaimWithTier(ClaimDNF, "A") != ClaimDNF || ClaimWithTier("s3-1-0/A", "") != "s3-1-0" || ClaimWithTier("s3-1-0/A", "B") != "s3-1-0/B" ||
		ClaimWithTier("s3-1-0", "Nigo") != "s3-1-0" {
		t.Fatal("ClaimWithTier")
	}
	for in, want := range map[string]string{"A tier": "A", " s+ ": "S+", "a": "A", "S+ tier": "S+", "D* tier": "", "Nigo tier": "",
		"Any tier": "", "": "", "pro league": ""} {
		if got, _ := NormalizeFormatTier(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	// The XP query reads only the first two numbers of an outcome: a tier after the score doesn't disturb it.
	if !strings.HasPrefix(tc(3, 1, 0, "A"), "s3-1-") {
		t.Fatal(tc(3, 1, 0, "A"))
	}
}

// Prefill from the board: both looking for the same format tier; the card starts with it; the player's own or the
// other player's reported tier wins over the board.
func TestBatch44Prefill(t *testing.T) {
	for _, c := range [][3]string{{"A tier", "A tier", "A"}, {"A tier", "a", "A"}, {"A tier", "B tier", ""}, {"A tier", "", ""},
		{"D* tier", "D* tier", ""}, {"Nigo tier", "Nigo tier", ""}, {"", "", ""}, {"S+ tier", "s+", "S+"}} {
		if got := BoardTierPrefill(c[0], c[1]); got != c[2] {
			t.Errorf("%v: %q", c, got)
		}
	}
	m := &Match{ID: 12, A: "1", B: "2", BoardTier: "A"}
	m.Report = Report{State: StatePending}
	text, comps := ResultPicker(m)
	if text != "**Who won?**\nTier: **A** (from the board)\n-# Optional: add the exact battle score after." || len(comps) != 2 ||
		strings.Contains(text, "More battle wins") || strings.Contains(text, "#12") {
		t.Fatal(text, comps)
	}
	if id := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID; id != "ux:q:12:won:A" {
		t.Fatal(id)
	}
	sel := comps[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if len(sel.Options) != 9 || sel.CustomID != "ux:qt:12" || sel.Options[0].Label != "No tier" || sel.Options[1].Label != "S+" ||
		sel.Options[8].Label != "F" {
		t.Fatal(sel)
	}
	for _, o := range sel.Options {
		if o.Default != (o.Value == "A") {
			t.Fatalf("default %+v", o)
		}
	}
	if ReportTier(m, ClaimA) != "A" {
		t.Fatal("board")
	}
	m.Report.ClaimB = tc(1, 0, 0, "B")
	if ReportTier(m, ClaimA) != "B" {
		t.Fatal("the other player's tier")
	}
	m.Report.ClaimA = sc(1, 0, 0)
	if ReportTier(m, ClaimA) != "" || ReportTier(m, ClaimB) != "B" {
		t.Fatal("own tier first")
	}
	m.TID = 3
	if ReportTier(m, ClaimB) != "" {
		t.Fatal("tournament set")
	}
	none := &Match{ID: 13}
	if text, comps := ResultPicker(none); !strings.Contains(text, "\nTier: none (pick one below if you played a tier)\n") ||
		comps[0].(discordgo.ActionsRow).Components[3].(discordgo.Button).CustomID != "ux:q:13:dnf:none" {
		t.Fatal(text)
	}
	// The score form carries the tier and names it; old ids still read.
	f := ScoreModalTier(12, ClaimA, "", "S+")
	if f.CustomID != "score:12:S+" || f.Title != "Exact score (S+ tier)" || utf8.RuneCountInString(f.Title) > 45 {
		t.Fatal(f.CustomID, f.Title)
	}
	if f := ScoreModalTier(12, ClaimA, "", ""); f.Title != "Exact score" {
		t.Fatal(f.CustomID, f.Title)
	}
	for id, want := range map[string]string{"score:12:S+": "S+", "score:12:none": "", "score:12": ""} {
		if n, tier, ok := ParseScoreModalID(id); !ok || n != 12 || tier != want {
			t.Errorf("%s: %d %q %v", id, n, tier, ok)
		}
	}
	if _, _, ok := ParseScoreModalID("score:12:Nigo"); ok {
		t.Fatal("bad tier accepted")
	}
	if f := ScoreModal(12, ClaimA, ""); f.CustomID != "score:12" || f.Title != "Battles won in this set" {
		t.Fatal(f.CustomID)
	}
}

// Agree means score and tier: equal claims finish with the tier; the label names it and fits 80 characters.
func TestBatch44AgreeScoreAndTier(t *testing.T) {
	r := Report{EndedAt: t0, State: StatePending}
	r.Answer(ClaimA, tc(3, 1, 0, "A"), t0.Add(time.Minute))
	m := &Match{ID: 7, A: "1", B: "2", Report: r}
	comps := BattleButtons(m, "Nate", "Tyra")
	agree := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if agree.Label != "✓ Agree: Nate 3–1 Tyra · A tier" || agree.CustomID != "rep:7:agreea" {
		t.Fatal(agree.Label)
	}
	long := strings.Repeat("W", 30)
	for _, both := range []bool{false, true} {
		l := AgreeLabel(tc(20, 19, 18, "S+"), long, long, long, both)
		if utf8.RuneCountInString(l) > 80 || !strings.HasSuffix(l, " · S+ tier") {
			t.Fatal(l)
		}
	}
	// Agree = B answers A's claim (the post's Agree button): final with the tier.
	r.Answer(ClaimB, r.ClaimA, t0.Add(2*time.Minute))
	if r.State != StateFinal || r.Outcome != "s3-1-0/A" || ClaimTier(r.Outcome) != "A" {
		t.Fatalf("%+v", r)
	}
	// A pick takes the other's claim only with the same tier.
	if c, adopted := QuickClaimTier(ClaimB, pickLost, tc(3, 1, 0, "A"), "A"); !adopted || c != "s3-1-0/A" {
		t.Fatal(c)
	}
	if c, adopted := QuickClaimTier(ClaimB, pickLost, tc(3, 1, 0, "A"), "B"); adopted || c != "s1-0-0/B" {
		t.Fatal(c)
	}
	if c, _ := QuickClaimTier(ClaimA, pickWon, ClaimNone, ""); c != "s1-0-0" {
		t.Fatal(c)
	}
	// The result card names the tier and shows both ratings.
	fin := &Match{ID: 7, A: "1", B: "2", Rated: true, DeltaA: 20, DeltaB: -20, AfterA: 1020, AfterB: 980, TierDeltaA: 20, TierDeltaB: -20,
		TierAfterA: 1020, TierAfterB: 980}
	fin.Report = Report{State: StateFinal, Outcome: tc(3, 1, 0, "A")}
	card := ResultCard(fin, "Nate", "Tyra")
	if card.Title != "Rated · A tier" || !strings.Contains(card.Description, "A tier: Nate 1020 ↑20 · Tyra 980 ↓20") {
		t.Fatal(card.Title, card.Description)
	}
	plain := &Match{ID: 8, A: "1", B: "2", Rated: true}
	plain.Report = Report{State: StateFinal, Outcome: sc(3, 1, 0)}
	if c := ResultCard(plain, "Nate", "Tyra"); c.Title != "Rated" || strings.Contains(c.Description, "tier") {
		t.Fatal(c.Title, c.Description)
	}
}

// A tier mismatch is a disagreement like a score mismatch and goes to the mods' Decide with the tier in the choices.
func TestBatch44TierMismatchDecide(t *testing.T) {
	r := Report{EndedAt: t0, State: StatePending}
	r.Answer(ClaimA, tc(3, 1, 0, "A"), t0.Add(time.Minute))
	r.Answer(ClaimB, sc(3, 1, 0), t0.Add(2*time.Minute)) // same score, no tier
	if r.State != StateWaiting || !r.Mismatch() {
		t.Fatalf("%+v", r)
	}
	m := &Match{ID: 9, A: "1", B: "2", Report: r}
	if s := BattleText(m); !strings.Contains(s, "Agree with one, or fix yours. A mod decides <t:") || strings.Contains(s, "to fix yours") ||
		!strings.Contains(s, "<@1> 3–1 <@2> (A tier)") || !strings.Contains(s, "<@1> 3–1 <@2> (no tier)") {
		t.Fatal(s)
	}
	if s := MismatchText(ClaimB, r.ClaimB, r.ClaimA, "<@1>", t0); !strings.Contains(s, "Your tier doesn't match <@1>'s.") ||
		!strings.Contains(s, "you 1, them 3 (no tier)") || !strings.Contains(s, "you 1, them 3 (A tier)") {
		t.Fatal(s)
	}
	// A answers again, still different: both confirmed: disputed.
	r.Answer(ClaimA, tc(3, 1, 0, "A"), t0.Add(3*time.Minute))
	if r.State != StateDisputed {
		t.Fatalf("%+v", r)
	}
	m.Report = r
	row := ModQueueButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow)
	if l := row.Components[0].(discordgo.Button).Label; l != "Nate's score is right: Nate 3–1 Tyra · A tier" {
		t.Fatal(l)
	}
	if l := row.Components[1].(discordgo.Button).Label; l != "Tyra's score is right: Nate 3–1 Tyra · no tier" {
		t.Fatal(l)
	}
	if q := ModQueueText(m); !strings.Contains(q, "(A tier)") || !strings.Contains(q, "(no tier)") {
		t.Fatal(q)
	}
	d := DashData{Disputes: []*Match{m}, Names: map[string]string{"1": "Nate", "2": "Tyra"}, Now: t0}
	secs := dashSections(d)
	if len(secs) != 1 || !strings.HasPrefix(secs[0].items[0].line, "Nate and Tyra reported different tiers") {
		t.Fatal(secs)
	}
	if DisagreeWhat(tc(3, 1, 0, "A"), tc(2, 1, 0, "B")) != "different scores and tiers" || DisagreeWhat(sc(3, 1, 0), sc(1, 3, 0)) != "different scores" ||
		DisagreeWhat(ClaimDNF, sc(1, 0, 0)) != "different scores" {
		t.Fatal("DisagreeWhat")
	}
	// The mod picks the first report: the outcome has its tier.
	if !r.ModResolve(ClaimA, "mod", t0.Add(time.Hour)) || ClaimTier(r.Outcome) != "A" {
		t.Fatalf("%+v", r)
	}
	// Without any tier no tier is named (batch 53: both names in the score).
	m2 := &Match{ID: 10, A: "1", B: "2", Report: Report{State: StateDisputed, ClaimA: sc(3, 1, 0), ClaimB: sc(1, 3, 0)}}
	if l := ModQueueButtons(m2, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).Label; l != "Nate's score is right: Nate 3–1 Tyra" {
		t.Fatal(l)
	}
}

func TestBatch44NoTierCombinedOnly(t *testing.T) {
	ps, ds := Replay([]RatedInput{ri44(1, "x", "y", sc(2, 1, 0), 0)})
	if ps["x"].Rating != 1020 || ps["x"].Tiers != nil || ps["y"].Tiers != nil {
		t.Fatalf("%+v", ps["x"])
	}
	if d := ds[1]; !d.Rated || d.TierDeltaA != 0 || d.TierAfterA != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestBatch44TierMatchUpdatesBoth(t *testing.T) {
	ps, ds := Replay([]RatedInput{ri44(1, "x", "y", sc(2, 1, 0), 0), ri44(2, "x", "y", tc(2, 1, 0, "A"), 30)})
	x, y := ps["x"], ps["y"]
	if x.Rated != 2 || len(x.Tiers) != 1 || x.Tiers["A"].Rated != 1 || x.Tiers["A"].Rating != 1020 || y.Tiers["A"].Rating != 980 {
		t.Fatalf("%+v %+v", x, x.Tiers["A"])
	}
	if x.Tiers["A"].Wins != 1 || y.Tiers["A"].Losses != 1 || x.Wins != 2 {
		t.Fatal("records")
	}
	d := ds[2]
	if !d.Rated || d.TierDeltaA != 20 || d.TierDeltaB != -20 || d.TierAfterA != 1020 || d.DeltaA == 0 || d.AfterA != x.Rating {
		t.Fatalf("%+v", d)
	}
	if TierBoardPlayers(ps, "A")["x"] != x.Tiers["A"] || len(TierBoardPlayers(ps, "B")) != 0 {
		t.Fatal("TierBoardPlayers")
	}
}

// Established per tier: 5 different opponents in that tier; the 25% scaling of a tier rating looks at tier status,
// the combined rating at combined status.
func TestBatch44PerTierEstablishedAndScaling(t *testing.T) {
	var in []RatedInput
	id, min := int64(0), 0
	add := func(a, b, outcome string) {
		id++
		min += 30
		in = append(in, ri44(id, a, b, outcome, min))
	}
	// x: established in combined (5 opponents, no tier); y: established in combined AND in A (5 opponents in A).
	for _, o := range []string{"o1", "o2", "o3", "o4", "o5"} {
		add("x", o, sc(1, 0, 0))
		add("y", "p"+o, tc(1, 0, 0, "A"))
	}
	ps, _ := Replay(in)
	r := DefaultRatingRules(nil)
	if !r.EstablishedPlayer(ps["x"]) || r.EstablishedPlayer(ps["x"].Tiers["A"]) || !r.EstablishedPlayer(ps["y"].Tiers["A"]) {
		t.Fatal("established")
	}
	// x (combined: established, A: new) vs y (both established) in A: combined unscaled; A: y's change scaled.
	add("y", "x", tc(1, 0, 0, "A"))
	ps2, ds := Replay(in)
	d := ds[id]
	if d.NewSide != "" {
		t.Fatalf("combined scaled: %+v", d)
	}
	// y's A change is a quarter of x's (both K 40: whole, they would be equal and opposite).
	if d.TierDeltaA < 1 || d.TierDeltaA > 5 || -d.TierDeltaB < 3*d.TierDeltaA {
		t.Fatalf("tier not scaled: %+v", d)
	}
	ya, xa := ps2["y"].Tiers["A"], ps2["x"].Tiers["A"]
	if xa.Rated != 1 || xa.Opponents != 1 || ya.Opponents != 6 {
		t.Fatalf("%+v %+v", xa, ya)
	}
	// The unscaled change would be ~4x bigger: x's own A change stays whole.
	if d.TierDeltaB > -10 {
		t.Fatalf("new player's change scaled: %+v", d)
	}
	// Now a new player z (no history) vs x with no tier: x's combined change is scaled (combined status).
	add("x", "z", sc(1, 0, 0))
	_, ds = Replay(in)
	if ds[id].NewSide != "b" || ds[id].NewOpps != 0 {
		t.Fatalf("%+v", ds[id])
	}
	// A short match (under 10 min) doesn't count towards a tier's opponents.
	short := ri44(999, "q", "w", tc(1, 0, 0, "B"), 5000)
	short.DurationS = 300
	ps3, _ := Replay([]RatedInput{short})
	if ps3["q"].Tiers["B"].Opponents != 0 || ps3["q"].Tiers["B"].Rated != 1 {
		t.Fatal("short match counted")
	}
}

// Caps: one match uses each budget once (not once per rating); a capped match is unrated everywhere.
func TestBatch44CapsCountedOnce(t *testing.T) {
	var in []RatedInput
	for k := 0; k < PairDailyRated+1; k++ {
		in = append(in, ri44(int64(k+1), "x", "y", tc(1, 0, 0, "A"), k*20))
	}
	ps, ds := Replay(in)
	for k := 1; k <= PairDailyRated; k++ {
		if !ds[int64(k)].Rated || ds[int64(k)].TierDeltaA == 0 {
			t.Fatalf("match %d: %+v", k, ds[int64(k)])
		}
	}
	last := ds[int64(PairDailyRated+1)]
	if last.Rated || !last.Capped || last.CapKind != CapPair || last.TierDeltaA != 0 || last.TierAfterA != 0 {
		t.Fatalf("capped: %+v", last)
	}
	if ps["x"].Rated != PairDailyRated || ps["x"].Tiers["A"].Rated != PairDailyRated {
		t.Fatalf("%+v %+v", ps["x"], ps["x"].Tiers["A"])
	}
}

func TestBatch44CappedUnratedEverywhere(t *testing.T) {
	same := ri44(1, "x", "y", tc(2, 0, 0, "B"), 0)
	same.SameOrigin = true
	unrated := ri44(2, "x", "y", tc(2, 0, 0, "B"), 30)
	unrated.Unrated = true // an unrated tournament
	frozenCapped := ri44(3, "x", "y", tc(2, 0, 0, "B"), 60)
	frozenCapped.Frozen, frozenCapped.FrozenRated = true, false
	ps, ds := Replay([]RatedInput{same, unrated, frozenCapped})
	for id := int64(1); id <= 3; id++ {
		if d := ds[id]; d.Rated || d.TierDeltaA != 0 || d.TierDeltaB != 0 {
			t.Fatalf("%d: %+v", id, d)
		}
	}
	if ps["x"].Rated != 0 || ps["x"].Tiers != nil || ps["x"].Rating != StartRating {
		t.Fatalf("%+v", ps["x"])
	}
}

// Replay determinism: any input order, any number of runs, the same ratings (tiers included) and deltas.
func TestBatch44ReplayDeterministic(t *testing.T) {
	var in []RatedInput
	players := []string{"a", "b", "c", "d", "e", "f", "g"}
	rng := rand.New(rand.NewSource(44))
	for k := 0; k < 300; k++ {
		x, y := players[rng.Intn(len(players))], players[rng.Intn(len(players))]
		if x == y {
			continue
		}
		out := sc(rng.Intn(3), rng.Intn(3), 0)
		if _, ok := ParseClaim(out); !ok {
			out = sc(1, 0, 0)
		}
		if k%3 != 0 {
			out = ClaimWithTier(out, FormatTiers[rng.Intn(len(FormatTiers))])
		}
		r := ri44(int64(k+1), x, y, out, k*37)
		r.DurationS = 300 + rng.Intn(900)
		in = append(in, r)
	}
	ps1, ds1 := Replay(in)
	for run := 0; run < 3; run++ {
		shuffled := append([]RatedInput(nil), in...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		ps2, ds2 := Replay(shuffled)
		if !reflect.DeepEqual(ps1, ps2) || !reflect.DeepEqual(ds1, ds2) {
			t.Fatal("replay depends on the input order")
		}
	}
	n := 0
	for _, p := range ps1 {
		n += len(p.Tiers)
	}
	if n == 0 {
		t.Fatal("no tier ratings")
	}
	// ratedInputs takes the tier from the final outcome.
	m := fm(5, "a", "b", tc(1, 0, 0, "C"), false, 0, 0)
	if got := ratedInputs([]*Match{m}); got[0].Tier != "C" || m.Tier() != "C" {
		t.Fatal(got[0].Tier)
	}
}

// /leaderboard tier:A: the option, the tier board's text and its buttons.
func TestBatch44LeaderboardTierOption(t *testing.T) {
	var opt *discordgo.ApplicationCommandOption
	for _, c := range commands {
		if c.Name == "leaderboard" {
			for _, o := range c.Options {
				if o.Name == "tier" {
					opt = o
				}
			}
		}
	}
	if opt == nil || len(opt.Choices) != 9 || opt.Choices[0].Name != "Combined" || opt.Choices[0].Value != boardCombined ||
		opt.Choices[3].Value != "A" || opt.Choices[3].Name != "A tier" {
		t.Fatalf("%+v", opt)
	}
	board := []*PlayerRating{{DiscordID: "1", Rating: 1032, Wins: 4, Losses: 1}, {DiscordID: "2", Rating: 1010, Wins: 2, Losses: 2}}
	d := BoardData{Board: board, Names: map[string]string{"1": "Nate", "2": "Tyra"}, Need: 5}
	q := BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: "9", Tier: "A"}
	text := BoardText(d, q, "2")
	for _, w := range []string{"**FFC leaderboard · A tier** · rating · W–L–D", "1. Nate · 1032 · 4–1–0", "You are #2.",
		"-# To get on this board: rated A tier matches vs 5 different players."} {
		if !strings.Contains(text, w) {
			t.Fatalf("%q missing:\n%s", w, text)
		}
	}
	if s := BoardText(BoardData{}, q, ""); !strings.Contains(s, "Nobody on the A tier board yet") {
		t.Fatal(s)
	}
	if s := BoardText(d, BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: "9"}, ""); !strings.HasPrefix(s, "**FFC leaderboard** ·") {
		t.Fatal(s)
	}
	comps := BoardComponents(q, 2)
	me := comps[0].(discordgo.ActionsRow).Components[2].(discordgo.Button).CustomID
	if me != "ux:lb:g:r:1:9:me:A" {
		t.Fatal(me)
	}
	if got, act, ok := ParseBoardButton(me); !ok || act != "me" || got.Tier != "A" {
		t.Fatal(got, act, ok)
	}
	if sel := comps[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); sel.CustomID != "ux:lbs:g:9:A" {
		t.Fatal(sel.CustomID)
	}
	// Combined: the ids are as before batch 44 (old messages keep working).
	if id := BoardComponents(BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: "9"}, 2)[0].(discordgo.ActionsRow).Components[2].(discordgo.Button).CustomID; id != "ux:lb:g:r:1:9:me" {
		t.Fatal(id)
	}
	if got, _, ok := ParseBoardButton("ux:lb:g:r:1:9:me"); !ok || got.Tier != "" {
		t.Fatal("old id")
	}
	if _, _, ok := ParseBoardButton("ux:lb:g:r:1:9:me:Nigo"); ok {
		t.Fatal("bad tier accepted")
	}
	// A tier board lists only players established in that tier (and active), by the tier rating.
	ps, _ := Replay(func() []RatedInput {
		var in []RatedInput
		for k, o := range []string{"o1", "o2", "o3", "o4", "o5"} {
			in = append(in, ri44(int64(k+1), "x", o, tc(1, 0, 0, "A"), k*30))
		}
		return in
	}())
	tb := BoardRules(TierBoardPlayers(ps, "A"), t0.Add(24*time.Hour), ActiveWindow, DefaultRatingRules(nil))
	if len(tb) != 1 || tb[0].DiscordID != "x" || tb[0] != ps["x"].Tiers["A"] {
		t.Fatalf("%+v", tb)
	}
	// The weekly post's tier lines sit above the footer.
	lp := LeaderboardPageOf(board, d.Names, nil, 1, 20, "", 0, BoardView{Top: true, TierTops: []string{TierTopLine("A", "Nate")}})
	if !strings.Contains(lp, "\nA tier: #1 Nate\n-# Not listed?") {
		t.Fatal(lp)
	}
	if !PlayedSince(ps, t0) || PlayedSince(ps, t0.Add(time.Hour*24)) {
		t.Fatal("PlayedSince")
	}
}

func TestBatch44ProfileTiersLine(t *testing.T) {
	p := &PlayerRating{Rating: 1040, Tiers: map[string]*PlayerRating{
		"B": {Rating: 1009.6, Rated: 3, Opponents: 2},
		"A": {Rating: 1032.2, Rated: 9, Opponents: 5},
		"C": {Rating: 1000, Rated: 0},
	}}
	if l := TiersLine(p, 5); l != "Tier ratings: A 1032 · B 1010 (2 of 5 opponents)" {
		t.Fatal(l)
	}
	if TiersLine(&PlayerRating{}, 5) != "" || TiersLine(nil, 5) != "" {
		t.Fatal("no tiers")
	}
	c := ProfileCard{Level: 1, Rating: 1040, Rated: 12, MinN: 5, Opponents: 5, TiersLine: TiersLine(p, 5)}
	if h := c.Headline(); !strings.Contains(h, "battles won\nTier ratings: A 1032 · B 1010 (2 of 5 opponents)") {
		t.Fatal(h)
	}
}

// The Beat #1 badge counts only the combined leaderboard's #1, never a tier's.
func TestBatch44BeatNo1CombinedOnly(t *testing.T) {
	var in []RatedInput
	id, min := int64(0), 0
	add := func(a, b, outcome string) {
		id++
		min += 30
		in = append(in, ri44(id, a, b, outcome, min))
	}
	for _, o := range []string{"o1", "o2", "o3", "o4", "o5", "o6"} {
		add("top", o, sc(1, 0, 0)) // the combined #1 (no tier matches)
	}
	for _, o := range []string{"p1", "p2", "p3", "p4", "p5"} {
		add("q", o, tc(1, 0, 0, "A")) // the A tier #1, combined #2
	}
	add("z", "q", tc(1, 0, 0, "A")) // z beats the A tier #1: no badge
	beatTier := id
	add("w", "top", sc(1, 0, 0)) // w beats the combined #1: badge
	_, ds := Replay(in)
	var finals []*Match
	for _, r := range in {
		d := ds[r.ID]
		m := fm(r.ID, r.A, r.B, r.Outcome, d.Rated, d.AfterA, d.AfterB)
		m.StartedAt, m.EndedAt, m.DurationS = r.StartedAt, r.StartedAt.Add(14*time.Minute), r.DurationS
		m.TierAfterA, m.TierAfterB = d.TierAfterA, d.TierAfterB
		finals = append(finals, m)
	}
	ps, _ := Replay(in[:beatTier-1])
	if ps["q"].Tiers["A"] == nil || ps["top"].Rating <= ps["q"].Rating {
		t.Fatal("setup")
	}
	e := ComputeAchievements(AchInputs{Finals: finals})
	if _, ok := e["z"][BadgeBeatNo1]; ok {
		t.Fatal("beating the A tier #1 gave the badge")
	}
	if _, ok := e["w"][BadgeBeatNo1]; !ok {
		t.Fatal("beating the combined #1 gave no badge")
	}
}

// Mod fix-score: the tier option sets the tier, "none" clears it, left out keeps the match's tier.
func TestBatch44FixScoreTier(t *testing.T) {
	final := &Match{Report: Report{State: StateFinal, Outcome: tc(2, 1, 0, "B")}}
	open := &Match{Report: Report{State: StateDisputed, ClaimA: tc(2, 1, 0, "C"), ClaimB: tc(1, 2, 0, "C")}}
	mixed := &Match{Report: Report{State: StateDisputed, ClaimA: tc(2, 1, 0, "C"), ClaimB: tc(1, 2, 0, "D")}}
	for _, c := range []struct {
		m        *Match
		opt, out string
	}{
		{final, "A", "A"}, {final, tierNone, ""}, {final, "", "B"}, {open, "", "C"}, {mixed, "", ""}, {mixed, "S+", "S+"},
	} {
		if got := FixTier(c.m, c.opt); got != c.out {
			t.Errorf("%+v %q: %q", c.m.Report, c.opt, got)
		}
	}
	r := Report{State: StateFinal, Outcome: sc(2, 1, 0)}
	if !r.SetScore(ClaimWithTier(sc(2, 1, 0), FixTier(&Match{Report: r}, "A")), "mod", t0) || ClaimTier(r.Outcome) != "A" {
		t.Fatal(r.Outcome)
	}
	// The command has the option on fix-score and enter, with 9 choices.
	for _, sub := range matchCommand.Options {
		if sub.Name != "fix-score" && sub.Name != "enter" {
			continue
		}
		found := false
		for _, o := range sub.Options {
			if o.Name == "tier" && len(o.Choices) == 9 && !o.Required {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s has no tier option", sub.Name)
		}
	}
}

func TestBatch44TextAndExport(t *testing.T) {
	g := &GuildConfig{GuildID: "1"}
	if h := HelpTopic(g, HelpRating); strings.Contains(strings.ToLower(h), "more battle wins") || !strings.Contains(h, "The teams set the tier (or you do). Each has its own leaderboard (`/leaderboard tier:A`).") || strings.Contains(h, "Combined counts") {
		t.Fatal(h)
	}
	if _, d, _ := HowToModAnswer("fix", ""); !strings.Contains(d, "Wrong tier: pick the tier, then the same winner.") { // batch 50; batch 58 (M24): the who-won card
		t.Fatal(d)
	}
	if d := whatElseAll(); !strings.Contains(d, "`/leaderboard tier:A`") {
		t.Fatal(d)
	}
	for _, s := range []string{HelpTopic(g, HelpRating), howToModAll(""), whatElseAll()} {
		if strings.Contains(s, "<@") {
			t.Fatal("mention")
		}
	}
	m := fm(7, "1", "2", tc(1, 0, 0, "A"), true, 1020, 980)
	m.TierDeltaA, m.TierDeltaB = 20, -20
	_, s := ExportCSV(map[string]*PlayerRating{}, []*Match{m})
	lines := strings.Split(strings.TrimSpace(string(s)), "\n")
	if !strings.HasSuffix(lines[0], ",tournament,tier,tier_delta_a,tier_delta_b") || !strings.HasSuffix(lines[1], ",0,A,20,-20") {
		t.Fatal(string(s))
	}
	tr := ExportTierCSV(map[string]*PlayerRating{"1": {DiscordID: "1", Tiers: map[string]*PlayerRating{
		"B": {Rating: 990, Rated: 1, Losses: 1}, "S+": {Rating: 1020.4, Rated: 1, Wins: 1, Opponents: 1}}}})
	if got := strings.TrimSpace(string(tr)); got != "discord_id,tier,rating,rated_sessions,wins,losses,draws,opponents,last_rated_at\n1,S+,1020,1,1,0,0,1,\n1,B,990,1,0,1,0,0," {
		t.Fatal(got)
	}
}

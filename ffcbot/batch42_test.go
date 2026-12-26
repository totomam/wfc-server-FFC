package main

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Batch 42 (owner @totomam, "Do 1-4"): anti-alt rating protection (rules42.go).

// r42: a rated-looking session of durS seconds.
func r42(id int64, a, b, outcome string, at time.Time, durS int) RatedInput {
	return RatedInput{ID: id, A: a, B: b, Outcome: outcome, StartedAt: at, DurationS: durS}
}

// ---------------------------------------------------------------- option 2: same console / same network

func TestBatch42SameConsoleUnrated(t *testing.T) {
	in := []RatedInput{r42(1, "x", "y", sc(1, 0, 0), t0, 900)}
	in[0].SameOrigin = true // the game server's same_console flag (NewMatch below)
	players, d := Replay(in)
	if d[1].Rated || !d[1].Capped || d[1].CapKind != CapOrigin || players["x"].Rating != StartRating || players["x"].Rated != 0 {
		t.Fatalf("%+v %+v", d[1], players["x"])
	}
	if players["x"].BattleWins != 1 { // the battles still count in the battle record
		t.Fatal(players["x"])
	}
	if m := NewMatch(ServerBattle{ID: 7, HostDiscord: "x", GuestDiscord: "y", DurationS: 900, SameConsole: true}); !m.SameOrigin {
		t.Fatal("same_console not kept")
	}
}

func TestBatch42SameNetworkUnrated(t *testing.T) {
	// The bot only ever sees the boolean (the /24 is worked out by the game server, gpcm ffc_same_origin.go).
	var sb ServerBattle
	if err := json.Unmarshal([]byte(`{"id":8,"host_discord":"x","guest_discord":"y","duration_s":900,"same_network":true}`), &sb); err != nil {
		t.Fatal(err)
	}
	m := NewMatch(sb)
	m.Report.State, m.Report.Outcome = StateFinal, sc(2, 1, 0)
	_, d := Replay(ratedInputs([]*Match{m}))
	if d[8].Rated || d[8].CapKind != CapOrigin {
		t.Fatalf("%+v", d[8])
	}
}

func TestBatch42AllowedPairRated(t *testing.T) {
	in := []RatedInput{r42(1, "x", "y", sc(1, 0, 0), t0, 900)}
	in[0].SameOrigin = true
	r := DefaultRatingRules(nil)
	r.Allowed = func(a, b string) bool { return pairKey(a, b) == pairKey("y", "x") }
	_, d := ReplayRules(in, r)
	if !d[1].Rated || d[1].Capped {
		t.Fatalf("allowed pair: %+v", d[1])
	}
	// The allow-list only lifts the same console / network rule: the daily pair cap still applies.
	for i := int64(2); i <= 4; i++ {
		x := r42(i, "x", "y", sc(1, 0, 0), t0.Add(time.Duration(i)*time.Minute), 900)
		x.SameOrigin = true
		in = append(in, x)
	}
	_, d = ReplayRules(in, r)
	if !d[3].Rated || d[4].Rated || d[4].CapKind != CapPair {
		t.Fatalf("cap: %+v", d[4])
	}
	// Someone else's pair isn't allowed.
	o := r42(9, "x", "z", sc(1, 0, 0), t0, 900)
	o.SameOrigin = true
	if _, d := ReplayRules([]RatedInput{o}, r); d[9].Rated {
		t.Fatal("other pair rated")
	}
	// A session already shown as rated stays rated; one frozen unrated stays unrated even once allowed.
	f := r42(10, "x", "y", sc(1, 0, 0), t0, 900)
	f.SameOrigin, f.Frozen, f.FrozenRated = true, true, true
	g := r42(11, "x", "y", sc(1, 0, 0), t0.Add(time.Hour), 900)
	g.SameOrigin, g.Frozen = true, true
	if _, d := ReplayRules([]RatedInput{f, g}, r); !d[10].Rated || d[11].Rated || d[11].CapKind != CapOrigin {
		t.Fatalf("frozen: %+v %+v", d[10], d[11])
	}
	// A rated tournament set is outside it, like the caps.
	tn := r42(12, "x", "y", sc(1, 0, 0), t0, 900)
	tn.SameOrigin, tn.NoCap = true, true
	if _, d := Replay([]RatedInput{tn}); !d[12].Rated {
		t.Fatal("rated tournament set")
	}
}

func TestBatch42SameOriginTexts(t *testing.T) {
	n := SameOriginNote()
	if n != "**Won't be rated** for you two right now. A mod can tell you why and may allow it." { // batch 168: public, so no reason
		t.Fatal(n)
	}
	for _, s := range []string{n, CapText(CapOrigin), RatingPairReply("1", "2", true, true), RatingPairReply("1", "2", false, true),
		RatingPairReply("1", "2", true, false), RatingPairReply("1", "2", false, false)} {
		low := strings.ToLower(s)
		for _, bad := range []string{" ip ", " ip.", "/24", "/64", "network", "address", "device"} {
			if strings.Contains(" "+low+" ", bad) {
				t.Fatalf("%q in %q", bad, s)
			}
		}
		if strings.Count(s, "\n") > 4 || hasEmoji(s) {
			t.Fatal(s)
		}
	}
	if CapText(CapOrigin) != "(not rated; a mod can tell you why)" {
		t.Fatal(CapText(CapOrigin))
	}
	// The integrity summary counts them (a count only).
	ms := []*Match{{ID: 1, A: "x", B: "y", SameOrigin: true, Report: Report{State: StateFinal}}, {ID: 2, A: "x", B: "z", Report: Report{State: StatePending}},
		{ID: 3, A: "x", B: "y", SameOrigin: true, Report: Report{State: StateSkipped}}}
	r := Integrity(ms, IntegritySummary{}.Thresholds())
	if r.SameOrigin != 1 || !strings.Contains(integrityCounts(r), "1 match between players on one console or home Wi-Fi") ||
		!strings.Contains(IntegrityText(r, IntegritySummary{}.Thresholds(), t0, t0), "**Same console or home Wi-Fi:** 1 match") {
		t.Fatalf("%+v %s", r, integrityCounts(r))
	}
}

// ---------------------------------------------------------------- option 3: weekly pair cap

func TestBatch42WeeklyPairCap(t *testing.T) {
	// 2 a day (the daily cap) for 3 server days: the 6th is over the weekly 5 (batch 47).
	var in []RatedInput
	id := int64(0)
	for day := 0; day < 3; day++ {
		for k := 0; k < 2; k++ {
			id++
			in = append(in, r42(id, "x", "y", sc(1, 0, 0), t0.Add(time.Duration(day)*24*time.Hour+time.Duration(k)*time.Minute), 900))
		}
	}
	_, d := Replay(in)
	if !d[5].Rated || d[6].Rated || !d[6].Capped || d[6].CapKind != CapPairWeek {
		t.Fatalf("%+v %+v", d[5], d[6])
	}
	if CapText(CapPairWeek) != "(not rated: weekly limit for you two)" {
		t.Fatal(CapText(CapPairWeek))
	}
	// 7 server days: the session's day and the 6 before. A week after the first day, that day's 2 drop out.
	in = in[:5]
	in = append(in, r42(20, "x", "y", sc(1, 0, 0), t0.Add(6*24*time.Hour), 900), r42(21, "x", "y", sc(1, 0, 0), t0.Add(7*24*time.Hour), 900))
	_, d = Replay(in)
	if d[20].Rated || d[20].CapKind != CapPairWeek || !d[21].Rated {
		t.Fatalf("rolling: %+v %+v", d[20], d[21])
	}
	// Configurable next to the other rules; 0 = the default.
	c := &Config{Batch42: Batch42{PairWeeklyRated: 4}}
	if c.RatingRules().PairWeekly != 4 || (&Config{}).RatingRules().PairWeekly != 5 {
		t.Fatal("config")
	}
	_, d = ReplayRules(in[:6], c.RatingRules())
	if !d[4].Rated || d[5].Rated || d[5].CapKind != CapPairWeek {
		t.Fatalf("pair_weekly_rated 4: %+v", d[5])
	}
	// Other players aren't touched.
	_, d = Replay(append(in[:5:5], r42(30, "x", "z", sc(1, 0, 0), t0.Add(2*24*time.Hour+time.Hour), 900)))
	if !d[30].Rated {
		t.Fatal("x vs z")
	}
}

func TestBatch42WeeklyCapNote(t *testing.T) {
	var finals []*Match
	for k := 0; k < 5; k++ { // batch 47: 3 + 2 on the two days before; none today
		at := t0.Add(time.Duration(k/3)*24*time.Hour + time.Duration(k)*time.Minute)
		finals = append(finals, &Match{ID: int64(k + 1), A: "x", B: "y", StartedAt: at, Rated: true, Report: Report{State: StateFinal, Outcome: sc(1, 0, 0)}})
	}
	day := defaultServerDay(t0.Add(2*24*time.Hour + time.Hour))
	a := RatedOnDay(finals, "x", day, defaultServerDay, 0)
	b := RatedOnDay(finals, "y", day, defaultServerDay, 0)
	if a.DayPairCount("y") != 0 || a.WeekPairCount("y") != 5 {
		t.Fatalf("%+v", a)
	}
	if n := CapNote(a, b, "y", func(string) string { return "" }); !strings.Contains(n, "Rating limit for you two this week") {
		t.Fatal(n)
	}
	if s := CapsLeftText(a, func(id string) string { return map[string]string{"y": "Tyra"}[id] }); !strings.Contains(s, "Limit reached vs Tyra") {
		t.Fatal(s)
	}
	a.WeekCap = 0
	if n := CapNote(a, b, "y", func(string) string { return "" }); n != "" {
		t.Fatal(n)
	}
}

// ---------------------------------------------------------------- options 1 and 4: established players

// establish: sessions making `who` established: one 15-minute session vs each of n different opponents.
func establish(who string, n int, from int64, at time.Time) []RatedInput {
	var in []RatedInput
	for k := 0; k < n; k++ {
		in = append(in, r42(from+int64(k), who, who+"-opp"+strconv.Itoa(k), sc(1, 1, 0), at.Add(time.Duration(k)*time.Hour), 900))
	}
	return in
}

func TestBatch42EstablishedOnFifthDistinctOpponent(t *testing.T) {
	in := establish("x", 4, 1, t0)
	players, _ := Replay(in)
	r := DefaultRatingRules(nil)
	if players["x"].Opponents != 4 || r.EstablishedPlayer(players["x"]) {
		t.Fatal(players["x"])
	}
	// Repeat opponents count once.
	in = append(in, r42(10, "x", "x-opp0", sc(1, 0, 0), t0.Add(10*time.Hour), 900), r42(11, "x", "x-opp1", sc(1, 0, 0), t0.Add(11*time.Hour), 900))
	players, _ = Replay(in)
	if players["x"].Opponents != 4 || r.EstablishedPlayer(players["x"]) {
		t.Fatal("repeat opponents", players["x"])
	}
	// Shorter than 10 minutes doesn't count.
	in = append(in, r42(12, "x", "short", sc(1, 0, 0), t0.Add(12*time.Hour), 599))
	players, _ = Replay(in)
	if players["x"].Opponents != 4 || players["x"].Rated != 7 {
		t.Fatal("short session", players["x"])
	}
	// The 5th different opponent (10 minutes exactly) makes x established.
	in = append(in, r42(13, "x", "fifth", sc(1, 0, 0), t0.Add(13*time.Hour), 600))
	players, _ = Replay(in)
	if players["x"].Opponents != 5 || !r.EstablishedPlayer(players["x"]) {
		t.Fatal("5th opponent", players["x"])
	}
	// Unrated sessions (over a cap, same console) don't count.
	o := r42(14, "y", "z", sc(1, 0, 0), t0, 900)
	o.SameOrigin = true
	if players, _ := Replay([]RatedInput{o}); players["y"].Opponents != 0 {
		t.Fatal("unrated counted")
	}
	// Configurable.
	f := 0.5
	c := &Config{Batch42: Batch42{EstablishedOpponents: 3, EstablishedMinMinutes: 20, UnestablishedOpponentFactor: &f}}
	cr := c.RatingRules()
	if cr.EstOpponents != 3 || cr.EstMinS != 1200 || cr.NewFactor != 0.5 || cr.Counts(1199) || !cr.Counts(1200) || !cr.Established(3) {
		t.Fatalf("%+v", cr)
	}
	if len(c.validateBatch42()) != 0 {
		t.Fatal(c.validateBatch42())
	}
	bad := -0.1
	if errs := (&Config{Batch42: Batch42{PairWeeklyRated: -1, EstablishedOpponents: 101, EstablishedMinMinutes: 181, UnestablishedOpponentFactor: &bad}}).validateBatch42(); len(errs) != 4 {
		t.Fatal(errs)
	}
}

func TestBatch42UnestablishedOpponentScaling(t *testing.T) {
	base := establish("est", 5, 1, t0) // est: 5 different opponents, draws
	at := t0.Add(24 * time.Hour)
	// est beats a new player, then loses to one.
	in := append(append([]RatedInput{}, base...), r42(50, "est", "new", sc(2, 0, 0), at, 900), r42(51, "new2", "est", sc(2, 0, 0), at.Add(time.Hour), 900))
	_, full := Replay(append(append([]RatedInput{}, base...), r42(50, "est", "new", sc(2, 0, 0), at, 900)))
	_, d := Replay(in)
	// Unscaled reference: the same history with scaling off.
	off := DefaultRatingRules(nil)
	off.NewFactor = 1
	_, ref := ReplayRules(in, off)
	if d[50].NewSide != "b" || d[50].NewOpps != 0 || d[50].NewNeed != 5 || full[50].NewSide != "b" {
		t.Fatalf("%+v", d[50])
	}
	// The established player's gain is 25%; the new player's own loss is whole.
	if math.Abs(float64(d[50].DeltaA)-float64(ref[50].DeltaA)*0.25) > 1 || d[50].DeltaA <= 0 || d[50].DeltaB != ref[50].DeltaB || ref[50].DeltaA <= 0 {
		t.Fatalf("gain: %+v ref %+v", d[50], ref[50])
	}
	pre := ref[5].AfterA // est's rating before session 50 (the same with and without scaling)
	if math.Abs((d[50].AfterA-pre)-0.25*(ref[50].AfterA-pre)) > 1e-9 {
		t.Fatalf("not 25%%: %v %v %v", pre, d[50].AfterA, ref[50].AfterA)
	}
	// Batch 48 (gains only): est (side b) loses its whole change; new2 gains its whole change; no "reduced" line.
	rEst := d[50].AfterA // est's rating before session 51 (K = 40: under 10 rated)
	if d[51].NewSide != "" || d[51].DeltaA != int(math.Round(KNew*(1-expected(StartRating, rEst)))) ||
		d[51].DeltaB != int(math.Round(KNew*(0-expected(rEst, StartRating)))) || d[51].DeltaB >= 0 {
		t.Fatalf("loss: %+v ref %+v", d[51], ref[51])
	}
	// Before GainsOnlyFrom (sessions players already saw): the loss stays scaled.
	old := DefaultRatingRules(nil)
	old.GainsOnlyFrom = t0.Add(1000 * time.Hour)
	if _, dOld := ReplayRules(in, old); dOld[51].NewSide != "a" ||
		dOld[51].DeltaB != int(math.Round(KNew*(0-expected(rEst, StartRating))*0.25)) {
		t.Fatalf("old loss: %+v", dOld[51])
	}
	// Both new: both whole.
	_, d2 := Replay([]RatedInput{r42(1, "n1", "n2", sc(1, 0, 0), t0, 900)})
	if d2[1].NewSide != "" || d2[1].DeltaA != 20 || d2[1].DeltaB != -20 {
		t.Fatalf("both new: %+v", d2[1])
	}
	// Both established: whole.
	two := append(establish("e1", 5, 100, t0), establish("e2", 5, 200, t0)...)
	two = append(two, r42(300, "e1", "e2", sc(1, 0, 0), at, 900))
	_, d3 := Replay(two)
	_, r3 := ReplayRules(two, off)
	if d3[300].NewSide != "" || d3[300].DeltaA != r3[300].DeltaA {
		t.Fatalf("both established: %+v", d3[300])
	}
	// Not before ScaleFrom (the deploy): history isn't rewritten.
	sf := DefaultRatingRules(nil)
	sf.ScaleFrom = at.Add(time.Minute)
	sf.GainsOnlyFrom = t0.Add(1000 * time.Hour) // batch 48: the old (gains and losses) scaling for session 51
	_, d4 := ReplayRules(in, sf)
	if d4[50].NewSide != "" || d4[50].DeltaA != ref[50].DeltaA || d4[51].NewSide != "a" {
		t.Fatalf("scale from: %+v %+v", d4[50], d4[51])
	}
}

func TestBatch42ReducedLineOnCard(t *testing.T) {
	m := &Match{ID: 5, A: "1", B: "2", Rated: true, DeltaA: 3, DeltaB: -12, AfterA: 1203, AfterB: 988, NewSide: "b", NewOpps: 3, NewNeed: 5,
		Report: Report{State: StateFinal, Outcome: sc(2, 0, 0)}}
	e := ResultCard(m, "Nate", "Tyra")
	if !strings.Contains(e.Description, "\nSmaller change: Tyra is new (3 of 5 different opponents played)") || strings.Count(e.Description, "\n") > 4 {
		t.Fatal(e.Description)
	}
	m.NewSide = ""
	if e := ResultCard(m, "Nate", "Tyra"); strings.Contains(e.Description, "reduced") {
		t.Fatal(e.Description)
	}
}

func TestBatch42LeaderboardNeedsEstablished(t *testing.T) {
	in := establish("x", 4, 1, t0)
	players, _ := Replay(in)
	if RankOf(Board(players, t0.Add(5*time.Hour)), "x") != 0 {
		t.Fatal("on the board with 4 opponents")
	}
	in = append(in, r42(9, "x", "fifth", sc(1, 0, 0), t0.Add(5*time.Hour), 900))
	players, _ = Replay(in)
	r := DefaultRatingRules(nil)
	board := Board(players, t0.Add(6*time.Hour))
	if RankOf(board, "x") != 1 || len(board) != 1 {
		t.Fatal("not on the board with 5", board)
	}
	// The same helper decides the board, the tier role and the profile line.
	for _, p := range players {
		if (RankOf(board, p.DiscordID) > 0) != r.EstablishedPlayer(p) || (TierFor(DefaultTiers, p, r) >= 0) != r.EstablishedPlayer(p) {
			t.Fatal(p)
		}
	}
	// Configured: established_opponents 6 takes x off.
	if len(BoardRules(players, t0.Add(6*time.Hour), ActiveWindow, (&Config{Batch42: Batch42{EstablishedOpponents: 6}}).RatingRules())) != 0 {
		t.Fatal("configured")
	}
	// /profile: the rating still shows, with the line.
	c := ProfileCard{Name: "Nate", Level: 1, PlaytimeOK: true, Rating: 1050, Rated: 8, Opponents: 3, MinN: 5}
	h := c.Headline()
	if !strings.Contains(h, "**Rating 1050** · not on the leaderboard yet\nNew player: on the leaderboard after rated matches vs 5 different players (3 of 5 so far)") {
		t.Fatal(h)
	}
	c.Opponents = 5
	if strings.Contains(c.Headline(), "New:") {
		t.Fatal(c.Headline())
	}
	// Beat #1 badge: #1 is the best established player.
	est := OpponentSet{}
	for k := 0; k < 4; k++ {
		est.Add("a", "o"+strconv.Itoa(k))
	}
	est.Add("b", "o0")
	for k := 0; k < 5; k++ {
		est.Add("c", "o"+strconv.Itoa(k))
	}
	if got := numberOne(map[string]float64{"a": 1500, "b": 1400, "c": 1100}, est, r); got != "c" {
		t.Fatal(got)
	}
	est.Add("a", "o9")
	if got := numberOne(map[string]float64{"a": 1500, "b": 1400, "c": 1100}, est, r); got != "a" {
		t.Fatal(got)
	}
}

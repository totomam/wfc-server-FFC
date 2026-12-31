package main

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// Batch 17b unit tests (no database).

func TestLFBBoardText(t *testing.T) {
	since := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	es := []LFBEntry{{DiscordID: "1", Name: "Nate", FriendCode: "123456789012", Since: since},
		{DiscordID: "2", Name: "Tyra", FriendCode: "000000000001", Since: since}}
	out := LFBBoardText(es, map[string]string{"1": "Nate", "2": "tyra_*"}, 4)
	for _, want := range []string{"4 online", "2 players looking", "**Nate** · `123456 789012`", "tyra\\_\\* (Tyra)", "<t:1797105600:R>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q missing: %s", want, out)
		}
	}
	if strings.Contains(LFBBoardText(nil, nil, -1), "online**") || !strings.Contains(LFBBoardText(nil, nil, -1), "Nobody is looking") {
		t.Fatal(LFBBoardText(nil, nil, -1))
	}
	var many []LFBEntry
	for k := 0; k < 40; k++ {
		many = append(many, LFBEntry{DiscordID: "x", FriendCode: "123456789012", Since: since})
	}
	if out := LFBBoardText(many, nil, 1); !strings.Contains(out, "and 15 more") || len([]rune(out)) > 2000 {
		t.Fatal(out)
	}
	if len(LFBButtons(false)) != 1 || strings.Contains(LFBPingText("a", "r", ""), "@everyone") {
		t.Fatal("buttons/ping text")
	}
}

func TestLFBConfig(t *testing.T) {
	c := &Config{Guilds: []GuildConfig{{GuildID: "100000000000000001", Main: true}, {GuildID: "100000000000000002"}}}
	if !c.LFBPings(&c.Guilds[0]) || !c.LFBPings(&c.Guilds[1]) || c.LFBPingRole() != "Battle pings" {
		t.Fatal("defaults (batch 21: on in every server)")
	}
	c.LFB = LFBConfig{PingRole: "Pings", Pings: map[string]bool{"100000000000000001": false, "100000000000000002": true}}
	if c.LFBPings(&c.Guilds[0]) || !c.LFBPings(&c.Guilds[1]) || c.LFBPingRole() != "Pings" || len(c.validateBatch17b()) != 0 {
		t.Fatal("overrides")
	}
	c.LFB = LFBConfig{PingRole: "@everyone", Pings: map[string]bool{"999": true}}
	if len(c.validateBatch17b()) != 2 {
		t.Fatal(c.validateBatch17b())
	}
}

// achM: a final match A vs B with score a-b at start (rated with the given ratings after).
func achM(id int64, a, bb string, sa, sb int, start time.Time, rated bool, afterA, afterB float64) *Match {
	m := &Match{ID: id, A: a, B: bb, StartedAt: start, EndedAt: start.Add(10 * time.Minute), DurationS: 600, Rated: rated, AfterA: afterA, AfterB: afterB}
	m.Report = Report{State: StateFinal, Outcome: sc(sa, sb, 0)}
	return m
}

func TestComputeAchievements(t *testing.T) {
	day := 24 * time.Hour
	start := time.Date(2027, 1, 1, 11, 0, 0, 0, time.UTC)
	var ms []*Match
	id := int64(0)
	next := func(a, bb string, sa, sb int, at time.Time, rated bool, ra, rb float64) *Match {
		id++
		m := achM(id, a, bb, sa, sb, at, rated, ra, rb)
		ms = append(ms, m)
		return m
	}
	// "top" plays 5 rated matches (on the board, rating 1200) against p1..p5 and wins each: 5 in a row.
	for k := 1; k <= 5; k++ {
		next("top", "p"+strconv.Itoa(k), 2, 0, start.Add(time.Duration(k)*time.Hour), true, 1100+float64(k)*20, 980)
	}
	// "kid" beats "top" (on the board, #1) after losing once, then plays 9 more opponents.
	next("kid", "top", 0, 1, start.Add(10*time.Hour), true, 990, 1210) // top's streak: 6 wins
	next("kid", "top", 3, 1, start.Add(11*time.Hour), true, 1010, 1190)
	for k := 1; k <= 9; k++ {
		next("kid", "q"+strconv.Itoa(k), 1, 1, start.Add(time.Duration(20+k)*time.Hour), true, 1010, 1000) // batch 48: rated (skill badges)
	}
	// A didn't-finish match counts for nothing; a tombstone opponent isn't "a different opponent" and earns nothing.
	dnf := achM(999, "kid", "zz", 0, 0, start.Add(40*time.Hour), false, 0, 0)
	dnf.Report.Outcome = ClaimDNF
	ms = append(ms, dnf)
	next("kid", "forgotten-ab", 1, 0, start.Add(41*time.Hour), false, 0, 0)
	season := Season{N: 2, Start: start, End: start.Add(15 * day)} // 2 weeks: the day left over belongs to the last one
	weekly := []time.Time{start.Add(day), start.Add(8 * day), start.Add(14*day + time.Hour)}
	for _, at := range weekly {
		next("wk", "wk2", 1, 0, at, false, 0, 0)
	}
	next("wk2", "wk3", 1, 0, start.Add(2*day), false, 0, 0)
	e := ComputeAchievements(AchInputs{Finals: ms, Links: map[string]time.Time{"kid": start, "forgotten-x": start},
		Seasons: []Season{season}, Tournaments: []AchTournament{{Champion: "kid", Finalists: []string{"kid", "top"}, FinishedAt: start.Add(50 * day)}}})
	has := func(id, badge string) bool { _, ok := e[id][badge]; return ok }
	for _, c := range []struct {
		id, badge string
		want      bool
	}{
		{"top", BadgeFirstMatch, true}, {"top", BadgeStreak5, true}, {"top", BadgeBeatNo1, false}, {"top", BadgeFinalist, true},
		{"top", BadgeChampion, false},
		{"kid", BadgeBeatNo1, true}, {"kid", BadgeMatches10, true}, {"kid", BadgeOpponents10, true}, {"kid", BadgeStreak5, false},
		{"kid", BadgeFirstLink, true}, {"kid", BadgeChampion, true}, {"kid", BadgeFinalist, true}, {"kid", BadgeMatches50, false},
		{"p1", BadgeFirstMatch, true}, {"p1", BadgeBeatNo1, false},
		{"wk", BadgeEveryWeek, true}, {"wk2", BadgeEveryWeek, true}, {"wk3", BadgeEveryWeek, false},
		{"zz", BadgeFirstMatch, false},
	} {
		if has(c.id, c.badge) != c.want {
			t.Errorf("%s %s: got %v", c.id, c.badge, !c.want)
		}
	}
	if len(e["forgotten-ab"])+len(e["forgotten-x"]) != 0 {
		t.Fatal("a deleted account earned badges")
	}
	// kid's first match: the loss at +10 h (ended 10 min later).
	if got := e["kid"][BadgeFirstMatch]; !got.Equal(start.Add(10*time.Hour + 10*time.Minute)) {
		t.Fatal(got)
	}
	// Same history, same badges (the run is repeatable).
	if again := ComputeAchievements(AchInputs{Finals: ms, Seasons: []Season{season}}); len(again["kid"]) == 0 || !again["kid"][BadgeBeatNo1].Equal(e["kid"][BadgeBeatNo1]) {
		t.Fatal("not repeatable")
	}
	// Owner: "beat the top player": only the #1 just before the match counts, not #2.
	var hs []*Match
	for k := 1; k <= 5; k++ {
		at := start.Add(time.Duration(k) * time.Hour)
		hs = append(hs, achM(int64(100+k), "one", "x"+strconv.Itoa(k), 1, 0, at, true, 1200+float64(k)*20, 990),
			achM(int64(200+k), "two", "y"+strconv.Itoa(k), 1, 0, at.Add(time.Minute), true, 1150+float64(k)*20, 990))
	}
	hs = append(hs, achM(301, "c", "two", 2, 1, start.Add(10*time.Hour), true, 1010, 1240), achM(302, "d", "one", 2, 1, start.Add(11*time.Hour), true, 1010, 1290),
		achM(303, "x1", "two", 0, 1, start.Add(12*time.Hour), true, 990, 1250)) // a loss to #2 earns nothing either (batch 48: rated)
	h := ComputeAchievements(AchInputs{Finals: hs})
	if _, ok := h["d"][BadgeBeatNo1]; !ok {
		t.Fatal("beat #1: no badge", h["d"])
	}
	if _, ok := h["c"][BadgeBeatNo1]; ok {
		t.Fatal("beat #2: badge")
	}
	if b, _ := BadgeByID(BadgeBeatNo1); b.Name != "Beat the #1 player" {
		t.Fatal(b)
	}
	if l := BadgesLine(map[string]bool{BadgeChampion: true, BadgeFirstMatch: true}); l != "Badges: First match · Tournament champion" {
		t.Fatal(l)
	}
}

func TestTournamentFinalists(t *testing.T) {
	de := &Tournament{Format: FormatDoubleElim}
	if f := TournamentFinalists(de, nil, []*TMatch{{Bracket: BracketFinal, State: TMDone, A: "a", B: "b", Winner: "b"}}); len(f) != 2 {
		t.Fatal(f)
	}
	sw := &Tournament{Format: FormatSwiss}
	ps := []TPlayer{{ID: "a", Rating: 1000}, {ID: "b", Rating: 1100, Dropped: true}, {ID: "c", Rating: 900}}
	ms := []*TMatch{{Bracket: BracketSwiss, State: TMDone, A: "b", B: "a", Winner: "b"}, {Bracket: BracketSwiss, State: TMDone, A: "a", B: "c", Winner: "a"}}
	if f := TournamentFinalists(sw, ps, ms); len(f) != 2 || f[0] != "a" || f[1] != "c" {
		t.Fatal(f) // b dropped
	}
}

func TestWeeklyHighlights(t *testing.T) {
	start := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	rated := func(id int64, a, c string, sa, sb int, at time.Time, beforeA, beforeB float64, da, db int) *Match {
		m := achM(id, a, c, sa, sb, at, true, beforeA+float64(da), beforeB+float64(db))
		m.DeltaA, m.DeltaB = da, db
		return m
	}
	ms := []*Match{
		rated(1, "low", "high", 2, 0, start, 950, 1150, 30, -30), // upset by 200
		rated(2, "low", "mid", 1, 0, start.Add(time.Hour), 980, 1000, 20, -20),
		rated(3, "high", "low", 1, 0, start.Add(2*time.Hour), 1120, 1000, 10, -10),   // low's streak ends at 2
		rated(4, "hidden", "high", 3, 0, start.Add(3*time.Hour), 800, 1200, 40, -40), // bigger, but hidden
		achM(5, "mid", "high", 1, 0, start.Add(4*time.Hour), false, 0, 0),
	}
	keep := func(id string) bool { return id != "hidden" }
	w := WeeklyStats(ms, []string{"new1", "hidden", "new1"}, []Achievement{{DiscordID: "low", Badge: BadgeFirstMatch},
		{DiscordID: "low", Badge: BadgeStreak5}, {DiscordID: "hidden", Badge: BadgeFirstMatch}}, keep)
	if w.Active != "high" || w.ActiveN != 4 {
		t.Fatal("active", w.Active, w.ActiveN)
	}
	if w.UpsetW != "low" || w.UpsetL != "high" || w.UpsetGap != 200 {
		t.Fatal("upset", w)
	}
	if w.Streak != "low" || w.StreakN != 2 {
		t.Fatal("streak", w.Streak, w.StreakN)
	}
	if len(w.NewPlayers) != 1 || len(w.NewBadgeOrder) != 1 {
		t.Fatal(w.NewPlayers, w.NewBadgeOrder)
	}
	e := HighlightsEmbed(w)
	for _, want := range []string{"<@high> · 4 matches", "<@low> beat <@high> (rated 200 higher)", "<@low> · 2 wins in a row",
		"New players:** <@new1>", "<@low>: First match, 5 wins in a row"} {
		if !strings.Contains(e.Description, want) {
			t.Fatalf("%q missing: %s", want, e.Description)
		}
	}
	if strings.Contains(e.Description, "hidden") {
		t.Fatal(e.Description)
	}
	if HighlightsEmbed(WeeklyStats(nil, nil, nil, keep)) != nil {
		t.Fatal("empty week embed")
	}
}

func TestSeasonRecap(t *testing.T) {
	start := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	m1 := achM(1, "a", "b", 2, 0, start, true, 1030, 1070)
	m1.DeltaA, m1.DeltaB = 30, -30 // a (1000) beat b (1100)
	ms := []*Match{m1}
	for k := 0; k < 3; k++ {
		ms = append(ms, achM(int64(10+k), "c", "d", 1, 0, start.Add(time.Duration(k+1)*time.Hour), false, 0, 0))
	}
	ms = append(ms, achM(20, "e", "hid", 0, 0, start.Add(5*time.Hour), false, 0, 0))
	ms[len(ms)-1].Report.Outcome = sc(0, 0, 2) // two draws
	in := RecapInputs{Finals: ms, Levels: map[string]int{"a": 3, "c": 5, "champ": 9}, Champions: map[string]string{"d": "Winter *Cup*"},
		Finalists: map[string]string{"b": "Winter *Cup*"}}
	lines := SeasonRecap(in, func(id string) bool { return id != "hid" })
	got := map[string]RecapLine{}
	for _, l := range lines {
		got[l.ID] = l
	}
	if len(lines) != 5 || lines[0].ID != "c" || got["c"].Level != 5 || got["c"].Matches != 3 || got["c"].Best != "3 wins in a row" {
		t.Fatal(lines)
	}
	if got["a"].Best != "beat a player rated 100 higher" || got["d"].Best != "won Winter \\*Cup\\*" ||
		got["b"].Best != "finalist in Winter \\*Cup\\*" || got["e"].Best != "played this season" || got["e"].Level != 1 {
		t.Fatal(got)
	}
	if _, ok := got["champ"]; ok {
		t.Fatal("a player without a match is in the recap")
	}
	// Many players: within Discord's limits (10 embeds, 4096 each, 6000 in all), the rest counted.
	var many []RecapLine
	names := map[string]string{}
	for k := 0; k < 300; k++ {
		id := strconv.Itoa(k)
		many = append(many, RecapLine{ID: id, Level: 3, Matches: 12, Best: "4 wins in a row"})
		names[id] = strings.Repeat("N", 20)
	}
	msg := RecapMessage(2, many, names)
	total := 0
	for _, e := range msg.Embeds {
		if n := len([]rune(e.Description)); n > 4096 {
			t.Fatal(n)
		} else {
			total += n
		}
	}
	if len(msg.Embeds) > 10 || total > 6000 || !strings.Contains(msg.Embeds[len(msg.Embeds)-1].Description, "more players") {
		t.Fatal(len(msg.Embeds), total)
	}
	if len(msg.AllowedMentions.Parse) != 0 || strings.Contains(msg.Content, "<@") {
		t.Fatal("recap may ping")
	}
}

func TestTierFor(t *testing.T) {
	tiers := DefaultTiers
	for _, c := range []struct {
		r    float64
		opps int // batch 42: established = 5 different opponents
		want int
	}{{900, 5, 0}, {999.6, 5, 1}, {1000, 5, 1}, {1150, 9, 2}, {1300, 5, 3}, {1300, 4, -1}} {
		if got := TierFor(tiers, &PlayerRating{Rating: c.r, Rated: 20, Opponents: c.opps}, DefaultRatingRules(nil)); got != c.want {
			t.Errorf("%v/%d: %d", c.r, c.opps, got)
		}
	}
	if TierFor(tiers, nil, DefaultRatingRules(nil)) != -1 {
		t.Fatal("nil")
	}
	c := &Config{Guilds: []GuildConfig{{GuildID: "100000000000000001", Main: true}}}
	if c.TiersIn("100000000000000001") || len(c.TierList()) != 4 {
		t.Fatal("tiers must be off by default")
	}
	c.RatingTiers = TiersConfig{Guilds: map[string]bool{"100000000000000001": true}, Tiers: []Tier{{"A", 0}, {"A", 0}}}
	if len(c.validateBatch17b()) != 2 {
		t.Fatal(c.validateBatch17b())
	}
}

func TestFindErrorCodes(t *testing.T) {
	known := func(c string) bool { _, _, ok := LookupError(c); return ok }
	got := FindErrorCodes("got 86420 then 60000,86420! fc 123456 789012, phone 5551234567, 020110 and 12345", known, 5)
	if strings.Join(got, " ") != "86420 60000 020110" {
		t.Fatal(got)
	}
	if out := ExplainText("hello 99", nil, known); !strings.HasPrefix(out, "No error code in that message.") {
		t.Fatal(out)
	}
	out := ExplainText("I get 86420", func(c string) string { return ErrorTextURL(c, "", DefaultRestoreURL) }, known)
	if !strings.Contains(out, "Error 86420") {
		t.Fatal(out)
	}
}

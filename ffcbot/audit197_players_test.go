package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 197 (bot audit): linking, the board, the profile and the leaderboard.

func TestAudit197FullWidthFriendCode(t *testing.T) {
	text, _, ok := ReadBack("１２３４５６　７８９０１２")
	if !ok || !strings.Contains(text, "# 123456 789012") {
		t.Fatal(text)
	}
	_, comps, ok := ReadBack("１２")
	if raw, _ := json.Marshal(comps); ok || !strings.Contains(string(raw), "ux:p:link") {
		t.Fatal("no way to try again", comps)
	}
}

// New code while no new one can be had: the card with the code that is being typed in comes back.
func TestAudit197NewCodeKeepsTheOldOne(t *testing.T) {
	b, fd, fs := b17Bot(t)
	press := func(content string) string {
		i := b31Prompt(testMain, member("111"), "ux:lk:n:111:210987654321")
		i.Message.Flags = discordgo.MessageFlagsEphemeral
		i.Message.Content = content
		i.Message.Components = LinkStepsButtons("111", 9, time.Unix(1800000000, 0), "999100000123", "210987654321")
		b.onInteraction(b.s, i)
		return b55Calls(fd.take())
	}
	fs.answers["/api/ffc/bot/link/start"] = answer(429, `{"error":"too_many_requests"}`)
	card := "**Link Nate**\n# 999100 000123"
	out := press(card)
	if !strings.Contains(out, "999100 000123") || !strings.Contains(out, "ux:lk:c:111:9:") {
		t.Fatal(out)
	}
	// Pressed again: one error, not two.
	fs.answers["/api/ffc/bot/link/start"] = answer(500, `{"error":"database_error"}`)
	out = press(linkErrors["too_many_requests"] + "\n\n" + card)
	if strings.Contains(out, linkErrors["too_many_requests"]) || !strings.Contains(out, linkNoAnswerText) || !strings.Contains(out, "999100 000123") {
		t.Fatal(out)
	}
}

func TestAudit197ProfileCard(t *testing.T) {
	c := ProfileCard{Name: "Nate", Level: 1, PlaytimeOK: true, Rating: 1000, MinN: 5, MinS: 600, Mode: cardCasual}
	if h := c.Headline(); !strings.Contains(h, "**Casual** ·") || strings.Contains(h, " won") || strings.Contains(h, "leaderboard") {
		t.Fatal(h)
	}
	c.Mode = cardRanked
	if h := c.Headline(); !strings.Contains(h, "**Ranked** · **Rating 1000** · no rated match yet") || !strings.Contains(h, "rated matches (10+ min) vs 5") {
		t.Fatal(h)
	}
	// Inactive, but never on the leaderboard: not told to get back on it.
	c.Rated, c.Opponents, c.Inactive = 1, 1, true
	if h := c.Headline(); strings.Contains(h, "get back") || !strings.Contains(h, "not on the leaderboard yet") {
		t.Fatal(h)
	}
	c.Opponents = 5
	if h := c.Headline(); !strings.Contains(h, "get back on the leaderboard") {
		t.Fatal(h)
	}
	c.HideXP = true
	if h := c.Headline(); strings.Contains(h, "leaderboard") {
		t.Fatal(h)
	}
}

func TestAudit197EmptyBoard(t *testing.T) {
	d := BoardData{Need: 5, MinS: 600}
	if s := BoardText(d, BoardQuery{Tier: "A"}, "1"); !strings.Contains(s, "It takes rated A tier matches (10+ min) vs 5 different players.") {
		t.Fatal(s)
	}
	if s := BoardText(d, BoardQuery{}, "1"); !strings.Contains(s, "It takes rated matches (10+ min) vs 5 different players.") {
		t.Fatal(s)
	}
	if c := BoardComponents(BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: "1"}, 0); len(c) != 1 {
		t.Fatal(c)
	}
}

// A season of 13 weeks and a day: 13 weeks of play are every week. A match that gives no badge doesn't fill a week.
func TestAudit197EveryWeek(t *testing.T) {
	start := time.Date(2027, 7, 1, 10, 0, 0, 0, time.UTC)
	week := 7 * 24 * time.Hour
	rules := DefaultRatingRules(nil)
	rules.SamePerson = func(a, b string) bool { return pairKey(a, b) == pairKey("c", "d") }
	var ms []*Match
	for k := 0; k < 13; k++ {
		at := start.Add(time.Duration(k)*week + time.Hour)
		ms = append(ms, achM(int64(k+1), "a", "b", 1, 0, at, false, 0, 0), achM(int64(k+101), "c", "d", 1, 0, at, false, 0, 0))
	}
	in := AchInputs{Finals: ms, Seasons: []Season{{N: 3, Start: start, End: start.Add(13*week + 25*time.Hour)}}, Rules: &rules}
	e := ComputeAchievements(in)
	if _, ok := e["a"][BadgeEveryWeek]; !ok {
		t.Fatal("13 full weeks give no badge")
	}
	if len(e["c"]) != 0 {
		t.Fatal("one person's two accounts got a badge", e["c"])
	}
	in.Finals = ms[2:] // the first week is missing
	if _, ok := ComputeAchievements(in)["a"][BadgeEveryWeek]; ok {
		t.Fatal("a week without a match")
	}
}

func TestAudit197MatchListWords(t *testing.T) {
	m := &Match{ID: 1, A: "1", B: "2", Report: Report{State: StateWaiting, ClaimA: sc(2, 0, 0)}}
	if l := HistoryLine(m, "1", ""); !strings.Contains(l, "waiting for the second score") {
		t.Fatal(l)
	}
	m.Report.ClaimB = sc(0, 2, 0)
	if l := HistoryLine(m, "1", ""); !strings.Contains(l, "the scores differ") || matchStateText(m) != "scores differ" {
		t.Fatal(l, matchStateText(m))
	}
	m.Report = Report{State: StateDisputed, DisputedBy: "2"}
	if l := HistoryLine(m, "1", ""); strings.Contains(l, "differ") || strings.Contains(matchStateText(m), "differ") {
		t.Fatal(l, matchStateText(m))
	}
}

func TestAudit197HighlightTies(t *testing.T) {
	m := achM(1, "1", "2", 2, 0, time.Unix(1800000000, 0), false, 0, 0)
	w := WeeklyStats([]*Match{m}, []string{"1"}, []Achievement{{DiscordID: "1", Badge: BadgeFirstLink}, {DiscordID: "1", Badge: BadgeFirstMatch}}, func(string) bool { return true })
	d := HighlightsEmbed(w).Description
	if !strings.Contains(d, "**Most active:** <@1>, <@2> · 1 match each") || strings.Contains(d, "Linked a friend code") || !strings.Contains(d, "<@1>: First match") {
		t.Fatal(d)
	}
}

func TestAudit197LooseVivosaurNames(t *testing.T) {
	for _, n := range []string{"trex", "T REX", "t-rex"} {
		if v, ok := roster.Lookup(n); !ok || v.Short != "T-Rex" {
			t.Fatal(n, v)
		}
	}
	for _, v := range roster.List {
		if got, ok := roster.Lookup(v.Short); !ok || got.Row != v.Row {
			t.Fatal(v.Short, got)
		}
	}
}

// The battle-ping role: made with no permissions; a copy of @everyone's from before is cleared; Delete my data takes it away.
func TestAudit197PingRole(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	roles := "GET /api/v9/guilds/" + testMain + "/roles"
	rd.set(roles, 200, `[{"id":"`+testMain+`","name":"@everyone","permissions":"1024"}]`)
	rd.set("POST /api/v9/guilds/"+testMain+"/roles", 200, `{"id":"ping1","name":"Battle pings"}`)
	if id := b.lfbRole(ctx, testMain, true); id != "ping1" {
		t.Fatal(id)
	}
	if c := callsTo(rd.take(), "POST", "/guilds/"+testMain+"/roles"); len(c) != 1 || !strings.Contains(c[0].Body, `"permissions":"0"`) {
		t.Fatal(c)
	}
	rd.set(roles, 200, `[{"id":"`+testMain+`","name":"@everyone","permissions":"1024"},{"id":"ping1","name":"Battle pings","permissions":"1024"}]`)
	_ = s.SetMeta(ctx, "lfb_role:"+testMain, "") // the stored id is lost: found by its name
	if id := b.lfbRole(ctx, testMain, true); id != "ping1" {
		t.Fatal(id)
	}
	calls := rd.take()
	if c := callsTo(calls, "PATCH", "/guilds/"+testMain+"/roles/ping1"); len(c) != 1 || !strings.Contains(c[0].Body, `"permissions":"0"`) {
		t.Fatal(sentText(calls))
	}
	rd.set("GET /api/v9/guilds/"+testMain+"/members/111", 200, `{"user":{"id":"111"},"roles":["ping1"]}`)
	rd.set("GET /api/v9/guilds/"+testMain+"/members/222", 200, `{"user":{"id":"222"},"roles":[]}`)
	if on, off := b.pingServers(ctx, "111"), b.pingServers(ctx, "222"); len(on) != 1 || on[testMain] != "ping1" || len(off) != 0 {
		t.Fatal(on, off)
	}
	rd.take()
	b.dropPingRoles(ctx, "111")
	if c := callsTo(rd.take(), "DELETE", "/guilds/"+testMain+"/members/111/roles/ping1"); len(c) != 1 {
		t.Fatal(c)
	}
}

func TestAudit197RestoresToUndo(t *testing.T) {
	_, _, _, s := bot17b(t)
	ctx := context.Background()
	for _, d := range []struct {
		ref          int64
		kind, action string
	}{{1, RestoreKindClose, "resolve"}, {2, RestoreKindClose, "dismiss"}, {3, RestoreKindClose, "resolve"}, {3, RestoreKindUndo, "undo"}} {
		if _, ok, err := s.ClaimRestoreDecision(ctx, d.ref, d.kind, d.action, "9", testMain); !ok || err != nil {
			t.Fatal(d, ok, err)
		}
	}
	if ds, err := s.RestoresToUndo(ctx, 25); err != nil || len(ds) != 1 || ds[0].Ref != 1 {
		t.Fatal(ds, err)
	}
}

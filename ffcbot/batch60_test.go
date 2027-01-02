package main

import (
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 60 unit tests: finding battles (find60.go).

func b60Row(t *testing.T, c discordgo.MessageComponent) []discordgo.MessageComponent {
	t.Helper()
	r, ok := c.(discordgo.ActionsRow)
	if !ok {
		t.Fatalf("not a row: %#v", c)
	}
	if len(r.Components) > 3 {
		t.Fatalf("more than 3 in a row: %d", len(r.Components))
	}
	return r.Components
}

// P8: the challenger's card: a tier select (any + the match tiers) and [Send challenge] [Don't send]; the ids carry
// both players and the tier.
func TestBatch60ChallengeCard(t *testing.T) {
	text, comps := ChallengeCard("111", "222", "Tyra_*", "")
	if !strings.Contains(text, "**Challenge Tyra\\_\\* to a battle?**") || strings.Count(text, "\n") > 4 || !strings.Contains(text, "15 minutes") {
		t.Fatal(text)
	}
	for _, bad := range []string{"press", "click", "tap"} {
		if strings.Contains(strings.ToLower(text), bad) {
			t.Fatal(bad, text)
		}
	}
	if len(comps) != 2 {
		t.Fatal(len(comps))
	}
	sel := b60Row(t, comps[0])[0].(discordgo.SelectMenu)
	if sel.CustomID != "x60:ct:111:222" || len(sel.Options) != 1+len(FormatTiers) || !sel.Options[0].Default || sel.Options[0].Value != "any" {
		t.Fatal(sel)
	}
	btns := b60Row(t, comps[1])
	if btns[0].(discordgo.Button).CustomID != "x60:cs:111:222:any" || btns[0].(discordgo.Button).Label != "Send challenge" ||
		btns[1].(discordgo.Button).CustomID != "x60:cx:111" || btns[1].(discordgo.Button).Label != "Don't send" {
		t.Fatal(btns)
	}
	_, comps = ChallengeCard("111", "222", "Tyra", "S+")
	if b60Row(t, comps[1])[0].(discordgo.Button).CustomID != "x60:cs:111:222:S+" {
		t.Fatal(comps)
	}
	for _, o := range b60Row(t, comps[0])[0].(discordgo.SelectMenu).Options {
		if o.Default != (o.Value == "S+") {
			t.Fatal(o)
		}
	}
	if !validChallengeTier("") || !validChallengeTier("A") || validChallengeTier("Z") || validChallengeTier("A tier") {
		t.Fatal("tier check")
	}
}

// P8: the post mentions only the challenged player (the challenger is a name); the end texts have no mention.
func TestBatch60ChallengePostTexts(t *testing.T) {
	exp := time.Unix(1700000000, 0)
	post := ChallengePostText("Nate", "222", "A", exp)
	if !strings.HasPrefix(post, "**Nate** challenges <@222> to a battle (A tier). Answer <t:1700000000:R>.") || strings.Count(post, "<@") != 1 ||
		strings.Count(post, "\n") > 4 {
		t.Fatal(post)
	}
	if !strings.Contains(ChallengePostText("<@999>", "222", "", exp), "(any tier)") || strings.Contains(ChallengePostText("<@999>", "222", "", exp), "<@999>") {
		t.Fatal("name not escaped")
	}
	btns := b60Row(t, ChallengeButtons(12)[0])
	if btns[0].(discordgo.Button).CustomID != "x60:ca:12" || btns[0].(discordgo.Button).Label != "Accept" ||
		btns[1].(discordgo.Button).CustomID != "x60:cn:12" || btns[1].(discordgo.Button).Label != "Not now" {
		t.Fatal(btns)
	}
	for state, want := range map[string]string{"accepted": "**Tyra** accepted **Nate**'s challenge (A tier).", "declined": "not this time",
		"expired": "no answer in time"} {
		got := ChallengeEndText(state, "Nate", "Tyra", "A")
		if !strings.Contains(got, want) || strings.Contains(got, "<@") {
			t.Fatal(state, got)
		}
	}
	if b60Row(t, FriendCodesButton(12)[0])[0].(discordgo.Button).CustomID != "x60:cf:12" {
		t.Fatal("friend codes id")
	}
	codes := FriendCodesText("Nate", []Profile{{Name: "Toto", FriendCode: "123456789012"}, {Name: "Alt", FriendCode: "210987654321"},
		{Name: "Third", FriendCode: "111111111111"}}, []Profile{{Name: "Tyra", FriendCode: "999999999999"}})
	if !strings.Contains(codes, "**Nate**: Toto `123456 789012` · Alt `210987 654321`") || strings.Contains(codes, "Third") ||
		!strings.Contains(codes, "**You**: `999999 999999`") || strings.Count(codes, "\n") > 4 {
		t.Fatal(codes)
	}
	// One refusal text whatever the reason (hidden, pings off, banned): no setting shows.
	if r := ChallengeRefusedText("Tyra"); !strings.Contains(r, "You can't challenge **Tyra** right now:") || strings.Contains(r, "hid") {
		t.Fatal(r)
	}
}

// P8 limits: one open challenge per player, 10 minutes between two sent and two received, 24 hours after Not now.
func TestBatch60ChallengeLimits(t *testing.T) {
	now := time.Unix(1700000000, 0)
	if s := ChallengeLimitText(ChallengeLimits{}, "111", "Tyra", now); s != "" {
		t.Fatal(s)
	}
	open := &Challenge{From: "111", To: "333", ExpiresAt: now.Add(5 * time.Minute)}
	for _, c := range []struct {
		l    ChallengeLimits
		want string
	}{
		{ChallengeLimits{OpenFrom: open}, "Your challenge is still waiting"},
		{ChallengeLimits{OpenFrom: &Challenge{From: "333", To: "111", ExpiresAt: now}}, "Someone challenged you"},
		{ChallengeLimits{DeclinedAt: now.Add(-23 * time.Hour)}, "**Tyra** said not now. You can challenge them again <t:"},
		{ChallengeLimits{LastSent: now.Add(-9 * time.Minute)}, "You can send another challenge <t:"},
		{ChallengeLimits{OpenTo: &Challenge{From: "444", To: "222", ExpiresAt: now}}, "**Tyra** already has a challenge waiting"},
		{ChallengeLimits{LastGot: now.Add(-9 * time.Minute)}, "**Tyra** was just challenged"},
	} {
		if s := ChallengeLimitText(c.l, "111", "Tyra", now); !strings.Contains(s, c.want) {
			t.Fatal(c.want, s)
		}
	}
	for _, l := range []ChallengeLimits{{DeclinedAt: now.Add(-25 * time.Hour)}, {LastSent: now.Add(-11 * time.Minute)}, {LastGot: now.Add(-10 * time.Minute)}} {
		if s := ChallengeLimitText(l, "111", "Tyra", now); s != "" {
			t.Fatal(l, s)
		}
	}
}

// P9: the stay buttons (3 in a row, the current one greyed out) and the answer.
func TestBatch60StayButtons(t *testing.T) {
	rows := LFBStayButtons("111", 30)
	btns := b60Row(t, rows[0])
	labels := []string{"30 min", "1 hour", "2 hours"}
	if bt := b60Row(t, rows[1])[0].(discordgo.Button); len(btns) != 3 || bt.Label != "Stop looking" || bt.CustomID != "lfb:off:here" {
		t.Fatal(btns)
	}
	for k, c := range btns {
		bt := c.(discordgo.Button)
		if bt.Label != labels[k] || bt.CustomID != "x60:st:111:"+[]string{"30", "60", "120"}[k] || bt.Disabled != (k == 0) {
			t.Fatal(bt)
		}
	}
	if s := LFBStayText(120, time.Unix(1700000000, 0)); !strings.Contains(s, "for 2 hours, until <t:1700000000:t>") || strings.Count(s, "\n") > 4 {
		t.Fatal(s)
	}
	if stayWords(30) != "30 minutes" || stayWords(60) != "1 hour" {
		t.Fatal(stayWords(30), stayWords(60))
	}
}

// P12: an empty board says when most players are usually on; a board with players, or without data, doesn't.
func TestBatch60BusyLine(t *testing.T) {
	busy := "<t:1:t>–<t:2:t>"
	out := LFBBoardTextBusy(nil, nil, 3, busy)
	if !strings.Contains(out, "Nobody is looking") || !strings.Contains(out, "Most players are usually on <t:1:t>–<t:2:t>.") {
		t.Fatal(out)
	}
	if strings.Contains(LFBBoardText(nil, nil, 3), "Most players") {
		t.Fatal("line without data")
	}
	es := []LFBEntry{{DiscordID: "1", FriendCode: "123456789012", Since: time.Unix(1700000000, 0)}}
	if strings.Contains(LFBBoardTextBusy(es, map[string]string{"1": "Nate"}, 3, busy), "Most players") {
		t.Fatal("line on a board with players")
	}
	// The hours come from the weekly post's counts (no per-player data): every hour sampled for 7 days.
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, bestTimeLoc)
	m := map[string]HourBucket{}
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			n := 1
			if h == 21 || h == 22 {
				n = 9
			}
			m[time.Date(2026, 12, 17-d, h, 0, 0, 0, bestTimeLoc).Format("2006-01-02T15")] = HourBucket{Sum: n * 60, N: 60}
		}
	}
	b := &Bot{now: func() time.Time { return now }}
	b.online.loaded, b.online.buckets = true, m
	want := BestTimeLocal(21, now)
	if got := b.busyHours(); got != want || !strings.HasPrefix(got, "<t:") {
		t.Fatal(got, want)
	}
	b.online.buckets = map[string]HourBucket{}
	if got := b.busyHours(); got != "" {
		t.Fatal(got)
	}
}

// P8: the board's select lists the players looking, never one hidden from leaderboards; none: no select.
func TestBatch60BoardSelect(t *testing.T) {
	es := []LFBEntry{{DiscordID: "1", Name: "Nate"}, {DiscordID: "2", Name: "Tyra", Tier: "A tier"}, {DiscordID: "3", Name: "Hid"}}
	rows := lfbChallengeSelect(es, map[string]string{"1": "Nate D"}, map[string]bool{"3": true})
	sel := b60Row(t, rows[0])[0].(discordgo.SelectMenu)
	if sel.CustomID != "x60:cb" || len(sel.Options) != 2 || sel.Options[0].Label != "Nate D" || sel.Options[0].Description != "any tier" ||
		sel.Options[1].Value != "2" || sel.Options[1].Description != "A tier" {
		t.Fatal(sel.Options)
	}
	if lfbChallengeSelect(es[2:], nil, map[string]bool{"3": true}) != nil || lfbChallengeSelect(nil, nil, nil) != nil {
		t.Fatal("select with nobody to challenge")
	}
	var many []LFBEntry
	for k := 0; k < 30; k++ {
		many = append(many, LFBEntry{DiscordID: string(rune('a' + k)), Name: "x"})
	}
	if n := len(lfbChallengeSelect(many, nil, nil)[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu).Options); n != 25 {
		t.Fatal(n)
	}
}

// P3: the reminder names the match, mentions only the silent player and says when it becomes final.
func TestBatch60ScoreReminderText(t *testing.T) {
	at := time.Unix(1700000000, 0)
	m := &Match{ID: 12, A: "111", B: "222"}
	m.Report = Report{State: StateWaiting, FirstAt: at}
	s := ScoreReminderText(m, "222", "Nate")
	if !strings.HasPrefix(s, "<@222> your match `#12` vs **Nate** is waiting for your score.") || strings.Count(s, "<@") != 1 ||
		!strings.Contains(s, ts(at.Add(ReportWindow), "R")) || !strings.Contains(s, "Select **Agree** or **Report score**") {
		t.Fatal(s)
	}
}

// P46: [Challenge someone] after linking, in a row of 3; the help mentions challenges and the stay choice.
func TestBatch60LinkedNext(t *testing.T) {
	btns := b60Row(t, LinkedNextButtons(false)[0])
	if len(btns) != 3 || btns[1].(discordgo.Button).CustomID != "x60:cp" || btns[1].(discordgo.Button).Label != "Challenge someone" {
		t.Fatal(btns)
	}
	if !strings.Contains(LinkedText("Nate"), "find a battle or challenge someone") {
		t.Fatal(LinkedText("Nate"))
	}
	row := ChallengePickRow("111")[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if row.MenuType != discordgo.UserSelectMenu || row.CustomID != "x60:cu:111" {
		t.Fatal(row)
	}
	if bt := ChallengePlayerButton("222", "Tyra").(discordgo.Button); bt.Label != "Challenge Tyra" || bt.CustomID != "x60:pc:222" {
		t.Fatal(bt)
	}
}

// Permissions without a database: someone else's card, stay buttons or member pick, and broken ids, change nothing.
func TestBatch60Permissions(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	for _, c := range []struct{ id, want string }{
		{"x60:cs:111:222:any", NotYourButtonText},
		{"x60:cx:111", NotYourButtonText},
		{"x60:st:111:60", NotYourButtonText},
		{"x60:st:333:45", StaleButtonText},
		{"x60:st:333:abc", StaleButtonText},
		{"x60:cs:111:222:Z", StaleButtonText},
		{"x60:cs:1x1:222:any", StaleButtonText},
		{"x60:ca:abc", StaleButtonText},
		{"x60:zz", StaleButtonText},
		{"x60:pc:abc", StaleButtonText},
	} {
		b.onInteraction(b.s, button(testMain, member("333"), c.id))
		if out := sentText(fd.take()); !strings.Contains(out, c.want) || !strings.Contains(out, `"flags":64`) {
			t.Fatal(c.id, out)
		}
	}
	b.onInteraction(b.s, selectMenu(testMain, member("333"), "x60:ct:111:222", true, "A"))
	if out := sentText(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("333"), "x60:cu:111", true, "222"))
	if out := sentText(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	// The member pick after [Challenge someone] is the presser's own.
	b.onInteraction(b.s, button(testMain, member("333"), "x60:cp"))
	if out := sentText(fd.take()); !strings.Contains(out, "x60:cu:333") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// The tier select redraws the presser's own card in place.
	b.onInteraction(b.s, selectMenu(testMain, member("111"), "x60:ct:111:222", true, "B"))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "x60:cs:111:222:B") {
		t.Fatal(out)
	}
	// Bots can't be challenged.
	b.onInteraction(b.s, menu(testMain, member("111"), ChallengeMenu, discordgo.UserApplicationCommand, "9",
		&discordgo.ApplicationCommandInteractionDataResolved{Users: map[string]*discordgo.User{"9": {ID: "9", Bot: true}}}))
	if out := sentText(fd.take()); !strings.Contains(out, "Bots don't battle") {
		t.Fatal(out)
	}
}

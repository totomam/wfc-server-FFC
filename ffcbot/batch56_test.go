package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 56 (owner-approved "Do now" items of the 2026-12-17 audit): players help themselves. Database tests are in
// batch56_db_test.go (FFCBOT_TEST_PG).

// whatElseAll: the What else intro and every answer (batch 56), for the text checks.
func whatElseAll() string {
	parts := []string{WhatElseIntro}
	for _, t := range whatElseTopics {
		_, a, _ := WhatElseAnswer(t.Value)
		parts = append(parts, "**"+t.Label+"**", a)
	}
	return strings.Join(parts, "\n")
}

// b56Limits: Discord's limits and the owner's phone rule (3 buttons a row) on a message's components.
func b56Limits(t *testing.T, what string, comps []discordgo.MessageComponent) {
	t.Helper()
	if len(comps) > 5 {
		t.Fatalf("%s: %d rows", what, len(comps))
	}
	for _, r := range comps {
		row := r.(discordgo.ActionsRow).Components
		if len(row) > 3 {
			t.Fatalf("%s: %d buttons in a row", what, len(row))
		}
		for _, c := range row {
			switch x := c.(type) {
			case discordgo.Button:
				if len([]rune(x.Label)) > 80 || len(x.CustomID) > 100 || x.Label == "" {
					t.Fatalf("%s: %+v", what, x)
				}
				if strings.Contains(strings.ToLower(x.Label), "press") || strings.Contains(strings.ToLower(x.Label), "click") {
					t.Fatalf("%s: %q", what, x.Label)
				}
			case discordgo.SelectMenu:
				if len(x.Options) > 25 || len(x.CustomID) > 100 {
					t.Fatalf("%s: menu %+v", what, x)
				}
				for _, o := range x.Options {
					if len([]rune(o.Label)) > 100 || len(o.Value) > 100 {
						t.Fatalf("%s: option %+v", what, o)
					}
				}
			}
		}
	}
	raw, _ := json.Marshal(comps)
	if hasEmoji(string(raw)) {
		t.Fatalf("%s: emoji", what)
	}
}

// U3 (WR-W3), P29: the panel in rows of three, then the Help menu; the season countdown as a Discord time.
func TestBatch56PanelLayout(t *testing.T) {
	end := time.Date(2027, 4, 1, 10, 0, 0, 0, time.UTC)
	m := PanelMessageSeason("3 online · 1 battling", Season{N: 1, End: end})
	b56Limits(t, "panel", m.Components)
	want := [][]string{{"Link my game", "My matches", "Find a battle"}, {"My friend code", "Leaderboard", "My settings"}}
	ids := [][]string{{"ux:p:link", "ux:p:mm", "ux:p:lfb"}, {"ux:p:code", "ux:p:lb", "ux:p:set"}}
	if len(m.Components) != 3 {
		t.Fatal(m.Components)
	}
	for r := 0; r < 2; r++ {
		row := m.Components[r].(discordgo.ActionsRow).Components
		for k, c := range row {
			if bt := c.(discordgo.Button); bt.Label != want[r][k] || bt.CustomID != ids[r][k] {
				t.Fatal(r, k, bt)
			}
		}
	}
	menu := m.Components[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	var labels []string
	for _, o := range menu.Options {
		labels = append(labels, o.Label)
	}
	if menu.Placeholder != "Help…" || strings.Join(labels, "|") !=
		"How it works|Connection help|Levels and seasons|Tournaments|Vivosaurs and tier list|What the bot keeps|What else can I do?" {
		t.Fatal(labels)
	}
	d := m.Embeds[0].Description
	if !strings.HasSuffix(d, fmt.Sprintf("\n-# Season 1 ends <t:%d:R>", end.Unix())) || strings.Count(d, "\n")+1 > 5 {
		t.Fatal(d)
	}
	if strings.Contains(PanelMessage("x").Embeds[0].Description, "Season") || SeasonEndsLine(Season{}) != "" {
		t.Fatal("season line without a season")
	}
	// The bot's own panel carries the configured season.
	b, _, _ := b17Bot(t)
	if d := b.panelMessage("").Embeds[0].Description; !strings.Contains(d, "-# Season ") || !strings.Contains(d, " ends <t:") {
		t.Fatal(d)
	}
}

// U3: the Help menu answers privately (a new private message from the public panel); What else is its last entry.
func TestBatch56PanelHelpMenu(t *testing.T) {
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, selectMenu(testMain, member("1"), panelHelpID, false, panelHelpElse))
	out := b55Calls(fd.take())
	if !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) || !strings.Contains(out, "What else can I do?") ||
		!strings.Contains(out, `"custom_id":"ux:wf"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("1"), panelHelpID, false, HelpConnection))
	if out := b55Calls(fd.take()); !strings.Contains(out, "Connection help") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("1"), panelHelpID, false, "how"))
	if out := b55Calls(fd.take()); !strings.Contains(out, `"flags":64`) || !strings.Contains(out, helpSelectID) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("1"), panelHelpID, false, HelpMods)) // not on the menu
	if out := b55Calls(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	// The old panel buttons still answer (panels not edited yet).
	b.onInteraction(b.s, button(testMain, member("1"), "ux:p:feat"))
	if out := b55Calls(fd.take()); !strings.Contains(out, `"custom_id":"ux:wf"`) || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// An unknown ux id says so (it was silent).
	b.onInteraction(b.s, button(testMain, member("1"), "ux:zz:1"))
	if out := b55Calls(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
}

// U4: the players' feature list is a "What else can I do?" menu like How to mod: short answers, the pick kept.
func TestBatch56WhatElseMenu(t *testing.T) {
	if len(whatElseTopics) > 25 {
		t.Fatal("too many options")
	}
	seen := map[string]bool{}
	for _, tp := range whatElseTopics {
		_, a, ok := WhatElseAnswer(tp.Value)
		if !ok || seen[tp.Value] || strings.Count(a, "\n") > 2 || len(a) > 300 || hasEmoji(strings.ReplaceAll(a, "✓", "")) {
			t.Fatalf("%s: %q", tp.Value, a)
		}
		seen[tp.Value] = true
		for _, bad := range []string{"press", "click", "tap ", "Features"} { // "right-click" is the menu's name (batch 53)
			if strings.Contains(strings.ReplaceAll(strings.ToLower(a), "right-click", ""), strings.ToLower(bad)) {
				t.Fatalf("%s: %q", tp.Value, bad)
			}
		}
	}
	start := WhatElsePage("")
	if start.Content != WhatElseIntro || strings.Count(WhatElseIntro, "\n") > 4 {
		t.Fatal(start.Content)
	}
	p := WhatElsePage("find")
	b56Limits(t, "what else", p.Components)
	menu := p.Components[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if !strings.HasPrefix(p.Content, "**Find a battle**\n") || menu.CustomID != whatElseID || menu.Placeholder != "What do you want to do?" {
		t.Fatal(p.Content)
	}
	for _, o := range menu.Options {
		if o.Default != (o.Value == "find") {
			t.Fatal(o.Value)
		}
	}
	if WhatElsePage("nope").Content != WhatElseIntro {
		t.Fatal("unknown value")
	}
	// A pick on the private card turns that card (UpdateMessage).
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, selectMenu(testMain, member("1"), whatElseID, true, "settings"))
	if out := b55Calls(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "**Settings and my data**") {
		t.Fatal(out)
	}
}

// U2: the My matches card: what the other player said, a Report button each (3 a row), Last matches; 5 lines.
func TestBatch56MyMatchesCard(t *testing.T) {
	names := map[string]string{"ty": "Tyra", "bo": "Bob"}
	name := func(id string) string { return names[id] }
	m12 := &Match{ID: 12, A: "me", B: "ty", EndedAt: t0, Report: Report{State: StatePending}}
	m12.Report.ClaimB = sc(3, 1, 0) // Tyra (B) says A (me) won 3–1
	m15 := &Match{ID: 15, A: "bo", B: "me", EndedAt: t0.Add(-24 * time.Hour), Report: Report{State: StatePending}}
	text, comps := MyMatchesCard([]*Match{m12, m15}, "me", name, map[int64]string{12: "https://discord.com/channels/g/c/m"})
	want := fmt.Sprintf("**2 matches need your score**\n[#12](https://discord.com/channels/g/c/m) vs Tyra · <t:%d:R> · Tyra says you won 3–1\n"+
		"#15 vs Bob · <t:%d:R> · no score yet", t0.Unix(), t0.Add(-24*time.Hour).Unix())
	if text != want {
		t.Fatalf("%q\n%q", text, want)
	}
	b56Limits(t, "my matches", comps)
	row := comps[0].(discordgo.ActionsRow).Components
	if len(comps) != 2 || row[0].(discordgo.Button).Label != "Report #12 vs Tyra" || row[0].(discordgo.Button).CustomID != "ux:q:12:card" ||
		row[1].(discordgo.Button).Label != "Report #15 vs Bob" {
		t.Fatal(comps)
	}
	if last := comps[1].(discordgo.ActionsRow).Components[0].(discordgo.Button); last.Label != "Last matches" || last.CustomID != historyPrefix+"me:0" {
		t.Fatal(last)
	}
	// Scores differ: said so.
	m15.Report.ClaimA, m15.Report.ClaimB = sc(2, 0, 0), sc(0, 2, 0) // Bob (A) says Bob won; me (B) said I won
	if l := MyMatchLine(m15, "me", "Bob", ""); !strings.HasSuffix(l, "· scores differ: Bob says you lost 0–2") {
		t.Fatal(l)
	}
	// Many: 3 lines and "And N more", 9 buttons (3 rows of 3) and Last matches.
	var ms []*Match
	for k := int64(1); k <= 12; k++ {
		ms = append(ms, &Match{ID: k, A: "me", B: "ty", EndedAt: t0, Report: Report{State: StatePending}})
	}
	text, comps = MyMatchesCard(ms, "me", name, nil)
	if strings.Count(text, "\n")+1 > 5 || !strings.HasPrefix(text, "**12 matches need your score**") || !strings.HasSuffix(text, "-# And 9 more: select their buttons below.") {
		t.Fatal(text)
	}
	b56Limits(t, "my matches (12)", comps)
	if len(comps) != 4 {
		t.Fatal(len(comps))
	}
	// None: says so, Last matches still there.
	text, comps = MyMatchesCard(nil, "me", name, nil)
	if !strings.HasPrefix(text, "**Nothing needs your score right now.**") || len(comps) != 1 {
		t.Fatal(text)
	}
	if bt := myMatchesButton(2).(discordgo.Button); bt.Label != "My matches" || bt.CustomID != "ux:mm" {
		t.Fatal(bt)
	}
	if bt := myMatchesButton(0).(discordgo.Button); bt.Label != "My matches" {
		t.Fatal(bt)
	}
}

// P29: the season countdown on the /profile card.
func TestBatch56ProfileSeasonLine(t *testing.T) {
	end := time.Date(2027, 4, 1, 10, 0, 0, 0, time.UTC)
	c := ProfileCard{Name: "Nate", Level: 3, XP: 2250, PlaytimeOK: true, Rating: 1032, Season: Season{N: 2, End: end}}
	if h := c.Headline(); !strings.Contains(h, fmt.Sprintf("750 XP to Level 4\n-# Season 2 ends <t:%d:R>", end.Unix())) {
		t.Fatal(h)
	}
	c.Season = Season{}
	if strings.Contains(c.Headline(), "Season") {
		t.Fatal(c.Headline())
	}
}

// U1: the settings card: the values in 5 lines or fewer, buttons that say what they do, the menus, red Delete.
func TestBatch56SettingsCard(t *testing.T) {
	v := settingsView{User: "111", RankUsed: true, HomeName: "FFC Main", HomeID: "main",
		Servers: []*discordgo.ApplicationCommandOptionChoice{choice("FFC Main", "main"), choice("Offshoot", "off")},
		Games:   []Profile{{ProfileID: 5, Name: "Nate", FriendCode: "123456789012"}, {ProfileID: 6, Name: "Alt", FriendCode: "210987654321"}}}
	text, comps := SettingsCard(v)
	if text != "**Your settings**\nLeaderboards: shown · Rating role: off\nHome server: FFC Main (battle posts ping you there)" {
		t.Fatal(text)
	}
	b56Limits(t, "settings", comps)
	if len(comps) != 4 {
		t.Fatal(comps)
	}
	row := comps[0].(discordgo.ActionsRow).Components
	if row[0].(discordgo.Button).Label != "Hide me from leaderboards" || row[0].(discordgo.Button).CustomID != "ux:st:hide:111" ||
		row[1].(discordgo.Button).Label != "Turn rating role on" || row[1].(discordgo.Button).CustomID != "ux:st:rron:111" {
		t.Fatal(row)
	}
	home := comps[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if home.CustomID != "ux:st:home:111" || len(home.Options) != 2 || !home.Options[0].Default || home.Options[1].Default {
		t.Fatal(home)
	}
	ul := comps[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if ul.CustomID != "ux:st:ul:111" || ul.Placeholder != "Unlink a game…" || ul.Options[0].Description != "123456 789012" || ul.Options[0].Value != "5" {
		t.Fatal(ul)
	}
	if del := comps[3].(discordgo.ActionsRow).Components[0].(discordgo.Button); del.Style != discordgo.DangerButton || del.Label != "Delete my data…" ||
		del.CustomID != "ux:st:del:111" {
		t.Fatal(del)
	}
	// Hidden, rank role on, home server they left, games not loaded.
	v = settingsView{User: "111", Hidden: true, RankOn: true, HomeName: "Offshoot", HomeID: "off", HomeAway: true, GamesErr: true}
	text, comps = SettingsCard(v)
	if strings.Count(text, "\n")+1 > 5 || !strings.Contains(text, "Leaderboards: hidden") || !strings.Contains(text, "Rating role: on") ||
		!strings.Contains(text, "You aren't in that server") || !strings.Contains(text, "unlinking is not shown") {
		t.Fatal(text)
	}
	row = comps[0].(discordgo.ActionsRow).Components
	if row[0].(discordgo.Button).Label != "Show me on leaderboards" || row[0].(discordgo.Button).CustomID != "ux:st:show:111" ||
		row[1].(discordgo.Button).Label != "Turn rating role off" || len(comps) != 2 {
		t.Fatal(comps)
	}
	// No server uses rank roles and it's off: no rank button, no rank words; no home server.
	text, comps = SettingsCard(settingsView{User: "111"})
	if strings.Contains(text, "Rating role") || len(comps[0].(discordgo.ActionsRow).Components) != 1 || !strings.Contains(text, "Home server: none") {
		t.Fatal(text)
	}
}

// U1: only the player can use their card; old or broken ids are refused; Delete my data opens the usual prompt.
func TestBatch56SettingsPermissions(t *testing.T) {
	b, fd, fs := b17Bot(t)
	for _, id := range []string{"ux:st:hide:111", "ux:st:del:111", "ux:st:uy:111:5", "ux:st:un:111"} {
		b.onInteraction(b.s, b31Prompt(testMain, member("222"), id))
		if out := b55Calls(fd.take()); !strings.Contains(out, NotYourButtonText) || strings.Contains(out, "forget:") {
			t.Fatal(id, out)
		}
	}
	for _, id := range []string{"ux:st:hide", "ux:st:nope:111", "ux:st:uy:111", "ux:st:hide:111:x"} {
		b.onInteraction(b.s, b31Prompt(testMain, member("111"), id))
		if out := b55Calls(fd.take()); !strings.Contains(out, StaleButtonText) {
			t.Fatal(id, out)
		}
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal("the game server was asked:", r)
	}
	i := b31Prompt(testMain, member("111"), "ux:st:del:111")
	i.Message.Flags = discordgo.MessageFlagsEphemeral
	b.onInteraction(b.s, i)
	if out := b55Calls(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "**Delete your FFC BOT data?**") ||
		!strings.Contains(out, `"custom_id":"forget:111:yes"`) || !strings.Contains(out, `"custom_id":"forget:111:no"`) {
		t.Fatal(out)
	}
}

// U28: the battle pings answer says on or off and offers the way back; only its player can use it.
func TestBatch56BattlePingsReply(t *testing.T) {
	text, comps := BattlePingsReply(true, "111", "77")
	bt := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if text != "Battle pings are **on**: you get a ping in <#77> when someone starts looking, at most every 15 minutes." || bt.Label != "Turn off" || bt.CustomID != "lfb:ps:off:111" {
		t.Fatal(text, bt)
	}
	text, comps = BattlePingsReply(false, "111", "77")
	bt = comps[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if text != "Battle pings are **off**." || bt.Label != "Turn on" || bt.CustomID != "lfb:ps:on:111" {
		t.Fatal(text, bt)
	}
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, button(testMain, member("222"), "lfb:ps:off:111"))
	if out := b55Calls(fd.take()); !strings.Contains(out, NotYourButtonText) || strings.Contains(out, "/roles/") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "lfb:ps:maybe:111"))
	if out := b55Calls(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
}

// P43 (M14), P46: Check again and New code under the link steps; only the player who asked; what next once linked.
func TestBatch56LinkStatus(t *testing.T) {
	b, fd, fs := b17Bot(t)
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	exp := now.Add(11 * time.Minute)
	comps := LinkStepsButtons("111", 9, exp, "999100000123", "210987654321")
	b56Limits(t, "link steps", comps)
	row := comps[0].(discordgo.ActionsRow).Components
	check, fresh := row[0].(discordgo.Button), row[1].(discordgo.Button)
	if check.Label != "Check again" || fresh.Label != "New code" || fresh.CustomID != "ux:lk:n:111:210987654321" ||
		check.CustomID != fmt.Sprintf("ux:lk:c:111:9:%d:999100000123:210987654321", exp.Unix()) {
		t.Fatal(row)
	}
	// Someone else's buttons.
	for _, id := range []string{check.CustomID, fresh.CustomID} {
		b.onInteraction(b.s, b31Prompt(testMain, member("222"), id))
		if out := b55Calls(fd.take()); !strings.Contains(out, NotYourButtonText) {
			t.Fatal(out)
		}
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal(r)
	}
	press := func(id string) string {
		i := b31Prompt(testMain, member("111"), id)
		i.Message.Flags = discordgo.MessageFlagsEphemeral
		b.onInteraction(b.s, i)
		return b55Calls(fd.take())
	}
	// Still waiting: the time left, the code again, both buttons.
	fs.answers["/api/ffc/bot/link/status"] = answer(200, `{"request_id":9,"discord_id":"111","profile_id":5,"state":"pending"}`)
	out := press(check.CustomID)
	if !strings.Contains(out, "Waiting for you to add the code in the game: 11 minutes left") || !strings.Contains(out, "999100 000123") ||
		!strings.Contains(out, check.CustomID) || !strings.Contains(out, fresh.CustomID) {
		t.Fatal(out)
	}
	if l := LinkWaitingText("999100000123", 11*time.Minute, exp); strings.Count(l, "\n")+1 > 5 {
		t.Fatal(l)
	}
	// The 15 minutes are over: ran out, New code only.
	now = exp.Add(time.Second)
	out = press(check.CustomID)
	if !strings.Contains(out, "That code ran out.") || strings.Contains(out, "ux:lk:c:") || !strings.Contains(out, fresh.CustomID) {
		t.Fatal(out)
	}
	// Swept by the server: the same.
	fs.answers["/api/ffc/bot/link/status"] = answer(404, `{"error":"not_found"}`)
	if out := press(check.CustomID); !strings.Contains(out, "That code ran out.") {
		t.Fatal(out)
	}
	// The game server doesn't answer: the buttons stay.
	fs.answers["/api/ffc/bot/link/status"] = answer(500, `{"error":"database_error"}`)
	if out := press(check.CustomID); !strings.Contains(out, "didn't answer") || !strings.Contains(out, check.CustomID) {
		t.Fatal(out)
	}
	// Someone else's request id: refused.
	fs.answers["/api/ffc/bot/link/status"] = answer(200, `{"request_id":9,"discord_id":"333","profile_id":5,"state":"linked"}`)
	if out := press(check.CustomID); !strings.Contains(out, StaleButtonText) || strings.Contains(out, "is linked to you") {
		t.Fatal(out)
	}
	// Linked: the name and what next (P46).
	fs.answers["/api/ffc/bot/link/status"] = answer(200, `{"request_id":9,"discord_id":"111","profile_id":5,"state":"linked"}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"210987654321"}]}`)
	out = press(check.CustomID)
	if !strings.Contains(out, "**Nate** is linked to you.") || !strings.Contains(out, `"custom_id":"ux:p:lfb"`) ||
		!strings.Contains(out, `"custom_id":"ux:ht:battles"`) || !strings.Contains(out, "Find a battle") {
		t.Fatal(out)
	}
	// New code: a fresh link start for the same friend code, with the steps and the buttons.
	fs.take()
	fs.answers["/api/ffc/bot/link/start"] = answer(200, `{"request_id":10,"profile_id":5,"name":"Nate","challenge_code":"999100000456"}`)
	out = press(fresh.CustomID)
	if reqs := strings.Join(fs.take(), "\n"); !strings.Contains(reqs, "/link/start") || !strings.Contains(reqs, "210987654321") {
		t.Fatal(reqs)
	}
	if !strings.Contains(out, "Getting a new code") || !strings.Contains(out, "999100 000456") || !strings.Contains(out, "ux:lk:c:111:10:") {
		t.Fatal(out)
	}
	// Broken ids.
	for _, id := range []string{"ux:lk:c:111:x:1:999100000123:210987654321", "ux:lk:n:111:12", "ux:lk:q:111"} {
		if out := press(id); !strings.Contains(out, StaleButtonText) {
			t.Fatal(id, out)
		}
	}
}

// P46: the public link post ends with Find a battle and How battles work (each answer is the presser's own).
func TestBatch56LinkPostNext(t *testing.T) {
	b, fd, fs := b17Bot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"210987654321"}]}`)
	b.announceLink(context.Background(), LinkRequest{RequestID: 9, DiscordID: "111", GuildID: testMain, ProfileID: 5})
	calls := fd.take()
	p := callsTo(calls, "POST", "/channels/links/messages")
	if len(p) != 1 || !strings.Contains(p[0].Body, `"custom_id":"ux:p:lfb"`) || !strings.Contains(p[0].Body, `"custom_id":"ux:ht:battles"`) {
		t.Fatal(sentText(calls))
	}
	// Anyone's press: their own private answer.
	b.onInteraction(b.s, button(testMain, member("222"), "ux:ht:battles"))
	if out := b55Calls(fd.take()); !strings.Contains(out, `"flags":64`) || !strings.Contains(out, helpLabel(HelpBattles)) {
		t.Fatal(out)
	}
}

// WR-W113: the rules post has More help (the /help card) and What else can I do? (the menu).
func TestBatch56RulesButtons(t *testing.T) {
	comps := RulesButtons()
	b56Limits(t, "rules", comps)
	row := comps[0].(discordgo.ActionsRow).Components
	if row[0].(discordgo.Button).Label != "More help" || row[0].(discordgo.Button).CustomID != "ux:ht:" ||
		row[1].(discordgo.Button).CustomID != "ux:p:feat" {
		t.Fatal(row)
	}
	if m := rulesMore(); !strings.Contains(m, "Select **More help** below") {
		t.Fatal(m)
	}
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, button(testMain, member("1"), "ux:ht:"))
	if out := b55Calls(fd.take()); !strings.Contains(out, `"flags":64`) || !strings.Contains(out, helpSelectID) {
		t.Fatal(out)
	}
	// The post carries them.
	b2, rd, _ := b17Bot(t)
	b2.postRules(b2.guild(testMain))
	if out := b55Calls(rd.take()); !strings.Contains(out, `"custom_id":"ux:ht:"`) || !strings.Contains(out, "More help") {
		t.Fatal(out)
	}
}

// W105 and U1: the help texts point to My matches and My settings.
func TestBatch56HelpPointers(t *testing.T) {
	if h := HelpTopic(nil, HelpBattles); !strings.Contains(h, "**My matches**") {
		t.Fatal(h)
	}
	if h := HelpTopic(nil, HelpData); !strings.Contains(h, "**My settings**") || !strings.Contains(h, "**Delete my data…**") || strings.Count(h, "\n") > 8 {
		t.Fatal(h)
	}
}

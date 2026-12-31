package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 17a (player UX and onboarding) unit tests; the database parts: store_batch17a_db_test.go.

// b17Bot: the restore test bot with a links channel in the main server.
func b17Bot(t *testing.T) (*Bot, *fakeDiscord, *fakeServer) {
	t.Helper()
	b, fd, fs := restoreTestBot(t)
	cfg := *b.cfg()
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[0].LinksChannel = "links"
	b.cfgp.Store(&cfg)
	return b, fd, fs
}

// Item 6: /link works in any channel (no "please use /link in #links"), privately.
func TestLinkAnywhere(t *testing.T) {
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "link", strOpt("friend_code", "123456789012"))) // channel "public"
	out := sentText(fd.take())
	if strings.Contains(out, "Please use /link") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
}

// Item 7: the friend code is read back (as the game shows it) with Confirm / Edit before the game server is asked;
// a code that isn't 12 digits is refused without a call; the form leads to the same card.
func TestFriendCodeReadBack(t *testing.T) {
	text, comps, ok := ReadBack("1234-5678-9012")
	if !ok || !strings.Contains(text, "# 123456 789012") || len(comps) != 1 {
		t.Fatal(text, comps)
	}
	if _, _, ok := ReadBack("12345"); ok {
		t.Fatal("short code accepted")
	}
	if f := LinkModal("123456789012"); f.CustomID != linkModalID || ModalValues(f.Components)[linkFCField] != "123456 789012" || len([]rune(f.Title)) > 45 {
		t.Fatal(f)
	}
	b, fd, fs := b17Bot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "link", strOpt("friend_code", "12 34")))
	if out := sentText(fd.take()); !strings.Contains(out, "isn't a valid friend code") || strings.Contains(out, "ux:fc:ok") || len(fs.take()) != 0 {
		t.Fatal(out)
	}
	// Edit opens the form prefilled; the form's answer is the card again (a new private message from a public post,
	// the same message updated from the private card).
	b.onInteraction(b.s, button(testMain, member("1"), "ux:fc:edit:123456789012"))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":9`) || !strings.Contains(out, "123456 789012") {
		t.Fatal(out)
	}
	sub := modal(testMain, member("1"), linkModalID, map[string]string{linkFCField: "210987654321"})
	b.onInteraction(b.s, sub)
	if out := sentText(fd.take()); !strings.Contains(out, `"type":4`) || !strings.Contains(out, "210987 654321") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	sub.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	b.onInteraction(b.s, sub)
	if out := sentText(fd.take()); !strings.Contains(out, `"type":7`) {
		t.Fatal(out)
	}
	// Confirm: the server is asked for exactly that code; the steps replace the card (its buttons gone; batch 56:
	// Check again and New code instead).
	fs.answers["/api/ffc/bot/link/start"] = answer(200, `{"request_id":9,"profile_id":5,"name":"Nate","challenge_code":"999100000123"}`)
	b.onInteraction(b.s, button(testMain, member("1"), "ux:fc:ok:210987654321"))
	calls := fd.take()
	if reqs := strings.Join(fs.take(), "\n"); !strings.Contains(reqs, "210987654321") {
		t.Fatal(reqs)
	}
	if out := sentText(calls); !strings.Contains(out, "999100 000123") || strings.Contains(out, "ux:fc:") ||
		!strings.Contains(out, `"custom_id":"ux:lk:c:1:9:`) || !strings.Contains(out, `"custom_id":"ux:lk:n:1:210987654321"`) {
		t.Fatal(out)
	}
}

// modal: a form of batch 17a coming back with the given values.
func modal(guild string, m *discordgo.Member, id string, vals map[string]string) *discordgo.InteractionCreate {
	var rows []discordgo.MessageComponent
	for k, v := range vals {
		rows = append(rows, &discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: k, Value: v}}})
	}
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i4", AppID: "app", Token: "tok4", Type: discordgo.InteractionModalSubmit,
		GuildID: guild, ChannelID: "public", Member: m, Data: discordgo.ModalSubmitInteractionData{CustomID: id, Components: rows}}}
}

// routeDiscord: like fakeDiscord (records every call), but answers by "METHOD path suffix" (first match), so role
// and member lookups get real JSON; anything else gets fakeDiscord's answer. gone: these paths answer 404.
type routeDiscord struct {
	fakeDiscord
	mu     sync.Mutex
	routes map[string]string
	gone   map[string]bool
}

func (r *routeDiscord) set(key, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routes[key] = body
}

func (r *routeDiscord) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.fakeDiscord.RoundTrip(req)
	r.mu.Lock()
	defer r.mu.Unlock()
	key := req.Method + " " + strings.TrimPrefix(req.URL.Path, "/api/v9")
	if r.gone[key] {
		resp.StatusCode = 404
		resp.Body = io.NopCloser(strings.NewReader(`{"message":"Unknown Message","code":10008}`))
		return resp, err
	}
	if body, ok := r.routes[key]; ok {
		resp.Body = io.NopCloser(strings.NewReader(body))
	}
	return resp, err
}

func routedBot(t *testing.T) (*Bot, *routeDiscord, *fakeServer, *memKV) {
	t.Helper()
	b, _, fs := b17Bot(t)
	rd := &routeDiscord{routes: map[string]string{}, gone: map[string]bool{}}
	b.s.Client = &http.Client{Transport: rd}
	kv := &memKV{m: map[string]string{}}
	b.ux.meta = kv
	return b, rd, fs, kv
}

// Item 14: the linked role is created when missing (never mentionable, no permissions), renamed in place by its
// stored id, added after a link, removed when the last profile is unlinked.
func TestLinkedRole(t *testing.T) {
	b, rd, fs, kv := routedBot(t)
	cfg := *b.cfg()
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[0].LinkedRole = "Linked ✅"
	b.cfgp.Store(&cfg)
	ctx := context.Background()
	rd.set("GET /guilds/main/roles", `[]`)
	rd.set("POST /guilds/main/roles", `{"id":"r1","name":"Linked"}`)
	rd.set("GET /guilds/main/members/1", `{"user":{"id":"1"},"roles":[]}`)
	b.giveLinkedRole(ctx, "1")
	out := sentText(rd.take())
	// Emoji policy: a config that still says "Linked ✅" makes the role "Linked".
	if !strings.Contains(out, `POST /api/v9/guilds/main/roles {"name":"Linked","hoist":false,"permissions":"0","mentionable":false}`) ||
		!strings.Contains(out, "PUT /api/v9/guilds/main/members/1/roles/r1") || strings.Contains(out, "/guilds/off/") {
		t.Fatal(out)
	}
	if kv.m[metaLinkedRole+"main"] != "r1" {
		t.Fatal(kv.m)
	}
	// Renamed in the config (or made mentionable by hand): edited in place, never a second role.
	cfg.Guilds[0].LinkedRole = "Fighter"
	rd.set("GET /guilds/main/roles", `[{"id":"r1","name":"Linked","mentionable":true}]`)
	rd.set("GET /guilds/main/members/1", `{"user":{"id":"1"},"roles":["r1"]}`)
	b.giveLinkedRole(ctx, "1")
	out = sentText(rd.take())
	if !strings.Contains(out, `PATCH /api/v9/guilds/main/roles/r1 {"name":"Fighter","mentionable":false}`) || strings.Contains(out, "POST /api/v9/guilds/main/roles") ||
		strings.Contains(out, "PUT ") {
		t.Fatal(out)
	}
	// /unlink of the last profile takes it away; with a profile left it stays.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1","name":"Nate","friend_code":"123456789012"}]}`)
	fs.answers["/api/ffc/bot/unlink"] = answer(200, `{"unlinked":true}`)
	b.onInteraction(b.s, slash(testMain, member("1"), "unlink"))
	if out := sentText(rd.take()); !strings.Contains(out, "DELETE /api/v9/guilds/main/members/1/roles/r1") {
		t.Fatal(out)
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1","name":"Nate","friend_code":"123456789012"},
		{"profile_id":6,"discord_id":"1","name":"Nat2","friend_code":"123456789013"}]}`)
	b.onInteraction(b.s, slash(testMain, member("1"), "unlink", strOpt("friend_code", "123456789013")))
	if out := sentText(rd.take()); strings.Contains(out, "/roles/r1") {
		t.Fatal("removed with a profile left:", out)
	}
	// The sync gives it to linked members who lack it.
	rd.set("GET /guilds/main/members/1", `{"user":{"id":"1"},"roles":[]}`)
	b.syncLinkedRoles(true)
	if out := sentText(rd.take()); !strings.Contains(out, "PUT /api/v9/guilds/main/members/1/roles/r1") {
		t.Fatal(out)
	}
	b.syncLinkedRoles(false) // seen: no new lookup
	if out := sentText(rd.take()); strings.Contains(out, "/members/1") {
		t.Fatal(out)
	}
	// Config: the name can't look like a mention.
	bad := &Config{Guilds: []GuildConfig{{GuildID: "100000000000000101", GuildUX: GuildUX{LinkedRole: "@everyone"}}}}
	if errs := bad.validateBatch17A(); len(errs) != 1 {
		t.Fatal(errs)
	}
}

// selectMenu: a select menu choice from member m.
func selectMenu(guild string, m *discordgo.Member, customID string, ephemeral bool, values ...string) *discordgo.InteractionCreate {
	i := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i5", AppID: "app", Token: "tok5", Type: discordgo.InteractionMessageComponent,
		GuildID: guild, ChannelID: "public", Member: m, Data: discordgo.MessageComponentInteractionData{CustomID: customID,
			ComponentType: discordgo.SelectMenuComponent, Values: values}}}
	if ephemeral {
		i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	}
	return i
}

// Item 11: /help is one card with three numbered steps and a topic select; topics answer privately (the same card
// turns); the mods topic is offered to and answered for mods only.
func TestHelpCard(t *testing.T) {
	idx := HelpIndex(false)
	for _, step := range []string{"1. Connect the game", "2. Link your game: `/link`", "3. Battle", "4. Both of you confirm the score"} {
		if !strings.Contains(idx, step) {
			t.Fatal(idx)
		}
	}
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "help"))
	out := sentText(fd.take())
	if !strings.Contains(out, helpSelectID) || strings.Contains(out, `"value":"mods"`) || !strings.Contains(out, `"flags":64`) ||
		!strings.Contains(out, `"value":"battles"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("2", testModRole), "help"))
	if out := sentText(fd.take()); !strings.Contains(out, `"value":"mods"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("1"), helpSelectID, true, HelpConnection))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "Connection help") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("1"), helpSelectID, true, HelpMods))
	if out := sentText(fd.take()); strings.Contains(out, "/mod unlink-player") || !strings.Contains(out, "Link your game: `/link`") || !strings.Contains(out, "Only mods can open that page.") {
		t.Fatal("mods topic for a member:", out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("2", testModRole), helpSelectID, true, HelpMods))
	if out := sentText(fd.take()); !strings.Contains(out, "/mod unlink-player") {
		t.Fatal(out)
	}
}

// Item 1: /setup panel (batch 21: in any approved server) posts one panel (batch 19: not pinned) with four buttons; it is
// posted again when it was deleted; every button answers privately ("Link my game" opens the friend-code form).
func TestGetStartedPanel(t *testing.T) {
	b, rd, fs, kv := routedBot(t)
	ctx := context.Background()
	if msg := b.setupPanel(b.guild(testOff), "opc"); msg != "" {
		t.Fatal("batch 21: an offshoot gets a panel too:", msg)
	}
	if out := sentText(rd.take()); !strings.Contains(out, "POST /api/v9/channels/opc/messages") || kv.m[metaPanelChannel+testOff] != "opc" {
		t.Fatal(out)
	}
	if msg := b.setupPanel(b.guild(testMain), "pc"); msg != "" {
		t.Fatal(msg)
	}
	out := sentText(rd.take())
	if strings.Contains(out, "/pins/") {
		t.Fatal("batch 19: the panel isn't pinned", out)
	}
	for _, want := range []string{"POST /api/v9/channels/pc/messages", "ux:p:link", "ux:p:code", "ux:p:mm", "ux:p:lfb", "ux:p:set", "ux:p:lb", // batch 56
		`"custom_id":"ux:ph"`, `"value":"connection"`, `"value":"how"`, `"value":"else"`,
		`"allowed_mentions":{"parse":[]`} {
		if !strings.Contains(out, want) {
			t.Fatal(want, out)
		}
	}
	if kv.m[metaPanelChannel+testMain] != "pc" || kv.m[metaPanelMsg+testMain] != "1" {
		t.Fatal(kv.m)
	}
	b.checkPanel(ctx)
	if out := sentText(rd.take()); strings.Contains(out, "POST") {
		t.Fatal("posted again while it exists:", out)
	}
	rd.gone["GET /channels/pc/messages/1"] = true
	b.checkPanel(ctx)
	if out := sentText(rd.take()); !strings.Contains(out, "POST /api/v9/channels/pc/messages") || strings.Contains(out, "/pins/") {
		t.Fatal(out)
	}
	// The buttons: all private.
	b.onInteraction(b.s, button(testMain, member("1"), "ux:p:link"))
	if out := sentText(rd.take()); !strings.Contains(out, `"type":9`) || !strings.Contains(out, linkModalID) {
		t.Fatal(out)
	}
	for _, act := range []string{"conn", "how"} {
		b.onInteraction(b.s, button(testMain, member("1"), "ux:p:"+act))
		out := sentText(rd.take())
		if !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) {
			t.Fatal(act, out)
		}
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1","name":"Nate","friend_code":"123456789012"}]}`)
	b.onInteraction(b.s, button(testMain, member("1"), "ux:p:code"))
	calls := rd.take()
	if !deferKind(t, calls) || !strings.Contains(sentText(calls), "123456 789012") {
		t.Fatal(sentText(calls))
	}
}

// Item 3: who-won picks are ordinary scores the rating accepts (whoever won more battles); a pick that names the
// same winner as the other player's answer takes their claim, counts included, so the answers agree.
func TestQuickClaim(t *testing.T) {
	for _, c := range []struct {
		side, pick, other, want string
		adopted                 bool
	}{
		{ClaimA, pickWon, ClaimNone, sc(1, 0, 0), false},
		{ClaimB, pickWon, ClaimNone, sc(0, 1, 0), false},
		{ClaimA, pickLost, ClaimNone, sc(0, 1, 0), false},
		{ClaimB, pickEven, ClaimNone, sc(0, 0, 1), false},
		{ClaimB, pickLost, sc(3, 2, 1), sc(3, 2, 1), true}, // B says A won; A said 3–2: agree with A's counts
		{ClaimB, pickWon, sc(3, 2, 1), sc(0, 1, 0), false}, // B says B won: a real mismatch
		{ClaimA, pickEven, sc(2, 2, 0), sc(2, 2, 0), true},
		{ClaimA, pickWon, ClaimDNF, sc(1, 0, 0), false},
		{ClaimA, pickWon, sc(1, 0, 0), sc(1, 0, 0), false}, // the same quick answer: equal anyway
	} {
		got, adopted := QuickClaim(c.side, c.pick, c.other)
		if got != c.want || adopted != c.adopted {
			t.Fatalf("%+v: %s %v", c, got, adopted)
		}
		sc, ok := ParseClaim(got)
		if !ok {
			t.Fatal("not a score", got)
		}
		want := map[string]float64{pickWon: 1, pickLost: 0, pickEven: 0.5}[c.pick]
		if c.side == ClaimB && c.pick != pickEven {
			want = 1 - want
		}
		if SessionResult(sc) != want {
			t.Fatalf("%+v: rating result %v", c, SessionResult(sc))
		}
	}
	if !SameWinner(sc(1, 0, 0), sc(3, 2, 1)) || SameWinner(sc(1, 0, 0), sc(0, 0, 1)) || SameWinner(ClaimDNF, ClaimDNF) {
		t.Fatal("SameWinner")
	}
	text, comps := ResultPicker(&Match{ID: 12})
	row := comps[0].(discordgo.ActionsRow)
	if !strings.HasPrefix(text, "**Who won?**") || len(row.Components) != 4 || row.Components[0].(discordgo.Button).CustomID != "ux:q:12:won:none" || len(comps) != 2 ||
		row.Components[3].(discordgo.Button).Label != "Didn't finish" {
		t.Fatal(text, row)
	}
	// Same winner, different counts: the private note says so and points at Agree.
	if s := MismatchText(ClaimA, sc(1, 0, 0), sc(3, 1, 0), "<@222>", t0); !strings.Contains(s, "Same winner") || !strings.Contains(s, "Agree") {
		t.Fatal(s)
	}
	if s := MismatchText(ClaimA, sc(1, 0, 0), sc(0, 1, 0), "<@222>", t0); strings.Contains(s, "Same winner") {
		t.Fatal(s)
	}
}

// Item 10: /reports has a Report button per waiting match (at most waitingShown), opening the who-won card.
func TestReportButtons(t *testing.T) {
	var ms []*Match
	for k := int64(1); k <= 12; k++ {
		ms = append(ms, &Match{ID: k})
	}
	rows := ReportButtons(ms)
	if len(rows) != 4 || len(rows[0].(discordgo.ActionsRow).Components) != 3 || len(rows[3].(discordgo.ActionsRow).Components) != 1 { // batch 56: rows of 3
		t.Fatal(rows)
	}
	if btn := rows[0].(discordgo.ActionsRow).Components[0].(discordgo.Button); btn.CustomID != "ux:q:1:card" || btn.Label != "Report #1" {
		t.Fatal(btn)
	}
	if ReportButtons(nil) != nil {
		t.Fatal("buttons without matches")
	}
	// Batch 53 (wording audit W54): the opponent's name on the button.
	vs := ReportButtonsVs([]*Match{{ID: 12, A: "me", B: "ty"}}, "me", func(id string) string { return map[string]string{"ty": "Tyra"}[id] })
	if btn := vs[0].(discordgo.ActionsRow).Components[0].(discordgo.Button); btn.Label != "Report #12 vs Tyra" {
		t.Fatal(btn)
	}
}

// Item 4: the /profile headline: level with a progress bar, rating with its place, provisional while new, the
// record in one line.
func TestProfileCard(t *testing.T) {
	bar, pct, next := LevelProgress(1000 + 1250) // Level 3 (1000..3000): 1250 of 2000
	if bar != "▰▰▰▰▰▰▱▱▱▱ 62%" || pct != 62 || next != 750 {
		t.Fatal(bar, pct, next)
	}
	if bar, _, next := LevelProgress(0); bar != "▱▱▱▱▱▱▱▱▱▱ 0%" || next != 300 {
		t.Fatal(bar, next)
	}
	if bar, pct, next := LevelProgress(99999); pct != 100 || next != 0 || !strings.HasPrefix(bar, "▰▰▰▰▰▰▰▰▰▰") {
		t.Fatal(bar)
	}
	c := ProfileCard{Name: "Nate", Level: 3, XP: 2250, PlaytimeOK: true, Rating: 1032, Rated: 12, Place: 4,
		MatchesWon: 12, BattlesWon: 31, MinN: 5, Days: 30, Opponents: 7}
	h := c.Headline()
	for _, want := range []string{"**Level 3**", "▰▰▰▰▰▰▱▱▱▱ 62% · 750 XP to Level 4", "**Rating 1032** · #4 on the leaderboard",
		"12 rated matches won · 31 battles won"} {
		if !strings.Contains(h, want) {
			t.Fatal(want, "\n", h)
		}
	}
	if strings.Contains(h, "New:") || strings.Contains(h, "Playtime") {
		t.Fatal(h)
	}
	c.Rated, c.Place, c.MatchesWon, c.BattlesWon, c.Opponents = 3, 0, 1, 1, 3 // batch 42: the established line
	if h := c.Headline(); !strings.Contains(h, "New player: on the leaderboard after rated matches vs 5 different players (3 of 5 so far)") || !strings.Contains(h, "not on the leaderboard yet") ||
		!strings.Contains(h, "1 rated match won · 1 battle won") {
		t.Fatal(h)
	}
	c.Rated, c.PlaytimeOK, c.Opponents = 0, false, 0
	if h := c.Headline(); !strings.Contains(h, "no rated match yet") || !strings.Contains(h, "(0 of 5 so far)") || !strings.Contains(h, "Playtime unavailable") {
		t.Fatal(h)
	}
}

// Item 2: /reports, the /link steps and /profile say which battles show up; /profile counts the short ones.
func TestShortNote(t *testing.T) {
	main := &GuildConfig{GuildID: "m", Main: true, BattleChannel: "B"}
	// Batch 20: the 2-minute rule lives in /help Battles and reports; the steps point there.
	if s := LinkStepsText(main, "Nate", "999100000123", false); !strings.Contains(s, HelpRef(HelpBattles)) ||
		!strings.Contains(HelpTopic(main, HelpBattles), "**2+ minute** battles between **linked** players") {
		t.Fatal(s)
	}
	if ShortCountText(0) != "" || ShortCountText(1) != "1 short match (under 2 minutes) not posted in the last 30 days." ||
		!strings.Contains(ShortCountText(3), "3 short matches") {
		t.Fatal(ShortCountText(1))
	}
	if MinSessionS != 120 {
		t.Fatal("the note says 2 minutes")
	}
}

// Item 5: the rated matches left today, and the battle post's up-front note when a cap is already full.
func TestCapWarnings(t *testing.T) {
	day := func(tm time.Time) string { return tm.Format("2006-01-02") }
	fin := func(id int64, a, b string, at time.Time, rated bool) *Match {
		return &Match{ID: id, A: a, B: b, StartedAt: at, Rated: rated, Report: Report{State: StateFinal, Outcome: sc(1, 0, 0)}}
	}
	var finals []*Match
	for k := int64(1); k <= 3; k++ {
		finals = append(finals, fin(k, "x", "y", t0, true))
	}
	finals = append(finals, fin(4, "z", "x", t0, true), fin(5, "x", "w", t0, false), fin(6, "x", "y", t0.Add(-48*time.Hour), true))
	c := RatedOnDay(finals, "x", day(t0), day, 0)
	if c.Total != 4 || c.DayPairCount("y") != 3 || c.DayPairCount("z") != 1 || c.DayPairCount("w") != 0 {
		t.Fatal(c)
	}
	name := func(id string) string { return map[string]string{"y": "Tyra", "z": "Max"}[id] }
	if s := CapsLeftText(c, name); s != "Rated matches left today: 16\n-# Rating limit reached vs Tyra for today ("+HelpRef(HelpRating)+")." {
		t.Fatal(s)
	}
	if s := CapsLeftText(DayCount{Total: 25}, name); !strings.Contains(s, "left today: 0") {
		t.Fatal(s)
	}
	cy := RatedOnDay(finals, "y", day(t0), day, 0)
	if s := CapNote(c, cy, "y", name); !strings.HasPrefix(s, "**Rating limit for you two today:** only a win by **Tyra** or a draw still changes ratings") || !strings.Contains(s, HelpRef(HelpRating)) {
		t.Fatal(s)
	}
	if s := CapNote(c, RatedOnDay(finals, "z", day(t0), day, 0), "z", name); s != "" {
		t.Fatal(s)
	}
	if s := CapNote(DayCount{Total: PlayerDailyRated}, DayCount{}, "q", name); !strings.Contains(s, "one of you") {
		t.Fatal(s)
	}
	// The match being posted isn't counted against itself.
	if c := RatedOnDay(finals, "x", day(t0), day, 3); c.DayPairCount("y") != 2 {
		t.Fatal(c)
	}
}

// Item 9: leaderboard sorts, provisional marks, page buttons and the sort select.
func TestBoardV2(t *testing.T) {
	var board []*PlayerRating
	names := map[string]string{}
	for k := 0; k < 45; k++ {
		id := fmt.Sprintf("p%02d", k)
		board = append(board, &PlayerRating{DiscordID: id, Rating: float64(1500 - k), Rated: 5 + k%10, Opponents: k % 10, Wins: k}) // batch 43: NEW = < 5 opponents
		names[id] = "N" + id
	}
	levels := map[string]int{"p40": 9, "p03": 9, "p10": 2}
	active := map[string]int{"p44": 30, "p01": 3}
	if s := SortBoard(board, SortLevel, levels, nil); s[0].DiscordID != "p03" || s[1].DiscordID != "p40" || s[2].DiscordID != "p10" || s[3].DiscordID != "p00" {
		t.Fatal(s[0], s[1], s[2], s[3])
	}
	if s := SortBoard(board, SortActive, nil, active); s[0].DiscordID != "p44" || s[1].DiscordID != "p01" || s[2].DiscordID != "p00" {
		t.Fatal(s[0])
	}
	if board[0].DiscordID != "p00" {
		t.Fatal("sorted in place")
	}
	d := BoardData{Board: board, Names: names, Days: 30}
	s := BoardText(d, BoardQuery{Sort: SortRating, Page: 1}, "p30")
	if !strings.Contains(s, "page 1/3") || !strings.Contains(s, "1. Np00 · 1500 · 0–0–0\n") || strings.Contains(s, "(new)") /* batch 43: no NEW tag */ || !strings.Contains(s, "6. Np05 · 1495 · 5–0–0\n") ||
		!strings.Contains(s, "You are #31.") || strings.Contains(s, "21. ") {
		t.Fatal(s)
	}
	d.Levels, d.Active = levels, active
	if s := BoardText(d, BoardQuery{Sort: SortLevel, Page: 1}, ""); !strings.Contains(s, "by level") || !strings.Contains(s, "1. Np00 · Lv 1 · rating 1500") {
		t.Fatal(s)
	}
	if s := BoardText(d, BoardQuery{Sort: SortActive, Page: 9}, ""); !strings.Contains(s, "page 3/3") || !strings.Contains(s, "41. Np40 · 0 matches · rating 1460") {
		t.Fatal(s)
	}
	if s := BoardText(BoardData{Days: 30}, BoardQuery{Sort: SortRating}, ""); !strings.Contains(s, "No one on the board yet") {
		t.Fatal(s)
	}
	comps := BoardComponents(BoardQuery{Scope: scopeAll, Sort: SortLevel, Page: 1, Owner: "u1"}, 45)
	row := comps[0].(discordgo.ActionsRow).Components
	if !row[0].(discordgo.Button).Disabled || row[1].(discordgo.Button).Disabled || row[2].(discordgo.Button).CustomID != "ux:lb:g:l:1:u1:me" {
		t.Fatal(row)
	}
	sel := comps[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if sel.CustomID != "ux:lbs:g:u1" || len(sel.Options) != 3 || !sel.Options[1].Default || sel.Options[0].Default {
		t.Fatal(sel)
	}
	if row := BoardComponents(BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 3, Owner: "u1"}, 45)[0].(discordgo.ActionsRow).Components; !row[1].(discordgo.Button).Disabled {
		t.Fatal("next on the last page")
	}
	for id, want := range map[string]bool{"ux:lb:g:l:2:u1:next": true, "ux:lb:x:l:2:u1:next": false, "ux:lb:g:z:2:u1:next": false, "ux:lb:g:l:two:u1:next": false, "ux:lb:g:l:2:u1": false} {
		if _, _, ok := ParseBoardButton(id); ok != want {
			t.Fatal(id)
		}
	}
	for _, id := range []string{"ux:lb:g:a:12:12345678901234567890:prev", "ux:lbs:h:12345678901234567890"} {
		if len(id) > 100 {
			t.Fatal("custom id too long", id)
		}
	}
}

// Item 12: the live leaderboard is edited only when its text changed, at most once per liveEvery.
func TestLiveDue(t *testing.T) {
	if !LiveDue(liveState{}, "x", t0) || LiveDue(liveState{text: "x", at: t0}, "x", t0.Add(time.Hour)) ||
		LiveDue(liveState{text: "x", at: t0}, "y", t0.Add(4*time.Minute)) || !LiveDue(liveState{text: "x", at: t0}, "y", t0.Add(liveEvery)) {
		t.Fatal("LiveDue")
	}
}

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

// Batch 198, ease of use: what a player sees outside tournaments.

func privatePress(m *discordgo.Member, message, id string) *discordgo.InteractionCreate {
	i := button(testMain, m, id)
	i.Message = &discordgo.Message{ID: message, Flags: discordgo.MessageFlagsEphemeral}
	return i
}

func TestFriendCodeTypo(t *testing.T) {
	for _, pid := range []uint32{1, 5, 600000201, 1999999990, 4294967295} {
		for _, game := range []string{gameEnglish, gameJapanese} {
			if friendCodeTypo(friendCodeFor(pid, game)) {
				t.Error(pid, game)
			}
		}
	}
	if friendCodeTypo("418611827702") { // checked against the game (common/friend_code_test.go)
		t.Error("the game's own code")
	}
	for _, d := range []string{"418611827703", "418611827720", "000000000000", "999999999999"} {
		if !friendCodeTypo(d) {
			t.Error(d)
		}
	}
	// A warning, never a refusal: both ways on, Edit first.
	text, comps, ok := ReadBack("4186 1182 7703")
	raw, _ := json.Marshal(comps)
	if !ok || !strings.Contains(text, "typo") || !strings.Contains(string(raw), "ux:fc:ok:418611827703") || !strings.Contains(string(raw), "ux:fc:edit:418611827703") {
		t.Error(text, string(raw))
	}
	if text, _, _ = ReadBack("4186 1182 7702"); strings.Contains(text, "typo") {
		t.Error(text)
	}
}

// The card with the link code turns by itself, once, and never over a newer card.
func TestLinkCardTurns(t *testing.T) {
	b, fd, fs := b17Bot(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"210987654321"}]}`)
	start := func(request int, id string) {
		t.Helper()
		fs.answers["/api/ffc/bot/link/start"] = answer(200, fmt.Sprintf(`{"request_id":%d,"profile_id":5,"name":"Nate","challenge_code":"999100000456"}`, request))
		b.onInteraction(b.s, privatePress(member("111"), "card", id))
		if out := b55Calls(fd.take()); !strings.Contains(out, "999100 000456") {
			t.Fatal(out)
		}
	}
	turn := func(request int64, user string, linked bool) string {
		b.turnLinkCard(ctx, LinkRequest{RequestID: request, DiscordID: user, ProfileID: 5}, linked)
		return b55Calls(fd.take())
	}
	start(1, "ux:fc:ok:210987654321")
	out := turn(1, "111", true)
	if !strings.Contains(out, "**Nate** is linked to you.") || !strings.Contains(out, "/webhooks/app/tok2/messages/@original") {
		t.Fatal(out)
	}
	if out = turn(1, "111", true); out != "" {
		t.Fatal("twice", out)
	}
	// Check again, answered "pending" just before: it must not say "waiting" over the linked card.
	fs.answers["/api/ffc/bot/link/status"] = answer(200, `{"request_id":1,"discord_id":"111","profile_id":5,"state":"pending"}`)
	b.onInteraction(b.s, privatePress(member("111"), "card", fmt.Sprintf("ux:lk:c:111:1:%d:999100000456:210987654321", now.Add(time.Minute).Unix())))
	if out = b55Calls(fd.take()); strings.Contains(out, "Waiting for you") {
		t.Fatal(out)
	}
	// New code: the old request's end leaves the new card alone; the new one's shows.
	start(2, "ux:fc:ok:210987654321")
	start(3, "ux:lk:n:111:210987654321")
	if out = turn(2, "111", false); out != "" {
		t.Fatal(out)
	}
	if out = turn(3, "111", false); !strings.Contains(out, "That code ran out.") || !strings.Contains(out, "ux:lk:n:111:210987654321") {
		t.Fatal(out)
	}
	// Linked with the older code after New code: the card shows it too.
	start(4, "ux:fc:ok:210987654321")
	start(5, "ux:lk:n:111:210987654321")
	b.linkCards.cards["card"] = func(c linkCard) linkCard { c.fc = friendCodeFor(5, gameEnglish); return c }(b.linkCards.cards["card"])
	if out = turn(4, "111", true); !strings.Contains(out, "is linked to you") {
		t.Fatal(out)
	}
	// Too late for Discord, or somebody else's request: nothing is sent.
	start(6, "ux:fc:ok:210987654321")
	now = now.Add(cardEditFor)
	if out = turn(6, "111", true); out != "" {
		t.Fatal(out)
	}
	start(7, "ux:fc:ok:210987654321")
	if out = turn(7, "222", true); out != "" || len(b.linkCards.cards) != 0 {
		t.Fatal(out)
	}
}

func TestErrorCodeForm(t *testing.T) {
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, privatePress(member("111"), "help", "ux:ec"))
	if out := b55Calls(fd.take()); !strings.Contains(out, `"custom_id":"ux:ecm"`) || !strings.Contains(out, `"type":9`) {
		t.Fatal(out)
	}
	send := func(code string) string {
		i := modal(testMain, member("111"), errorFormID, map[string]string{errorCodeField: code})
		i.Message = &discordgo.Message{ID: "help", Flags: discordgo.MessageFlagsEphemeral}
		b.onInteraction(b.s, i)
		return b55Calls(fd.take())
	}
	if out := send("５２１００"); !strings.Contains(out, "**Error 52100: ") || !strings.Contains(out, `"embeds":[]`) || !strings.Contains(out, "ux:ht:connection") {
		t.Fatal(out)
	}
	if out := send("hello"); !strings.Contains(out, "No fix steps") {
		t.Fatal(out)
	}
	// /help error: Connection help only where the answer names it.
	for code, want := range map[string]bool{"20110": true, "31337": true, "60000": false} {
		if got := errorHelpButtons(ErrorTable, code) != nil; got != want || strings.Contains(ErrorText(code, ""), "**Connection help**") != want {
			t.Error(code, got)
		}
	}
}

// Every system's steps end with going online in the game, with the button that comes next.
func TestConnectionStepsLeadToLinking(t *testing.T) {
	b, fd, _ := b17Bot(t)
	for _, s := range []string{"ds", "dsi", "3ds", "melonds", "restore", "errors"} {
		b.onInteraction(b.s, selectMenu(testMain, member("111"), dnsSelectID, true, s))
		out := b55Calls(fd.take())
		if want := s != "restore" && s != "errors"; strings.Contains(out, "5. In the game, go online once.") != want || strings.Contains(out, "ux:p:link") != want {
			t.Error(s, out)
		}
	}
	if s := DNSSection("3ds", "", "", ""); !strings.HasSuffix(s, "**Link my game**.\nOur DNS is only for the game: set Auto-obtain DNS back to Yes for other online use.") {
		t.Error(s)
	}
}

func TestNoGameSettings(t *testing.T) {
	text, comps := SettingsCard(settingsView{User: "1", Modes: true})
	raw, _ := json.Marshal(comps)
	if !strings.Contains(text, "No game linked yet") || !strings.Contains(string(raw), "ux:p:link") {
		t.Error(text, string(raw))
	}
	for _, v := range []settingsView{{User: "1", GamesErr: true}, {User: "1", Games: []Profile{{ProfileID: 5}}}} {
		text, comps = SettingsCard(v)
		if raw, _ = json.Marshal(comps); strings.Contains(text, "No game linked") || strings.Contains(string(raw), "ux:p:link") {
			t.Error(text, string(raw))
		}
	}
	// /settings unlink asks first.
	b, fd, fs := b17Bot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"210987654321"}]}`)
	b.onInteraction(b.s, slash(testMain, member("111"), "settings", strOpt("unlink", "210987654321")))
	if out := b55Calls(fd.take()); !strings.Contains(out, "**Unlink Nate (210987 654321)?**") || !strings.Contains(out, "ux:st:uy:111:5") {
		t.Error(out)
	}
	if r := strings.Join(fs.take(), "\n"); strings.Contains(r, "unlink") {
		t.Error(r)
	}
}

func TestPickModePostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DELETE FROM member_modes`); err != nil {
		t.Fatal(err)
	}
	modesOn(b, true)
	press := func(id string) string {
		b.onInteraction(b.s, privatePress(member("111"), "card", id))
		return b55Calls(fd.take())
	}
	out := press("ux:p:mode:ranked")
	if !strings.Contains(out, "You're Ranked from your next match.") || !strings.Contains(out, "ux:p:mode:casual") || strings.Contains(out, "Delete my data") || strings.Contains(out, "ux:p:link") {
		t.Fatal(out)
	}
	if on, err := s.RankedAt(ctx, "111", b.now()); err != nil || !on {
		t.Fatal(on, err)
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	if out = press("ux:p:mode:casual"); !strings.Contains(out, "You're Casual from your next match.") || !strings.Contains(out, linkNowText) || !strings.Contains(out, "ux:p:link") {
		t.Fatal(out)
	}
	// Old cards keep working (the settings card answers).
	if out = press(settingsID("ranked", "111")); !strings.Contains(out, "**Saved.** "+linkNowText) || !strings.Contains(out, "Delete my data") {
		t.Fatal(out)
	}
	modesOn(b, false)
	if out = press("ux:p:mode:casual"); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	if on, _ := s.RankedAt(ctx, "111", b.now()); !on {
		t.Fatal("saved while the modes are off")
	}
}

// Delete my data deletes the public link post; a post the bot didn't keep is still named.
func TestForgetDeletesLinkPostPostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	cfg := *b.cfg()
	cfg.AnnounceLinks = true
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[0].LinksChannel = "links"
	b.cfgp.Store(&cfg)
	b.reloadGuilds(ctx)
	fs.answers["/api/ffc/bot/link/status"] = answer(200, `{"state":"linked"}`)
	fs.answers["/api/ffc/bot/unlink"] = answer(200, `{"unlinked":true}`)
	rd.set("POST /api/v9/channels/links/messages", 200, `{"id":"77"}`)
	link := func(request int64) {
		if err := s.AddLinkRequest(ctx, LinkRequest{RequestID: request, DiscordID: "111", GuildID: testMain, ProfileID: 5, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		b.pollLinks()
	}
	link(5301)
	if p, err := s.LinkPosts(ctx, "111"); err != nil || p[5301] != "links/77" {
		t.Fatal(p, err)
	}
	rd.take()
	forget := func() string {
		b.onInteraction(b.s, privatePress(member("111"), "card", "forget:111:yes"))
		return b55Calls(rd.take())
	}
	out := forget()
	if !strings.Contains(out, "DELETE /api/v9/channels/links/messages/77") || !strings.Contains(out, "Done:") || strings.Contains(out, "Ask a mod") {
		t.Fatal(out)
	}
	link(5302)
	if _, err := s.pool.Exec(ctx, `UPDATE link_requests SET post = '' WHERE request_id = 5302`); err != nil { // linked before the bot kept the post
		t.Fatal(err)
	}
	rd.take()
	if out = forget(); strings.Contains(out, "DELETE /api/v9/channels/links/messages") || !strings.Contains(out, "Ask a mod") {
		t.Fatal(out)
	}
}

// A contest waits for the other player on My matches and /profile; the answer works from there; Take it back works from the private card.
func TestContestInMyMatchesPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9001, 1, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	_ = s.AddPost(ctx, Post{MatchID: 9003, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "p9003"})
	fd.take()
	press := func(user, id string) string {
		b.onInteraction(b.s, privatePress(member(user), "card", id))
		return b55Calls(fd.take())
	}
	if out := press("222", "rep:9003:cvoid"); !strings.Contains(out, `"label":"Take it back"`) || !strings.Contains(out, "rep:9003:cno") {
		t.Fatal(out)
	}
	if out := press("222", "ux:mm"); strings.Contains(out, "your answer") || !strings.Contains(out, "contested") || !strings.Contains(out, "/battles/p9003)") {
		t.Fatal(out)
	}
	out := press("111", "ux:mm")
	if !strings.Contains(out, "**1 match needs your answer**") || !strings.Contains(out, "says it doesn't count") || !strings.Contains(out, "ux:ans:9003") || strings.Contains(out, "ux:q:9003") {
		t.Fatal(out)
	}
	if l := b.waitingLine(ctx, testMain, "111"); !strings.HasPrefix(l, "1 match needs your answer: [#9003](") {
		t.Fatal(l)
	}
	for user, want := range map[string]string{"111": "rep:9003:cyes", "222": "decided already", "333": "This isn't your match"} {
		if out = press(user, "ux:ans:9003"); !strings.Contains(out, want) {
			t.Fatal(user, out)
		}
	}
	if out = press("222", "rep:9003:cno"); !strings.Contains(out, `"content":"Taken back. The result stands. You can contest it once more.`) {
		t.Fatal(out)
	}
	if out = press("111", "rep:9003:cyes"); !strings.Contains(out, "decided already") {
		t.Fatal(out)
	}
	if ms, _ := b.waitingMatches(ctx, testMain, "111"); len(ms) != 0 {
		t.Fatal(ms)
	}
	// A day later the number is only a number.
	*now = now.Add(25 * time.Hour)
	if h, _ := b.historyBlock(ctx, testMain, "111"); !strings.Contains(h, "`#9003`") {
		t.Fatal(h)
	}
}

// "I won" is no score: nobody is shown one.
func TestOnlyWhoWonTexts(t *testing.T) {
	m := &Match{ID: 7, A: "1", B: "2", Report: Report{State: StateWaiting, ClaimA: sc(1, 0, 0)}}
	label := func() string {
		raw, _ := json.Marshal(BattleButtons(m, "Nate", "Tyra"))
		return string(raw)
	}
	if s := label(); !strings.Contains(s, "Agree: Nate won\"") {
		t.Error(s)
	}
	m.Report.ClaimB = sc(0, 0, 1)
	if s := label(); !strings.Contains(s, "Agree with Tyra: a draw\"") {
		t.Error(s)
	}
	m.TID = 3 // a set: 1–0 is a score
	if s := label(); !strings.Contains(s, "Nate 1–0 Tyra") {
		t.Error(s)
	}
	if s := MismatchText(ClaimA, sc(1, 0, 0), sc(0, 1, 0), "@T", t0, true); !strings.Contains(s, "• Yours: you won · @T: you lost\n") {
		t.Error(s)
	}
	if s := MismatchText(ClaimA, sc(1, 0, 0), sc(0, 1, 0), "@T", t0, false); !strings.Contains(s, "you 1, them 0") {
		t.Error(s)
	}
	if s := QuickSavedText(ClaimB, pickAgree, sc(1, 0, 0), true, "@N"); s != "Saved: you lost (the same as @N's answer)." {
		t.Error(s)
	}
}

func TestTierMenuMarksOnlyAListedPlayer(t *testing.T) {
	for _, listed := range []bool{false, true} {
		sel := LFBTierSelect([]string{"S"}, 5, "", listed)[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
		if sel.Options[0].Default != listed {
			t.Error(listed, sel.Options)
		}
	}
}

func TestBoardWhy(t *testing.T) {
	rules := DefaultRatingRules(nil)
	for want, got := range map[string]string{
		"Not on this leaderboard yet: 3 of 5 different opponents (rated, 10+ min).":        boardWhy(&PlayerRating{Rated: 4, Opponents: 3}, "", rules, true),
		"Not on this leaderboard yet: 0 of 5 different opponents (rated A tier, 10+ min).": boardWhy(nil, "A", rules, false),
		"Not on this leaderboard: you're **Casual**.":                                      boardWhy(nil, "", rules, true),
		"Not on this leaderboard: play a rated match to get back.":                         boardWhy(&PlayerRating{Rated: 9, Opponents: 5}, "", rules, false),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	d := BoardData{Board: []*PlayerRating{{DiscordID: "2"}}, Why: "WHY"}
	if s := BoardText(d, BoardQuery{Sort: SortRating}, "1"); !strings.HasSuffix(s, "\nWHY") {
		t.Error(s)
	}
	if s := BoardText(d, BoardQuery{Sort: SortRating}, "2"); strings.Contains(s, "WHY") {
		t.Error(s)
	}
	if s := fmt.Sprint(BoardComponents(BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: "1"}, boardPer)); strings.Contains(s, "Prev") || !strings.Contains(s, "Jump to me") {
		t.Error(s)
	}
}

// Battle pings and an accepted challenge carry the next button; a refused pick keeps the menu; the card says whether it's rated.
func TestChallengeShortcutsPostgres(t *testing.T) {
	b, rd, _, s, now := bot60(t)
	ctx := context.Background()
	modesOn(b, true)
	for _, id := range []string{"111", "222"} {
		if err := s.SetMode(ctx, id, false, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	onBoard(t, s, "222", *now)
	open := func() string {
		b.onInteraction(b.s, selectMenu(testMain, member("111"), "x60:cb", false, "222"))
		return b55Calls(rd.take())
	}
	if out := open(); !strings.Contains(out, "Not rated: you're **Casual**.") {
		t.Fatal(out)
	}
	_ = s.SetMode(ctx, "111", true, *now)
	if out := open(); !strings.Contains(out, "Not rated: **Tyra** is **Casual**.") {
		t.Fatal(out)
	}
	_ = s.SetMode(ctx, "222", true, *now)
	if out := open(); !strings.Contains(out, "Rated: you're both **Ranked**.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, privatePress(member("111"), "card", "x60:cp"))
	if out := b55Calls(rd.take()); !strings.Contains(out, `"x60:cb"`) || !strings.Contains(out, `"x60:cu:111"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, privatePress(member("222"), "card", "x60:cp"))
	if out := b55Calls(rd.take()); strings.Contains(out, `"x60:cb"`) { // only they are looking
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("111"), "x60:cu:111", true, "333"))
	if out := b55Calls(rd.take()); !strings.Contains(out, "You can't challenge **Mo** right now") || !strings.Contains(out, `"x60:cu:111"`) {
		t.Fatal(out)
	}
	b60Send(b, "111", "222", "any")
	rd.take()
	c := challengeRow(t, s, "111")
	// The challenged player tries to challenge somebody: a link to what waits for them.
	l, err := s.ChallengeLimitsFor(ctx, "222", "333", *now)
	if why := ChallengeLimitText(l, "222", "Mo", *now); err != nil || c.MessageID != "" && !strings.Contains(why, "[answer that first](https://discord.com/channels/") {
		t.Fatal(why, err)
	}
	b.onInteraction(b.s, button(testMain, member("222"), fmt.Sprintf("x60:ca:%d", c.ID)))
	var ping string
	for _, x := range callsTo(rd.take(), "POST", "/channels/lfbch/messages") {
		ping += x.Body
	}
	if !strings.Contains(ping, "accepted your challenge.") || !strings.Contains(ping, fmt.Sprintf("x60:cf:%d", c.ID)) {
		t.Fatal(ping)
	}
}

func TestLastLinesFit(t *testing.T) {
	if s := fitLines("aa\nbb\ncc", 6); s != "aa\nbb" {
		t.Error(s)
	}
	if s := fitLines(strings.Repeat("x", 9), 5); len([]rune(s)) > 5 {
		t.Error(s)
	}
}

// Your own /profile has the choice while the modes are on, else My matches; somebody else's has neither.
func TestProfileModeButtonPostgres(t *testing.T) {
	b, fd, fs, _ := dbBot(t)
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	for _, on := range []bool{true, false} {
		modesOn(b, on)
		b.cool.Reset()
		b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
		if out := b55Calls(fd.take()); strings.Contains(out, `"ux:p:mode"`) != on || strings.Contains(out, `"ux:mm"`) == on {
			t.Error(on, out)
		}
	}
}

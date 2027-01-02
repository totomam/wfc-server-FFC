package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 56 database tests (FFCBOT_TEST_PG, a THROWAWAY database: its tables are wiped).

// b56Private: a press on a private card of member m (the card it is on is ephemeral).
func b56Private(guild string, m *discordgo.Member, customID string, values ...string) *discordgo.InteractionCreate {
	if len(values) > 0 {
		return selectMenu(guild, m, customID, true, values...)
	}
	i := b31Prompt(guild, m, customID)
	i.Message.Flags = discordgo.MessageFlagsEphemeral
	return i
}

// U1 (P1): /settings and My settings are one private card; each button or menu saves and redraws it; the typed
// options still work; only the player can use it.
func TestBatch56SettingsCardPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, "DELETE FROM rating_tier_optin"); err != nil {
		t.Fatal(err)
	}
	cfg := *b.cfg()
	cfg.RatingTiers.Guilds = map[string]bool{testMain: true}
	b.cfgp.Store(&cfg)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"},`+
		`{"profile_id":6,"discord_id":"111","name":"Alt","friend_code":"210987654321"}]}`)
	// The panel's My settings: a new private card.
	b.onInteraction(b.s, button(testMain, member("111"), "ux:p:set"))
	out := b55Calls(fd.take())
	for _, want := range []string{`"flags":64`, "**Your settings**", "Leaderboards: shown · Rating role: off", `"custom_id":"ux:st:hide:111"`,
		`"custom_id":"ux:st:rron:111"`, `"custom_id":"ux:st:home:111"`, `"custom_id":"ux:st:ul:111"`, `"custom_id":"ux:st:del:111"`, "123456 789012"} {
		if !strings.Contains(out, want) {
			t.Fatal(want, out)
		}
	}
	// Someone else's card: nothing saved.
	b.onInteraction(b.s, b56Private(testMain, member("222"), "ux:st:hide:111"))
	if out := b55Calls(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	if st, _ := s.Settings(ctx, "111"); st.HideBoard {
		t.Fatal("saved by someone else")
	}
	// Hide me: saved, the card redrawn in place with Show me.
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:hide:111"))
	out = b55Calls(fd.take())
	if st, _ := s.Settings(ctx, "111"); !st.HideBoard {
		t.Fatal("not hidden")
	}
	if !strings.Contains(out, `"type":6`) || !strings.Contains(out, "**Saved.** Your settings") || !strings.Contains(out, "Leaderboards: hidden") ||
		!strings.Contains(out, `"custom_id":"ux:st:show:111"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:show:111"))
	fd.take()
	if st, _ := s.Settings(ctx, "111"); st.HideBoard {
		t.Fatal("still hidden")
	}
	// Rank role on.
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:rron:111"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "Rating role: on") || !strings.Contains(out, "ux:st:rroff:111") {
		t.Fatal(out)
	}
	if on, _ := s.TierOptIn(ctx, "111"); !on {
		t.Fatal("rank role not saved")
	}
	// Home server menu: a server they're not in is refused; their own is saved.
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:home:111", "nowhere"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "That isn't an approved FFC server.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:home:111", testMain))
	fd.take()
	if h, _, _ := s.Home(ctx, "111"); h != testMain {
		t.Fatal("home", h)
	}
	// Unlink a game: asks first; Keep it changes nothing; Unlink unlinks that game only.
	fs.take()
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:ul:111", "6"))
	out = b55Calls(fd.take())
	if !strings.Contains(out, "**Unlink Alt (210987 654321)?**") || !strings.Contains(out, `"custom_id":"ux:st:uy:111:6"`) ||
		!strings.Contains(out, `"label":"Keep it"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:un:111"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "**Your settings**") {
		t.Fatal(out)
	}
	for _, r := range fs.take() {
		if strings.Contains(r, "/unlink") {
			t.Fatal("unlinked on Keep it", r)
		}
	}
	b.onInteraction(b.s, b56Private(testMain, member("222"), "ux:st:uy:111:6"))
	if out := b55Calls(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	fs.answers["/api/ffc/bot/unlink"] = answer(200, `{"unlinked":true}`)
	b.onInteraction(b.s, b56Private(testMain, member("111"), "ux:st:uy:111:6"))
	out = b55Calls(fd.take())
	reqs := strings.Join(fs.take(), "\n")
	if !strings.Contains(reqs, `"profile_id":6`) || strings.Contains(reqs, `"profile_id":5`) || !strings.Contains(out, "Unlinked **Alt** (210987 654321).") {
		t.Fatal(reqs, out)
	}
	// The typed options are gone: with an old command list nothing changes, and the card says so.
	for _, o := range []*discordgo.ApplicationCommandInteractionDataOption{boolOpt18("hide_from_leaderboard", true), boolOpt18("forget_me", true), strOpt("rank_role", "off"),
		strOpt("unlink", "123456789012"), strOpt("home_server", testOff)} {
		b.onInteraction(b.s, slash(testMain, member("111"), "settings", o))
		out = b55Calls(fd.take())
		if !strings.Contains(out, "**Nothing was changed.**") || !strings.Contains(out, "Leaderboards: shown") || !strings.Contains(out, "Rating role: on") ||
			!strings.Contains(out, `"flags":64`) || !strings.Contains(out, "ux:st:hide:111") || !strings.Contains(out, "ux:st:del:111") {
			t.Fatal(o.Name, out)
		}
	}
	if reqs := strings.Join(fs.take(), "\n"); strings.Contains(reqs, "/unlink") {
		t.Fatal(reqs)
	}
}

// U2, U19: My matches lists the matches waiting for the presser's score with Report buttons; /profile keeps the
// card public and moves the limit line, the waiting matches and the history into one private reply.
func TestBatch56MyMatchesPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	now := time.Now()
	m1 := b17Match(t, s, 61, "111", "222", now.Add(-time.Hour))
	m1.Report.ClaimB = sc(1, 2, 0) // 222 (B) says they won 2–1
	if err := s.SaveReport(ctx, m1); err != nil {
		t.Fatal(err)
	}
	b17Match(t, s, 62, "333", "111", now.Add(-2*time.Hour))
	_ = s.AddPost(ctx, Post{MatchID: 61, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "p61"})
	b.onInteraction(b.s, button(testMain, member("111"), "ux:p:mm"))
	out := b55Calls(fd.take())
	if !strings.Contains(out, "**2 matches need your answer**") || !strings.Contains(out, "[#61](https://discord.com/channels/"+testMain+"/battles/p61)") ||
		!strings.Contains(out, "says you lost 1–2") || !strings.Contains(out, `"custom_id":"ux:q:61:card"`) || !strings.Contains(out, `"custom_id":"ux:q:62:card"`) ||
		!strings.Contains(out, "**Last matches**") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// Another player's My matches: their own list (nothing of 111's).
	b.onInteraction(b.s, button(testMain, member("444"), "ux:mm"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "No matches yet.") || strings.Contains(out, "#61") {
		t.Fatal(out)
	}
	// A Report button pressed by someone not in the match: refused (re-checked on the press).
	b.onInteraction(b.s, button(testMain, member("444"), "ux:q:61:card"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "This isn't your match") {
		t.Fatal(out)
	}
	// Last matches: page 0 = the newest; someone else's is refused.
	b.onInteraction(b.s, button(testMain, member("111"), "hist:111:0"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "[#61](https://discord.com/channels/"+testMain+"/battles/p61)") || !strings.Contains(out, "`#62`") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("444"), "hist:111:0"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "Only that player") {
		t.Fatal(out)
	}
	// /profile: the public card has My matches (2); the rest is private.
	b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
	calls := fd.take()
	var public, private []string
	for _, c := range calls {
		switch {
		case c.Method == "PATCH" && strings.Contains(c.Path, "/messages/@original"):
			public = append(public, c.Body)
		case c.Method == "POST" && strings.Contains(c.Path, "/webhooks/"):
			private = append(private, c.Body)
		}
	}
	if len(public) != 1 || len(private) != 1 {
		t.Fatal(b55Calls(calls))
	}
	pub := strings.NewReplacer(`<`, "<", `>`, ">", `&`, "&").Replace(public[0])
	if !strings.Contains(pub, `"label":"My matches"`) || !strings.Contains(pub, `"custom_id":"ux:mm"`) || strings.Contains(pub, "Last matches") ||
		strings.Contains(pub, "need your answer") || strings.Contains(pub, "Rated matches left") || !strings.Contains(pub, "-# Season ") {
		t.Fatal(pub)
	}
	if !strings.Contains(private[0], `"flags":64`) || !strings.Contains(private[0], "Last matches") || !strings.Contains(private[0], "2 matches need your answer") ||
		!strings.Contains(private[0], "ux:q:61:card") {
		t.Fatal(private[0])
	}
}

// U19: someone else's /profile: the card in public, your record against them and (mods) their matches in one
// private reply.
func TestBatch56ProfileOthersOnePrivateReplyPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	m := b17Match(t, s, 71, "111", testMod, time.Now().Add(-3*time.Hour))
	m.Report.Answer(ClaimA, sc(1, 0, 0), m.EndedAt)
	m.Report.Answer(ClaimB, sc(1, 0, 0), m.EndedAt)
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	b.replay(ctx)
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "profile", userOpt("player", "111")))
	calls := fd.take()
	var private []string
	for _, c := range calls {
		if c.Method == "POST" && strings.Contains(c.Path, "/webhooks/") {
			private = append(private, c.Body)
		}
	}
	if len(private) != 1 || !strings.Contains(private[0], "Last matches") || !strings.Contains(private[0], `"flags":64`) {
		t.Fatal(b55Calls(calls))
	}
	if strings.Contains(b55Calls(calls), "ux:mm") {
		t.Fatal("My matches on someone else's card")
	}
}

// U28: the board's Battle pings button says on or off with the way back; Turn off / Turn on set it (only theirs).
func TestBatch56BattlePingsPostgres(t *testing.T) {
	b, rd, _, _ := bot17b(t)
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[{"id":"pingrole","name":"Battle pings"}]`)
	b.onInteraction(b.s, button(testMain, member("333"), "lfb:ping"))
	calls := rd.take()
	if len(callsTo(calls, "PUT", "/guilds/"+testMain+"/members/333/roles/pingrole")) != 1 ||
		!strings.Contains(sentText(calls), "Battle pings are **on**") || !strings.Contains(sentText(calls), `"custom_id":"lfb:ps:off:333"`) {
		t.Fatal(sentText(calls))
	}
	// Turn off, pressed by someone else: nothing changes.
	b.onInteraction(b.s, b56Private(testMain, member("444", "pingrole"), "lfb:ps:off:333"))
	calls = rd.take()
	if !strings.Contains(sentText(calls), NotYourButtonText) || len(callsTo(calls, "DELETE", "/guilds/"+testMain+"/members/444/roles/pingrole")) != 0 {
		t.Fatal(sentText(calls))
	}
	// Turn off by its player: the role goes, the answer turns to off with Turn on (in place).
	b.onInteraction(b.s, b56Private(testMain, member("333", "pingrole"), "lfb:ps:off:333"))
	calls = rd.take()
	if len(callsTo(calls, "DELETE", "/guilds/"+testMain+"/members/333/roles/pingrole")) != 1 || !strings.Contains(sentText(calls), `"type":6`) ||
		!strings.Contains(sentText(calls), "Battle pings are **off**.") || !strings.Contains(sentText(calls), `"custom_id":"lfb:ps:on:333"`) {
		t.Fatal(sentText(calls))
	}
	// Turn off again (already off): no role call, still off.
	b.onInteraction(b.s, b56Private(testMain, member("333"), "lfb:ps:off:333"))
	calls = rd.take()
	if len(callsTo(calls, "DELETE", "/guilds/"+testMain+"/members/333/roles/pingrole")) != 0 || !strings.Contains(sentText(calls), "Battle pings are **off**.") {
		t.Fatal(sentText(calls))
	}
	// Find a battle on the panel: the board privately, with its buttons.
	b.onInteraction(b.s, button(testMain, member("333"), "ux:p:lfb"))
	out := sentText(rd.take())
	if !strings.Contains(out, "Looking for a battle") || !strings.Contains(out, `"custom_id":"lfb:on"`) || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
}

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 60 database tests (FFCBOT_TEST_PG, a THROWAWAY database: its tables are wiped).

// bot60: the batch 17b bot with the challenges wiped, a board channel, fixed names and a fixed clock.
func bot60(t *testing.T) (*Bot, *routeDiscord17b, *fakeServer, *Store, *time.Time) {
	t.Helper()
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, "DELETE FROM challenges"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	for id, n := range map[string]string{"111": "Nate", "222": "Tyra", "333": "Mo", "444": "Lu", "555": "Pia"} {
		b.names[testMain+":"+id] = nameEntry{name: n, at: now.Add(time.Hour)}
		b.names["m:"+testMain+":"+id] = nameEntry{name: "1", at: now.Add(time.Hour)}
	}
	if err := s.SetMeta(ctx, "lfb_channel:"+testMain, "lfbch"); err != nil {
		t.Fatal(err)
	}
	// Every linked game is the presser's own (profilesOf keeps profiles without a Discord id).
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"","name":"Toto","friend_code":"123456789012"}]}`)
	return b, rd, fs, s, &now
}

func onBoard(t *testing.T, s *Store, id string, now time.Time) {
	t.Helper()
	if _, err := s.SetLFB(context.Background(), LFBEntry{DiscordID: id, ProfileID: 7, Name: "G" + id, FriendCode: "999999999999",
		Since: now, ExpiresAt: now.Add(LFBFor)}); err != nil {
		t.Fatal(err)
	}
}

// b60Card: player from opens the card for to from the board's select and sends it with tier ("any" or a label).
func b60Send(b *Bot, from, to, tier string) {
	b.onInteraction(b.s, selectMenu(testMain, member(from), "x60:cb", false, to))
	b.onInteraction(b.s, b56Private(testMain, member(from), "x60:cs:"+from+":"+to+":"+tier))
}

func challengeRow(t *testing.T, s *Store, from string) Challenge {
	t.Helper()
	cs, err := s.ChallengesOf(context.Background(), from)
	if err != nil || len(cs) == 0 {
		t.Fatal(cs, err)
	}
	return cs[0]
}

// P8 end to end: the board's select opens the card; Send posts in the board channel pinging only the challenged
// player; only they can answer; Accept shows the codes privately, edits the post and pings the challenger once;
// Friend codes only for the two; one open challenge per player.
func TestBatch60ChallengeAcceptPostgres(t *testing.T) {
	b, rd, _, s, now := bot60(t)
	onBoard(t, s, "222", *now)
	b.lfbRefresh()
	calls := rd.take()
	if p := callsTo(calls, "POST", "/channels/lfbch/messages"); len(p) != 1 || !strings.Contains(p[0].Body, `"custom_id":"x60:cb"`) ||
		!strings.Contains(p[0].Body, `"value":"222"`) {
		t.Fatal(sentText(calls))
	}
	// The card (private, the presser's own).
	b.onInteraction(b.s, selectMenu(testMain, member("111"), "x60:cb", false, "222"))
	out := sentText(rd.take())
	if !strings.Contains(out, "**Challenge Tyra to a battle?**") || !strings.Contains(out, "x60:cs:111:222:any") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// Someone else's Send: nothing posted.
	b.onInteraction(b.s, b56Private(testMain, member("333"), "x60:cs:111:222:A"))
	if out := sentText(rd.take()); !strings.Contains(out, NotYourButtonText) || strings.Contains(out, "challenges") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b56Private(testMain, member("111"), "x60:cs:111:222:A"))
	calls = rd.take()
	noDMs(t, calls)
	posts := callsTo(calls, "POST", "/channels/lfbch/messages")
	if len(posts) != 1 || !strings.Contains(posts[0].Body, "**Nate** challenges \\u003c@222\\u003e to a battle (A tier).") ||
		!strings.Contains(posts[0].Body, `"custom_id":"x60:ca:`) || !strings.Contains(posts[0].Body, `"custom_id":"x60:cn:`) {
		t.Fatal(sentText(calls))
	}
	if parse, users, roles, ok := allowed(t, posts[0].Body); !ok || len(parse) != 0 || len(roles) != 0 || len(users) != 1 || users[0] != "222" {
		t.Fatal(posts[0].Body)
	}
	if out := sentText(calls); !strings.Contains(out, "Challenge sent to **Tyra** in \\u003c#lfbch\\u003e") {
		t.Fatal(out)
	}
	c := challengeRow(t, s, "111")
	if c.State != "open" || c.To != "222" || c.Tier != "A" || c.MessageID != "1" || !c.ExpiresAt.Equal(now.Add(ChallengeFor)) {
		t.Fatal(c)
	}
	id := itoa64(c.ID)
	// One open challenge per player: Nate again, and Mo to Tyra, are refused (nothing posted).
	b60Send(b, "111", "222", "any")
	if out := sentText(rd.take()); !strings.Contains(out, "Your challenge is still waiting") || strings.Contains(out, "challenges \\u003c@") {
		t.Fatal(out)
	}
	b60Send(b, "333", "222", "any")
	if out := sentText(rd.take()); !strings.Contains(out, "**Tyra** already has a challenge waiting") {
		t.Fatal(out)
	}
	// Only Tyra can answer.
	b.onInteraction(b.s, button(testMain, member("111"), "x60:ca:"+id))
	if out := sentText(rd.take()); !strings.Contains(out, "Only **Tyra** can answer this challenge.") {
		t.Fatal(out)
	}
	if c := challengeRow(t, s, "111"); c.State != "open" {
		t.Fatal(c)
	}
	b.onInteraction(b.s, button(testMain, member("222"), "x60:ca:"+id))
	calls = rd.take()
	noDMs(t, calls)
	if e := callsTo(calls, "PATCH", "/channels/lfbch/messages/1"); len(e) != 1 || !strings.Contains(e[0].Body, "**Tyra** accepted **Nate**") ||
		!strings.Contains(e[0].Body, "x60:cf:"+id) {
		t.Fatal(sentText(calls))
	} else if _, users, roles, ok := allowed(t, e[0].Body); !ok || len(users)+len(roles) != 0 {
		t.Fatal("the edit may ping", e[0].Body)
	}
	pings := callsTo(calls, "POST", "/channels/lfbch/messages")
	if len(pings) != 1 || !strings.Contains(pings[0].Body, "\\u003c@111\\u003e **Tyra** accepted your challenge") || !strings.Contains(pings[0].Body, `"message_reference"`) {
		t.Fatal(sentText(calls))
	}
	if _, users, _, _ := allowed(t, pings[0].Body); len(users) != 1 || users[0] != "111" {
		t.Fatal(pings[0].Body)
	}
	if out := sentText(calls); !strings.Contains(out, "**Friend codes.**") || !strings.Contains(out, "123456 789012") {
		t.Fatal(out)
	}
	// A second Accept changes nothing.
	b.onInteraction(b.s, button(testMain, member("222"), "x60:ca:"+id))
	if out := sentText(rd.take()); !strings.Contains(out, "already answered") {
		t.Fatal(out)
	}
	// Friend codes: the two players only.
	b.onInteraction(b.s, button(testMain, member("333"), "x60:cf:"+id))
	if out := sentText(rd.take()); !strings.Contains(out, "Only **Nate** and **Tyra** can see these friend codes.") || strings.Contains(out, "123456 789012") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "x60:cf:"+id))
	if out := sentText(rd.take()); !strings.Contains(out, "**Tyra**: `123456 789012`") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// 10 minutes between two challenges sent.
	*now = now.Add(5 * time.Minute)
	onBoard(t, s, "333", *now)
	b60Send(b, "111", "333", "any")
	if out := sentText(rd.take()); !strings.Contains(out, "You can send another challenge") {
		t.Fatal(out)
	}
	*now = now.Add(6 * time.Minute)
	onBoard(t, s, "333", *now)
	b60Send(b, "111", "333", "any")
	if p := callsTo(rd.take(), "POST", "/channels/lfbch/messages"); len(p) == 0 || !strings.Contains(p[len(p)-1].Body, "challenges \\u003c@333\\u003e") {
		t.Fatal(p)
	}
}

// P8: Not now is quiet (the post edited, nobody pinged) and the same player waits 24 hours; a challenge runs out
// after 15 minutes; 10 minutes between two challenges received.
func TestBatch60ChallengeNotNowPostgres(t *testing.T) {
	b, rd, _, s, now := bot60(t)
	onBoard(t, s, "222", *now)
	b60Send(b, "111", "222", "any")
	rd.take()
	c := challengeRow(t, s, "111")
	b.onInteraction(b.s, button(testMain, member("222"), "x60:cn:"+itoa64(c.ID)))
	calls := rd.take()
	if len(callsTo(calls, "POST", "/channels/lfbch/messages")) != 0 {
		t.Fatal("Not now posted", sentText(calls))
	}
	if e := callsTo(calls, "PATCH", "/channels/lfbch/messages/1"); len(e) != 1 || !strings.Contains(e[0].Body, "not this time") || strings.Contains(e[0].Body, "x60:ca") {
		t.Fatal(sentText(calls))
	}
	if out := sentText(calls); !strings.Contains(out, "Okay. **Nate** isn't pinged.") {
		t.Fatal(out)
	}
	// Tyra was just challenged: Mo waits 10 minutes too.
	b60Send(b, "333", "222", "any")
	if out := sentText(rd.take()); !strings.Contains(out, "**Tyra** was just challenged") {
		t.Fatal(out)
	}
	*now = now.Add(11 * time.Minute)
	onBoard(t, s, "222", *now)
	b60Send(b, "111", "222", "any")
	if out := sentText(rd.take()); !strings.Contains(out, "**Tyra** said not now. You can challenge them again") {
		t.Fatal(out)
	}
	// Mo's challenge runs out after 15 minutes: the post says so; a late Accept changes nothing.
	b60Send(b, "333", "222", "any")
	rd.take()
	mo := challengeRow(t, s, "333")
	*now = now.Add(ChallengeFor)
	b.tick17b()
	if e := callsTo(rd.take(), "PATCH", "/channels/lfbch/messages/1"); len(e) != 1 || !strings.Contains(e[0].Body, "no answer in time") {
		t.Fatal(e)
	}
	b.onInteraction(b.s, button(testMain, member("222"), "x60:ca:"+itoa64(mo.ID)))
	if out := sentText(rd.take()); !strings.Contains(out, "already answered or ran out") {
		t.Fatal(out)
	}
	if c := challengeRow(t, s, "333"); c.State != "expired" {
		t.Fatal(c)
	}
	// After 24 hours Nate may challenge Tyra again.
	*now = now.Add(ChallengeNoWait)
	onBoard(t, s, "222", *now)
	b60Send(b, "111", "222", "any")
	if p := callsTo(rd.take(), "POST", "/channels/lfbch/messages"); len(p) != 1 {
		t.Fatal(p)
	}
}

// P8: who can be challenged: on the board or with battle pings on; never hidden; never yourself; you need a game.
func TestBatch60ChallengeWhoPostgres(t *testing.T) {
	b, rd, fs, s, now := bot60(t)
	ctx := context.Background()
	// Lu: not on the board, no battle pings.
	b.onInteraction(b.s, menu(testMain, member("111"), ChallengeMenu, discordgo.UserApplicationCommand, "444", nil))
	if out := sentText(rd.take()); !strings.Contains(out, "You can't challenge **Lu** right now:") || strings.Contains(out, "x60:cs") {
		t.Fatal(out)
	}
	// Pia has battle pings on in her home server: the card opens.
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[{"id":"pingrole","name":"Battle pings"}]`)
	rd.set("GET /api/v9/guilds/"+testMain+"/members/555", 200, `{"user":{"id":"555","username":"pia"},"roles":["pingrole"]}`)
	b.onInteraction(b.s, menu(testMain, member("111"), ChallengeMenu, discordgo.UserApplicationCommand, "555", nil))
	if out := sentText(rd.take()); !strings.Contains(out, "x60:cs:111:555:any") {
		t.Fatal(out)
	}
	// Hidden from leaderboards: refused with the same words, and left out of the board's select.
	onBoard(t, s, "222", *now)
	if err := s.SetSettings(ctx, "222", MemberSettings{HideBoard: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.pool.Exec(ctx, "DELETE FROM member_settings") })
	b60Send(b, "111", "222", "any")
	if out := sentText(rd.take()); !strings.Contains(out, "You can't challenge **Tyra** right now:") || strings.Contains(out, "challenges \\u003c@") {
		t.Fatal(out)
	}
	b.lfbRefresh()
	if out := sentText(rd.take()); strings.Contains(out, "x60:cb") {
		t.Fatal("hidden player offered", out)
	}
	// Yourself.
	onBoard(t, s, "111", *now)
	b.onInteraction(b.s, selectMenu(testMain, member("111"), "x60:cb", false, "111"))
	if out := sentText(rd.take()); !strings.Contains(out, "You can't challenge yourself.") {
		t.Fatal(out)
	}
	// No linked game.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b.onInteraction(b.s, menu(testMain, member("333"), ChallengeMenu, discordgo.UserApplicationCommand, "555", nil))
	if out := sentText(rd.take()); !strings.Contains(out, "Link your game first") {
		t.Fatal(out)
	}
	if cs, _ := s.ChallengesOf(ctx, "111"); len(cs) != 0 {
		t.Fatal(cs)
	}
}

// P8 from /profile and after linking: someone else's /profile has [Challenge Tyra]; [Challenge someone] opens the
// member pick, whose pick opens the card.
func TestBatch60ChallengeFromProfilePostgres(t *testing.T) {
	b, rd, fs, s, now := bot60(t)
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	onBoard(t, s, "222", *now)
	b.onInteraction(b.s, slash(testMain, member("111"), "profile", &discordgo.ApplicationCommandInteractionDataOption{
		Name: "player", Type: discordgo.ApplicationCommandOptionUser, Value: "222"}))
	if out := sentText(rd.take()); !strings.Contains(out, `"custom_id":"x60:pc:222"`) || !strings.Contains(out, "Challenge Tyra") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b56Private(testMain, member("111"), "x60:pc:222"))
	if out := sentText(rd.take()); !strings.Contains(out, "x60:cs:111:222:any") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("111"), "x60:cu:111", true, "222"))
	if out := sentText(rd.take()); !strings.Contains(out, "x60:cs:111:222:any") || !strings.Contains(out, `"type":6`) {
		t.Fatal(out)
	}
	// Don't send: nothing saved.
	b.onInteraction(b.s, b56Private(testMain, member("111"), "x60:cx:111"))
	if out := sentText(rd.take()); !strings.Contains(out, "Not sent.") {
		t.Fatal(out)
	}
	if cs, _ := s.ChallengesOf(context.Background(), "111"); len(cs) != 0 {
		t.Fatal(cs)
	}
}

// /forget-me deletes a player's challenges; a transfer moves them (and ends the open ones).
func TestBatch60ChallengeRewritePostgres(t *testing.T) {
	_, _, _, s, now := bot60(t)
	ctx := context.Background()
	c := &Challenge{GuildID: testMain, From: "111", To: "222", CreatedAt: *now, ExpiresAt: now.Add(ChallengeFor)}
	if err := s.CreateChallenge(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateChallenge(ctx, &Challenge{GuildID: testMain, From: "111", To: "333", CreatedAt: *now, ExpiresAt: now.Add(ChallengeFor)}); err != errChallengeBusy {
		t.Fatal("two open challenges from one player", err)
	}
	if err := s.RewriteMember(ctx, "222", "777", false); err != nil {
		t.Fatal(err)
	}
	if got := challengeRow(t, s, "777"); got.To != "777" || got.State != "expired" {
		t.Fatal(got)
	}
	if cs, _ := s.ChallengesOf(ctx, "222"); len(cs) != 0 {
		t.Fatal(cs)
	}
	if err := s.RewriteMember(ctx, "111", NewTombstone(), true); err != nil {
		t.Fatal(err)
	}
	if cs, _ := s.ChallengesOf(ctx, "777"); len(cs) != 0 {
		t.Fatal("forgotten player's challenge kept", cs)
	}
}

// P9: the join answer has the stay buttons; another player's press changes nothing; 2 hours is saved, a tier change
// keeps it, and off the board the buttons say so.
func TestBatch60StayPostgres(t *testing.T) {
	b, rd, fs, s, now := bot60(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"}]}`)
	lfbJoin(b, testMain, member("111"), "5", "any")
	out := sentText(rd.take())
	if !strings.Contains(out, "for 30 minutes") || !strings.Contains(out, `"custom_id":"x60:st:111:120"`) || !strings.Contains(out, "Stay longer? Pick below.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b56Private(testMain, member("222"), "x60:st:111:120"))
	if out := sentText(rd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	if m, until, ok, _ := s.LFBStay(ctx, "111", *now); !ok || m != 30 || !until.Equal(now.Add(30*time.Minute)) {
		t.Fatal(m, until, ok)
	}
	*now = now.Add(5 * time.Minute)
	b.onInteraction(b.s, b56Private(testMain, member("111"), "x60:st:111:120"))
	if out := sentText(rd.take()); !strings.Contains(out, "for 2 hours, until") || !strings.Contains(out, `"type":7`) {
		t.Fatal(out)
	}
	if m, until, ok, _ := s.LFBStay(ctx, "111", *now); !ok || m != 120 || !until.Equal(now.Add(2*time.Hour)) {
		t.Fatal(m, until, ok)
	}
	// A tier change keeps the 2 hours.
	lfbJoin(b, testMain, member("111"), "5", "t:A")
	if out := sentText(rd.take()); !strings.Contains(out, "for 2 hours, until") {
		t.Fatal(out)
	}
	if es, _ := s.LFBEntries(ctx, now.Add(90*time.Minute)); len(es) != 1 {
		t.Fatal("stay shortened", es)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "lfb:off"))
	rd.take()
	b.onInteraction(b.s, b56Private(testMain, member("111"), "x60:st:111:60"))
	if out := sentText(rd.take()); !strings.Contains(out, "You're not on the board any more.") {
		t.Fatal(out)
	}
}

// P12: the empty board shows the busiest hours from the hourly counts.
func TestBatch60BusyBoardPostgres(t *testing.T) {
	b, rd, _, _, now := bot60(t)
	m := map[string]HourBucket{}
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			m[now.In(bestTimeLoc).AddDate(0, 0, -d).Format("2006-01-02")+"T"+[]string{"00", "01", "02", "03", "04", "05", "06", "07", "08", "09", "10",
				"11", "12", "13", "14", "15", "16", "17", "18", "19", "20", "21", "22", "23"}[h]] = HourBucket{Sum: 5 * 60, N: 60}
		}
	}
	b.online.loaded, b.online.buckets = true, m
	b.lfbRefresh()
	if p := callsTo(rd.take(), "POST", "/channels/lfbch/messages"); len(p) != 1 || !strings.Contains(p[0].Body, "Most players are usually on \\u003ct:") {
		t.Fatal(p)
	}
}

// P3: one reply under the battle post in the silent player's home server, pinging only them, once per match.
func TestBatch60ScoreReminderPostgres(t *testing.T) {
	b, rd, _, s, _ := bot60(t)
	ctx := context.Background()
	start := time.Now().Add(-20 * time.Hour)
	m := b17Match(t, s, 71, "111", "222", start)
	m.Report.Answer(ClaimA, sc(2, 1, 0), start.Add(15*time.Minute))
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	_ = s.AddPost(ctx, Post{MatchID: 71, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "p71"})
	_ = s.AddPost(ctx, Post{MatchID: 71, GuildID: testOff, Kind: "battle", ChannelID: "offb", MessageID: "o71"})
	at := m.Report.FirstAt.Add(ReportWindow - RemindBeforeWindow + time.Minute)
	b.tickMatch(71, at)
	calls := rd.take()
	posts := callsTo(calls, "POST", "/channels/battles/messages")
	if len(posts) != 1 || !strings.Contains(posts[0].Body, "\\u003c@222\\u003e your match `#71` vs **Nate** is waiting for your score") ||
		!strings.Contains(posts[0].Body, `"message_id":"p71"`) || len(callsTo(calls, "POST", "/channels/offb/messages")) != 0 {
		t.Fatal(sentText(calls))
	}
	if parse, users, roles, ok := allowed(t, posts[0].Body); !ok || len(parse) != 0 || len(roles) != 0 || len(users) != 1 || users[0] != "222" {
		t.Fatal(posts[0].Body)
	}
	// Once per match: the flag is kept even when the reminder state is set again.
	if _, err := s.pool.Exec(ctx, "UPDATE matches SET reminder = '' WHERE id = 71"); err != nil {
		t.Fatal(err)
	}
	b.tickMatch(71, at.Add(time.Minute))
	if p := callsTo(rd.take(), "POST", "/channels/battles/messages"); len(p) != 0 {
		t.Fatal("pinged twice", p)
	}
	// Nobody reported yet: no ping (there is no single silent player).
	start2 := time.Now().Add(-70 * time.Hour)
	b17Match(t, s, 72, "111", "222", start2)
	_ = s.AddPost(ctx, Post{MatchID: 72, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "p72"})
	b.tickMatch(72, time.Now())
	if p := callsTo(rd.take(), "POST", "/channels/battles/messages"); len(p) != 0 {
		t.Fatal(p)
	}
}

// W76: a battle ping that can't go out (the role is gone) tells the player and the mods, one mod-log line in 6 hours.
func TestBatch60PingsBrokenPostgres(t *testing.T) {
	b, rd, fs, _, now := bot60(t)
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[{"id":"everyone","name":"@everyone"}]`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"}]}`)
	lfbJoin(b, testMain, member("111"), "5", "any")
	calls := rd.take()
	if out := sentText(calls); !strings.Contains(out, PingsBrokenText) || !strings.Contains(out, "You're on the board") {
		t.Fatal(out)
	}
	if l := callsTo(calls, "POST", "/channels/"+testModLog+"/messages"); len(l) != 1 || !strings.Contains(l[0].Body, "battle-ping role is gone") {
		t.Fatal(sentText(calls))
	}
	*now = now.Add(20 * time.Minute)
	b.onInteraction(b.s, button(testMain, member("111"), "lfb:off"))
	rd.take()
	lfbJoin(b, testMain, member("111"), "5", "any")
	calls = rd.take()
	if !strings.Contains(sentText(calls), PingsBrokenText) || len(callsTo(calls, "POST", "/channels/"+testModLog+"/messages")) != 0 {
		t.Fatal(sentText(calls))
	}
}

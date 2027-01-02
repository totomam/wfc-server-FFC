package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 17a database tests (FFCBOT_TEST_PG, a THROWAWAY database: its tables are wiped).

// b17Match stores a pending match a vs b that ended a minute ago.
func b17Match(t *testing.T, s *Store, id int64, a, b string, at time.Time) *Match {
	t.Helper()
	m := &Match{ID: id, A: a, B: b, APID: 1, BPID: 2, StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	if _, err := s.InsertMatch(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Item 3: Report score opens the who-won card; a pick is saved, the card offers battle counts; the other player's
// pick for the same winner takes the first answer and the result counts. Tournament sets get the form at once.
func TestWhoWonFlowPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	now := time.Now()
	b17Match(t, s, 41, "111", "222", now.Add(-time.Hour))
	b.onInteraction(b.s, button(testMain, member("111"), "rep:41:score"))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":4`) || !strings.Contains(out, "ux:q:41:won") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("333"), "ux:q:41:won"))
	if out := sentText(fd.take()); !strings.Contains(out, "isn't your match") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "ux:q:41:won"))
	out := sentText(fd.take())
	if !strings.Contains(out, "Saved: you won.") || !strings.Contains(out, "ux:q:41:counts") {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 41); got.Report.ClaimA != sc(1, 0, 0) || got.Report.State != StateWaiting {
		t.Fatalf("%+v", got.Report)
	}
	// Add battle counts: the usual form, prefilled from the pick.
	b.onInteraction(b.s, button(testMain, member("111"), "ux:q:41:counts"))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":9`) || !strings.Contains(out, "score:41") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modalSubmit(testMain, member("111"), 41, "3", "1", ""))
	fd.take()
	// The other player says they lost: that takes 111's counts, the result counts at once.
	b.onInteraction(b.s, button(testMain, member("222"), "ux:q:41:lost"))
	out = sentText(fd.take())
	if !strings.Contains(out, "the same as") || !strings.Contains(out, "it's final") || strings.Contains(out, "ux:q:41:counts") {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 41); got.Report.State != StateFinal || got.Report.Outcome != sc(3, 1, 0) || !got.Rated {
		t.Fatalf("%+v", got)
	}
	// Didn't finish from the card; a decided match refuses.
	b17Match(t, s, 42, "111", "222", now.Add(-time.Hour))
	b.onInteraction(b.s, button(testMain, member("222"), "ux:q:42:dnf"))
	if out := sentText(fd.take()); !strings.Contains(out, "didn't finish") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "ux:q:41:won"))
	if out := sentText(fd.take()); !strings.Contains(out, "already final") {
		t.Fatal(out)
	}
	// A tournament set's session: the form at once.
	m := b17Match(t, s, 43, "111", "222", now.Add(-time.Hour))
	m.TID, m.TKey = 5, 1
	if _, err := s.pool.Exec(ctx, `UPDATE matches SET t_id = 5, t_key = 1 WHERE id = 43`); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "rep:43:score"))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":9`) || strings.Contains(out, "ux:q:") {
		t.Fatal(out)
	}
}

// Item 10: /reports lists the waiting matches with a Report button each; the button opens the who-won card.
func TestReportsButtonsPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	now := time.Now()
	b17Match(t, s, 51, "111", "222", now.Add(-time.Hour))
	b.onInteraction(b.s, slash(testMain, member("111"), "reports"))
	if out := sentText(fd.take()); !strings.Contains(out, "ux:q:51:card") || !strings.Contains(out, "Report #51") {
		t.Fatal(out)
	}
	// From the private list: the card is a NEW private message (the list stays).
	fromList := button(testMain, member("111"), "ux:q:51:card")
	fromList.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	b.onInteraction(b.s, fromList)
	if out := sentText(fd.take()); !strings.Contains(out, "ux:q:51:won") || !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("333"), "ux:q:51:card"))
	if out := sentText(fd.take()); !strings.Contains(out, "isn't your match") {
		t.Fatal(out)
	}
}

// Existing level roles are kept by their stored id and never re-created: the bot's own old name "FFC Rank N" becomes "FFC Level N", a
// name the server gave stays (batch 195).
func TestLevelRolesRenamedPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	rd := &routeDiscord{routes: map[string]string{}, gone: map[string]bool{}}
	b.s.Client = &http.Client{Transport: rd}
	var roles []string
	for r := 1; r <= MaxRank; r++ {
		id := "r" + strconv.Itoa(r)
		if err := s.SetRankRole(ctx, testMain, r, id); err != nil {
			t.Fatal(err)
		}
		roles = append(roles, `{"id":"`+id+`","name":"`+map[bool]string{true: "FFC Rank ", false: "Lv "}[r <= 2]+strconv.Itoa(r)+`","position":`+strconv.Itoa(r)+`}`)
	}
	rd.set("GET /guilds/main/roles", "["+strings.Join(roles, ",")+"]")
	if _, err := b.ensureRankRoles(ctx, testMain); err != nil {
		t.Fatal(err)
	}
	out := sentText(rd.take())
	if !strings.Contains(out, `PATCH /api/v9/guilds/main/roles/r1 {"name":"FFC Level 1"}`) || !strings.Contains(out, `PATCH /api/v9/guilds/main/roles/r2 {"name":"FFC Level 2"}`) ||
		strings.Count(out, `"name":"FFC Level`) != 2 || strings.Contains(out, "POST /api/v9/guilds/main/roles") {
		t.Fatal(out)
	}
}

// Item 2: /profile counts the player's short (unposted) matches of the last 30 days; /reports says which battles
// show up.
func TestShortMatchesPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	now := time.Now()
	for k, ago := range []time.Duration{time.Hour, 2 * time.Hour, 40 * 24 * time.Hour} {
		sb := ServerBattle{ID: int64(60 + k), HostDiscord: "111", GuestDiscord: "222", HostPID: 1, GuestPID: 2,
			StartedAt: now.Add(-ago), EndedAt: now.Add(-ago + 30*time.Second), DurationS: 30}
		if _, err := s.InsertMatch(ctx, NewMatch(sb)); err != nil {
			t.Fatal(err)
		}
	}
	b17Match(t, s, 70, "111", "222", now.Add(-time.Hour)) // a posted one doesn't count
	if n, err := s.ShortMatchesSince(ctx, "111", now.Add(-shortWindow)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
	if out := sentText(fd.take()); !strings.Contains(out, "2 short matches (under 2 minutes)") || !strings.Contains(out, "Missing a battle?") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("333"), "reports"))
	if out := sentText(fd.take()); !strings.Contains(out, "Missing a battle?") {
		t.Fatal(out)
	}
}

// Item 5: a battle post says up front that it won't count when the pair's daily cap is full; /profile shows the
// rated matches left today.
func TestCapWarningsPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	now := time.Now()
	for k := int64(1); k <= 3; k++ {
		m := b17Match(t, s, 80+k, "111", "222", now.Add(-time.Duration(k)*time.Minute))
		m.Report.Answer(ClaimA, sc(1, 0, 0), now)
		m.Report.Answer(ClaimB, sc(1, 0, 0), now)
		_ = s.SaveReport(ctx, m)
	}
	b.replay(ctx)
	m := b17Match(t, s, 90, "111", "222", now)
	_ = s.AddPost(ctx, Post{MatchID: 90, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "p90"})
	b.render(ctx, m)
	if out := sentText(fd.take()); !strings.Contains(out, "only a win by **") { // batch 47: 111 leads 3-0
		t.Fatal(out)
	}
	if b.dayIsToday(now) {
		b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
		if out := sentText(fd.take()); !strings.Contains(out, "Rated matches left today: 17") || !strings.Contains(out, "Rating limit reached vs") {
			t.Fatal(out)
		}
	}
	// Another pair the same day: no note.
	o := b17Match(t, s, 91, "111", "333", now)
	_ = s.AddPost(ctx, Post{MatchID: 91, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "p91"})
	b.render(ctx, o)
	if out := sentText(fd.take()); strings.Contains(out, "won't count") {
		t.Fatal(out)
	}
}

// dayIsToday: t is on today's server day (a test near the 06:00 reset could straddle it).
func (b *Bot) dayIsToday(t time.Time) bool { return b.cfg().DayOf()(t) == b.cfg().DayOf()(b.now()) }

// Item 9: /leaderboard has page buttons and a sort select; the member who asked turns their message, anyone else
// gets a private copy; "Jump to me" goes to the viewer's page.
func TestLeaderboardButtonsPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	now := time.Now()
	var id int64 = 100
	// 25 players with 5 rated wins each against "opp" (opp is on the board too), every 5 hours over the last 26
	// days (inside the inactivity window, under the daily caps). Batch 42: one opponent makes a player established
	// here (the rule itself: batch42_test.go).
	cfg := *b.cfg()
	cfg.EstablishedOpponents = 1
	b.cfgp.Store(&cfg)
	n := 0
	for r := 0; r < 5; r++ {
		for k := 0; k < 25; k++ {
			id++
			n++
			at := now.Add(-time.Duration(n) * 5 * time.Hour)
			m := b17Match(t, s, id, "p"+strconv.Itoa(10+k), "opp", at)
			m.Report.Answer(ClaimA, sc(1+k%3, 0, 0), at.Add(time.Hour))
			m.Report.Answer(ClaimB, sc(1+k%3, 0, 0), at.Add(time.Hour))
			_ = s.SaveReport(ctx, m)
		}
	}
	b.replay(ctx)
	b.onInteraction(b.s, slash(testMain, member("p34"), "leaderboard"))
	out := sentText(fd.take())
	if !strings.Contains(out, "page 1/2") || !strings.Contains(out, "ux:lb:g:r:1:p34:next") || !strings.Contains(out, "ux:lbs:g:p34") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("p34"), "ux:lb:g:r:1:p34:next"))
	calls := fd.take()
	if !strings.Contains(calls[0].Body, `"type":6`) || !strings.Contains(sentText(calls), "page 2/2") {
		t.Fatal(sentText(calls))
	}
	b.onInteraction(b.s, button(testMain, member("p20"), "ux:lb:g:r:1:p34:me"))
	calls = fd.take()
	if !deferKind(t, calls) || !strings.Contains(sentText(calls), "ux:lb:g:r:") || !strings.Contains(sentText(calls), ":p20:") {
		t.Fatal(sentText(calls))
	}
	b.onInteraction(b.s, selectMenu(testMain, member("p34"), "ux:lbs:g:p34", false, SortActive))
	if out := sentText(fd.take()); !strings.Contains(out, "most matches in 30 days") || !strings.Contains(out, `1. \\(left the server\\) · 125 matches · rating 555`) {
		t.Fatal(out)
	}
	if lv, err := s.LevelsNow(ctx, 1); err != nil || lv == nil {
		t.Fatal(lv, err)
	}
	_ = s.SetMemberRank(ctx, testMain, "p20", 4, b.cfg().SeasonRule().At(now).N)
	b.onInteraction(b.s, selectMenu(testMain, member("p34"), "ux:lbs:g:p34", false, SortLevel))
	if out := sentText(fd.take()); !strings.Contains(out, "by level") || !strings.Contains(out, `1. \\(left the server\\) · Lv 4 ·`) {
		t.Fatal(out)
	}
}

// Item 12: /setup leaderboard_live posts one message; it is edited when the board changes (at most every 5
// minutes) and posted again when deleted; its buttons answer privately.
func TestLiveLeaderboardPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	rd := &routeDiscord{routes: map[string]string{}, gone: map[string]bool{}}
	b.s.Client = &http.Client{Transport: rd}
	now := time.Now()
	clock := now
	b.now = func() time.Time { return clock }
	rate := func(id int64, a, bb string, at time.Time) {
		m := b17Match(t, s, id, a, bb, at)
		m.Report.Answer(ClaimA, sc(2, 0, 0), at.Add(time.Hour))
		m.Report.Answer(ClaimB, sc(2, 0, 0), at.Add(time.Hour))
		_ = s.SaveReport(ctx, m)
	}
	cfg := *b.cfg() // batch 42: one opponent makes a player established here (the rule itself: batch42_test.go)
	cfg.EstablishedOpponents = 1
	b.cfgp.Store(&cfg)
	for k := int64(0); k < 5; k++ {
		rate(200+k, "111", "222", now.Add(-time.Duration(k+1)*25*time.Hour))
	}
	b.replay(ctx)
	g := b.guild(testMain)
	if msg := b.setupLiveBoard(g, "live"); msg != "" {
		t.Fatal(msg)
	}
	out := sentText(rd.take())
	if !strings.Contains(out, "POST /api/v9/channels/live/messages") || !strings.Contains(out, "Live leaderboard") || !strings.Contains(out, "ux:lbs:g:-") {
		t.Fatal(out)
	}
	b.liveTick(ctx)
	if out := sentText(rd.take()); strings.Contains(out, "/channels/live/") {
		t.Fatal("edited without a change:", out)
	}
	rate(210, "222", "111", now.Add(-2*time.Hour))
	b.replay(ctx)
	clock = now.Add(time.Minute)
	b.liveTick(ctx)
	if out := sentText(rd.take()); strings.Contains(out, "/channels/live/") {
		t.Fatal("edited within 5 minutes:", out)
	}
	clock = now.Add(6 * time.Minute)
	b.liveTick(ctx)
	if out := sentText(rd.take()); !strings.Contains(out, "PATCH /api/v9/channels/live/messages/1") {
		t.Fatal(out)
	}
	rate(211, "222", "111", now.Add(-3*time.Hour))
	b.replay(ctx)
	rd.gone["PATCH /channels/live/messages/1"] = true
	clock = now.Add(12 * time.Minute)
	b.liveTick(ctx)
	if out := sentText(rd.take()); !strings.Contains(out, "POST /api/v9/channels/live/messages") {
		t.Fatal(out)
	}
	// A press on the live message: a private copy for the presser.
	b.onInteraction(b.s, button(testMain, member("111"), "ux:lb:g:r:1:-:me"))
	calls := rd.take()
	if !deferKind(t, calls) || !strings.Contains(sentText(calls), ":111:") {
		t.Fatal(sentText(calls))
	}
}

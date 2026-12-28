package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// batch16Store: the store on a THROWAWAY Postgres (FFCBOT_TEST_PG; its tables are wiped), skipped without it.
func batch16Store(t *testing.T) *Store {
	t.Helper()
	url := testPGURL(t)
	ctx := context.Background()
	s, err := OpenStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, tb := range []string{"tournament_matches", "tournament_players", "tournaments", "guild_settings", "posts", "matches",
		"ratings", "ratings_tier", "member_settings", "season_results", "member_ranks", "member_levels", "meta", "home_servers", "restore_decisions",
		"rating_same_person", "rating_allowed_pairs"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// Batch 16: the last known ban list is kept in meta; a bot that starts while the game server is down uses it, and
// a later refresh replaces it.
func TestBannedFallbackPostgres(t *testing.T) {
	s := batch16Store(t)
	ctx := context.Background()
	fs := &fakeServer{answers: map[string]func(w http.ResponseWriter){}}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	now := t0
	mk := func() *Bot {
		b := &Bot{api: NewServerAPI(srv.URL, "k"), store: s, now: func() time.Time { return now }, names: map[string]nameEntry{}}
		b.cfgp.Store(&Config{})
		return b
	}
	// Game server up: two bans, saved.
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[{"profile_id":1,"discord_id":"b1"},{"profile_id":2,"discord_id":"b2"}]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b := mk()
	if got := b.bannedSet(ctx); !got["b1"] || !got["b2"] || len(got) != 2 {
		t.Fatal(got)
	}
	if v, _ := s.Meta(ctx, metaBanned); v != "ban:b1,b2" {
		t.Fatal(v)
	}
	// Restart while the game server is down: the saved list hides them.
	fs.answers["/api/ffc/bot/banned"] = answer(500, `{}`)
	b = mk()
	if got := b.bannedSet(ctx); !got["b1"] || !got["b2"] {
		t.Fatal("banned players not hidden after a restart with the game server down", got)
	}
	// Retried after bannedRetry, not on every call; once it answers, the new list replaces the saved one.
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[{"profile_id":2,"discord_id":"b2"}]}`)
	if got := b.bannedSet(ctx); !got["b1"] {
		t.Fatal("refreshed before bannedRetry", got)
	}
	now = now.Add(bannedRetry + time.Second)
	if got := b.bannedSet(ctx); got["b1"] || !got["b2"] {
		t.Fatal(got)
	}
	if v, _ := s.Meta(ctx, metaBanned); v != "ban:b2" {
		t.Fatal(v)
	}
}

// failDiscord: a fake Discord that refuses posts in the channels in fail (403), else answers like fakeDiscord.
type failDiscord struct {
	*fakeDiscord
	fail map[string]bool
}

func (f *failDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	for ch := range f.fail {
		if r.URL.Path == "/api/v9/channels/"+ch+"/messages" {
			_, _ = f.fakeDiscord.RoundTrip(r)
			return &http.Response{StatusCode: 403, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"message":"Missing Access","code":50001}`)), Request: r}, nil
		}
	}
	return f.fakeDiscord.RoundTrip(r)
}

// Batch 16: the season-end top 10 leaves out hidden, banned and deleted players like /leaderboard; servers without
// a leaderboard channel are skipped; a failed post is retried later and not repeated where it worked.
func TestSeasonEndPostsPostgres(t *testing.T) {
	s := batch16Store(t)
	ctx := context.Background()
	b, fd, fs := restoreTestBot(t)
	fdl := &failDiscord{fakeDiscord: fd, fail: map[string]bool{"lbfail": true}}
	b.s.Client = &http.Client{Transport: fdl}
	b.store = s
	now := t0
	b.now = func() time.Time { return now }
	b.cfgp.Store(&Config{Guilds: []GuildConfig{
		{GuildID: testMain, Main: true, LeaderboardChannel: "lbmain"},
		{GuildID: testOff},
		{GuildID: "off2", LeaderboardChannel: "lbfail"},
	}})
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[{"profile_id":2,"discord_id":"222"}]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	if err := s.SetSettings(ctx, "111", MemberSettings{HideBoard: true, Reminders: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSeasonResults(ctx, 1, []SeasonResult{{"111", 900, 5}, {"222", 800, 4}, {"333", 700, 4},
		{tombstonePrefix + "ab", 600, 3}}); err != nil {
		t.Fatal(err)
	}
	_ = s.SetMeta(ctx, metaSeasonPosts, SeasonPostsPending{Season: 1, Since: now}.String())
	b.seasonEndPosts(ctx)
	calls := fd.take()
	var posts []discordCall
	for _, c := range calls {
		if strings.HasSuffix(c.Path, "/messages") && c.Method == "POST" {
			posts = append(posts, c)
		}
	}
	if len(posts) != 2 || !strings.Contains(posts[0].Path, "lbmain") || !strings.Contains(posts[1].Path, "lbfail") {
		t.Fatal(sentText(posts))
	}
	if !strings.Contains(posts[0].Body, "700 XP") || strings.Contains(posts[0].Body, "900 XP") || strings.Contains(posts[0].Body, "800 XP") ||
		strings.Contains(posts[0].Body, "600 XP") {
		t.Fatal("hidden, banned or deleted players in the top 10:", posts[0].Body)
	}
	if v, _ := s.Meta(ctx, metaSeasonPosts); v == "" {
		t.Fatal("pending cleared although a post failed")
	}
	// Not retried before seasonPostRetry; then only the failed server.
	now = now.Add(time.Minute)
	b.seasonEndPosts(ctx)
	if c := fd.take(); len(c) != 0 {
		t.Fatal(sentText(c))
	}
	delete(fdl.fail, "lbfail")
	now = now.Add(seasonPostRetry)
	b.seasonEndPosts(ctx)
	posts = nil
	for _, c := range fd.take() {
		if strings.HasSuffix(c.Path, "/messages") && c.Method == "POST" {
			posts = append(posts, c)
		}
	}
	if len(posts) != 1 || !strings.Contains(posts[0].Path, "lbfail") {
		t.Fatal(sentText(posts))
	}
	if v, _ := s.Meta(ctx, metaSeasonPosts); v != "" {
		t.Fatal("still pending", v)
	}
	if p, ok := ParseSeasonPosts(SeasonPostsPending{Season: 3, Since: t0}.String()); !ok || p.Season != 3 || !p.Since.Equal(t0) {
		t.Fatal(p)
	}
	if _, ok := ParseSeasonPosts(""); ok {
		t.Fatal("empty parsed")
	}
}

// dbBot: the restore test bot (fake Discord and game server) with the throwaway store.
func dbBot(t *testing.T) (*Bot, *fakeDiscord, *fakeServer, *Store) {
	t.Helper()
	s := batch16Store(t)
	b, fd, fs := restoreTestBot(t)
	b.store = s
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"}]}`)
	return b, fd, fs, s
}

// Batch 16: /profile doesn't fail when the playtime lookup fails.
func TestProfilePlaytimeUnavailablePostgres(t *testing.T) {
	b, fd, fs, _ := dbBot(t)
	fs.answers["/api/ffc/bot/playtime"] = answer(500, `{}`)
	b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
	out := sentText(fd.take())
	if !strings.Contains(out, "Playtime unavailable") || !strings.Contains(out, "Level 1") || strings.Contains(out, "didn't answer") {
		t.Fatal(out)
	}
	// Batch 17a: the playtime line moved to More stats.
	b.onInteraction(b.s, button(testMain, member("111"), morePrefix+"111"))
	if out := sentText(fd.take()); !strings.Contains(out, "Playtime: unavailable") {
		t.Fatal(out)
	}
}

// Batch 16: /forget-me edits every post of the player's sessions and tournaments: no mention or name of them left.
func TestForgetMeRerendersPostsPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	b.noPace = true
	// The forgotten player has a snowflake-sized id: a short one like "111" could also be a tournament id
	// (trn:111:0) or a message id in an edit and fail the check below for nothing.
	const gone = "731900000000000111"
	fs.answers["/api/ffc/bot/unlink"] = answer(200, `{"unlinked":true}`)
	m := &Match{ID: 77, A: gone, B: "222", APID: 1, BPID: 2, StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	if _, err := s.InsertMatch(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.Report.Answer(ClaimA, sc(2, 0, 0), t0.Add(time.Hour))
	_ = s.SaveReport(ctx, m)
	for _, p := range []Post{{MatchID: 77, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "m1"},
		{MatchID: 77, GuildID: testOff, Kind: "battle", ChannelID: "offb", MessageID: "m2"},
		{MatchID: 77, GuildID: testMain, Kind: "modq", ChannelID: "mq", MessageID: "m3"}} {
		if err := s.AddPost(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	tr := &Tournament{GuildID: testOff, Name: "Cup", Format: FormatSwiss, BestOf: 3, Seeding: "elo", CreatedBy: "9"}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	_, _ = s.AddPlayer(ctx, tr.ID, gone, 1000)
	_, _ = s.AddPlayer(ctx, tr.ID, "222", 1000)
	tr.State, tr.BracketChannel, tr.BracketMsg = TStateRunning, "tch", "br1"
	_ = s.SaveTournament(ctx, tr)
	if err := s.SaveTMatches(ctx, tr.ID, []*TMatch{{Key: 0, Bracket: "S", Round: 1, A: gone, B: "222", State: TMPlayable,
		MsgChannel: "tch", MsgID: "pair1"}}); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, button(testMain, member(gone), "forget:"+gone+":yes"))
	calls := waitFor(t, fd, "/channels/tch/messages/pair1")
	var edits []discordCall
	for _, c := range calls {
		if c.Method == "PATCH" && strings.HasPrefix(c.Path, "/api/v9/channels/") {
			edits = append(edits, c)
		}
	}
	want := map[string]bool{"/api/v9/channels/battles/messages/m1": false, "/api/v9/channels/offb/messages/m2": false,
		"/api/v9/channels/mq/messages/m3": false, "/api/v9/channels/tch/messages/br1": false, "/api/v9/channels/tch/messages/pair1": false}
	for _, e := range edits {
		if _, ok := want[e.Path]; ok {
			want[e.Path] = true
		}
		if strings.Contains(e.Body, gone) {
			t.Fatalf("edited post still shows the forgotten player: %s", e.Body)
		}
	}
	for p, ok := range want {
		if !ok {
			t.Fatalf("post %s not edited: %s", p, sentText(edits))
		}
	}
	if !strings.Contains(sentText(edits), "(deleted player)") {
		t.Fatal(sentText(edits))
	}
}

// Batch 16: someone else's public /profile doesn't show the playtime of a player who hid from the leaderboard.
func TestProfileHiddenPlaytimePostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{"active_s":36000},"last_7_days":{"active_s":7200},"days":{}}`)
	// Batch 17a: playtime is under More stats (a private answer to whoever presses it).
	other := button(testMain, member("222"), morePrefix+"111")
	b.onInteraction(b.s, other)
	if out := sentText(fd.take()); !strings.Contains(out, "Playtime: 10.0 h") {
		t.Fatal(out)
	}
	_ = s.SetSettings(ctx, "111", MemberSettings{HideBoard: true, Reminders: true})
	b.onInteraction(b.s, other)
	if out := sentText(fd.take()); strings.Contains(out, "10.0 h") || !strings.Contains(out, "Playtime: private") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("222"), "profile", userOpt("player", "111")))
	if out := sentText(fd.take()); strings.Contains(out, "10.0 h") || !strings.Contains(out, morePrefix+"111") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), morePrefix+"111"))
	if out := sentText(fd.take()); !strings.Contains(out, "Playtime: 10.0 h") {
		t.Fatal("own profile hides own playtime:", out)
	}
}

// Batch 16: /history folded into /profile: your last 5 matches, "More matches" pages privately; a main-server mod
// gets someone else's list privately; nobody else sees it.
func TestProfileHistoryPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	for k := int64(1); k <= 7; k++ {
		at := t0.Add(time.Duration(k) * time.Hour)
		m := &Match{ID: k, A: "111", B: "222", APID: 1, BPID: 2, StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
	out := sentText(fd.take())
	if !strings.Contains(out, "Last matches") || !strings.Contains(out, "`#7`") || strings.Contains(out, "`#2`") ||
		!strings.Contains(out, historyPrefix+"111:1") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("222"), historyPrefix+"111:1"))
	if out := sentText(fd.take()); !strings.Contains(out, "Only that player") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), historyPrefix+"111:1"))
	out = sentText(fd.take())
	if !strings.Contains(out, "`#2`") || !strings.Contains(out, "`#1`") || strings.Contains(out, "`#3`") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// Someone else's profile: no list for a regular member, a private one for a main-server mod.
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("222"), "profile", userOpt("player", "111")))
	if out := sentText(fd.take()); strings.Contains(out, "Last matches") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "profile", userOpt("player", "111")))
	calls := fd.take()
	last := calls[len(calls)-1]
	if !strings.Contains(last.Path, "/webhooks/") || last.Method != "POST" || !strings.Contains(last.Body, "Last matches") ||
		!strings.Contains(last.Body, `"flags":64`) {
		t.Fatal(sentText(calls))
	}
}

// Batch 16: a mod can't create, set, void or settle a match they played in.
func TestModsCantDecideOwnMatchesPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	m := &Match{ID: 9, A: testMod, B: "222", APID: 1, BPID: 2, StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	_, _ = s.InsertMatch(ctx, m)
	m.Report.Answer(ClaimA, sc(2, 0, 0), t0.Add(time.Minute))
	m.Report.Answer(ClaimB, sc(0, 2, 0), t0.Add(2*time.Minute))
	m.Report.State, m.Report.DisputedAt = StateDisputed, t0.Add(2*time.Minute)
	_ = s.SaveReport(ctx, m)
	for _, i := range []*discordgo.InteractionCreate{
		slash(testMain, mod, "match", subOpt("create", userOpt("a", testMod), userOpt("b", "222"), intOpt("a_wins", 2), intOpt("b_wins", 0))),
		slash(testMain, mod, "match", subOpt("set-score", intOpt("match", 9), intOpt("a_wins", 2), intOpt("b_wins", 0))),
		slash(testMain, mod, "match", subOpt("void", intOpt("match", 9))),
		button(testMain, mod, "mod:9:a"),
	} {
		b.onInteraction(b.s, i)
		if out := sentText(fd.take()); !strings.Contains(out, OwnMatchText) {
			t.Fatal(out)
		}
	}
	if got, _ := s.Match(ctx, 9); got.Report.State != StateDisputed {
		t.Fatal("changed:", got.Report.State)
	}
	// Another mod can.
	b55Do(t, b, fd.take, button(testMain, member("777", testModRole), "mod:9:a")) // batch 55: Yes on the prompt
	if got, _ := s.Match(ctx, 9); got.Report.State != StateFinal {
		t.Fatal(got.Report.State)
	}
	if !PlayedIn("1", "1", "2") || PlayedIn("3", "1", "2") || PlayedIn("", "", "2") {
		t.Fatal("PlayedIn")
	}
	// Tournament sets: set-result of their own set, and forfeiting others while they play, are refused.
	tr := &Tournament{GuildID: testMain, Name: "Cup", Format: FormatSwiss, BestOf: 3, Seeding: "elo", CreatedBy: "9"}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	_, _ = s.AddPlayer(ctx, tr.ID, testMod, 1000)
	_, _ = s.AddPlayer(ctx, tr.ID, "222", 1000)
	tr.State = TStateRunning
	_ = s.SaveTournament(ctx, tr)
	_ = s.SaveTMatches(ctx, tr.ID, []*TMatch{{Key: 0, Bracket: "S", Round: 1, A: testMod, B: "222", State: TMPlayable}})
	b.onInteraction(b.s, slash(testMain, mod, "tournament-admin", subOpt("set-result", intOpt("match", 1), intOpt("a_wins", 2), intOpt("b_wins", 0))))
	if out := sentText(fd.take()); !strings.Contains(out, OwnMatchText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, mod, "tournament-admin", subOpt("forfeit", userOpt("player", "222"))))
	if out := sentText(fd.take()); !strings.Contains(out, "another mod has to remove players") {
		t.Fatal(out)
	}
	if ms, _ := s.TMatches(ctx, tr.ID); ms[0].State != TMPlayable {
		t.Fatal(ms[0].State)
	}
}

// Batch 16: /mod transfer asks first (only the asking mod's button works) and logs how to undo it.
func TestTransferConfirmPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`) // the new account has no profile; batch 54: a plain mod
	fs.answers["/api/ffc/bot/transfer"] = answer(200, `{"moved":1}`)
	m := &Match{ID: 3, A: "111", B: "222", APID: 1, BPID: 2, StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	_, _ = s.InsertMatch(ctx, m)
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("bot", subOpt("transfer", userOpt("old", "111"), userOpt("new", "333")))))
	out := sentText(fd.take())
	if !strings.Contains(out, transferPrefix+"111:333:"+testMod) || !strings.Contains(out, "can be undone") {
		t.Fatal(out)
	}
	for _, r := range fs.take() {
		if strings.Contains(r, "/transfer") {
			t.Fatal("moved before the confirm")
		}
	}
	other := member("777", testModRole)
	b.onInteraction(b.s, button(testMain, other, transferPrefix+"111:333:"+testMod))
	if out := sentText(fd.take()); !strings.Contains(out, "isn't yours") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("778"), transferPrefix+"111:333:"+testMod)) // batch 54: a player
	if out := sentText(fd.take()); !strings.Contains(out, "Only mods") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, transferPrefix+"111:333:"+testMod))
	calls := fd.take()
	// Batch 54: a mod action: the transfer and its undo line go to the mod log (batch 43: the journal).
	if logs := modLogPosts(calls); len(logs) != 1 || !strings.Contains(logs[0], "/mod bot transfer old:333 new:111") ||
		!strings.Contains(sentText(calls), "/mod bot transfer old:333 new:111") {
		t.Fatal(sentText(calls))
	}
	if got, _ := s.Match(ctx, 3); got.A != "333" {
		t.Fatal(got.A)
	}
	// Onto an account that already has matches: no simple undo.
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("bot", subOpt("transfer", userOpt("old", "222"), userOpt("new", "333")))))
	if out := sentText(fd.take()); !strings.Contains(out, "already has profiles or matches") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, transferPrefix+"222:333:"+testMod))
	if logs := modLogPosts(fd.take()); len(logs) != 1 || !strings.Contains(logs[0], "No simple undo") {
		t.Fatal(logs)
	}
}

// modalSubmit: a score form coming back from member m.
func modalSubmit(guild string, m *discordgo.Member, id int64, mine, theirs, draws string) *discordgo.InteractionCreate {
	box := func(cid, v string) discordgo.MessageComponent {
		return &discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: cid, Value: v}}}
	}
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i3", AppID: "app", Token: "tok3", Type: discordgo.InteractionModalSubmit,
		GuildID: guild, ChannelID: "battles", Member: m, Data: discordgo.ModalSubmitInteractionData{CustomID: scoreModalPrefix + strconv.FormatInt(id, 10),
			Components: []discordgo.MessageComponent{box(fieldMine, mine), box(fieldTheirs, theirs), box(fieldDraws, draws)}}}}
}

// Batch 16: a mismatching answer gets a private Fix mine / Send to mods prompt instead of a dispute; Send to mods
// disputes it; Agree makes it count.
func TestMismatchPromptPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	b.cfgp.Store(&Config{Guilds: []GuildConfig{{GuildID: testMain, Main: true, ModRole: testModRole, LogChannel: testModLog,
		BattleChannel: "battles", ModQueueChannel: "mq"}}})
	now := time.Now()
	for _, id := range []int64{21, 22} {
		m := &Match{ID: id, A: "111", B: "222", APID: 1, BPID: 2, StartedAt: now.Add(-time.Hour), EndedAt: now.Add(-50 * time.Minute), DurationS: 600}
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		_, _ = s.InsertMatch(ctx, m)
		_ = s.AddPost(ctx, Post{MatchID: id, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "p" + strconv.FormatInt(id, 10)})
	}
	b.onInteraction(b.s, modalSubmit(testMain, member("111"), 21, "3", "2", ""))
	if out := sentText(fd.take()); !strings.Contains(out, "rep:21:agreea") || !strings.Contains(out, "You can change it") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modalSubmit(testMain, member("222"), 21, "3", "2", "")) // 222 says THEY won 3-2
	out := sentText(fd.take())
	if !strings.Contains(out, "rep:21:fix") || !strings.Contains(out, "rep:21:mods") || !strings.Contains(out, "doesn't match") ||
		strings.Contains(out, "/channels/mq/") {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 21); got.Report.State != StateWaiting || !got.Report.ConfirmB || got.Report.ConfirmA {
		t.Fatalf("%+v", got.Report)
	}
	// Someone else can't press it; the player's Send to mods disputes it (mod queue post).
	b.onInteraction(b.s, button(testMain, member("333"), "rep:21:mods"))
	if out := sentText(fd.take()); !strings.Contains(out, "isn't your match") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("222"), "rep:21:mods"))
	out = sentText(fd.take())
	if got, _ := s.Match(ctx, 21); got.Report.State != StateDisputed || !strings.Contains(out, "/channels/mq/messages") {
		t.Fatal(got.Report.State, out)
	}
	// Agree: one press by the other player.
	b.onInteraction(b.s, modalSubmit(testMain, member("222"), 22, "1", "2", "1"))
	fd.take()
	b.onInteraction(b.s, button(testMain, member("222"), "rep:22:agreeb"))
	if out := sentText(fd.take()); !strings.Contains(out, "your own answer") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "rep:22:agreeb"))
	fd.take()
	if got, _ := s.Match(ctx, 22); got.Report.State != StateFinal || got.Report.Outcome != sc(2, 1, 1) {
		t.Fatalf("%+v", got.Report)
	}
}

// notMember: a fake Discord where the users in out aren't members of the main server.
type notMember struct {
	*fakeDiscord
	out map[string]bool
}

func (f *notMember) RoundTrip(r *http.Request) (*http.Response, error) {
	for id := range f.out {
		if r.Method == "GET" && r.URL.Path == "/api/v9/guilds/"+testMain+"/members/"+id {
			_, _ = f.fakeDiscord.RoundTrip(r)
			return &http.Response{StatusCode: 404, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"message":"Unknown Member","code":10007}`)), Request: r}, nil
		}
	}
	return f.fakeDiscord.RoundTrip(r)
}

// Batch 16: players only in offshoots hear about reports waiting for them (/reports, /profile, /code), with a link
// to the copy in their server (batch 21: the one-sided window is 24 h for them too).
func TestOffshootPlayersWaitingPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	b.s.Client = &http.Client{Transport: &notMember{fakeDiscord: fd, out: map[string]bool{"222": true}}}
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":6,"discord_id":"222","name":"Tyra","friend_code":"123456789013"}]}`)
	now := time.Now()
	m := &Match{ID: 31, A: "111", B: "222", APID: 1, BPID: 2, StartedAt: now.Add(-time.Hour), EndedAt: now.Add(-50 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	_, _ = s.InsertMatch(ctx, m)
	_ = s.AddPost(ctx, Post{MatchID: 31, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "pm"})
	_ = s.AddPost(ctx, Post{MatchID: 31, GuildID: testOff, Kind: "battle", ChannelID: "offb", MessageID: "po"})
	b.onInteraction(b.s, slash(testOff, member("222"), "reports"))
	if out := sentText(fd.take()); !strings.Contains(out, "1 match needs your score") || !strings.Contains(out, "channels/"+testOff+"/offb/po") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testOff, member("222"), "profile"))
	if out := sentText(fd.take()); !strings.Contains(out, "1 match needs your score") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testOff, member("222"), "code"))
	calls := fd.take()
	if last := calls[len(calls)-1]; !strings.Contains(last.Body, "1 match needs your score") || !strings.Contains(last.Body, `"flags":64`) {
		t.Fatal(sentText(calls))
	}
	// 111 answers first; batch 21: 24 h for everyone (222 not being in the legacy main server changes nothing).
	b.onInteraction(b.s, modalSubmit(testMain, member("111"), 31, "2", "0", ""))
	fd.take()
	got, _ := s.Match(ctx, 31)
	if got.Report.LongWindow || got.Report.Tick(got.Report.FirstAt.Add(23*time.Hour)) || !got.Report.Tick(got.Report.FirstAt.Add(24*time.Hour)) {
		t.Fatalf("%+v", got.Report)
	}
	b.onInteraction(b.s, slash(testMain, member("111"), "reports"))
	if out := sentText(fd.take()); !strings.Contains(out, "Nothing is waiting") {
		t.Fatal(out)
	}
}

// Batch 16: the replay stores which cap kept a final match unrated (matches.cap_kind), and a void clears it.
func TestCapKindPostgres(t *testing.T) {
	s := batch16Store(t)
	ctx := context.Background()
	for k := int64(1); k <= 4; k++ {
		at := t0.Add(time.Duration(k) * time.Minute)
		m := &Match{ID: k, A: "x", B: "y", APID: 1, BPID: 2, StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		_, _ = s.InsertMatch(ctx, m)
		m.Report.Answer(ClaimA, sc(1, 0, 0), at.Add(time.Hour))
		m.Report.Answer(ClaimB, sc(1, 0, 0), at.Add(time.Hour))
		_ = s.SaveReport(ctx, m)
	}
	replay := func() {
		finals, _ := s.FinalMatches(ctx)
		players, deltas := ReplayWith(ratedInputs(finals), defaultServerDay)
		if _, err := s.SaveReplay(ctx, players, deltas, finals); err != nil {
			t.Fatal(err)
		}
	}
	replay()
	if got, _ := s.Match(ctx, 4); !got.Capped || got.CapKind != CapPair {
		t.Fatalf("%+v", got)
	}
	got, _ := s.Match(ctx, 4)
	got.Report.Void("mod", got.Report.FinalAt)
	_ = s.SaveReport(ctx, got)
	replay()
	if got, _ := s.Match(ctx, 4); got.Capped || got.CapKind != "" {
		t.Fatalf("%+v", got)
	}
}

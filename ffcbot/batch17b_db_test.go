package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 17b tests against the throwaway Postgres (FFCBOT_TEST_PG), a fake Discord and a fake game server.

// routeDiscord17b: fakeDiscord with canned answers for some requests ("METHOD /api/v9/path" -> status and body).
type routeDiscord17b struct {
	*fakeDiscord
	mu     sync.Mutex
	routes map[string]func() (int, string)
}

func (f *routeDiscord17b) set(key string, code int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[key] = func() (int, string) { return code, body }
}

func (f *routeDiscord17b) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	h := f.routes[r.Method+" "+r.URL.Path]
	f.mu.Unlock()
	if h == nil {
		return f.fakeDiscord.RoundTrip(r)
	}
	_, _ = f.fakeDiscord.RoundTrip(r) // recorded
	code, body := h()
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// bot17b: the restore test bot with the throwaway store (batch 17b tables wiped too) and a routable fake Discord.
func bot17b(t *testing.T) (*Bot, *routeDiscord17b, *fakeServer, *Store) {
	t.Helper()
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	for _, tb := range tables17b {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	rd := &routeDiscord17b{fakeDiscord: fd, routes: map[string]func() (int, string){}}
	b.s.Client = &http.Client{Transport: rd}
	b.b17.sync = true
	b.noPace = true
	return b, rd, fs, s
}

// tables17b: every batch 17b table (wiped before each test).
var tables17b = []string{"lfb_entries", "rematches", "achievements", "link_requests", "rating_tier_optin", "tier_roles", "ratings", "ratings_tier", "error_codes"}

func chanOpt(name, id string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionChannel, Value: id}
}

// admin: a server admin. Batch 43: Administrator too (/admin setup needs Administrator in the main server, or its
// owner: ownMain).
func admin(id string) *discordgo.Member {
	m := member(id)
	m.Permissions = discordgo.PermissionManageGuild | discordgo.PermissionAdministrator
	return m
}

// ownMain makes id the main server's owner in the session state (batch 43: /admin from another server).
func ownMain(t *testing.T, b *Bot, id string) {
	t.Helper()
	if err := b.s.State.GuildAdd(&discordgo.Guild{ID: testMain, OwnerID: id}); err != nil {
		t.Fatal(err)
	}
}

// callsTo: the calls with this method and path.
func callsTo(calls []discordCall, method, path string) []discordCall {
	var out []discordCall
	for _, c := range calls {
		if c.Method == method && c.Path == "/api/v9"+path {
			out = append(out, c)
		}
	}
	return out
}

// noDMs: nothing went to a DM channel.
func noDMs(t *testing.T, calls []discordCall) {
	t.Helper()
	for _, c := range calls {
		if strings.Contains(c.Path, "/users/@me/channels") {
			t.Fatalf("DM: %+v", c)
		}
	}
}

// allowed: the allowed_mentions of a message body.
func allowed(t *testing.T, body string) (parse []string, users, roles []string, present bool) {
	t.Helper()
	var m struct {
		AM *struct {
			Parse []string `json:"parse"`
			Users []string `json:"users"`
			Roles []string `json:"roles"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err, body)
	}
	if m.AM == nil {
		return nil, nil, nil, false
	}
	return m.AM.Parse, m.AM.Users, m.AM.Roles, true
}

// ---------------------------------------------------------------- looking for battle

func TestLFBBoardPostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[{"id":"everyone","name":"@everyone"}]`)
	rd.set("POST /api/v9/guilds/"+testMain+"/roles", 200, `{"id":"pingrole","name":"Battle pings"}`)
	b.lfbSetOnline(7, true)

	// /setup lfb_channel in the main server: board posted (batch 19: not pinned), the ping role created (not mentionable).
	b.onInteraction(b.s, slash(testMain, admin("9"), "setup", chanOpt("lfb_channel", "lfbch")))
	calls := rd.take()
	noDMs(t, calls)
	if p := callsTo(calls, "POST", "/channels/lfbch/messages"); len(p) != 1 || !strings.Contains(p[0].Body, "7 online") ||
		!strings.Contains(p[0].Body, "Nobody is looking") || !strings.Contains(p[0].Body, "lfb:ping") {
		t.Fatal(sentText(calls))
	}
	if len(callsTo(calls, "PUT", "/channels/lfbch/pins/1")) != 0 {
		t.Fatal("pinned", sentText(calls))
	}
	if c := callsTo(calls, "POST", "/guilds/"+testMain+"/roles"); len(c) != 1 || !strings.Contains(c[0].Body, `"mentionable":false`) {
		t.Fatal(sentText(calls))
	}
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[{"id":"pingrole","name":"Battle pings"}]`)

	// Player 111 (one profile) starts looking: the board is edited and the role pinged once.
	lfbJoin(b, testMain, member("111"), "5", "any") // batch 22: then the tier select
	calls = rd.take()
	noDMs(t, calls)
	if e := callsTo(calls, "PATCH", "/channels/lfbch/messages/1"); len(e) != 1 || !strings.Contains(e[0].Body, "123456 789012") ||
		!strings.Contains(e[0].Body, "1 player looking") {
		t.Fatal(sentText(calls))
	}
	pings := callsTo(calls, "POST", "/channels/lfbch/messages")
	if len(pings) != 1 || !strings.Contains(pings[0].Body, "\\u003c@\\u0026pingrole\\u003e") {
		t.Fatal(sentText(calls))
	}
	if parse, users, roles, ok := allowed(t, pings[0].Body); !ok || len(parse) != 0 || len(users) != 0 || len(roles) != 1 || roles[0] != "pingrole" {
		t.Fatal(pings[0].Body)
	}
	// Edits never ping.
	if _, users, roles, ok := allowed(t, callsTo(calls, "PATCH", "/channels/lfbch/messages/1")[0].Body); !ok || len(users)+len(roles) != 0 {
		t.Fatal("board edit may ping")
	}
	// A second player 10 minutes later: listed, no second ping (15-minute limit).
	now = now.Add(10 * time.Minute)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":6,"discord_id":"222","name":"Tyra","friend_code":"123456789013"}]}`)
	lfbJoin(b, testMain, member("222"), "6", "any")
	calls = rd.take()
	if len(callsTo(calls, "POST", "/channels/lfbch/messages")) != 0 {
		t.Fatal("pinged twice in 15 minutes", sentText(calls))
	}
	if e := callsTo(calls, "PATCH", "/channels/lfbch/messages/1"); len(e) != 1 || !strings.Contains(e[0].Body, "2 players looking") {
		t.Fatal(sentText(calls))
	}
	// Their battle is recorded: both leave the board.
	fs.answers["/api/ffc/bot/results"] = answer(200, `{"results":[]}`)
	if err := b.recordBattle(ctx, ServerBattle{ID: 500, HostDiscord: "111", GuestDiscord: "222", HostPID: 5, GuestPID: 6,
		StartedAt: now.Add(time.Minute), EndedAt: now.Add(9 * time.Minute), DurationS: 480}); err != nil {
		t.Fatal(err)
	}
	if es, _ := s.LFBEntries(ctx, now); len(es) != 0 {
		t.Fatal(es)
	}
	// Looking again, then the 30 minutes run out.
	now = now.Add(20 * time.Minute)
	lfbJoin(b, testMain, member("222"), "6", "any")
	if c := callsTo(rd.take(), "POST", "/channels/lfbch/messages"); len(c) != 1 {
		t.Fatal("no ping after 15 minutes", c)
	}
	now = now.Add(LFBFor)
	b.lfbTick()
	if e := callsTo(rd.take(), "PATCH", "/channels/lfbch/messages/1"); len(e) != 1 || !strings.Contains(e[0].Body, "Nobody is looking") {
		t.Fatal(e)
	}
	// Stop looking.
	lfbJoin(b, testMain, member("222"), "6", "any")
	rd.take()
	b.onInteraction(b.s, button(testMain, member("222"), "lfb:off"))
	if es, _ := s.LFBEntries(ctx, now); len(es) != 0 {
		t.Fatal(es)
	}
	// The ping toggle adds, then removes the role.
	b.onInteraction(b.s, button(testMain, member("333"), "lfb:ping"))
	if c := callsTo(rd.take(), "PUT", "/guilds/"+testMain+"/members/333/roles/pingrole"); len(c) != 1 {
		t.Fatal("role not added")
	}
	b.onInteraction(b.s, button(testMain, member("333", "pingrole"), "lfb:ping"))
	if c := callsTo(rd.take(), "DELETE", "/guilds/"+testMain+"/members/333/roles/pingrole"); len(c) != 1 {
		t.Fatal("role not removed")
	}
	// The online count changes: the board follows; no change: no edit.
	b.lfbSetOnline(9, true)
	if e := callsTo(rd.take(), "PATCH", "/channels/lfbch/messages/1"); len(e) != 1 || !strings.Contains(e[0].Body, "9 online") {
		t.Fatal(e)
	}
	b.lfbSetOnline(9, true)
	if c := rd.take(); len(c) != 0 {
		t.Fatal(sentText(c))
	}
}

// A server with lfb.pings off (batch 21: pings are on by default everywhere): no pings and no Battle pings button; a player with
// several profiles picks one from a menu.
func TestLFBOffshootAndPickPostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	b.cfg().LFB.Pings = map[string]bool{testOff: false}
	ownMain(t, b, "9") // batch 43: setup is /admin's: the owner, from the other server
	b.onInteraction(b.s, slash(testOff, admin("9"), "setup", chanOpt("lfb_channel", "offlfb")))
	calls := rd.take()
	if p := callsTo(calls, "POST", "/channels/offlfb/messages"); len(p) != 1 || strings.Contains(p[0].Body, "lfb:ping") {
		t.Fatal(sentText(calls))
	}
	if len(callsTo(calls, "POST", "/guilds/"+testOff+"/roles")) != 0 {
		t.Fatal("role created in an offshoot without pings")
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"},
		{"profile_id":7,"discord_id":"111","name":"Alt","friend_code":"999999999999"}]}`)
	b.onInteraction(b.s, button(testOff, member("111"), "lfb:on"))
	calls = rd.take()
	if !strings.Contains(sentText(calls), "lfb:pick") {
		t.Fatal(sentText(calls))
	}
	pick := button(testOff, member("111"), "lfb:pick")
	pick.Data = discordgo.MessageComponentInteractionData{CustomID: "lfb:pick", ComponentType: discordgo.SelectMenuComponent, Values: []string{"7"}}
	b.onInteraction(b.s, pick)
	if out := sentText(rd.take()); !strings.Contains(out, "lfb:tier:7") { // batch 22: then the tier of that game
		t.Fatal(out)
	}
	b.onInteraction(b.s, lfbTierPick(testOff, member("111"), "7", "any"))
	calls = rd.take()
	if es, _ := s.LFBEntries(ctx, time.Now()); len(es) != 1 || es[0].FriendCode != "999999999999" {
		t.Fatal(es)
	}
	if len(callsTo(calls, "POST", "/channels/offlfb/messages")) != 0 {
		t.Fatal("offshoot pinged", sentText(calls))
	}
	if !strings.Contains(sentText(callsTo(calls, "PATCH", "/channels/offlfb/messages/1")), "999999 999999") {
		t.Fatal(sentText(calls))
	}
	// The ping button in an offshoot that doesn't ping.
	b.onInteraction(b.s, button(testOff, member("111"), "lfb:ping"))
	if out := sentText(rd.take()); !strings.Contains(out, "doesn't use battle pings") {
		t.Fatal(out)
	}
	// /forget-me drops the entry.
	if err := s.RewriteMember(ctx, "111", NewTombstone(), true); err != nil {
		t.Fatal(err)
	}
	if es, _ := s.LFBEntries(ctx, time.Now()); len(es) != 0 {
		t.Fatal(es)
	}
}

// ---------------------------------------------------------------- status additions

func TestStatusAdditionsPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	_, _ = s.SetLFB(ctx, LFBEntry{DiscordID: "111", FriendCode: "123456789012", Since: now, ExpiresAt: now.Add(LFBFor)})
	e := b.statusEmbed17b(StatusEmbed(ServerStatus{Online: 3}, nil))
	if f := e.Fields[len(e.Fields)-1]; f.Name != "Looking for a battle" || f.Value != "1" {
		t.Fatal(f)
	}
	if e := b.statusEmbed17b(StatusEmbed(ServerStatus{}, context.DeadlineExceeded)); len(e.Fields) != 0 {
		t.Fatal("field on an error embed")
	}
	ownMain(t, b, "9") // batch 43: setup is /admin's: the owner, from the other server
	b.onInteraction(b.s, slash(testOff, admin("9"), "setup", chanOpt("status_channel_name", "vc")))
	rd.take()
	renames := func() []string {
		var out []string
		for _, c := range callsTo(rd.take(), "PATCH", "/channels/vc") {
			out = append(out, c.Body)
		}
		return out
	}
	b.statusRename(5, true)
	if r := renames(); len(r) != 1 || !strings.Contains(r[0], "5 online") {
		t.Fatal(r)
	}
	// Changed count within 10 minutes: no rename; the same count later: none either; a new count after 10: one.
	now = now.Add(5 * time.Minute)
	b.statusRename(6, true)
	now = now.Add(6 * time.Minute)
	b.statusRename(5, true)
	b.statusRename(6, false) // game server not answering: nothing
	if r := renames(); len(r) != 0 {
		t.Fatal(r)
	}
	b.statusRename(7, true)
	b.statusRename(8, true)
	if r := renames(); len(r) != 1 || !strings.Contains(r[0], "7 online") {
		t.Fatal(r)
	}
}

// ---------------------------------------------------------------- rematch

func TestRematchPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	now := time.Now()
	m := &Match{ID: 41, A: "111", B: "222", APID: 5, BPID: 6, StartedAt: now.Add(-time.Hour), EndedAt: now.Add(-50 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	_, _ = s.InsertMatch(ctx, m)
	m.Report.Answer(ClaimA, sc(2, 1, 0), now.Add(-40*time.Minute))
	m.Report.Answer(ClaimB, sc(2, 1, 0), now.Add(-30*time.Minute))
	if m.Report.State != StateFinal {
		t.Fatal(m.Report.State)
	}
	_ = s.SaveReport(ctx, m)
	_ = s.AddPost(ctx, Post{MatchID: 41, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "pm"})
	_ = s.AddPost(ctx, Post{MatchID: 41, GuildID: testOff, Kind: "battle", ChannelID: "offb", MessageID: "po"})
	b.render(ctx, m)
	calls := rd.take()
	for _, p := range []string{"/channels/battles/messages/pm", "/channels/offb/messages/po"} {
		if c := callsTo(calls, "PATCH", p); len(c) != 1 || !strings.Contains(c[0].Body, "rematch:41") {
			t.Fatal(sentText(calls))
		}
	}
	// Someone else can't press it.
	b.onInteraction(b.s, button(testMain, member("333"), "rematch:41"))
	if out := sentText(rd.take()); !strings.Contains(out, "Only the two players") || strings.Contains(out, "wants a rematch") {
		t.Fatal(out)
	}
	// A presses in the main server: B is pinged, A isn't; the main post loses the button, the offshoot copy keeps it.
	b.onInteraction(b.s, button(testMain, member("111"), "rematch:41"))
	calls = rd.take()
	noDMs(t, calls)
	post := callsTo(calls, "POST", "/channels/battles/messages") // batch 52 (bot audit M9): in the battle post's channel
	if len(post) != 1 || !strings.Contains(post[0].Body, "wants a rematch with") {
		t.Fatal(sentText(calls))
	}
	if _, users, roles, ok := allowed(t, post[0].Body); !ok || len(users) != 1 || users[0] != "222" || len(roles) != 0 {
		t.Fatal(post[0].Body)
	}
	if c := callsTo(calls, "PATCH", "/channels/battles/messages/pm"); len(c) != 1 || strings.Contains(c[0].Body, "rematch:41") {
		t.Fatal(sentText(calls))
	}
	if c := callsTo(calls, "PATCH", "/channels/offb/messages/po"); len(c) != 1 || !strings.Contains(c[0].Body, "rematch:41") {
		t.Fatal(sentText(calls))
	}
	// One per post.
	b.onInteraction(b.s, button(testMain, member("222"), "rematch:41"))
	if out := sentText(rd.take()); !strings.Contains(out, "already asked") {
		t.Fatal(out)
	}
	// In the offshoot copy: posted, nobody pinged.
	off := button(testOff, member("222"), "rematch:41")
	off.ChannelID = "offb"
	b.onInteraction(b.s, off)
	calls = rd.take()
	post = callsTo(calls, "POST", "/channels/offb/messages")
	if len(post) != 1 {
		t.Fatal(sentText(calls))
	}
	if parse, users, roles, ok := allowed(t, post[0].Body); !ok || len(parse)+len(users)+len(roles) != 0 {
		t.Fatal("offshoot rematch pings", post[0].Body)
	}
	// Too old.
	b.now = func() time.Time { return now.Add(RematchFor) }
	_, _ = s.pool.Exec(ctx, `DELETE FROM rematches`)
	b.onInteraction(b.s, button(testMain, member("111"), "rematch:41"))
	if out := sentText(rd.take()); !strings.Contains(out, "Too old") {
		t.Fatal(out)
	}
}

// ---------------------------------------------------------------- achievements

// finalMatch stores a final scored match between a and c at start.
func finalMatch(t *testing.T, s *Store, id int64, a, c string, sa, sb int, start time.Time) {
	t.Helper()
	ctx := context.Background()
	m := &Match{ID: id, A: a, B: c, APID: 5, BPID: 6, StartedAt: start, EndedAt: start.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	if _, err := s.InsertMatch(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.Report.Answer(ClaimA, sc(sa, sb, 0), start.Add(20*time.Minute))
	m.Report.Answer(ClaimB, sc(sa, sb, 0), start.Add(21*time.Minute))
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
}

func TestAchievementsPostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	finalMatch(t, s, 1, "111", "222", 2, 1, now.Add(-48*time.Hour))
	_ = s.AddLinkRequest(ctx, LinkRequest{RequestID: 1, DiscordID: "111", GuildID: testMain, ProfileID: 5, CreatedAt: now.Add(-72 * time.Hour)})
	_ = s.SetLinkRequestState(ctx, 1, "linked")
	// First run: everything from history, not announced.
	b.achievementsTick(ctx)
	if as, _ := s.AchievementsOf(ctx, "111"); len(as) != 2 || as[0].Announce {
		t.Fatal(as)
	}
	if as, _ := s.NewAchievements(ctx, now.Add(-time.Hour), now.Add(time.Hour)); len(as) != 0 {
		t.Fatal("first run announced", as)
	}
	// /profile shows them.
	b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
	if out := sentText(rd.take()); !strings.Contains(out, "Badges: Linked a friend code · First match") {
		t.Fatal(out)
	}
	// Within the hour nothing runs; after it, a new player's first match is stored to announce. Idempotent.
	finalMatch(t, s, 2, "333", "111", 1, 0, now.Add(-time.Hour))
	now = now.Add(30 * time.Minute)
	b.achievementsTick(ctx)
	if as, _ := s.AchievementsOf(ctx, "333"); len(as) != 0 {
		t.Fatal("ran within the hour")
	}
	now = now.Add(31 * time.Minute)
	b.achievementsTick(ctx)
	b.achievementsTick(ctx)
	if err := b.updateAchievements(ctx); err != nil {
		t.Fatal(err)
	}
	as, _ := s.NewAchievements(ctx, now.Add(-time.Hour), now.Add(time.Hour))
	if len(as) != 1 || as[0].DiscordID != "333" || as[0].Badge != BadgeFirstMatch || !as[0].Announce {
		t.Fatal(as)
	}
	// /mod transfer moves them; /forget-me deletes them, and the next run gives the stand-in none.
	if err := s.RewriteMember(ctx, "111", "444", false); err != nil {
		t.Fatal(err)
	}
	if as, _ := s.AchievementsOf(ctx, "444"); len(as) != 2 {
		t.Fatal(as)
	}
	if err := s.RewriteMember(ctx, "444", "forgotten-1", true); err != nil {
		t.Fatal(err)
	}
	_ = b.updateAchievements(ctx)
	if as, _ := s.AchievementsOf(ctx, "forgotten-1"); len(as) != 0 {
		t.Fatal(as)
	}
	if as, _ := s.AchievementsOf(ctx, "444"); len(as) != 0 {
		t.Fatal(as)
	}
}

// The weekly post carries the highlights embed; nobody is pinged; hidden players are left out.
func TestWeeklyHighlightsPostPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 18, 30, 0, 0, time.UTC) // Monday 13:30 New York
	b.now = func() time.Time { return now }
	cfg := *b.cfg()
	cfg.Guilds = []GuildConfig{{GuildID: testMain, Main: true, LeaderboardChannel: "lb"}}
	h := 13
	cfg.WeeklyPost = WeeklyPost{Enabled: true, Weekday: "Monday", Hour: &h, Zone: "America/New_York"}
	cfg.WeeklyPost.loc, _ = time.LoadLocation("America/New_York")
	cfg.WeeklyPost.hour = h
	b.cfgp.Store(&cfg)
	_ = s.SetMeta(ctx, "achievements_seeded", "1")
	finalMatch(t, s, 1, "111", "222", 2, 1, now.Add(-24*time.Hour))
	finalMatch(t, s, 2, "111", "333", 2, 1, now.Add(-23*time.Hour))
	_ = s.SetSettings(ctx, "333", MemberSettings{HideBoard: true})
	b.weekly()
	calls := callsTo(rd.take(), "POST", "/channels/lb/messages")
	if len(calls) != 1 {
		t.Fatal(calls)
	}
	body := calls[0].Body
	if !strings.Contains(body, "This week's highlights") || !strings.Contains(body, `Most active:** \u003c@111\u003e · 2 matches`) ||
		!strings.Contains(body, "First match") || strings.Contains(body, "333") {
		t.Fatal(body)
	}
	if parse, users, roles, ok := allowed(t, body); !ok || len(parse)+len(users)+len(roles) != 0 {
		t.Fatal("weekly post may ping", body)
	}
}

// Season recap: queued at the rollover, posted once per server with a leaderboard channel, no pings, hidden players
// left out, retried when a post failed.
func TestSeasonRecapPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	cfg := *b.cfg()
	cfg.Guilds = []GuildConfig{{GuildID: testMain, Main: true, LeaderboardChannel: "lb"}, {GuildID: testOff, LeaderboardChannel: "lbfail"},
		{GuildID: "nolb"}}
	b.cfgp.Store(&cfg)
	s1 := cfg.SeasonRule().ByNumber(1)
	now := s1.End.Add(time.Hour)
	b.now = func() time.Time { return now }
	finalMatch(t, s, 1, "111", "222", 2, 1, s1.End.Add(-48*time.Hour))
	finalMatch(t, s, 2, "111", "333", 2, 1, s1.End.Add(-47*time.Hour))
	finalMatch(t, s, 3, "111", "222", 2, 1, s1.End.Add(time.Minute)) // next season: not in it
	_ = s.SaveSeasonResults(ctx, 1, []SeasonResult{{DiscordID: "111", XP: 300, Rank: 3}, {DiscordID: "222", XP: 100, Rank: 2}})
	_ = s.SetSettings(ctx, "333", MemberSettings{HideBoard: true})
	fail := &failDiscord{fakeDiscord: rd.fakeDiscord, fail: map[string]bool{"lbfail": true}}
	b.s.Client = &http.Client{Transport: fail}
	b.queueSeasonRecap(ctx, 1, now)
	b.seasonRecapPosts(ctx)
	calls := rd.take()
	posts := callsTo(calls, "POST", "/channels/lb/messages")
	if len(posts) != 1 || !strings.Contains(posts[0].Body, "Season 1 recap") || !strings.Contains(posts[0].Body, "Level 3 · 2 matches") ||
		strings.Contains(posts[0].Body, "333") || strings.Contains(posts[0].Body, `<@`) {
		t.Fatal(sentText(calls))
	}
	if parse, users, roles, ok := allowed(t, posts[0].Body); !ok || len(parse)+len(users)+len(roles) != 0 {
		t.Fatal("recap may ping")
	}
	// The failed server is retried after seasonPostRetry, the done one not again.
	b.s.Client = &http.Client{Transport: rd}
	b.seasonRecapPosts(ctx)
	if c := rd.take(); len(c) != 0 {
		t.Fatal("retried too soon", sentText(c))
	}
	now = now.Add(seasonPostRetry)
	b.seasonRecapPosts(ctx)
	calls = rd.take()
	if len(callsTo(calls, "POST", "/channels/lbfail/messages")) != 1 || len(callsTo(calls, "POST", "/channels/lb/messages")) != 0 {
		t.Fatal(sentText(calls))
	}
	if v, _ := s.Meta(ctx, metaSeasonRecap); v != "" {
		t.Fatal("still pending", v)
	}
}

// ---------------------------------------------------------------- rating tiers

func TestRatingTiersPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	cfg := *b.cfg()
	cfg.RatingTiers = TiersConfig{Guilds: map[string]bool{testMain: true}}
	b.cfgp.Store(&cfg)
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[]`)
	n := 0
	rd.mu.Lock()
	rd.routes["POST /api/v9/guilds/"+testMain+"/roles"] = func() (int, string) { n++; return 200, `{"id":"tier` + strconv.Itoa(n) + `"}` }
	rd.mu.Unlock()
	rd.set("GET /api/v9/guilds/"+testMain+"/members/111", 200, `{"user":{"id":"111"},"roles":[]}`)
	_, _ = s.pool.Exec(ctx, `INSERT INTO ratings (discord_id, rating, rated, wins, losses, opponents) VALUES ('111', 1120, 6, 4, 2, 5)`)
	// Off by default: no roles at all.
	b.syncTiers()
	if c := rd.take(); len(callsTo(c, "POST", "/guilds/"+testMain+"/roles")) != 0 {
		t.Fatal(sentText(c))
	}
	b.onInteraction(b.s, slash(testMain, member("111"), "settings", strOpt("rank_role", "on")))
	calls := rd.take()
	created := callsTo(calls, "POST", "/guilds/"+testMain+"/roles")
	if len(created) != 4 {
		t.Fatal(sentText(calls))
	}
	for _, c := range created {
		if !strings.Contains(c.Body, `"mentionable":false`) {
			t.Fatal("mentionable tier role", c.Body)
		}
	}
	if len(callsTo(calls, "PUT", "/guilds/"+testMain+"/members/111/roles/tier3")) != 1 || !strings.Contains(sentText(calls), "Rating role: on") {
		t.Fatal(sentText(calls)) // 1120 = Gold (the third)
	}
	// Turned off: the role goes; the roles are found again by id (no new ones).
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, `[{"id":"tier1"},{"id":"tier2"},{"id":"tier3"},{"id":"tier4"}]`)
	rd.set("GET /api/v9/guilds/"+testMain+"/members/111", 200, `{"user":{"id":"111"},"roles":["tier3"]}`)
	b.onInteraction(b.s, slash(testMain, member("111"), "settings", strOpt("rank_role", "off")))
	calls = rd.take()
	if len(callsTo(calls, "DELETE", "/guilds/"+testMain+"/members/111/roles/tier3")) != 1 || len(callsTo(calls, "POST", "/guilds/"+testMain+"/roles")) != 0 {
		t.Fatal(sentText(calls))
	}
	// /forget-me: the row is marked gone, the next check removes the role and then drops the row.
	_ = s.SetTierOptIn(ctx, "111", true)
	if err := s.RewriteMember(ctx, "111", NewTombstone(), true); err != nil {
		t.Fatal(err)
	}
	b.syncTiers()
	if c := rd.take(); len(callsTo(c, "DELETE", "/guilds/"+testMain+"/members/111/roles/tier3")) != 1 {
		t.Fatal(sentText(c))
	}
	if rows, _ := s.TierOptIns(ctx); len(rows) != 0 {
		t.Fatal(rows)
	}
}

// "View FFC profile" answers with that member's profile, privately (one private defer, no public answer).
func TestViewProfileMenuPostgres(t *testing.T) {
	b, rd, fs, _ := bot17b(t)
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{},"last_7_days":{},"days":{}}`)
	b.onInteraction(b.s, menu(testMain, member("222"), ViewProfileMenu, discordgo.UserApplicationCommand, "111", nil))
	calls := rd.take()
	cb := callsTo(calls, "POST", "/interactions/i1/tok/callback")
	if len(cb) != 1 || !strings.Contains(cb[0].Body, `"type":5`) || !strings.Contains(cb[0].Body, `"flags":64`) {
		t.Fatal("not one private defer:", sentText(calls))
	}
	for _, c := range calls {
		if c.Method == "POST" && strings.HasPrefix(c.Path, "/api/v9/channels/") {
			t.Fatal("posted in a channel", c)
		}
	}
	noDMs(t, calls)
	// Batch 17 (with 17a's card): the profile card with its More stats button (in-game names are under More stats).
	if out := sentText(calls); !strings.Contains(out, "**Rating 1000**") || !strings.Contains(out, morePrefix+"111") {
		t.Fatal(out)
	}
}

// ---------------------------------------------------------------- error codes editable by mods

func errForm(guild string, m *discordgo.Member, customID string, fields map[string]string) *discordgo.InteractionCreate {
	var rows []discordgo.MessageComponent
	for id, v := range fields {
		rows = append(rows, &discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: id, Value: v}}})
	}
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i3", AppID: "app", Token: "tok3", Type: discordgo.InteractionModalSubmit,
		GuildID: guild, ChannelID: "public", Member: m, Data: discordgo.ModalSubmitInteractionData{CustomID: customID, Components: rows}}}
}

func TestErrorCodesEditablePostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	// Batch 54: /mod bot error-edit, every mod (batch 43 had it the owner's).
	// Seeded once from the Go table, idempotent.
	b.errorCodesTick()
	if err := s.SeedErrorCodes(ctx, ErrorTable); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.ErrorRows(ctx)
	if len(rows) != len(ErrorTable) {
		t.Fatal(len(rows), len(ErrorTable))
	}
	// A regular member can't edit.
	b.onInteraction(b.s, slash(testMain, member("1"), "mod", groupOpt("bot", subOpt("error-edit", intOpt("code", 86420)))))
	if out := sentText(rd.take()); !strings.Contains(out, "Only members with the") || strings.Contains(out, "errmod:") {
		t.Fatal(out)
	}
	// A mod gets the form of the row /error shows (86420 has its own row; 86421 is in 86000-86999).
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("bot", subOpt("error-edit", intOpt("code", 86421)))))
	if out := sentText(rd.take()); !strings.Contains(out, "errmod:86000:86999") || !strings.Contains(out, "whole range") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, errForm(testMain, mod, "errmod:86420:86420", map[string]string{"title": "Opponent unreachable",
		"steps": "Both of you restart the game. See {restore_url} if 60000."}))
	calls := rd.take()
	// Batch 54: a mod action again: the mod log (batch 43: the journal).
	if logs := modLogPosts(calls); len(logs) != 1 || !strings.Contains(logs[0], "edited the /help error text of 86420") {
		t.Fatal(sentText(calls))
	}
	if !strings.Contains(sentText(calls), "Opponent unreachable") {
		t.Fatal(sentText(calls))
	}
	// /error uses it (the restore page filled in); the seed doesn't overwrite it; the list names the editor.
	_ = s.SeedErrorCodes(ctx, ErrorTable)
	b.onInteraction(b.s, slash(testMain, member("1"), "error", strOpt("code", "86420")))
	if out := sentText(rd.take()); !strings.Contains(out, "Error 86420: Opponent unreachable") || !strings.Contains(out, DefaultRestoreURL) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("bot", subOpt("error-list"))))
	if out := sentText(rd.take()); !strings.Contains(out, "`86420` Opponent unreachable · edited by") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// A code with no row: a new single-code row.
	b.onInteraction(b.s, errForm(testMain, mod, "errmod:12345:12345", map[string]string{"title": "New", "steps": "Try again."}))
	rd.take()
	if _, e, ok := LookupErrorIn(b.errorTable(), "12345"); !ok || e.Title != "New" {
		t.Fatal(e, ok)
	}
	// Empty steps are refused.
	b.onInteraction(b.s, errForm(testMain, mod, "errmod:86420:86420", map[string]string{"title": "x", "steps": " "}))
	if out := sentText(rd.take()); !strings.Contains(out, "can't be empty") {
		t.Fatal(out)
	}
	// The database down (closed store): the Go table answers.
	b.forgetErrorCache()
	s.Close()
	if _, e, ok := LookupErrorIn(b.errorTable(), "86420"); !ok || e.Title != "The connection to your opponent failed" {
		t.Fatal(e)
	}
}

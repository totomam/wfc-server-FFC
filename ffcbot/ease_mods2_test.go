package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// dashBot: a server with a dashboard in "dash" (its message is the last one there), nothing for the mods yet.
func dashBot(t *testing.T) (*Bot, *stickyDiscord, *Store, *stickyClock) {
	t.Helper()
	b, _, fs, s := b57Bot(t)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, `{"reviews":[]}`)
	sd := newStickyDiscord()
	b.s.Client = &http.Client{Transport: sd}
	ctx := context.Background()
	clk := &stickyClock{t: time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)}
	b.now = clk.now
	if _, err := s.pool.Exec(ctx, "DELETE FROM matches"); err != nil {
		t.Fatal(err)
	}
	set := func(k, v string) {
		if err := s.SetMeta(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	set(metaDashItems+testMain, "")
	set(metaDashDue+testMain, "")
	set("dashboard_msg:"+testMain, "")
	set("dashboard_channel:"+testMain, "dash")
	t.Cleanup(func() {
		_ = s.SetMeta(ctx, "dashboard_channel:"+testMain, "")
		_ = s.SetMeta(ctx, "dashboard_msg:"+testMain, "")
	})
	b.stickyChannelsChanged()
	b.refreshDashboard()
	clk.add(2 * time.Minute)
	b.stickyDue()
	sd.take()
	return b, sd, s, clk
}

// restoreAPI: a game server whose restore requests are body.
func restoreAPI(b *Bot, t *testing.T, body string) {
	fs := &fakeServer{answers: map[string]func(http.ResponseWriter){"/api/ffc/bot/restore_reviews": answer(200, body)}}
	srv := httptest.NewServer(fs)
	t.Cleanup(srv.Close)
	b.api = NewServerAPI(srv.URL, "k")
}

func dispute(t *testing.T, s *Store, id int64, at time.Time) {
	t.Helper()
	m := &Match{ID: id, A: "111", B: "222", StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(1, 0, 0), ClaimB: sc(0, 1, 0), DisputedAt: at}
	if _, err := s.InsertMatch(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReport(context.Background(), m); err != nil {
		t.Fatal(err)
	}
}

// Something new moves the dashboard once, below what members wrote; the old copy goes after the new one is there.
func TestDashboardMovesForNewsPostgres(t *testing.T) {
	b, sd, s, clk := dashBot(t)
	ctx := context.Background()
	old, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	posts := func(calls []discordCall) int { return len(callsTo(calls, "POST", "/channels/dash/messages")) }
	step := func() []discordCall {
		b.refreshDashboard()
		clk.add(61 * time.Second)
		b.stickyDue()
		return sd.take()
	}
	// It is the last message already: posted again all the same (an edit doesn't make the channel unread), once.
	dispute(t, s, 19901, clk.now())
	if c := step(); posts(c) != 1 || len(callsTo(c, "DELETE", "/channels/dash/messages/"+old)) != 1 {
		t.Fatal(sentText(c))
	}
	if c := step(); posts(c) != 0 {
		t.Fatal(sentText(c))
	}
	old, _ = s.Meta(ctx, "dashboard_msg:"+testMain)
	// Members wrote below; two new things: one move.
	sd.memberPosts("dash", "9999")
	dispute(t, s, 19902, clk.now())
	b.refreshDashboard()
	dispute(t, s, 19903, clk.now())
	c := step()
	cur, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	post, del := indexOf(c, "POST", "/channels/dash/messages"), indexOf(c, "DELETE", "/channels/dash/messages/"+old)
	if posts(c) != 1 || del < post || cur == old || cur != sd.lastOf("dash") || !strings.Contains(sentText(c), `"flags":4096`) || strings.Contains(sentText(c), `"users":["`) {
		t.Fatal(sentText(c))
	}
	// Solved, or the same list after a restart: no move.
	sd.memberPosts("dash", "9999")
	if _, err := s.pool.Exec(ctx, "UPDATE matches SET state = 'void' WHERE id = 19901"); err != nil {
		t.Fatal(err)
	}
	b.dash.hash = nil
	if c := step(); posts(c) != 0 {
		t.Fatal(sentText(c))
	}
	// A refused delete: the id is kept and the copy goes at the next move.
	sd.failDelete = true
	dispute(t, s, 19904, clk.now())
	if c := step(); posts(c) != 1 {
		t.Fatal(sentText(c))
	}
	sd.failDelete = false
	sd.memberPosts("dash", "9999")
	dispute(t, s, 19905, clk.now())
	if c := step(); posts(c) != 1 || len(callsTo(c, "DELETE", "/channels/dash/messages/"+cur)) != 1 {
		t.Fatal(sentText(c))
	}
}

// A copy left by a crash goes at the start; a source that doesn't answer makes nothing new when it is back.
func TestDashboardNeverTwicePostgres(t *testing.T) {
	b, sd, s, _ := dashBot(t)
	ctx := context.Background()
	cur, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	b.cfg().AppID = "app"
	menu := `"components":[{"type":1,"components":[{"type":3,"custom_id":"x57:mt","options":[]}]}]`
	sd.routes["GET /channels/dash/messages"] = `[{"id":"` + cur + `","author":{"id":"app"},` + menu + `},{"id":"77","author":{"id":"app"},` + menu + `},
		{"id":"78","author":{"id":"app"},"components":[]},{"id":"79","author":{"id":"5"},` + menu + `}]`
	b.stickyStartup()
	c := sd.take()
	if len(callsTo(c, "DELETE", "/channels/dash/messages/77")) != 1 || strings.Count(sentText(c), "DELETE") != 1 {
		t.Fatal(sentText(c))
	}
	d := DashData{Reviews: []RestoreReview{{ID: 5}}}
	b.dashNews(ctx, testMain, "dash", d, false)
	b.dashNews(ctx, testMain, "dash", DashData{Unread: []string{dashKeyRestore}}, false)
	b.sticky.mu.Lock()
	b.sticky.dirty = nil
	b.sticky.mu.Unlock()
	b.dashNews(ctx, testMain, "dash", d, false)
	b.sticky.mu.Lock()
	defer b.sticky.mu.Unlock()
	if len(b.sticky.dirty) != 0 {
		t.Fatal("moved for something old")
	}
}

// Turning things off: the post goes, it stays off (also against the config file and create-channels), and on again by setting it.
func TestTurnOffPostgres(t *testing.T) {
	b, fg, _, s := bot18(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	b.cfgp.Store(&Config{Guilds: []GuildConfig{{GuildID: testMain, Main: true, ModRole: testModRole, BattleChannel: "battles", TournamentChannel: "file", LogChannel: testModLog, ModQueueChannel: "modq"}}})
	for k, v := range map[string]string{metaLiveChannel + testMain: "live", metaLiveMsg + testMain: "77", metaSetupOff + testMain: "", metaSetupLost + testMain: "",
		metaPanelChannel + testMain: "", "dashboard_channel:" + testMain: ""} {
		if err := s.SetMeta(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	b.reloadGuilds(ctx)
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("setup", subOpt("turn-off"))))
	out := sentText(fg.take())
	for _, want := range []string{`"value":"leaderboard_live"`, `"value":"tournament_channel"`, `"custom_id":"x57:to:` + testMod} {
		if !strings.Contains(out, want) {
			t.Fatal(want, out)
		}
	}
	for _, not := range []string{`"value":"battle_channel"`, `"value":"modqueue_channel"`, `"value":"log_channel"`, `"value":"panel"`} {
		if strings.Contains(out, not) {
			t.Fatal(not, out)
		}
	}
	pick := func(k string) []discordCall {
		b.onInteraction(b.s, selectMenu(testMain, mod, "x57:to:"+testMod, true, k))
		return fg.take()
	}
	c := pick("leaderboard_live")
	if len(callsTo(c, "DELETE", "/channels/live/messages/77")) != 1 || !strings.Contains(sentText(c), "**Live leaderboard** is off; its post is deleted.") || !strings.Contains(sentText(c), "turned off: live leaderboard") {
		t.Fatal(sentText(c))
	}
	if c := pick("battle_channel"); !strings.Contains(sentText(c), StaleButtonText) || b.guild(testMain).BattleChannel != "battles" {
		t.Fatal(sentText(c))
	}
	pick("tournament_channel")
	g := b.guild(testMain)
	if no, _ := noTournaments(g); g.TournamentChannel != "" || no != TournamentsOffText {
		t.Fatal(g.TournamentChannel, no)
	}
	if text, _ := b.setupAnswer(g); !strings.Contains(text, "Turned off: tournaments, live leaderboard") {
		t.Fatal(text)
	}
	if p := PlanChannels(b.withOff(ctx, testMain, b.createState(ctx, g))); strings.Contains(slotLabels(append(p.Create[0].Keys, "")), "tournaments") || len(p.Reuse) == 0 {
		t.Fatal(p)
	}
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("setup", subOpt("channels", chanOpt("tournament_channel", "222333444555666777")))))
	fg.take()
	if g := b.guild(testMain); g.TournamentsOff || g.TournamentChannel != "222333444555666777" || strings.Join(b.metaList(ctx, metaSetupOff+testMain), ",") != "leaderboard_live" {
		t.Fatal(g, b.metaList(ctx, metaSetupOff+testMain))
	}
	// The old name of create-channels from a client that still shows it.
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("setup", subOpt("create_channels"))))
	if out := sentText(fg.take()); !strings.Contains(out, "cch:go:") && !strings.Contains(out, "nothing to create") {
		t.Fatal(out)
	}
}

// What the bot lost is one thing on the dashboard, gone when it is fixed; a forgotten channel stays named until it is set or off.
func TestDashboardShowsWhatIsLostPostgres(t *testing.T) {
	b, fg, fs, s := bot18(t)
	b.cfg().AppID = "app"
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, `{"reviews":[]}`)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	_ = s.SetMeta(ctx, metaSetupLost+testMain, "")
	_ = s.SetMeta(ctx, metaSetupOff+testMain, "")
	_ = s.SetMeta(ctx, metaLiveChannel+testMain, "")
	fg.channels = `[{"id":"modlog","type":0}]` // #battles is gone
	g := b.guild(testMain)
	d := b.dashData(ctx, g)
	text := DashboardText(DashData{Lost: d.Lost})
	if len(d.Lost) != 1 || !strings.Contains(text, "· 1 thing needs you**") || !strings.Contains(text, "• Deleted channel: match posts.") || strings.Join(dashKeys(DashData{Lost: []string{"a", "b"}}), ",") != dashKeyLost {
		t.Fatal(d.Lost, text)
	}
	if ids := strings.Join(customIDsOf(DashboardButtons(DashData{Lost: d.Lost})), ","); ids != "x57:go:setup=Check the setup" {
		t.Fatal(ids)
	}
	fg.channels = `[{"id":"modlog","type":0},{"id":"battles","type":0}]`
	if d := b.dashData(ctx, g); len(d.Lost) != 1 { // read again after dashCheckEvery, or ...
		t.Fatal(d.Lost)
	}
	b.onInteraction(b.s, button(testMain, mod, "x57:go:setup")) // ... after a look at the setup
	fg.take()
	if d := b.dashData(ctx, g); len(d.Lost) != 0 {
		t.Fatal(d.Lost)
	}
	b.noteLost(ctx, metaLiveChannel+testMain)
	if d := b.dashData(ctx, g); len(d.Lost) != 1 || !strings.Contains(d.Lost[0], "live leaderboard") {
		t.Fatal(d.Lost)
	}
	if no, _ := b.turnOff(g, testMod, "leaderboard_live"); no != "" {
		t.Fatal(no)
	}
	if d := b.dashData(ctx, g); len(d.Lost) != 0 {
		t.Fatal(d.Lost)
	}
}

// The buttons and menus that took the place of the removed /mod commands.
func moveAsk(guild string, m *discordgo.Member, old, now string) *discordgo.InteractionCreate {
	return selectMenu(guild, m, "x57:ms:"+old+":"+m.User.ID, true, now)
}

func unlinkAsk(guild string, m *discordgo.Member, player, game string) *discordgo.InteractionCreate {
	return selectMenu(guild, m, "x57:gu:"+player+":"+m.User.ID, true, game)
}

// fixExact: the exact score form of the fix card.
func fixScoreForm(guild string, m *discordgo.Member, id, aw, bw string) *discordgo.InteractionCreate {
	return modal(guild, m, "x58:f:"+id+":none:"+m.User.ID, map[string]string{"a": aw, "b": bw, "d": ""})
}

// A client that still shows a removed command gets its entry of Mod tools; a player is refused.
func TestRemovedModCommandsPostgres(t *testing.T) {
	b, fd, fs, _ := b57Bot(t)
	mod := member(testMod, testModRole)
	for _, p := range modCommand.Options {
		if removedModCommands[p.Name] != "" {
			t.Error("still there:", p.Name)
		}
		for _, s := range p.Options {
			if removedModCommands[p.Name+" "+s.Name] != "" {
				t.Error("still there:", p.Name, s.Name)
			}
		}
	}
	for path, want := range map[string]string{"player pairs": "**Pairs of accounts**", "player board": "**Looking for a battle**", "bot stats": "7 days", "bot transfer": "**Move games to another account**",
		"rating remove-pair": "**Pairs of accounts**", "rating not-same-person": "**Pairs of accounts**", "restore resolve": "select **Review**", "unlink-player": "**Unlink a game…**"} {
		opt := subOpt(path)
		if g, s, ok := strings.Cut(path, " "); ok {
			opt = groupOpt(g, subOpt(s))
		}
		b.onInteraction(b.s, slash(testMain, mod, "mod", opt))
		if out := sent17(fd.take()); !strings.Contains(out, want) || !strings.Contains(out, ModToolsMenuID) || !strings.Contains(out, `"flags":64`) {
			t.Error(path, out)
		}
		b.onInteraction(b.s, slash(testMain, member("1"), "mod", opt))
		if out := sent17(fd.take()); !strings.Contains(out, "Only members with the") {
			t.Error(path, out)
		}
	}
	// Somebody who left the server, or has no game: found by Discord ID.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b.onInteraction(b.s, modal(testMain, mod, "x57:lm:"+testMod, map[string]string{"q": "731900000000000111"}))
	if out := sent17(fd.take()); !strings.Contains(out, "x57:mv:731900000000000111:"+testMod) {
		t.Fatal(out)
	}
	// ... and moved to an account that isn't in this server.
	b.onInteraction(b.s, modal(testMain, mod, "x57:mn:111:"+testMod, map[string]string{"q": "731900000000000222"}))
	if out := sent17(fd.take()); !strings.Contains(out, transferPrefix+"111:731900000000000222:"+testMod) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modal(testMain, mod, "x57:mn:111:"+testMod, map[string]string{"q": "nate"}))
	if out := sent17(fd.take()); !strings.Contains(out, "isn't a Discord ID") {
		t.Fatal(out)
	}
	// More saves than a row of buttons, and more requests than a row: every one can be picked.
	r := RestoreReview{Ref: "R-12", ID: 12}
	for k := 0; k < 6; k++ {
		r.Candidates = append(r.Candidates, RestoreCandidate{ThrowawayProfileID: uint32(k + 1), ProfileCreatedAt: &t0})
	}
	_, comps := RestoreDecide(r, nil)
	if m := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); m.CustomID != "x17:rr:12" || len(m.Options) != 6 {
		t.Fatal(m)
	}
	fs.answers["/api/ffc/bot/owner_checks"] = answer(200, `{"checks":[]}`)
	b.onInteraction(b.s, selectMenu(testMain, mod, "x17:rr:12", true, "5"))
	if out := sent17(fd.take()); !strings.Contains(out, "rrv:resolve:12:5:"+testMod) {
		t.Fatal(out)
	}
	if rows := RestoreListButtons(make([]RestoreReview, 25)); len(rows) != 5 {
		t.Fatal(len(rows))
	}
}

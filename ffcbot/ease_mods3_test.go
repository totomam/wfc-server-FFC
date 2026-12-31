package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Fixes after the review of batch 198's setup, menus and access.

// markedEntry: an entry of the Mod tools menu is marked in out.
func markedEntry(out string) bool {
	k := strings.Index(out, `"custom_id":"`+ModToolsMenuID+`"`)
	return k >= 0 && strings.Contains(out[k:], `"default":true`)
}

// A tool's answer marks no entry, so that entry opens the tool again; a text page marks its own.
func TestToolsCanBeOpenedAgainPostgres(t *testing.T) {
	b, fd, _, _ := b57Bot(t)
	mod := member(testMod, testModRole)
	fd.take()
	for _, tp := range modMenuTopics {
		if tp.Value == "tournament" { // its card has buttons for that
			continue
		}
		b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, true, tp.Value))
		if out := sent17(fd.take()); !strings.Contains(out, ModToolsMenuID) || markedEntry(out) == tp.Tool {
			t.Error(tp.Value, out)
		}
	}
	for _, i := range []*discordgo.InteractionCreate{selectMenu(testMain, mod, "x57:lu:"+testMod, true, "111"), button(testMain, mod, "x57:go:setup"), button(testMain, mod, "x57:go:off"),
		button(testMain, mod, "x57:go:activity"), button(testMain, mod, "x57:hp:link")} {
		b.onInteraction(b.s, i)
		if out := sent17(fd.take()); !strings.Contains(out, ModToolsMenuID) || markedEntry(out) {
			t.Error(out)
		}
	}
}

// Without a dashboard a restore request is a note with its Review button: once per request, also for what waited when the
// dashboard was turned off.
func TestRestoreNotesPostgres(t *testing.T) {
	b, sd, s, _ := dashBot(t)
	ctx := context.Background()
	g := *b.cfg()
	g.Guilds = []GuildConfig{{GuildID: testMain, Main: true, ModRole: testModRole, ModQueueChannel: "mq", LogChannel: testModLog}}
	b.cfgp.Store(&g)
	b.reloadGuilds(ctx)
	_ = s.SetMeta(ctx, metaRestoreNotes+testMain, "")
	defer s.SetMeta(ctx, metaSetupOff+testMain, "")
	api := func(ids ...int) {
		var rs []string
		for _, id := range ids {
			rs = append(rs, fmt.Sprintf(`{"ref":"R-%d","id":%d,"ingame_name":"Secret","friend_code":"123456789012","created_at":"2026-12-19T20:00:00Z","candidates":[]}`, id, id))
		}
		restoreAPI(b, t, `{"reviews":[`+strings.Join(rs, ",")+`]}`)
	}
	notes := func() []discordCall { return callsTo(sd.take(), "POST", "/channels/mq/messages") }
	api(12)
	b.restoreNotes()
	if n := notes(); len(n) != 0 {
		t.Fatal("the dashboard has it", sentText(n))
	}
	if no, _ := b.turnOff(b.guild(testMain), testMod, "mod_dashboard"); no != "" {
		t.Fatal(no)
	}
	n := notes()
	if len(n) != 1 || !strings.Contains(n[0].Body, "R-12") || !strings.Contains(n[0].Body, b17Prefix+"dr:12") || strings.Contains(n[0].Body, "Secret") || strings.Contains(n[0].Body, "123456") {
		t.Fatal(sentText(n))
	}
	api(13, 12)
	b.restoreNotes()
	b.restoreNotes()
	if n := notes(); len(n) != 1 || !strings.Contains(n[0].Body, "R-13") {
		t.Fatal(sentText(n))
	}
	api(13)
	b.restoreNotes()
	if l := b.metaList(ctx, metaRestoreNotes+testMain); strings.Join(l, ",") != "R-13" {
		t.Fatal(l)
	}
	// /help doesn't offer to set up what was turned off.
	if ids := strings.Join(customIDsOf(b.helpCard(b.guild(testMain), member(testMod, testModRole), "").Components), " "); strings.Contains(ids, "x57:go:create") {
		t.Fatal(ids)
	}
}

// The wish to move is kept over a restart, and gone after the move.
func TestDashboardMoveSurvivesRestartPostgres(t *testing.T) {
	b, sd, s, clk := dashBot(t)
	ctx := context.Background()
	dispute(t, s, 19951, clk.now())
	b.refreshDashboard()
	sd.take()
	b.sticky.mu.Lock() // a restart
	b.sticky.dirty, b.sticky.started = nil, false
	b.sticky.mu.Unlock()
	clk.add(2 * time.Minute)
	b.stickyLoop()
	if n := len(callsTo(sd.take(), "POST", "/channels/dash/messages")); n != 1 {
		t.Fatal(n, "moves")
	}
	if v, _ := s.Meta(ctx, metaDashDue+testMain); v != "" {
		t.Fatal(v)
	}
	b.stickyMark("dash", clk.now())
	clk.add(2 * time.Minute)
	b.stickyDue()
	if n := len(callsTo(sd.take(), "POST", "/channels/dash/messages")); n != 0 {
		t.Fatal("moved again")
	}
}

// The sweep at the start reads the id under the lock: a dashboard posted meanwhile stays.
func TestStartSweepKeepsNewDashboardPostgres(t *testing.T) {
	b, sd, s, _ := dashBot(t)
	b.cfg().AppID = "app"
	menu := `"components":[{"type":1,"components":[{"type":3,"custom_id":"x57:mt","options":[]}]}]`
	sd.routes["GET /channels/dash/messages"] = `[{"id":"new","author":{"id":"app"},` + menu + `},{"id":"old","author":{"id":"app"},` + menu + `}]`
	b.dash.run.Lock() // the first refresh is at work
	done := make(chan struct{})
	go func() { b.stickyStartup(); close(done) }()
	time.Sleep(100 * time.Millisecond)
	if err := s.SetMeta(context.Background(), "dashboard_msg:"+testMain, "new"); err != nil {
		t.Fatal(err)
	}
	b.dash.run.Unlock()
	<-done
	if c := sd.take(); len(callsTo(c, "DELETE", "/channels/dash/messages/new")) != 0 || len(callsTo(c, "DELETE", "/channels/dash/messages/old")) != 1 {
		t.Fatal(sentText(c))
	}
}

// Discord doesn't answer the look at the setup: what was known stays, and what isn't known makes nothing new later.
func TestFailedSetupLookIsNoNewsPostgres(t *testing.T) {
	b, fg, _, s := bot18(t)
	b.cfg().AppID = "app"
	ctx := context.Background()
	for _, k := range []string{metaSetupLost, metaSetupOff, metaLiveChannel} {
		_ = s.SetMeta(ctx, k+testMain, "")
	}
	g := b.guild(testMain)
	fg.channels = "" // no answer that can be read
	d := b.dashData(ctx, g)
	if len(d.Lost) != 0 || !strings.Contains(strings.Join(d.Unread, ""), dashKeyLost) {
		t.Fatal(d.Lost, d.Unread)
	}
	fg.channels = `[{"id":"modlog","type":0}]` // looked at again at once
	if d = b.dashData(ctx, g); len(d.Lost) == 0 || strings.Contains(strings.Join(d.Unread, ""), dashKeyLost) {
		t.Fatal(d.Lost, d.Unread)
	}
	fg.channels = ""
	b.forgetSetupCheck(testMain)
	if d := b.dashData(ctx, g); len(d.Lost) == 0 || strings.Contains(strings.Join(d.Unread, ""), dashKeyLost) {
		t.Fatal("forgotten", d.Lost, d.Unread)
	}
}

// Open the tournament is for everybody who may run tournaments; the other tools aren't.
func TestOpenTournamentWithManageServer(t *testing.T) {
	b, fd, _, _ := b57Bot(t)
	m := member("5")
	m.Permissions = discordgo.PermissionManageGuild
	b.onInteraction(b.s, button(testMain, m, "x57:go:tournament"))
	if out := sent17(fd.take()); strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	for _, id := range []string{"x57:go:lookup", "x57:mt"} {
		b.onInteraction(b.s, button(testMain, m, id))
		if out := sent17(fd.take()); !strings.Contains(out, "Only members with the") {
			t.Fatal(id, out)
		}
	}
	b.onInteraction(b.s, button(testMain, member("6"), "x57:go:tournament"))
	if out := sent17(fd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
}

// Undo doesn't open a tournament again where they are turned off.
func TestUndoCancelWithTournamentsOffPostgres(t *testing.T) {
	b, _, _, s := b57Bot(t)
	ctx := context.Background()
	tr := &Tournament{GuildID: testMain, Name: "Cup", Format: FormatSwiss, BestOf: 3, State: TStateCancelled}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	tr.State = TStateCancelled // a new one is always open
	if err := s.SaveTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	was := *tr
	was.State = TStateSignup
	g := *b.guild(testMain)
	g.TournamentsOff = true
	a := ModAction{Kind: ActTState, Guild: testMain, Target: fmt.Sprint(tr.ID), Before: &ActSnap{TFull: &TFullSnap{T: was}}, After: &ActSnap{TFull: &TFullSnap{T: *tr}}}
	if msg, _ := b.undoTournament(ctx, &g, a, testMod); msg != TournamentsOffText {
		t.Fatal(msg)
	}
}

// The season-end post fits Discord with the worst names, and keeps its last line.
func TestSeasonEndTextFits(t *testing.T) {
	names, best := map[string]string{}, map[string]string{}
	var rs []SeasonResult
	for k := 0; k < 10; k++ {
		id := fmt.Sprint(k)
		names[id], best[id] = strings.Repeat("_", 32), "won **"+strings.Repeat(`\*`, 60)+"**"
		rs = append(rs, SeasonResult{id, 100 - k, 1})
	}
	s := SeasonEndText(4, rs, names, best)
	if n := runeLen(s); n > 1990 || !strings.HasPrefix(s, "**Season 4 ended**") || !strings.Contains(s, "\n5. ") || !strings.HasSuffix(s, "\n-# Season 5 has started: levels began again at 1. Ratings stay.") {
		t.Fatal(n, s)
	}
}

// The mod role can't be a role the bot gives to players.
func TestModRoleNotABotRolePostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	if err := s.SetRankRole(ctx, testMain, 3, "7003"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChampion(ctx, testMain, "7010", ""); err != nil {
		t.Fatal(err)
	}
	b.reloadGuilds(ctx)
	roles := []string{"7003", "7010"}
	for k, key := range []string{metaLinkedRole, rankedRoleKey, casualRoleKey, "lfb_role:", "news_role:", "tournament_role:"} {
		id := fmt.Sprint(7020 + k)
		if err := s.SetMeta(ctx, key+testMain, id); err != nil {
			t.Fatal(err)
		}
		defer s.SetMeta(ctx, key+testMain, "")
		roles = append(roles, id)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO tier_roles (guild_id, name, role_id) VALUES ($1, 'Gold', '7030') ON CONFLICT (guild_id, name) DO UPDATE SET role_id = '7030'`, testMain); err != nil {
		t.Fatal(err)
	}
	defer s.pool.Exec(ctx, `DELETE FROM tier_roles`)
	for _, id := range append(roles, "7030") {
		b.onInteraction(b.s, slash(testMain, admin("9"), "admin", subOpt("mod-role", roleOpt("role", id))))
		if calls := fd.take(); !b54Refused(calls, BotRoleModText) {
			t.Fatal(id, sentText(calls))
		}
	}
	if set, _ := s.AllGuildSettings(ctx); set[testMain].ModRole != "" {
		t.Fatal(set[testMain])
	}
}

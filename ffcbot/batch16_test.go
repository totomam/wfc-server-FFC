package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 16 unit tests (the DB parts: store_batch16_db_test.go).

func TestBannedText(t *testing.T) {
	if s := BannedText(map[string]bool{"2": true, "1": true, "3": false}); s != "ban:1,2" {
		t.Fatal(s)
	}
	if ParseBanned("") != nil || ParseBanned("1,2") != nil {
		t.Fatal("unsaved list parsed")
	}
	if m := ParseBanned("ban:"); m == nil || len(m) != 0 {
		t.Fatal(m)
	}
	if m := ParseBanned("ban:1,2"); !m["1"] || !m["2"] || len(m) != 2 {
		t.Fatal(m)
	}
}

// deferKind: the first call must be a deferred answer; ephemeral reports its flag.
func deferKind(t *testing.T, calls []discordCall) (ephemeral bool) {
	t.Helper()
	if len(calls) == 0 || !strings.HasSuffix(calls[0].Path, "/callback") || !strings.Contains(calls[0].Body, `"type":5`) {
		t.Fatalf("not deferred first: %s", sentText(calls))
	}
	return strings.Contains(calls[0].Body, `"flags":64`)
}

// Batch 16: commands that call the game API defer first (Discord's 3 s), ephemeral where the answer is.
func TestAPICommandsDeferFirst(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/link/start"] = answer(409, `{"error":"linked_to_other_account"}`)
	// Batch 17a: /link reads the code back first (no API call); its Confirm button defers, then asks the server.
	b.onInteraction(b.s, slash(testMain, member("1"), "link", strOpt("friend_code", "123456789012")))
	if calls := fd.take(); len(calls) != 1 || !strings.Contains(calls[0].Body, "ux:fc:ok:123456789012") || len(fs.take()) != 0 {
		t.Fatal(sentText(calls))
	}
	b.onInteraction(b.s, button(testMain, member("1"), "ux:fc:ok:123456789012"))
	calls := fd.take()
	if !deferKind(t, calls) || len(calls) != 2 || !strings.Contains(calls[1].Body, "another Discord account") {
		t.Fatal(sentText(calls))
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1","name":"Nate","friend_code":"123456789012"}]}`)
	b.onInteraction(b.s, slash(testMain, member("1"), "unlink", strOpt("friend_code", "999")))
	if calls := fd.take(); !deferKind(t, calls) || !strings.Contains(sentText(calls), "None of your linked games") {
		t.Fatal(sentText(calls))
	}
	// /code answers publicly: a public defer, then the edit.
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "code"))
	calls = fd.take()
	if deferKind(t, calls) || len(calls) != 2 || calls[1].Method != "PATCH" || !strings.Contains(calls[1].Body, "123456 789012") {
		t.Fatal(sentText(calls))
	}
	// ...and its errors go private: the public "thinking" answer is deleted, an ephemeral followup says why.
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "code", strOpt("name", "Someone")))
	calls = fd.take()
	if deferKind(t, calls) || len(calls) != 3 || calls[1].Method != "DELETE" || !strings.Contains(calls[2].Body, `"flags":64`) ||
		!strings.Contains(calls[2].Body, "None of your games is called") {
		t.Fatal(sentText(calls))
	}
}

// Batch 16: /link's steps match the configuration and never show a broken channel mention. Batch 21: no main-server
// line or invite in any server.
func TestLinkStepsText(t *testing.T) {
	main := &GuildConfig{GuildID: "m", Main: true, LinksChannel: "L", BattleChannel: "B"}
	s := LinkStepsText(main, "Nate", "999100000123", true)
	if !strings.Contains(s, "link message in <#L>") || !strings.Contains(s, HelpRef(HelpBattles)) || !strings.Contains(s, "999100 000123") {
		t.Fatal(s)
	}
	if s := LinkStepsText(main, "Nate", "1", false); strings.Contains(s, "link message") || !strings.Contains(s, "/profile") {
		t.Fatal("announce_links off still promises the link message:", s)
	}
	off := &GuildConfig{GuildID: "o"}
	s = LinkStepsText(off, "Nate", "1", true)
	if strings.Contains(s, "<#") || strings.Contains(s, "link message") || strings.Contains(strings.ToLower(s), "main") || !strings.Contains(s, "/profile") {
		t.Fatal(s)
	}
}

// Batch 16: /setup warns when a server has no mod log or mod queue channel (batch 21: every server, not just main).
func TestSetupWarnings(t *testing.T) {
	for _, g := range []GuildConfig{{Main: true}, {}} {
		if s := SetupWarnings(g); !strings.Contains(s, "Note: no channel for notes to the mods") || !strings.Contains(s, "Note: no mod log channel") {
			t.Fatal(s)
		}
	}
	if s := SetupWarnings(GuildConfig{LogChannel: "1", ModQueueChannel: "2"}); s != "" {
		t.Fatal(s)
	}
}

// Batch 16: the integrity summary counts disputes per player and who loses them (counts only, no pings).
func TestIntegrityDisputes(t *testing.T) {
	disputed := func(id int64, a, b, ca, cb string) *Match {
		m := sess(id, a, b, "", t0, t0)
		m.Report = Report{EndedAt: t0, State: StatePending}
		m.Report.Answer(ClaimA, ca, t0)
		m.Report.Answer(ClaimB, cb, t0.Add(time.Minute))
		m.Report.Answer(ClaimA, ca, t0.Add(2*time.Minute)) // both stand by their answers
		return m
	}
	var ms []*Match
	for k := int64(1); k <= 3; k++ { // x vs y three times: the mods use y's report twice, void once
		m := disputed(k, "x", "y", sc(2, 0, 0), sc(0, 2, 0))
		if m.Report.State != StateDisputed {
			t.Fatalf("not disputed: %+v", m.Report)
		}
		pick := ClaimB
		if k == 3 {
			pick = StateVoid
		}
		m.Report.ModResolve(pick, "mod", t0.Add(time.Hour))
		ms = append(ms, m)
	}
	// z disputes a modded result twice; the mods keep it both times.
	for k := int64(4); k <= 5; k++ {
		m := sess(k, "z", "w", "", t0, t0)
		m.Report = Report{EndedAt: t0, State: StatePending}
		m.Report.AutoFinal(sc(2, 1, 0), t0)
		m.Report.Contest("z", sc(0, 2, 0), t0.Add(time.Hour))
		m.Report.ContestToMods(ContestNo, t0.Add(time.Hour))
		m.Report.ModResolve(ClaimA, "mod", t0.Add(2*time.Hour))
		ms = append(ms, m)
	}
	th := IntegritySummary{}.Thresholds()
	rep := Integrity(ms, th)
	got := map[string]int{}
	for _, row := range rep.Disputes {
		got[row.A] = row.N
	}
	if got["x"] != 3 || got["y"] != 3 || got["z"] != 2 || got["w"] != 0 {
		t.Fatal(rep.Disputes)
	}
	lost := map[string]int{}
	for _, row := range rep.LostDisputes {
		lost[row.A] = row.N
	}
	if lost["x"] != 2 || lost["y"] != 0 || lost["z"] != 2 || len(lost) != 2 {
		t.Fatal(rep.LostDisputes)
	}
	text := IntegrityText(rep, th, t0, t0)
	if !strings.Contains(text, "Several of their scores went to the mods") || !strings.Contains(text, "<@x>: 2 of 3 decided scores") {
		t.Fatal(text)
	}
}

// Batch 16: one public answer per 10 s per user per command; the next one inside that time is private.
func TestCooldowns(t *testing.T) {
	var c cooldowns
	if c.Allow("1", "dns", t0) != 0 || c.Allow("2", "dns", t0) != 0 || c.Allow("1", "error", t0) != 0 {
		t.Fatal("first uses refused")
	}
	if w := c.Allow("1", "dns", t0.Add(3*time.Second)); w != 7*time.Second {
		t.Fatal(w)
	}
	if c.Allow("1", "dns", t0.Add(CooldownEvery)) != 0 {
		t.Fatal("refused after the cooldown")
	}
	if s := CooldownText("dns", 6500*time.Millisecond); s != "You just used /dns. Try again in 7 s." {
		t.Fatal(s)
	}
	b, fd, _ := restoreTestBot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "dns"))
	publicAnswer(t, fd.take())
	b.onInteraction(b.s, slash(testMain, member("1"), "dns"))
	calls := fd.take()
	if len(calls) != 1 || !strings.Contains(calls[0].Body, `"flags":64`) || !strings.Contains(calls[0].Body, "Try again in") {
		t.Fatal(sentText(calls))
	}
	b.onInteraction(b.s, slash(testMain, member("2"), "dns")) // someone else isn't affected
	publicAnswer(t, fd.take())
}

// Batch 16: the command list after the cuts and merges; mod commands are hidden from regular members by default.
func TestCommandList(t *testing.T) {
	byName := map[string]*discordgo.ApplicationCommand{}
	for _, c := range commands {
		if byName[c.Name] != nil {
			t.Fatal("duplicate", c.Name)
		}
		byName[c.Name] = c
	}
	// Batch 29 (owner: "I like all your suggestions, but keep code and tierlist"): 9 player commands, one mod command.
	players := []string{"link", "code", "crosscode", "profile", "leaderboard", "vivo", "tierlist", "tournament", "help", "settings"}
	mods := []string{"mod"}
	for _, n := range players {
		if c := byName[n]; c == nil || c.DefaultMemberPermissions != nil {
			t.Fatalf("player command %s missing or hidden", n)
		}
	}
	for _, n := range mods {
		if c := byName[n]; c == nil || c.DefaultMemberPermissions == nil || *c.DefaultMemberPermissions != discordgo.PermissionManageMessages {
			t.Fatalf("mod command %s missing or not hidden", n)
		}
	}
	for _, gone := range []string{"void", "history", "transfer", "export", "stats", "unlink-player", "restore-reviews", "restore-review",
		"unlink", "error", "dns", "h2h", "forget-me", "reports", "match", "restore", "tournament-admin", "setup"} { // batch 29
		if byName[gone] != nil {
			t.Fatalf("/%s should be gone", gone)
		}
	}
	// Batch 43: /admin, Administrator only (admin43.go).
	if c := byName["admin"]; c == nil || c.DefaultMemberPermissions == nil || *c.DefaultMemberPermissions != discordgo.PermissionAdministrator {
		t.Fatal("/admin missing or not Administrator-only")
	}
	// Batch 57 (U17): + the members' Apps menu item for mods, hidden like /mod.
	if c := byName[LookupMenuName]; c == nil || c.Type != discordgo.UserApplicationCommand || c.DefaultMemberPermissions == nil ||
		*c.DefaultMemberPermissions != discordgo.PermissionManageMessages {
		t.Fatal("the mods' member menu is missing or not hidden")
	}
	// Batch 58 (M20): + the message Apps menu "Fix this match" for mods, hidden like /mod.
	if c := byName[FixMatchMenu]; c == nil || c.Type != discordgo.MessageApplicationCommand || c.DefaultMemberPermissions == nil ||
		*c.DefaultMemberPermissions != discordgo.PermissionManageMessages {
		t.Fatal("the mods' message menu is missing or not hidden")
	}
	// Batch 60 (P8): + the members' Apps menu "Challenge to a battle", for everyone (not hidden).
	if c := byName[ChallengeMenu]; c == nil || c.Type != discordgo.UserApplicationCommand || c.DefaultMemberPermissions != nil {
		t.Fatal("the challenge menu is missing or hidden")
	}
	if len(byName) != len(players)+len(mods)+1+len(contextMenus17b)+1+1+1 { // batch 17b: + the two context menus; batch 43: + /admin; batch 57: + the mods' menu; batch 58: + Fix this match; batch 60: + Challenge to a battle
		t.Fatalf("unexpected commands: %d", len(byName))
	}
	subs := func(os []*discordgo.ApplicationCommandOption) string {
		var out []string
		for _, o := range os {
			out = append(out, o.Name)
		}
		return strings.Join(out, ",")
	}
	group := func(name string) []*discordgo.ApplicationCommandOption {
		cmd := "mod" // batch 54: setup is /mod's again
		for _, o := range byName[cmd].Options {
			if o.Name == name {
				if o.Type != discordgo.ApplicationCommandOptionSubCommandGroup {
					t.Fatal(name, "is not a group")
				}
				return o.Options
			}
		}
		t.Fatal("no group", name)
		return nil
	}
	for n, want := range map[string]string{
		"mod":        "unlink-player,rating,tier-set,tier-remove,tier-image,match,restore,tournament,setup,bot,player", // batch 54: + setup, bot; batch 57: + player
		"admin":      "export,mod-role",                                                                                // batch 54: only the owner's
		"tournament": "join,leave,drop,bracket,next-set", "profile": "player,versus", "help": "topic,error",
		"settings": "hide_from_leaderboard,unlink,forget_me,home_server,rank_role"} {
		if got := subs(byName[n].Options); got != want {
			t.Fatalf("/%s: %s, want %s", n, got, want)
		}
	}
	for g, want := range map[string]string{"match": "enter,fix-score,cancel", // batch 43: were create,set-score,void "restore": "list,resolve,dismiss,undo,check",
		"tournament": "create,start,manage,forfeit,set-result,next-round,cancel,export", "setup": "channels,create_channels,consolidate",
		"rating": "allow-pair,remove-pair,same-person,not-same-person,cancel-pair", // batch 48
		"bot":    "stats,regulars,error-edit,error-list,transfer"} {                // batch 54
		if got := subs(group(g)); got != want {
			t.Fatalf("/mod %s: %s, want %s", g, got, want)
		}
	}
	// /mod setup channels: every old /setup option except create_channels (its own subcommand now) and mod_role (batch
	// 54: the owner's, /admin mod-role).
	if got := subs(group("setup")[0].Options); got != "links_channel,battle_channel,leaderboard_channel,modqueue_channel,tournament_channel,weekly_scope,"+
		"log_channel,post_rules,status_channel,panel,leaderboard_live,mod_dashboard,lfb_channel,status_channel_name" {
		t.Fatal(got)
	}
	var walk func(path string, os []*discordgo.ApplicationCommandOption, depth int)
	walk = func(path string, os []*discordgo.ApplicationCommandOption, depth int) { // Discord: 25 per level, groups 1 deep
		if len(os) > 25 {
			t.Fatalf("%s has %d options", path, len(os))
		}
		for _, o := range os {
			if len(o.Description) > 100 || len(o.Description) == 0 {
				t.Fatalf("%s %s: description %q", path, o.Name, o.Description)
			}
			if o.Type == discordgo.ApplicationCommandOptionSubCommandGroup && depth > 0 {
				t.Fatalf("%s %s: nested group", path, o.Name)
			}
			walk(path+" "+o.Name, o.Options, depth+1)
		}
	}
	for _, c := range commands {
		walk("/"+c.Name, c.Options, 0)
	}
	for _, n := range []string{ViewProfileMenu, ExplainErrorMenu} {
		if byName[n] == nil {
			t.Fatalf("context menu %q missing", n)
		}
	}
	// The mod gate stays the bot's own: a regular member who calls a mod command is refused.
	b, fd, fs := restoreTestBot(t)
	for _, i := range []*discordgo.InteractionCreate{
		slash(testMain, member("1"), "match", subOpt("void", intOpt("match", 5))),
		slash(testMain, member("1"), "restore", subOpt("list")),
		slash(testMain, member("1"), "mod", subOpt("unlink-player", userOpt("user", "2"))),
		// batch 22: the tier list's /mod subcommands
		slash(testOff, member("1"), "mod", subOpt("tier-set", strOpt("vivosaur", "Aeros"), strOpt("tier", "S"))),
		slash(testMain, member("1"), "mod", subOpt("tier-remove", strOpt("vivosaur", "Aeros"))),
	} {
		b.onInteraction(b.s, i)
		calls := fd.take()
		if len(calls) != 1 || !strings.Contains(calls[0].Body, `"flags":64`) || !strings.Contains(calls[0].Body, "Only mods") {
			t.Fatal(sentText(calls))
		}
	}
	// Batch 54: the bot tools refuse players (as /mod bot or an old /mod registration); export stays the owner's; an
	// old /admin path of a moved tool says where it is now.
	for i, want := range map[*discordgo.InteractionCreate]string{
		slash(testMain, member("1"), "mod", subOpt("stats")):                  "Only mods",
		slash(testMain, member("1"), "mod", groupOpt("bot", subOpt("stats"))): "Only mods",
		slash(testOff, member("1"), "mod", subOpt("export")):                  OwnerAdminText,
		slash(testMain, member("1"), "admin", subOpt("stats")):                "This moved to `/mod bot stats`.",
	} {
		b.onInteraction(b.s, i)
		var calls []discordCall
		for _, c := range fd.take() {
			if c.Method != "GET" { // from another server: the bot reads the member's roles in the main server
				calls = append(calls, c)
			}
		}
		if len(calls) != 1 || !strings.Contains(calls[0].Body, `"flags":64`) || !strings.Contains(calls[0].Body, want) {
			t.Fatal(sentText(calls))
		}
	}
	b.onInteraction(b.s, slash(testOff, member("1"), "tournament-admin", subOpt("cancel")))
	if c := fd.take(); len(c) != 1 || !strings.Contains(c[0].Body, "Only this server's mods") {
		t.Fatal(sentText(c))
	}
	// A mod subcommand sent under the player command does nothing.
	b.onInteraction(b.s, slash(testOff, member("1", testModRole), "tournament", subOpt("cancel")))
	if c := fd.take(); len(c) != 0 {
		t.Fatal(sentText(c))
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal(r)
	}
}

// Batch 16 report state machine: a mismatch waits for a fix, a confirm from both, "Send to mods" or the window.
func TestReportMismatchFlow(t *testing.T) {
	// The second answer differs: waiting, only it is confirmed; fixing it to match makes the result count.
	r := newReport()
	r.Answer(ClaimA, sc(3, 2, 0), t0)
	r.Answer(ClaimB, sc(2, 3, 0), t0.Add(time.Minute))
	if r.State != StateWaiting || !r.Mismatch() || r.ConfirmA || !r.ConfirmB || !r.DisputedAt.IsZero() {
		t.Fatalf("%+v", r)
	}
	r.Answer(ClaimB, sc(3, 2, 0), t0.Add(2*time.Minute)) // Fix mine
	if r.State != StateFinal || r.Outcome != sc(3, 2, 0) || r.FinalBy != "players" {
		t.Fatalf("%+v", r)
	}
	// Agree = answering with the other player's claim.
	r = newReport()
	r.Answer(ClaimA, sc(1, 2, 1), t0)
	if !r.Answer(ClaimB, r.ClaimA, t0.Add(time.Hour)) || r.State != StateFinal || r.Outcome != sc(1, 2, 1) {
		t.Fatalf("%+v", r)
	}
	// The first player can also come round to the second's answer.
	r = newReport()
	r.Answer(ClaimA, sc(3, 2, 0), t0)
	r.Answer(ClaimB, ClaimDNF, t0.Add(time.Minute))
	r.Answer(ClaimA, ClaimDNF, t0.Add(2*time.Minute))
	if r.State != StateFinal || r.Outcome != ClaimDNF {
		t.Fatalf("%+v", r)
	}
	// The window ends with a mismatch: disputed at the window's end (also when only the tick sees it), and later
	// answers are refused.
	r = newReport()
	r.Answer(ClaimA, sc(3, 2, 0), t0)
	r.Answer(ClaimB, sc(2, 3, 0), t0.Add(time.Hour))
	if r.Tick(t0.Add(ReportWindow - time.Second)) {
		t.Fatal("disputed before the window ended")
	}
	if r.Answer(ClaimB, sc(3, 2, 0), t0.Add(ReportWindow+time.Minute)) || r.State != StateDisputed || !r.DisputedAt.Equal(t0.Add(ReportWindow)) {
		t.Fatalf("%+v", r)
	}
	// Send to mods: only on an open mismatch.
	r = newReport()
	r.Answer(ClaimA, sc(1, 0, 0), t0)
	if r.Escalate(ClaimA, t0) || r.State != StateWaiting {
		t.Fatal("escalated without a mismatch")
	}
	r.Answer(ClaimB, sc(0, 1, 0), t0)
	if r.Escalate("x", t0) || !r.Escalate(ClaimA, t0.Add(time.Minute)) || r.State != StateDisputed || !r.ConfirmA ||
		!r.DisputedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("%+v", r)
	}
	if r.Escalate(ClaimB, t0.Add(2*time.Minute)) || r.Answer(ClaimB, sc(1, 0, 0), t0.Add(2*time.Minute)) {
		t.Fatal("changed while disputed")
	}
	// A one-sided report still counts after the window (unchanged).
	r = newReport()
	r.Answer(ClaimB, sc(0, 2, 0), t0)
	if !r.Tick(t0.Add(ReportWindow)) || r.State != StateFinal || r.FinalBy != "timeout" {
		t.Fatalf("%+v", r)
	}
}

// Batch 16: the post shows both answers on a mismatch, and Agree buttons with the other player's score.
func TestRenderMismatchAndAgree(t *testing.T) {
	m := &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, Report: Report{State: StatePending, EndedAt: t0}}
	m.Report.Answer(ClaimA, sc(3, 2, 1), t0)
	row := BattleButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow)
	if len(row.Components) != 2 || row.Components[0].(discordgo.Button).CustomID != "rep:7:agreea" || // batch 55 (U8): no Didn't finish
		row.Components[0].(discordgo.Button).Label != "✓ Agree: Nate 3–2 Tyra (1 draw)" {
		t.Fatal(row.Components)
	}
	m.Report.Answer(ClaimB, ClaimDNF, t0.Add(time.Minute))
	s := BattleText(m)
	if !strings.Contains(s, "<@111> says <@111> 3–2 <@222> (1 draw) · <@222> says it didn't finish") || !strings.Contains(s, "A mod decides") {
		t.Fatal(s)
	}
	row = BattleButtons(m, "Nate", strings.Repeat("T", 50))[0].(discordgo.ActionsRow)
	if len(row.Components) != 3 || row.Components[1].(discordgo.Button).CustomID != "rep:7:agreeb" ||
		!strings.HasPrefix(row.Components[1].(discordgo.Button).Label, "✓ Agree with TTTT") || len([]rune(row.Components[0].(discordgo.Button).Label)) > 80 {
		t.Fatal(row.Components)
	}
	if s := MismatchText(ClaimB, ClaimDNF, sc(3, 2, 1), "<@111>", t0); !strings.Contains(s, "Yours: didn't finish · <@111>: you 2, them 3, 1 draw") {
		t.Fatal(s)
	}
}

// Batch 16: which open reports wait for a player, and the line with links.
func TestWaitingReports(t *testing.T) {
	m := &Match{ID: 5, A: "a", B: "b", Report: Report{State: StatePending, EndedAt: t0}}
	if !WaitsFor(m, "a") || !WaitsFor(m, "b") || WaitsFor(m, "c") {
		t.Fatal("pending")
	}
	m.Report.Answer(ClaimA, sc(1, 0, 0), t0)
	if WaitsFor(m, "a") || !WaitsFor(m, "b") {
		t.Fatal("one answer")
	}
	m.Report.Answer(ClaimB, sc(0, 1, 0), t0) // b says b won: a mismatch only b stands by
	if !WaitsFor(m, "a") || WaitsFor(m, "b") {
		t.Fatal("mismatch")
	}
	m.Report.Answer(ClaimA, sc(0, 1, 0), t0)
	if WaitsFor(m, "a") || WaitsFor(m, "b") {
		t.Fatal("final")
	}
	ms := []*Match{{ID: 12}, {ID: 13}}
	if s := WaitingText(ms, map[int64]string{12: "https://discord.com/channels/g/c/m"}); s != "2 matches need your score: [#12](https://discord.com/channels/g/c/m) · #13" {
		t.Fatal(s)
	}
	if WaitingText(nil, nil) != "" || !strings.Contains(WaitingText(ms[:1], nil), "1 match needs your score") {
		t.Fatal("counts")
	}
	if r := (Report{LongWindow: true}); r.Window() != 48*time.Hour || (&Report{}).Window() != 24*time.Hour {
		t.Fatal("window")
	}
}

// Batch 16: /help is a short index; topics answer one section; the mods topic only for mods.
func TestHelpTopics(t *testing.T) {
	idx := HelpIndex(false)
	if lines := strings.Count(idx, "\n") + 1; lines > 10 || len([]rune(idx)) > 600 || strings.Contains(idx, "For mods") {
		t.Fatalf("index too long for a phone screen (%d lines): %s", lines, idx)
	}
	if !strings.Contains(HelpIndex(true), "For mods") {
		t.Fatal("mods line")
	}
	for _, c := range helpCommand.Options[0].Choices {
		s := HelpTopic(&GuildConfig{Main: true}, c.Value.(string))
		if s == "" || len([]rune(s)) > 1500 || strings.Contains(strings.ToLower(s), "session") {
			t.Fatalf("topic %v: %q", c.Value, s)
		}
	}
	if !strings.Contains(HelpTopic(nil, HelpLevels), "**50 XP** per rated match, win or lose") {
		t.Fatal(HelpTopic(nil, HelpLevels))
	}
	if HelpTopic(nil, "nope") != "" || len([]rune(HelpText(nil))) > 4000 {
		t.Fatal("rules post")
	}
	b, fd, _ := restoreTestBot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "help", strOpt("topic", HelpMods)))
	if out := sentText(fd.take()); strings.Contains(out, "For mods**\\n") || strings.Contains(out, "/mod unlink-player") || !strings.Contains(out, `"flags":64`) {
		t.Fatal("mods topic shown to a member:", out)
	}
	b.onInteraction(b.s, slash(testMain, member("2", testModRole), "help", strOpt("topic", HelpMods)))
	if out := sentText(fd.take()); !strings.Contains(out, "/mod unlink-player") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("3"), "help", strOpt("topic", HelpBattles)))
	if out := sentText(fd.take()); !strings.Contains(out, "Agree") {
		t.Fatal(out)
	}
}

// Batch 16: the replay says which daily cap kept a match unrated (frozen ones too).
func TestCapKind(t *testing.T) {
	var in []RatedInput
	for k := 0; k < 4; k++ { // the 4th of the pair that day: the pair cap
		in = append(in, m(int64(k+1), "x", "y", sc(1, 0, 0), t0.Add(time.Duration(k)*time.Minute)))
	}
	for k := 0; k < 21; k++ { // z: 20 opponents, then a 21st: the player cap
		in = append(in, m(int64(100+k), "z", fmt.Sprintf("o%02d", k), sc(1, 0, 0), t0.Add(time.Duration(10+k)*time.Minute)))
	}
	_, d := Replay(in)
	if !d[4].Capped || d[4].CapKind != CapPair || !d[120].Capped || d[120].CapKind != CapPlayer || d[1].CapKind != "" {
		t.Fatal(d[4], d[120], d[1])
	}
	// Frozen capped: the reason is worked out again from the day's frozen budget.
	for k := range in {
		in[k].Frozen, in[k].FrozenRated = true, d[in[k].ID].Rated
	}
	_, d2 := Replay(in)
	if d2[4].CapKind != CapPair || d2[120].CapKind != CapPlayer {
		t.Fatal(d2[4], d2[120])
	}
}

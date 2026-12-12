package main

import (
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
	b.onInteraction(b.s, slash(testMain, member("1"), "link", strOpt("friend_code", "123456789012")))
	calls := fd.take()
	if !deferKind(t, calls) || len(calls) != 2 || !strings.Contains(calls[1].Body, "another Discord account") {
		t.Fatal(sentText(calls))
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1","name":"Nate","friend_code":"123456789012"}]}`)
	b.onInteraction(b.s, slash(testMain, member("1"), "unlink", strOpt("friend_code", "999")))
	if calls := fd.take(); !deferKind(t, calls) || !strings.Contains(sentText(calls), "None of the linked profiles") {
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
	b.onInteraction(b.s, slash(testMain, member("1"), "code", strOpt("ign", "Someone")))
	calls = fd.take()
	if deferKind(t, calls) || len(calls) != 3 || calls[1].Method != "DELETE" || !strings.Contains(calls[2].Body, `"flags":64`) ||
		!strings.Contains(calls[2].Body, "None of your linked profiles") {
		t.Fatal(sentText(calls))
	}
}

// Batch 16: /link's steps match the configuration and never show a broken channel mention.
func TestLinkStepsText(t *testing.T) {
	main := &GuildConfig{GuildID: "m", Main: true, LinksChannel: "L", BattleChannel: "B"}
	s := LinkStepsText(main, main, "Nate", "999100000123", true, "")
	if !strings.Contains(s, "✅ message in <#L>") || !strings.Contains(s, "posted in <#B>") || !strings.Contains(s, "999100 000123") {
		t.Fatal(s)
	}
	if s := LinkStepsText(main, main, "Nate", "1", false, ""); strings.Contains(s, "✅") || !strings.Contains(s, "/profile") {
		t.Fatal("announce_links off still promises the ✅ message:", s)
	}
	off := &GuildConfig{GuildID: "o"}
	s = LinkStepsText(off, main, "Nate", "1", true, "https://discord.gg/x")
	if strings.Contains(s, "<#>") || strings.Contains(s, "✅") || !strings.Contains(s, "main FFC server's battle-report channel") ||
		!strings.Contains(s, "https://discord.gg/x") {
		t.Fatal(s)
	}
	if s := LinkStepsText(off, nil, "Nate", "1", true, ""); strings.Contains(s, "<#") {
		t.Fatal(s)
	}
	if linkWhere(off) != "/link" || linkWhere(main) != "/link in <#L>" {
		t.Fatal(linkWhere(off))
	}
}

// Batch 16: /setup warns when the main server has no mod log or mod queue channel.
func TestSetupWarnings(t *testing.T) {
	if s := SetupWarnings(GuildConfig{Main: true}); !strings.Contains(s, "No mod queue channel") || !strings.Contains(s, "No mod log channel") {
		t.Fatal(s)
	}
	if s := SetupWarnings(GuildConfig{Main: true, LogChannel: "1", ModQueueChannel: "2"}); s != "" {
		t.Fatal(s)
	}
	if s := SetupWarnings(GuildConfig{}); s != "" {
		t.Fatal("offshoot warned:", s)
	}
}

// Batch 16: the integrity summary counts disputes per player and who loses them (counts only, no pings).
func TestIntegrityDisputes(t *testing.T) {
	disputed := func(id int64, a, b, ca, cb string) *Match {
		m := sess(id, a, b, "", t0, t0)
		m.Report = Report{EndedAt: t0, State: StatePending}
		m.Report.Answer(ClaimA, ca, t0)
		m.Report.Answer(ClaimB, cb, t0.Add(time.Minute))
		m.Report.Tick(t0.Add(time.Minute))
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
		m.Report.DisputeAuto("z", t0.Add(time.Hour))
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
	if !strings.Contains(text, "Most disputes") || !strings.Contains(text, "<@x>: lost 2 of 3 disputes") {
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
	players := []string{"link", "code", "unlink", "profile", "leaderboard", "help", "error", "dns", "h2h", "settings", "forget-me", "tournament"}
	mods := []string{"match", "mod", "restore", "tournament-admin"}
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
	if c := byName["setup"]; c == nil || c.DefaultMemberPermissions == nil || *c.DefaultMemberPermissions != discordgo.PermissionManageGuild {
		t.Fatal("setup")
	}
	for _, gone := range []string{"void", "history", "transfer", "export", "stats", "unlink-player", "restore-reviews", "restore-review"} {
		if byName[gone] != nil {
			t.Fatalf("/%s should be gone", gone)
		}
	}
	if len(byName) != len(players)+len(mods)+1 {
		t.Fatalf("unexpected commands: %d", len(byName))
	}
	subs := func(c *discordgo.ApplicationCommand) string {
		var out []string
		for _, o := range c.Options {
			out = append(out, o.Name)
		}
		return strings.Join(out, ",")
	}
	for n, want := range map[string]string{"match": "create,set-score,void", "mod": "unlink-player,transfer,export,stats",
		"restore": "list,resolve,dismiss,undo,check", "tournament": "join,leave,drop,bracket",
		"tournament-admin": "create,start,forfeit,set-result,next-round,cancel", "settings": "hide_from_leaderboard"} {
		if got := subs(byName[n]); got != want {
			t.Fatalf("/%s: %s, want %s", n, got, want)
		}
	}
	// The mod gate stays the bot's own: a regular member who calls a mod command is refused.
	b, fd, fs := restoreTestBot(t)
	for _, i := range []*discordgo.InteractionCreate{
		slash(testMain, member("1"), "mod", subOpt("stats")),
		slash(testMain, member("1"), "match", subOpt("void", intOpt("match", 5))),
		slash(testMain, member("1"), "restore", subOpt("list")),
		slash(testMain, member("1"), "mod", subOpt("unlink-player", userOpt("user", "2"))),
		slash(testOff, member("1", testModRole), "mod", subOpt("export")), // offshoot mods: main-server only
	} {
		b.onInteraction(b.s, i)
		calls := fd.take()
		if len(calls) != 1 || !strings.Contains(calls[0].Body, `"flags":64`) ||
			!(strings.Contains(calls[0].Body, "Only mods") || strings.Contains(calls[0].Body, "main FFC server")) {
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

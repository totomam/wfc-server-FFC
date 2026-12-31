package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The mods' and the server setup's buttons that were commands to type (modtools198.go, setup198.go).

func TestPairsWithButtonsPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	pick := func(id string, vs ...string) string {
		b.onInteraction(b.s, selectMenu(testMain, mod, id, true, vs...))
		return sent17(fd.take())
	}
	if out := pick("x57:pk:"+testMod, "111", "222"); !strings.Contains(out, "x57:pa:111:222:"+testMod) || !strings.Contains(out, "x57:ps:111:222:"+testMod) {
		t.Fatal(out)
	}
	if out := pick("x57:pk:"+testMod, "111", testMod); !strings.Contains(out, OwnPairText) {
		t.Fatal(out)
	}
	if out := pick("x57:pk:"+testMod, "111"); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	press := func(m *discordgo.Member, id string) string {
		b.onInteraction(b.s, button(testMain, m, id))
		return sent17(fd.take())
	}
	if out := press(mod, "x57:pa:111:222:"+testMod); !strings.Contains(out, "are rated now") || !strings.Contains(out, "x57:u:") {
		t.Fatal(out)
	}
	if l, _ := s.AllowedPairs(ctx); !l[pairKey("111", "222")] {
		t.Fatal("not allowed")
	}
	if out := press(mod, "x57:ps:111:222:"+testMod); !strings.Contains(out, "marked as one person") || !strings.Contains(out, "x17:cp:111:222:") || !strings.Contains(out, "x57:u:") {
		t.Fatal(out)
	}
	if out := press(mod, "x57:pa:111:222:"+testMod); !strings.Contains(out, "Select **Remove** first") { // one person wins over the allow-list
		t.Fatal(out)
	}
	if out := press(member("5"), "x57:pa:111:222:5"); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	r := IntegrityReport{SameOrigin: []IntegrityRow{{A: "1", B: testMod}, {A: "1", B: "2"}, {A: "1", B: "3"}, {A: "1", B: "4"}, {A: "1", B: "5"}}}
	rows := SameOriginButtons(r, testMod, func(id string) string { return strings.Repeat("n", 40) + id })
	if len(rows) != originShown {
		t.Fatal(len(rows))
	}
	b56Limits(t, "pairs", rows)
}

func TestAddMatchWithMenusPostgres(t *testing.T) {
	b, fd, _, _ := b57Bot(t)
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:ma:"+testMod, true, "111", "222"))
	if out := sent17(fd.take()); !strings.Contains(out, "x57:mw:111:222:"+testMod) || !strings.Contains(out, "6 days ago") {
		t.Fatal(out)
	}
	at := b.now().Add(-2 * time.Hour).Unix()
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:mw:111:222:"+testMod, true, jsonInt(at)))
	if out := sent17(fd.take()); !strings.Contains(out, "**Add a match: ") || !strings.Contains(out, "Who won?") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:ma:"+testMod, true, "111", testMod))
	if out := sent17(fd.take()); !strings.Contains(out, OwnMatchText) {
		t.Fatal(out)
	}
	// 9:30 PM: "1 hour ago" and "Today 8 PM" never give the same value twice, and nothing is older than a match may be.
	for h := 0; h < 24*12; h++ {
		now := time.Date(2026, 3, 8, 0, 0, 0, 0, b.zone()).Add(time.Duration(h) * 5 * time.Minute)
		seen := map[int64]bool{}
		for _, p := range enterTimes(now, b.zone()) {
			if seen[p.At.Unix()] || p.At.After(now) || now.Sub(p.At) > EnterMaxAge {
				t.Fatal(now, p)
			}
			seen[p.At.Unix()] = true
		}
	}
}

func jsonInt(n int64) string { d, _ := json.Marshal(n); return string(d) }

// Cancel is on the fix card while the match can still be cancelled; a member's own matches can be picked out.
func TestCancelFromThePostPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	mod := member(testMod, testModRole)
	b57Final(t, b, s, 19801, "111", "222", sc(2, 0, 0))
	b57Final(t, b, s, 19802, "333", "444", sc(2, 0, 0))
	b.showFixCard(button(testMain, mod, "x"), 19801, nil)
	if out := sent17(fd.take()); !strings.Contains(out, "x58:w:19801:n:none:"+testMod) || !strings.Contains(out, `"label":"It doesn't count"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:c:19801:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "**Match `#19801`") || !strings.Contains(out, b17Prefix+"cf:s:") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:mp:cancel:"+testMod, true, "333"))
	if out := sent17(fd.take()); !strings.Contains(out, "#19802 ") || strings.Contains(out, "#19801 ") || !strings.Contains(out, `"default_values":[{"id":"333"`) {
		t.Fatal(out)
	}
	// Long after: still possible, once; then the card doesn't offer it, and Undo brings the result and its rating back.
	now := b.now().Add(90 * 24 * time.Hour)
	b.now = func() time.Time { return now }
	text, undo := b.applySetScore(testMod, testMain, true, 19801, ClaimDNF)
	m, _ := s.Match(context.Background(), 19801)
	if undo == 0 || !m.Report.takenOut() || m.Rated || m.DeltaA != 0 || !strings.Contains(HistoryLine(m, "111", ""), "doesn't count") {
		t.Fatal(text, m.Report)
	}
	if text, _ := b.applySetScore(testMod, testMain, true, 19801, ClaimDNF); text != AlreadyOutText {
		t.Fatal(text)
	}
	fd.take()
	b.showFixCard(button(testMain, mod, "x"), 19801, nil)
	if out := sent17(fd.take()); strings.Contains(out, "x58:w:19801:n:") || !strings.Contains(out, "Now: it doesn't count.") {
		t.Fatal(out)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, undo); !strings.HasPrefix(msg, "Undone.") {
		t.Fatal(msg)
	}
	if m, _ = s.Match(context.Background(), 19801); m.Report.Outcome != sc(2, 0, 0) || !m.Rated || m.DeltaA == 0 {
		t.Fatal(m.Report, m.Rated)
	}
}

// Ask for proof: the save (asked only when there is a choice), who, where; the steps go to that channel.
func TestAskForProof(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	mod := member(testMod, testModRole)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, `{"reviews":[{"ref":"R-12","id":12,"ingame_name":"Nate","friend_code":"123456789012","created_at":"2026-12-11T20:00:00Z",
		"candidates":[{"throwaway_profile_id":7,"profile_created_at":"2026-12-11T19:00:00Z"},{"throwaway_profile_id":8}]}]}`)
	b.onInteraction(b.s, button(testMain, mod, "x57:rp:12"))
	if out := sent17(fd.take()); !strings.Contains(out, "x57:rw:12:7:"+testMod) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:rw:12:7:"+testMod, true, "111"))
	if out := sent17(fd.take()); !strings.Contains(out, "x57:rc:12:7:111:"+testMod) {
		t.Fatal(out)
	}
	exp := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	fs.answers["/api/ffc/bot/owner_check/start"] = answer(200, `{"check_id":8,"profile_id":7,"challenge_code":"9991-0000-0002","expires_at":"`+exp+`"}`)
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:rc:12:7:111:"+testMod, true, "777"))
	calls := fd.take()
	if len(callsTo(calls, "POST", "/channels/777/messages")) != 1 || !strings.Contains(sent17(calls), "Posted the steps in <#777> for <@111>") {
		t.Fatal(sent17(calls))
	}
	// Undo under a given code opens the question; a player can't.
	b.onInteraction(b.s, button(testMain, mod, "x57:ru:12"))
	if out := sent17(fd.take()); !strings.Contains(out, "Take back the friend code given for R-12") || !strings.Contains(out, `"flags":64`) || !strings.Contains(out, "rrv:undo:12:0:") {
		t.Fatal(out)
	}
	for _, id := range []string{"x57:ru:12", "x57:rp:12", "x57:mb:1:2"} {
		b.onInteraction(b.s, button(testMain, member("5"), id))
		if out := sent17(fd.take()); !strings.Contains(out, "Only members with the") {
			t.Fatal(id, out)
		}
	}
}

// Move it back opens the move the other way round, for any mod but the two.
func TestMoveItBack(t *testing.T) {
	b, fd, _, _ := b57Bot(t)
	b.onInteraction(b.s, button(testMain, member(testMod, testModRole), "x57:mb:222:111"))
	if out := sent17(fd.take()); !strings.Contains(out, "**Move everything of <@222> to <@111>?**") || !strings.Contains(out, transferPrefix+"222:111:"+testMod) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("222", testModRole), "x57:mb:222:111"))
	if out := sent17(fd.take()); !strings.Contains(out, OwnTransferText) {
		t.Fatal(out)
	}
}

// The hello: once, only where nothing is set, never pinging.
func TestHelloOncePostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	b.cfgp.Store(&Config{Guilds: []GuildConfig{{GuildID: "fresh", ModRole: testModRole}, {GuildID: "used", BattleChannel: "x"}}})
	b.reloadGuilds(ctx)
	for _, g := range []string{"fresh", "used"} {
		_ = s.SetMeta(ctx, metaHello+g, "")
	}
	b.hello("fresh", "") // no system channel: nothing, and not used up
	b.hello("fresh", "sys")
	b.hello("fresh", "sys")
	b.hello("used", "sys2")
	b.cfgp.Load().Guilds[1].BattleChannel = "" // set up once: never again
	b.reloadGuilds(ctx)
	b.hello("used", "sys2")
	b.hello("other", "sys3")
	calls := fd.take()
	posts := callsTo(calls, "POST", "/channels/sys/messages")
	if len(posts) != 1 || !strings.Contains(posts[0].Body, "x57:go:create") || len(calls) != 1 {
		t.Fatal(sentText(calls))
	}
}

// Help: a mod gets the Mod tools menu below it, and Set up channels while there is no dashboard; a tool takes the embed away.
func TestHelpHasModToolsPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	_ = s.SetMeta(ctx, "dashboard_channel:"+testMain, "")
	g := b.guild(testMain)
	ids := func(m *discordgo.Member) string {
		c := b.helpCard(g, m, "").Components
		b56Limits(t, "help", c)
		return strings.Join(customIDsOf(c), " ")
	}
	mod := member(testMod, testModRole)
	if s := ids(mod); !strings.Contains(s, "x57:mt=") || !strings.Contains(s, "x57:go:create") {
		t.Fatal(s)
	}
	if s := ids(member("5")); strings.Contains(s, "x57:") {
		t.Fatal(s)
	}
	_ = s.SetMeta(ctx, "dashboard_channel:"+testMain, "d")
	defer s.SetMeta(ctx, "dashboard_channel:"+testMain, "")
	if s := ids(mod); strings.Contains(s, "x57:go:create") {
		t.Fatal(s)
	}
	for _, v := range []string{"fix", "log", "lookup", "missing"} {
		b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, true, v))
		if out := sent17(fd.take()); !strings.Contains(out, `"embeds":[]`) {
			t.Fatal(v, out)
		}
	}
}

// Nothing set: one button instead of a list. A new mod role gets into the hidden mod channel, and only there.
func TestSetupWithButtonsPostgres(t *testing.T) {
	b, fg, _, s := bot18(t)
	ctx := context.Background()
	b.cfgp.Store(&Config{Guilds: []GuildConfig{{GuildID: testMain, Main: true}}})
	b.reloadGuilds(ctx)
	if text, comps := b.setupAnswer(b.guild(testMain)); !strings.Contains(text, "Nothing is set up here yet") || strings.Join(customIDsOf(comps), "") != "x57:go:create="+CreateChannelsLabel {
		t.Fatal(text)
	}
	b.onInteraction(b.s, button(testMain, admin("9"), "x57:go:create"))
	if out := sentText(fg.take()); !strings.Contains(out, "**Create 3 channels?**") || !strings.Contains(out, "cch:go:9:") {
		t.Fatal(out)
	}
	if err := s.SetGuildChannels(ctx, GuildSettings{GuildID: testMain, BattleChannel: "pub", ModQueueChannel: "hidden", LogChannel: "seen"}, "9"); err != nil {
		t.Fatal(err)
	}
	b.reloadGuilds(ctx)
	fg.channels = `[{"id":"pub","type":0},{"id":"seen","type":0,"permission_overwrites":[{"id":"` + testMain + `","type":0,"allow":"1024","deny":"0"}]},
		{"id":"hidden","type":0,"permission_overwrites":[{"id":"` + testMain + `","type":0,"allow":"0","deny":"1024"},{"id":"new","type":0,"allow":"64","deny":"1024"}]}]`
	fg.take()
	set := slash(testMain, admin("9"), "admin", &discordgo.ApplicationCommandInteractionDataOption{Name: "mod-role", Type: discordgo.ApplicationCommandOptionSubCommand,
		Options: []*discordgo.ApplicationCommandInteractionDataOption{{Name: "role", Type: discordgo.ApplicationCommandOptionRole, Value: "new"}}})
	b.onInteraction(b.s, set)
	calls := fg.take()
	puts := callsTo(calls, "PUT", "/channels/hidden/permissions/new")
	if len(puts) != 1 || countCalls(calls, "PUT", "/channels/seen/") != 0 || countCalls(calls, "PUT", "/channels/pub/") != 0 {
		t.Fatal(sent17(calls))
	}
	var raw map[string]any
	_ = json.Unmarshal([]byte(puts[0].Body), &raw)
	if a, d := raw["allow"], raw["deny"]; a != jsonInt(modAllow|64) || d != "0" {
		t.Fatal(puts[0].Body)
	}
	out := sent17(calls)
	if !strings.Contains(out, "**<@&new>** are the mods now. They can see <#hidden>.") || !strings.Contains(out, "That role can see <#hidden> now.") || strings.Contains(out, "settings for this server") {
		t.Fatal(out)
	}
}

// A mod role that was deleted: nobody is told to ask for it.
func TestDeletedModRoleRefusal(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	if err := b.s.State.GuildAdd(&discordgo.Guild{ID: testMain, Roles: []*discordgo.Role{{ID: testMain}}}); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, button(testMain, member("5"), "x57:mt"))
	if out := sentText(fd.take()); !strings.Contains(out, "no mod role yet") {
		t.Fatal(out)
	}
	if b.guild(testMain).ModRole != testModRole {
		t.Fatal("the setting changed")
	}
}

func TestWithUndo(t *testing.T) {
	link := linkRow("Open match post", "https://x")
	if c := withModUndo(link, 7); len(c) != 1 || len(c[0].(discordgo.ActionsRow).Components) != 2 || len(link[0].(discordgo.ActionsRow).Components) != 1 {
		t.Fatal(c)
	}
	if c := withModUndo([]discordgo.MessageComponent{ModMenu("")}, 7); len(c) != 2 {
		t.Fatal(c)
	}
	if withModUndo(nil, 0) != nil {
		t.Fatal("a button without an action")
	}
}

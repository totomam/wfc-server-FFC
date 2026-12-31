package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 29 (owner: "I like all your suggestions, but keep code and tierlist"): one /mod command with groups, the
// player commands folded into /profile, /help and /settings, the panel with the live status, and #start-here /
// #battles / #mod.

// groupOpt: a subcommand group with its subcommand.
func groupOpt(name string, sub *discordgo.ApplicationCommandInteractionDataOption) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionSubCommandGroup,
		Options: []*discordgo.ApplicationCommandInteractionDataOption{sub}}
}

func TestBatch29UnwrapModGroups(t *testing.T) {
	for _, c := range []struct {
		in       discordgo.ApplicationCommandInteractionData
		name     string
		firstOpt string
	}{
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			groupOpt("match", subOpt("void", intOpt("match", 5)))}}, "match", "void"},
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			groupOpt("restore", subOpt("list"))}}, "restore", "list"},
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			groupOpt("tournament", subOpt("cancel"))}}, "tournament-admin", "cancel"},
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			groupOpt("setup", subOpt("channels", chanOpt("links_channel", "L")))}}, "setup", "links_channel"},
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			groupOpt("setup", subOpt("create_channels"))}}, "setup", "create_channels"},
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			groupOpt("setup", subOpt("consolidate"))}}, "setup", "consolidate"},
	} {
		d, ok := unwrapModGroup(c.in)
		if !ok || d.Name != c.name || len(d.Options) == 0 || d.Options[0].Name != c.firstOpt {
			t.Fatalf("%+v -> %+v %v", c.in, d, ok)
		}
	}
	if d, ok := unwrapModGroup(discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{subOpt("stats")}}); ok || d.Name != "mod" {
		t.Fatal("a plain /mod subcommand was rewritten")
	}
	if _, ok := unwrapModGroup(discordgo.ApplicationCommandInteractionData{Name: "profile"}); ok {
		t.Fatal("profile")
	}
}

// The mod gate through the groups: regular members are refused the same way as before; setup needs Manage Server.
func TestBatch29ModGroupRouting(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	for _, i := range []*discordgo.InteractionCreate{
		slash(testMain, member("1"), "mod", groupOpt("match", subOpt("void", intOpt("match", 5)))),
		slash(testMain, member("1"), "mod", groupOpt("restore", subOpt("list"))),
	} {
		b.onInteraction(b.s, i)
		if c := fd.take(); len(c) != 1 || !strings.Contains(c[0].Body, `"flags":64`) || !strings.Contains(c[0].Body, "Only mods") {
			t.Fatal(sentText(c))
		}
	}
	b.onInteraction(b.s, slash(testOff, member("1"), "mod", groupOpt("tournament", subOpt("cancel"))))
	if c := fd.take(); len(c) != 1 || !strings.Contains(c[0].Body, "Only this server's mods") {
		t.Fatal(sentText(c))
	}
	// Batch 54: setup is /mod's again (every mod; a player is refused); the old /admin setup says where it moved.
	for _, sub := range []string{"channels", "create_channels", "consolidate"} {
		b.onInteraction(b.s, slash(testMain, member("1"), "mod", groupOpt("setup", subOpt(sub))))
		if c := fd.take(); len(c) != 1 || !strings.Contains(c[0].Body, "Only mods") || !strings.Contains(c[0].Body, `"flags":64`) {
			t.Fatal(sub, sentText(c))
		}
		b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "admin", groupOpt("setup", subOpt(sub))))
		if c := fd.take(); len(c) != 1 || !strings.Contains(c[0].Body, "This moved to `/mod setup "+sub+"`.") || !strings.Contains(c[0].Body, `"flags":64`) {
			t.Fatal(sub, sentText(c))
		}
	}
	// The pickers see the old shape: /mod restore resolve ref autocomplete is the restore picker (mods only).
	ac := slash(testMain, member("1"), "mod", groupOpt("restore", subOpt("resolve", focused(strOpt("ref", "R-")))))
	ac.Type = discordgo.InteractionApplicationCommandAutocomplete
	b.onInteraction(b.s, ac)
	if cs := choicesOf(t, fd.take()); len(cs) != 0 {
		t.Fatal(cs)
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal(r)
	}
}

// /help error:<code> is /error (public, no pings, its own cooldown); /help connection is the /dns content with the
// system select; /settings unlink and forget_me; /profile versus is the head-to-head.
func TestBatch29PlayerCommands(t *testing.T) {
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "help", strOpt("error", "60000")))
	if s := publicAnswer(t, fd.take()); !strings.Contains(s, "Error 60000") || !strings.Contains(s, "message @totomam") {
		t.Fatal(s)
	}
	b.onInteraction(b.s, slash(testMain, member("1"), "help", strOpt("error", "20110")))
	if out := sentText(fd.take()); !strings.Contains(out, "You just used /help error") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("2"), "help", strOpt("topic", HelpConnection)))
	out := sentText(fd.take())
	for _, w := range []string{"Connection help", "066.042.113.101", "Select your system below", `"custom_id":"dns:sys"`, `/help error:\u003ccode\u003e`} {
		if !strings.Contains(out, w) {
			t.Fatal(w, out)
		}
	}
	// An old "DNS and Wi-Fi" button still opens it.
	b.onInteraction(b.s, button(testMain, member("2"), "ux:ht:"+HelpDNS))
	if out := sentText(fd.take()); !strings.Contains(out, `"custom_id":"dns:sys"`) || !strings.Contains(out, "Connection help") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("3"), "settings", boolOpt18("forget_me", true)))
	if out := sentText(fd.take()); !strings.Contains(out, "forget:3:yes") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("3"), "settings", strOpt("unlink", "123456789012"), boolOpt18("hide_from_leaderboard", true)))
	if out := sentText(fd.take()); !strings.Contains(out, "on its own") {
		t.Fatal(out)
	}
	b.cool.Reset()
	b.onInteraction(b.s, slashUsers(testMain, member("1"), "profile", "player", "2", "versus", "2"))
	if out := sentText(fd.take()); !strings.Contains(out, "Pick two different players.") {
		t.Fatal(out)
	}
	if s := HelpTopic(nil, HelpConnection); strings.Count(s, "\n")+1 > 8 || len([]rune(s)) > 600 {
		t.Fatal("connection topic too long:", s)
	}
}

// The panel: the live status line, five buttons (Leaderboard among them), no emoji; the status round edits every
// panel when the line changes; the Leaderboard button answers privately.
func TestBatch29Panel(t *testing.T) {
	m := PanelMessage("3 online · 1 battling")
	if !strings.HasPrefix(m.Embeds[0].Description, "**3 online · 1 battling**\n1. Connect the game to our server once") {
		t.Fatal(m.Embeds[0].Description)
	}
	raw, _ := json.Marshal(m)
	for _, r := range string(raw) {
		if isEmojiRune(r) { // the batch 36 policy: the plain check mark (U+2713) is allowed (owner 2026-12-15)
			t.Fatalf("emoji %q in the panel", r)
		}
	}
	row := m.Components[1].(discordgo.ActionsRow).Components // batch 56 (U3): rows of three
	if len(row) != 3 || row[1].(discordgo.Button).CustomID != uxPrefix+"p:lb" || row[1].(discordgo.Button).Label != "Leaderboard" {
		t.Fatal(row)
	}
	if strings.Contains(PanelMessage("").Embeds[0].Description, "**") && !strings.HasPrefix(PanelMessage("").Embeds[0].Description, "1.") {
		t.Fatal("empty status line shown")
	}
	b, _, fs := b17Bot(t)
	sd := newStickyDiscord()
	b.s.Client = &http.Client{Transport: sd}
	b.ux.meta = &memKV{m: map[string]string{}}
	b.status.meta = &memKV{m: map[string]string{}}
	if msg := b.setupPanel(b.guild(testMain), "links"); msg != "" {
		t.Fatal(msg)
	}
	sd.take()
	fs.answers["/api/ffc/bot/status"] = answer(200, `{"online":3,"in_battle":1,"db":true}`)
	b.statusTick()
	deadline := time.Now().Add(5 * time.Second)
	for {
		calls := sd.take()
		if p := callsTo(calls, "PATCH", "/channels/links/messages/100"); len(p) == 1 {
			if !strings.Contains(p[0].Body, "3 online · 1 battling") || !strings.Contains(p[0].Body, "p:lb") {
				t.Fatal(p[0].Body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("panel not edited")
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.statusTick() // the same line: no edit
	time.Sleep(50 * time.Millisecond)
	if p := callsTo(sd.take(), "PATCH", "/channels/links/messages/100"); len(p) != 0 {
		t.Fatal("edited again")
	}
	// Re-posts carry the line too.
	if PanelMessage(b.panelStatusLine()).Embeds[0].Description[:2] != "**" {
		t.Fatal(b.panelStatusLine())
	}
}

// The new layout: which setting goes to which channel, and one sticky message per channel.
func TestBatch29Layout(t *testing.T) {
	want := map[string]string{"panel": "start-here", "battle_channel": "battles", "links_channel": "battles", "leaderboard_channel": "battles",
		"tournament_channel": "battles", "lfb_channel": "battles", "modqueue_channel": "mod", "log_channel": "mod", "mod_dashboard": "mod"}
	got := consolidateTargets()
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatal(k, got[k])
		}
	}
	// One sticky holder per channel: the panel (#start-here), the board (#battles), the dashboard (#mod).
	sticky := map[string][]string{}
	for _, k := range []string{"panel", "lfb_channel", "mod_dashboard"} {
		sticky[got[k]] = append(sticky[got[k]], k)
	}
	for ch, ks := range sticky {
		if len(ks) != 1 {
			t.Fatal(ch, ks)
		}
	}
	txt := ConsolidatePreviewText(map[string]string{"links_channel": "L", "battle_channel": "B", "status_channel": "ST"})
	for _, w := range []string{"**#start-here**: the Get-started panel", "**#battles**: battle reports, link announcements",
		"**#mod**: notes for mods", "<#B>, <#L>, <#ST>", "I never delete channels", "Select **Move**"} {
		if !strings.Contains(txt, w) {
			t.Fatal(w, txt)
		}
	}
	for _, r := range txt {
		if emojiRune27(r) {
			t.Fatalf("emoji %q", r)
		}
	}
	if old := oldChannels(map[string]string{"a": "X", "b": "X", "c": "N", "d": ""}, map[string]bool{"N": true}); len(old) != 1 || old[0] != "X" {
		t.Fatal(old)
	}
}

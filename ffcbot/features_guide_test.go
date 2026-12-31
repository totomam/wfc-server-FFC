package main

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// modMenuAll: the mods' menu as one text: the intro, every label and every page.
func modMenuAll(dns string) string {
	parts := []string{ModMenuIntro}
	for _, t := range modMenuTopics {
		_, a, _, _ := modTopic(t.Value, dns)
		parts = append(parts, "**"+t.Label+"**", a)
	}
	return strings.Join(parts, "\n")
}

func modAnswer(v string) string { _, a, _, _ := modTopic(v, ""); return a }

// modPaths: every /mod subcommand, "tier-set", "match enter".
func modPaths() map[string]bool {
	out := map[string]bool{}
	for _, o := range modCommand.Options {
		if o.Type != discordgo.ApplicationCommandOptionSubCommandGroup {
			out[o.Name] = true
			continue
		}
		for _, s := range o.Options {
			out[o.Name+" "+s.Name] = true
		}
	}
	return out
}

// The mods' menu names only commands that exist, and every /mod command is in it: by name, or as the tool that does the same.
func TestModMenuHasEveryCommand(t *testing.T) {
	all := modMenuAll("")
	paths := modPaths()
	named := map[string]bool{}
	for _, m := range regexp.MustCompile("`/mod ([a-z_-]+(?: [a-z_-]+)?)[^`]*`").FindAllStringSubmatch(all, -1) {
		if !paths[m[1]] {
			t.Errorf("/mod %s is not a command", m[1])
		}
		named[m[1]] = true
	}
	tools := map[string]string{"match fix-score": "fix", "match cancel": "cancel", "player pairs": "pairs", "player board": "board",
		"rating remove-pair": "pairs", "rating not-same-person": "pairs", // Remove on the pairs list
		"rating allow-pair": "pairs", "rating same-person": "pairs", "rating cancel-pair": "pairs", // the pick of two accounts
		"restore resolve": "restore", "restore dismiss": "restore", "restore check": "restore", // Review
		"tournament create": "tournament", "tournament start": "tournament", "tournament manage": "tournament", "tournament forfeit": "tournament",
		"tournament next-round": "tournament", "tournament cancel": "tournament"}
	for p := range paths {
		if v, ok := tools[p]; !named[p] {
			if _, _, _, known := modTopic(v, ""); !ok || !known {
				t.Errorf("/mod %s is not in the menu", p)
			}
		}
	}
	for _, want := range []string{"ask @totomam", "on the **Mod dashboard**", "select **Decide score**", "select **Review**", "Apps → Fix this match → Cancel the match", "**Contest**", "DNS (066.042.113.101)",
		"`/help error:<code>`", "Apps → " + ExplainErrorMenu, "Apps → " + FixMatchMenu, "Apps → " + LookupMenuName, "15 minutes", "select **Move it**", "`/settings unlink`"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"<@", "R-code", "head mod", "How to mod", "reported different"} {
		if strings.Contains(all, bad) {
			t.Errorf("%q in the menu", bad)
		}
	}
	if !strings.Contains(modMenuAll("10.0.0.1"), "DNS (010.000.000.001)") {
		t.Error("configured DNS not used")
	}
}

// Every page and the menu fit Discord and a phone; the pick stays marked.
func TestModMenuPages(t *testing.T) {
	if len(modMenuTopics) > 25 {
		t.Fatal(len(modMenuTopics), "entries")
	}
	seen := map[string]bool{}
	for _, tp := range modMenuTopics {
		if seen[tp.Value] || len([]rune(tp.Label)) > 60 || tp.Desc == "" || len([]rune(tp.Desc)) > 60 {
			t.Error(tp.Value)
		}
		seen[tp.Value] = true
		if n := len([]rune(tp.Text)); n > 480 || strings.Count(tp.Text, "\n") > 2 || !tp.Tool && n == 0 || hasEmoji(tp.Label+tp.Desc+tp.Text) {
			t.Errorf("%s: %d characters", tp.Value, n)
		}
		p := ModMenuPage(tp.Value, "")
		b56Limits(t, tp.Value, p.Components)
		menu := p.Components[len(p.Components)-1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
		if !strings.HasPrefix(p.Content, "**"+tp.Label+"**\n") || menu.CustomID != ModToolsMenuID || p.Embeds == nil {
			t.Error(p.Content)
		}
		for _, o := range menu.Options {
			if o.Default != (o.Value == tp.Value) {
				t.Error("marked:", o.Value)
			}
		}
	}
	for old, now := range modMenuAlias {
		if seen[old] || !seen[now] {
			t.Error(old, now)
		}
	}
	for v, x := range modTopicButtons {
		for _, bt := range x {
			if !seen[v] || bt.Label == "" {
				t.Error(v)
			}
		}
	}
	if p := ModMenuPage("nope", ""); p.Content != ModMenuIntro || len(p.Components) != 1 {
		t.Error(p.Content)
	}
}

// The menus before batch 198 on old posts: every value and button opens the same menu, privately; players are refused.
func TestOldModMenusStillAnswer(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, button(testMain, mod, "x17:df"))
	if out := sentText(fd.take()); !strings.Contains(out, "Pick what happened") || !strings.Contains(out, ModToolsMenuID) || !strings.Contains(out, `"type":4`) ||
		!strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	guide := []string{"connect", "link", "restore", "scores", "wrong", "move", "unlink", "cheat", "ban", "tiers", "roles"}
	for _, v := range guide {
		b.onInteraction(b.s, selectMenu(testMain, mod, "x17:dh", true, v))
		title, _, _, _ := modTopic(v, "")
		if out := sentText(fd.take()); title == "" || !strings.Contains(out, "**"+title+"**") || !strings.Contains(out, `"type":7`) {
			t.Error(v, out)
		}
	}
	for _, v := range []string{"tiers", "help", "posts", "activity"} { // the old Mod tools menu
		b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, false, v))
		title, _, _, _ := modTopic(v, "")
		if out := sentText(fd.take()); title == "" || !strings.Contains(out, "**"+title+"**") || !strings.Contains(out, `"flags":64`) {
			t.Error(v, out)
		}
	}
	for _, v := range []string{"fix", "cancel", "missing", "lookup", "pair", "pairs", "board", "undo", "tournament", "tset"} { // these open their tool
		if _, _, tool, ok := modTopic(v, ""); !ok || !tool {
			t.Error(v)
		}
	}
	for _, id := range []string{"x17:df", "x17:dh", "x57:mt", "x57:go:activity"} {
		b.onInteraction(b.s, selectMenu(testMain, member("5"), id, false, "connect"))
		if out := sentText(fd.take()); !strings.Contains(out, "Only members with the") {
			t.Error(id, out)
		}
	}
	b.onInteraction(b.s, button(testMain, mod, "x57:go:nope"))
	if out := sentText(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Error(out)
	}
}

// Every tool of the menu keeps the menu below it, and shows the entry's hint.
func TestModToolsKeepTheMenuPostgres(t *testing.T) {
	b, fd, _, _ := b57Bot(t)
	mod := member(testMod, testModRole)
	fd.take()
	for v, want := range map[string]string{"fix": "Wrong tier: pick the tier", "cancel": "Only this player", "lookup": "/mod player lookup", "pairs": "Pick the two accounts", "missing": "**Add a match**",
		"board": "**Looking for a battle**", "log": "works for 24 hours"} {
		b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, true, v))
		if out := sent17(fd.take()); !strings.Contains(out, want) || !strings.Contains(out, `"custom_id":"x57:mt"`) {
			t.Error(v, out)
		}
	}
	b.onInteraction(b.s, button(testMain, mod, "x57:go:activity"))
	if out := sent17(fd.take()); !strings.Contains(out, "7 days") || !strings.Contains(out, `"custom_id":"x57:mt"`) {
		t.Error(out)
	}
}

// One menu for players: the panel, /help and every page carry the same one.
func TestOneHelpMenu(t *testing.T) {
	b, fd, _ := b17Bot(t)
	panel := PanelMessage("x").Components
	if m := panel[len(panel)-1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); m.CustomID != helpSelectID || len(m.Options) != len(helpTopics) ||
		len(m.Options) > 25 {
		t.Fatal(m)
	}
	if len(helpCommand.Options[0].Choices) != len(helpTopics) {
		t.Fatal("/help choices")
	}
	known := map[string]bool{HelpPolicy: true}
	for _, tp := range helpTopics {
		known[tp.Value] = true
		b.onInteraction(b.s, selectMenu(testMain, member("1"), helpSelectID, true, tp.Value))
		out := sentText(fd.take())
		if !strings.Contains(out, helpSelectID) || !strings.Contains(out, `"type":7`) || !strings.Contains(out, `"value":"`+tp.Value+`","description":"`+tp.Desc+`","default":true`) {
			t.Error(tp.Value, out)
		}
		b56Limits(t, tp.Value, b.helpCard(nil, member("1"), tp.Value).Components)
	}
	for old, now := range helpAlias {
		if now != "" && !known[now] {
			t.Error(old, now)
		}
	}
	// What the bot keeps: behind a button, with the way back.
	b.onInteraction(b.s, button(testMain, member("1"), "ux:ht:"+HelpData))
	if out := sentText(fd.take()); !strings.Contains(out, "ux:ht:"+HelpPolicy) {
		t.Error(out)
	}
	b.onInteraction(b.s, button(testMain, member("1"), "ux:ht:"+HelpPolicy))
	if out := sentText(fd.take()); !strings.Contains(out, "ux:ht:"+HelpData) || !strings.Contains(out, "IP addresses") {
		t.Error(out)
	}
}

// The menus, buttons and typed topics of before batch 198 open the page that has their content now.
func TestOldHelpMenusStillAnswer(t *testing.T) {
	b, fd, _ := b17Bot(t)
	check := func(what, title string, private bool) {
		t.Helper()
		if out := sentText(fd.take()); !strings.Contains(out, `"title":"`+title+`"`) && !strings.Contains(out, "**"+title+"**") || !strings.Contains(out, helpSelectID) || strings.Contains(out, `"type":7`) != private {
			t.Errorf("%s: %s", what, out)
		}
	}
	for v, title := range map[string]string{"how": "How it works", HelpConnection: "Connection help", HelpLevels: "Levels and seasons", HelpTournaments: "Tournaments",
		HelpTierList: "Vivosaurs and tier list", HelpPolicy: "What the bot keeps", "else": "How it works"} {
		b.onInteraction(b.s, selectMenu(testMain, member("1"), "ux:ph", false, v))
		check("panel "+v, title, false)
	}
	for v, title := range map[string]string{"report": "Battles and scores", "rating": "Rating", "board": "Rating", "find": "Finding a battle", "tournament": "Tournaments",
		"vivo": "Vivosaurs and tier list", "tiers": "Vivosaurs and tier list", "code": "Linking and friend codes", "player": "Your profile, settings and data",
		"error": "Connection help", "settings": "Your profile, settings and data"} {
		b.onInteraction(b.s, selectMenu(testMain, member("1"), "ux:wf", true, v))
		check("what else "+v, title, true)
	}
	for id, title := range map[string]string{"ux:p:feat": "How it works", "ux:p:how": "How it works", "ux:p:conn": "Connection help", "ux:ht:": "How it works",
		"ux:ht:deadlines": "Battles and scores", "ux:ht:dns": "Connection help", "ux:ht:mods": "How it works"} {
		b.onInteraction(b.s, button(testMain, member("1"), id))
		check(id, title, false)
	}
	b.onInteraction(b.s, button(testMain, member("1"), "ux:zz:1"))
	if out := sentText(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Error(out)
	}
}

// No text tells players to report or confirm a score the old way.
func TestHelpHasTheNewScores(t *testing.T) {
	texts := []string{HelpIndex(), FeatureList(true), FeatureList(false), PanelMessage("").Embeds[0].Description, modMenuAll(""), LinkedText("Nate")}
	for _, tp := range helpTopics {
		texts = append(texts, HelpTopic(nil, tp.Value))
	}
	for k := 1; k < len(modeTexts); k += 2 {
		texts = append(texts, modeTexts[k])
	}
	for _, s := range texts {
		for _, bad := range []string{"Report score", "That's right", "That's wrong", "confirm the score", "Send to mods", "What else", "How to mod", "/tournament drop"} {
			if strings.Contains(s, bad) {
				t.Errorf("%q in %s", bad, s)
			}
		}
	}
	if s := FeatureList(true); s == FeatureListText || !strings.Contains(s, "**Ranked or Casual**") {
		t.Error("the feature list lost its other half")
	}
}

// Rating roles are offered in /settings only while a server uses them.
func TestRankRoleOnlyWhereUsed(t *testing.T) {
	has := func(cs []*discordgo.ApplicationCommand) bool {
		for _, c := range cs {
			if c.Name == "settings" {
				for _, o := range c.Options {
					if o.Name == "rank_role" {
						return true
					}
				}
			}
		}
		return false
	}
	cfg := &Config{}
	if has(commandList(cfg)) {
		t.Error("offered while unused")
	}
	cfg.RatingTiers.Guilds = map[string]bool{"1": false}
	if has(commandList(cfg)) {
		t.Error("offered while switched off")
	}
	cfg.RatingTiers.Guilds["2"] = true
	if !has(commandList(cfg)) || has(commands) || len(commandList(cfg)) != len(commands) {
		t.Error("missing where it is used, or the shared list changed")
	}
	if s, _ := SettingsCard(settingsView{User: "1", RankOn: true}); strings.Contains(s, "Rating role") {
		t.Error(s)
	}
	if s, _ := SettingsCard(settingsView{User: "1", RankOn: true, RankUsed: true}); !strings.Contains(s, "Rating role: on") {
		t.Error(s)
	}
}

// Nigo is an S+ like the others: in the roster, the labels, and for a row stored before; a mod's own choice stays.
func TestNigoIsSPlusPostgres(t *testing.T) {
	if v, ok := roster.Lookup("Nigo"); !ok || v.Tier != "S+" {
		t.Fatal(v)
	}
	for _, v := range roster.List {
		if _, ok := (&Config{}).TierLabel(v.Tier); !ok {
			t.Error(v.Short, v.Tier)
		}
	}
	if s := tierMeaning("S+"); strings.Contains(s, "Nigo") {
		t.Error(s)
	}
	b, _, _, s := dbBot(t)
	clearSeed(t, s)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	set := func(name, tier string) {
		t.Helper()
		if _, err := s.SetVivoTier(ctx, VivoTier{Name: name, Tier: tier, Note: "n", UpdatedBy: "41", UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	tier := func(name string) string { v, _, _ := s.VivoTierByName(ctx, name); return v.Tier }
	set("Nigo", "Nigo")
	set("Krypto", "D*")
	b.prepareTierList(ctx)
	if v, _, _ := s.VivoTierByName(ctx, "Nigo"); v.Tier != "S+" || v.Note != "n" || v.UpdatedBy != "41" || tier("Krypto") != "D*" {
		t.Fatal(v)
	}
	set("Nigo", "A") // a mod's later edit
	b.prepareTierList(ctx)
	if tier("Nigo") != "A" {
		t.Error("a mod's edit was overwritten")
	}
	if n, err := s.DropNigoTier(ctx); n != 0 || err != nil {
		t.Error(n, err)
	}
}

// The mods' weekly summary is posted only when something is unusual; the week counts as done either way.
func TestIntegrityOnlyWhenFlaggedPostgres(t *testing.T) {
	b, rd, s := b51Weekly(t)
	b.integrityWeekly()
	if c := callsTo(rd.take(), "POST", "/channels/"+testModLog+"/messages"); len(c) != 0 {
		t.Fatal(sentText(c))
	}
	if v, _ := s.Meta(context.Background(), "integrity_last"); v != "2026-12-14" {
		t.Fatal(v)
	}
}

// Error texts and connection help say the same as the web pages.
func TestCorrectedConnectionTexts(t *testing.T) {
	for code, want := range map[string]string{"23400": "Wait a few minutes and try again. Still there? Message @totomam with the code.", "51205": "Disconnect another device from the Wi-Fi, then try again.",
		"51000": "Advanced Setup, Connection 4, 5 or 6", "50010": "Advanced Setup, Connection 4, 5 or 6"} {
		if s := ErrorText(code, ""); !strings.Contains(s, want) {
			t.Error(s)
		}
	}
	if s := DNSSection("errors", "", "", "@totomam"); !strings.HasPrefix(s, "**Other errors**\nAny other code: select **I have an error code**\n") {
		t.Error(s)
	}
	if s := DNSSection("3ds", "", "", ""); !strings.HasSuffix(s, "set Auto-obtain DNS back to Yes for other online use.") {
		t.Error(s)
	}
}

package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// The feature guides stay short, emoji-free, and only name commands that exist.
func TestFeatureGuides(t *testing.T) {
	top := map[string]bool{}
	for _, c := range commands {
		top[c.Name] = true
	}
	modSubs := map[string]bool{}
	var walk func(prefix string, os []*discordgo.ApplicationCommandOption)
	walk = func(prefix string, os []*discordgo.ApplicationCommandOption) {
		for _, o := range os {
			switch o.Type {
			case discordgo.ApplicationCommandOptionSubCommandGroup:
				modSubs[o.Name] = true
				walk(o.Name+" ", o.Options)
			case discordgo.ApplicationCommandOptionSubCommand:
				modSubs[prefix+o.Name] = true
				modSubs[o.Name] = true
			}
		}
	}
	walk("", modCommand.Options) // batch 43: the guide names /mod only (never /admin)
	cmd := regexp.MustCompile("`/([a-z]+)((?: [a-z_-]+)*)`")
	sub := regexp.MustCompile("`([a-z_-]+)`")
	for _, e := range []*discordgo.MessageEmbed{{Title: "What else", Description: whatElseAll()}, {Title: "How to mod", Description: howToModAll("")}} {
		if n := len(e.Title) + len(e.Description); n > 3900 {
			t.Fatalf("%s: %d chars", e.Title, n)
		}
		if hasEmoji(e.Title + e.Description) {
			t.Fatalf("%s: emoji", e.Title)
		}
		for _, m := range cmd.FindAllStringSubmatch(e.Description, -1) {
			if !top[m[1]] {
				t.Errorf("%s: /%s is not a command", e.Title, m[1])
			}
			if m[1] == "mod" && strings.TrimSpace(m[2]) != "" && !modSubs[strings.TrimSpace(m[2])] {
				t.Errorf("%s: /mod%s is not a subcommand", e.Title, m[2])
			}
		}
		if e.Title == "How to mod" {
			for _, m := range sub.FindAllStringSubmatch(e.Description, -1) {
				if !modSubs[m[1]] {
					t.Errorf("how to mod: `%s` is not a /mod subcommand", m[1])
				}
			}
		}
	}
	p := PanelMessage("x")
	if len(p.Embeds) != 1 || len(p.Components) != 3 {
		t.Fatal("panel: one embed, two button rows and the Help menu (batch 56)")
	}
	menu := p.Components[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if last := menu.Options[len(menu.Options)-1]; last.Label != "What else can I do?" || last.Value != panelHelpElse || menu.CustomID != panelHelpID {
		t.Fatal("panel What else entry:", last)
	}
	rows := DashboardButtons(DashData{})
	last := rows[len(rows)-1].(discordgo.ActionsRow).Components
	if bt := last[len(last)-1].(discordgo.Button); bt.Label != "How to mod" || bt.CustomID != b17Prefix+"df" {
		t.Fatal("dashboard How to mod button:", bt)
	}
}

// Batch 43: the How to mod guide is organised by situation, names every /mod part a mod needs (the tier list in all
// its parts), only existing commands, no owner tools, and "@totomam" as plain text (never a mention).
func TestHowToModGuide(t *testing.T) {
	d := howToModAll("") // batch 50: the intro and every answer of the menu
	for _, want := range []string{"**How to mod**", "Pick what happened", "ask @totomam", "**Mod dashboard** post in #mod",
		"select **Decide score**", "select **Review**", "`/mod match fix-score`", "`/mod match enter`", "`/mod restore check`", "`/mod rating allow-pair`",
		"`/mod rating same-person`", "`/mod rating cancel-pair`", "`/mod match cancel`",
		"`/mod tier-set`", "`/mod tier-remove`", "`/mod tier-image`", "`/mod unlink-player`", "DNS (066.042.113.101)", "`/help error:<code>`",
		"Apps → " + ExplainErrorMenu, "**Link my game**", "15 minutes", "Problems with the game server",
		"`/mod bot transfer old:@old new:@new`", "select **Move it**", "`/mod bot`", "`/mod setup`"} { // batch 54
		if !strings.Contains(d, want) {
			t.Errorf("missing %q", want)
		}
	}
	// Batch 54: the bot tools are every mod's (/mod bot, /mod setup); only the owner's stay out.
	for _, bad := range []string{"/admin", "<@", "export", "mod-role", "mod_role", "R-code", "head mod", "can't move"} {
		if strings.Contains(strings.ToLower(d), bad) { // batch 53 (owner): no head mods at all
			t.Errorf("owner or jargon %q in the guide", bad)
		}
	}
	if _, d2, _ := HowToModAnswer("connect", "10.0.0.1"); !strings.Contains(d2, "DNS (010.000.000.001)") {
		t.Error("configured DNS not used")
	}
	// /help mods: short, the new structure, no owner tools.
	h := HelpTopic(nil, HelpMods)
	if strings.Count(h, "\n") > 8 || !strings.Contains(h, "**How to mod**") || !strings.Contains(h, "`/mod match fix-score`") {
		t.Fatal(h)
	}
	for _, bad := range []string{"/admin", "export", "mod_role", "Manage Server", "<@"} { // batch 54: setup and transfer are /mod's
		if strings.Contains(h, bad) {
			t.Errorf("/help mods mentions %q", bad)
		}
	}
	cmd := regexp.MustCompile("`/mod ([a-z-]+)(?: ([a-z-]+))?`")
	for _, m := range cmd.FindAllStringSubmatch(h, -1) {
		if !hasModSub(m[1], m[2]) {
			t.Errorf("/help mods: /mod %s %s is not a subcommand", m[1], m[2])
		}
	}
}

// hasModSub: /mod has subcommand (or group+subcommand) a [b].
func hasModSub(a, b string) bool {
	for _, o := range modCommand.Options {
		if o.Name != a {
			continue
		}
		if b == "" {
			return true
		}
		for _, s := range o.Options {
			if s.Name == b {
				return true
			}
		}
	}
	return false
}

// howToModAll: the How to mod intro and every answer (batch 50), for the text checks.
func howToModAll(dns string) string {
	parts := []string{HowToModIntro}
	for _, t := range howToModTopics {
		_, a, _ := HowToModAnswer(t.Value, dns)
		parts = append(parts, "**"+t.Label+"**", a)
	}
	return strings.Join(parts, "\n")
}

// Batch 50 (owner: "giant wall of text"): the guide is a menu; each answer is short; the menu keeps the pick.
func TestHowToModMenu(t *testing.T) {
	if len(howToModTopics) > 25 {
		t.Fatal("too many options for one menu")
	}
	seen := map[string]bool{}
	for _, tp := range howToModTopics {
		if seen[tp.Value] || len(tp.Label) > 100 || len(tp.Value) > 100 {
			t.Fatal(tp.Value)
		}
		seen[tp.Value] = true
		_, a, ok := HowToModAnswer(tp.Value, "")
		if !ok || strings.Count(a, "\n") > 1 || len(a) > 260 {
			t.Errorf("%s: answer too long (%d chars, %d lines)", tp.Value, len(a), strings.Count(a, "\n")+1)
		}
	}
	if strings.Count(HowToModIntro, "\n") > 2 {
		t.Fatal("intro too long")
	}
	start := HowToModPage("", "")
	if start.Content != HowToModIntro || len(start.Components) != 1 {
		t.Fatal(start.Content)
	}
	p := HowToModPage("restore", "")
	menu := p.Components[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if !strings.HasPrefix(p.Content, "**Someone lost their friend code**\n") || menu.CustomID != howToModPick || menu.Placeholder != "What happened?" {
		t.Fatal(p.Content)
	}
	for _, o := range menu.Options {
		if o.Default != (o.Value == "restore") {
			t.Fatal("picked option not shown", o.Value)
		}
	}
	if HowToModPage("nope", "").Content != HowToModIntro {
		t.Fatal("unknown value")
	}
}

// Bot audit UX-1: the How to mod menu reaches the dashboard handler.
func TestHowToModRouted(t *testing.T) {
	for _, id := range []string{"dh", "df", "di", "dd:1", "rd:2"} {
		if !isDashboardID(id) {
			t.Fatal(id)
		}
	}
	if isDashboardID("dx") || isDashboardID("cf:v") || !strings.HasPrefix(howToModPick, b17Prefix) || !isDashboardID(strings.TrimPrefix(howToModPick, b17Prefix)) {
		t.Fatal("routing")
	}
}

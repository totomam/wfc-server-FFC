package main

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The mods' one menu, "Mod tools" (batch 198): on the Mod dashboard post and under every private answer it opens. An
// entry is a situation, not a command. It opens the tool with its hints (a match list, the player lookup, the pairs, the
// board, the mod log), or a page that says what to do, with a button when there is a tool. Every /mod command is named
// where it helps (features_guide_test.go checks that). The menus before it ("How to mod", the old Mod tools values)
// open the same pages: modMenuAlias.
//
// The "Mod dashboard" is named without its channel: a server can have it anywhere. Game-server matters: "@totomam" as plain text. Mods only.

// modMenuTopics: the menu, grouped by what happened: matches, players, tournament and lists, the bot. Text uses {DNS} for the
// configured DNS. Tool: the entry opens its tool, which shows Text above it.
var modMenuTopics = []struct {
	Value, Label, Desc, Text string
	Tool                     bool
}{
	{"fix", "A score or tier is wrong", "Pick the match, set the score",
		"On the match post itself: **Apps → " + FixMatchMenu + "**. Wrong tier: pick the tier, then the same winner.", true},
	{"cancel", "A match shouldn't count", "Take it out, at any age", "On the match post itself: **Apps → " + FixMatchMenu + " → " + contestDNFLabel + "**.", true},
	{"missing", "A match is missing", "Add one the server missed",
		"Everybody starts as Casual: those matches aren't posted and can't be added.\nAnother time than the list has: `/mod match enter`.", true},
	{"scores", "A player contests a score", "What happens then",
		"The game server decides the scores. With **Contest** a player asks the other one to correct it.\n" +
			"No, or no answer for 24 hours? It shows on the **Mod dashboard**: select **Decide score**. Another mod decides your own matches.", false},
	{"connect", "Player can't connect or has an error code", "DNS, steps, error codes",
		"`/help` → **Connection help** has the DNS ({DNS}) and the steps for each system.\n" +
			"Error code: `/help error:<code>`, or hold (phone) or right-click the message → **Apps → " + ExplainErrorMenu + "**.", false},
	{"link", "Player can't link", "The steps",
		"They must have been online on our server once. Then: **Link my game** (or `/link`), their own friend code, and within 15 minutes the code from the bot goes into the game.\n" +
			"\"Linked to another account\"? See **Wrong or new Discord account, unlink a game**.", false},
	{"restore", "Someone lost their friend code", "The restore page, requests",
		"Send them the help below: the restore page usually works by itself.\n" +
			"If not, select **Review** on the **Mod dashboard** (or `/mod restore list`).\n" +
			"Given to the wrong save? **Undo** is in the mod log, or `/mod restore undo`.", false},
	{"lookup", LookupMenuName, "Games, rating, matches, marks",
		"Also on the member: hold or right-click → **Apps → " + LookupMenuName + "**, or `/mod player lookup`.", true},
	{"account", "Wrong or new Discord account, unlink a game", "Move or unlink a game",
		"**Look up a player**, then **Move games to another account**. " +
			"Check first that both are the same person. It shows what moves; then select **Move it**.\n" +
			"Unlink: players do it themselves in `/settings`. Left the server or lost the account? **Unlink a game…** in the lookup.", false},
	{"pairs", pairsLabel, "Siblings, or one person",
		"Pick the two accounts below, then say if they're two people (siblings, housemates) or one person.\n" +
			"Marked by mistake? Select **Remove**.", true},
	{"cheat", "Cheating, or someone should be banned", "What to send to whom",
		"Unusual matches show on the **Mod dashboard**: select **" + UnusualLabel + "**. One person with two accounts? See **" + pairsLabel + "**.\n" +
			"Mods can't ban from the game server. Send @totomam the friend code (**" + LookupMenuName + "** shows it) and what happened.\n" +
			"A player can look up their own ban: <" + bansURL(DefaultRestoreURL) + ">", false},
	{"board", "Someone shouldn't be on the board", "The Looking for a battle board", "", true},
	{"tournament", "Tournament", "Create, edit, players, sets",
		"Wrong result, also after the end: **Change a result…**. Files: `/mod tournament export`.", true},
	{"tiers", "Tier list changes", "A vivosaur's tier, the picture",
		"One vivosaur, as `/vivo` shows it: `/mod tier-set` or `/mod tier-remove`.\n" +
			"The `/tierlist` picture doesn't change by itself: upload a new one with `/mod tier-image`.", false},
	{"log", "A mod made a mistake, mod log", "Recent mod actions, with Undo",
		"**Undo** works for 24 hours (tournaments: any time). It shows what changes back first.\n" +
			"No **Undo**? An added match: say that it doesn't count. An unlinked game: the player links it again.", true},
	{"roles", "What do the bot's roles mean?", "Fighter, Ranked, levels",
		fmt.Sprintf("**Fighter**: linked a game. **Ranked** or **Casual**: their choice. **FFC Level 1–%d**: XP this season; levels start again at 1 each season.\n", MaxRank) +
			"**Battle pings**, **Tournament news**: they want those pings. **In tournament**: still in one. **日本語**: reads the bot in Japanese.\n" +
			"You may rename them all. Deleted ones come back. Keep them below the bot's own role.", false},
	{"setup", "The bot's channels and posts", "Panel, boards, channels",
		"You may rename or move the bot's channels and roles: it still finds them. A deleted post comes back by itself; to stop one, select **Turn something off** (or `/mod setup turn-off`).\n" +
			"A deleted channel: select **Create the missing channels** (or `/mod setup create-channels`). Another channel: `/mod setup channels`.\n" +
			"Who is a mod: an Administrator picks the roles with `/admin mod-role`.", false},
	{"bot", "Bot activity and error texts", "This week, regulars, /help error",
		"What the bot did in the last 7 days: the button. Regulars who went quiet: `/mod bot regulars`.\n" +
			"The answers to error codes: `/mod bot error-list`. Change one: `/mod bot error-edit`.\n" +
			"Problems with the game server: ask @totomam.", false},
}

// pairsLabel: the entry for two accounts on one console.
const pairsLabel = "Two accounts, one console or Wi-Fi"

// modMenuAlias: the values of the menus before batch 198 and the entry that has their content now.
var modMenuAlias = map[string]string{
	"wrong": "account", "move": "account", "unlink": "account", "pair": "pairs", "ban": "cheat", "tset": "tournament", "undo": "log", // How to mod
	"help": "bot", "posts": "setup", "activity": "bot", // Mod tools
}

func modTopicOf(v string) string {
	if t, ok := modMenuAlias[v]; ok {
		return t
	}
	return v
}

// ModMenuIntro: the page without a pick (the old How to mod button).
const ModMenuIntro = "**Mod tools**\nPick what happened. What waits for a mod also shows on the **Mod dashboard**.\n" +
	"Problems with the game server: ask @totomam."

// modTopic: a menu value's title, text (dns: the configured DNS, "" = default) and whether it opens a tool.
func modTopic(value, dns string) (title, text string, tool, ok bool) {
	for _, t := range modMenuTopics {
		if t.Value == modTopicOf(value) {
			return t.Label, strings.ReplaceAll(t.Text, "{DNS}", DNSPadded(dns)), t.Tool, true
		}
	}
	return "", "", false, false
}

// ModMenu: the menu (cur: the picked entry, shown as selected; "" = none).
func ModMenu(cur string) discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	for _, t := range modMenuTopics {
		opts = append(opts, discordgo.SelectMenuOption{Label: t.Label, Value: t.Value, Description: t.Desc, Default: cur != "" && t.Value == modTopicOf(cur)})
	}
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		MenuType: discordgo.StringSelectMenu, CustomID: ModToolsMenuID, Placeholder: "Mod tools: what happened?", Options: opts,
	}}}
}

// withModMenu (cur: as ModMenu's; only a text page marks its entry: Discord sends nothing when the marked one is picked again,
// and a tool's entry must open it anew): comps with the menu below them, when a message still has room for it.
func withModMenu(comps []discordgo.MessageComponent, cur string) []discordgo.MessageComponent {
	if len(comps) >= 5 {
		return comps
	}
	return append(comps, ModMenu(cur))
}

// modTopicButtons: the tools under a page's text.
var modTopicButtons = map[string][]struct{ Tool, Label string }{
	"account": {{"lookup", LookupMenuName}},
	"setup":   {{"setup", "Show the setup"}, {"create", "Create the missing channels"}, {"off", "Turn something off"}},
	"bot":     {{"activity", "The last 7 days"}},
}

// ModMenuPage: a page of the menu: the intro, or the picked entry's text with its buttons.
func ModMenuPage(value, dns string) *discordgo.InteractionResponseData {
	text, comps := ModMenuIntro, []discordgo.MessageComponent{}
	title, ans, _, ok := modTopic(value, dns)
	if !ok {
		value = ""
	} else {
		text = "**" + title + "**\n" + ans
		value = modTopicOf(value)
		var row []discordgo.MessageComponent
		for _, t := range modTopicButtons[value] {
			row = append(row, discordgo.Button{Label: t.Label, Style: discordgo.PrimaryButton, CustomID: b57Prefix + "go:" + t.Tool})
		}
		if t := helpPostOf(value); t != "" {
			row = append(row, HelpPostButton(t))
		}
		if len(row) > 0 {
			comps = append(comps, discordgo.ActionsRow{Components: row})
		}
	}
	return &discordgo.InteractionResponseData{Content: text, Components: withModMenu(comps, value), Embeds: []*discordgo.MessageEmbed{}}
}

// modHint: a tool's hint lines, small, under its first line.
func modHint(value string) string {
	_, text, _, _ := modTopic(value, "")
	if text == "" {
		return ""
	}
	return "\n-# " + strings.ReplaceAll(text, "\n", "\n-# ")
}

// openModMenu: an entry picked in the menu, or in one of the menus it replaced: privately, a private answer turns.
func (b *Bot) openModMenu(i *discordgo.InteractionCreate, g *GuildConfig, v string) {
	if _, _, tool, ok := modTopic(v, ""); ok && tool {
		b.openModTool(i, g, modTopicOf(v))
		return
	}
	if err := b.respondPrivate(i, ModMenuPage(v, b.cfg().DNSIP)); err != nil {
		log.Printf("mod tools: %v", err)
	}
}

// openModTool: one of the tools the menu and its pages open.
func (b *Bot) openModTool(i *discordgo.InteractionCreate, g *GuildConfig, tool string) {
	switch tool {
	case "fix", "cancel":
		b.deferPrivate(i)
		b.showMatchPick(i, g, tool == "cancel", "")
	case "missing":
		b.addMatchStart(i)
	case "lookup":
		b.respondComps(i, LookupStartText+modHint("lookup"), withModMenu(LookupStartComps(i.Member.User.ID), ""))
	case "board":
		b.deferPrivate(i)
		b.showBoard(i, g, "", 0)
	case "pairs":
		b.deferPrivate(i)
		b.showPairs(i, g, 0, "", "", 0)
	case "log":
		b.deferPrivate(i)
		b.showModLog(i)
	case "activity":
		b.deferPrivate(i)
		b.showActivity(i)
	case "setup":
		b.deferPrivate(i)
		text, comps := b.setupAnswer(g)
		b.editReplyComps(i, truncRunes(text, 1990), withModMenu(comps, ""))
	case "create":
		b.cmdCreateChannels(i, g)
	case "off":
		b.deferPrivate(i)
		text, comps := b.turnOffCard(g, i.Member.User.ID, "")
		b.editReplyComps(i, text, comps)
	case "tournament": // batch 59: the tournament card, step by step (tourn59.go)
		if !CanRunTournament(g, i.Member) {
			b.replyEphemeral(i, onlyModsText(g))
			return
		}
		b.showTCard(i, g, tcardHint())
	default:
		b.replyEphemeral(i, StaleButtonText)
	}
}

// showActivity answers the deferred interaction with the bot's last 7 days.
func (b *Bot) showActivity(i *discordgo.InteractionCreate) {
	text := "Couldn't read the stats. Try again."
	if b.store != nil {
		ctx, cancel := b.ctx()
		defer cancel()
		if counts, err := b.store.EventCounts(ctx, b.now().Add(-7*24*time.Hour)); err != nil {
			log.Printf("bot activity: %v", err)
		} else {
			text = StatsText(counts)
		}
	}
	b.editReplyComps(i, text, withModMenu(nil, ""))
}

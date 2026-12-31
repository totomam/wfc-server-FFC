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
// "Mod dashboard" is always named as the post in #mod. Game-server matters: "@totomam" as plain text. Mods only.

// modMenuTopics: the menu, grouped by what happened: matches, players, tournament and lists, the bot. Text uses {DNS} for the
// configured DNS. Tool: the entry opens its tool, which shows Text above it.
var modMenuTopics = []struct {
	Value, Label, Desc, Text string
	Tool                     bool
}{
	{"fix", "A score or tier is wrong", "Pick the match, set the score",
		"On the battle post itself: **Apps → " + FixMatchMenu + "**. Wrong tier: pick the tier, then the same winner.", true},
	{"cancel", "A match shouldn't count", "Cancel it", "", true},
	{"missing", "A match is missing", "Add one the server missed",
		"Both linked, both **Ranked** when it started, 2+ minutes? Add it: `/mod match enter` (up to 7 days old).\n" +
			"Everybody starts as Casual: those matches aren't posted. A post pings a player only in their home server.", false},
	{"scores", "A player contests a score", "What happens then",
		"The game server decides the scores. With **Contest** a player asks the other one to correct it.\n" +
			"No, or no answer for 24 hours? It shows on the **Mod dashboard** post in #mod: select **Decide score**. Another mod decides your own matches.", false},
	{"connect", "Player can't connect or has an error code", "DNS, steps, error codes",
		"`/help` → **Connection help** has the DNS ({DNS}) and the steps for each system.\n" +
			"Error code: `/help error:<code>`, or hold (phone) or right-click the message → **Apps → " + ExplainErrorMenu + "**.", false},
	{"link", "Player can't link", "The steps",
		"They must have been online on our server once. Then: **Link my game** (or `/link`), their own friend code, and within 15 minutes the code from the bot goes into the game.\n" +
			"\"Linked to another account\"? See **Wrong or new Discord account, unlink a game**.", false},
	{"restore", "Someone lost their friend code", "The restore page, requests",
		"Send them `/help error:60000` (the restore page). It usually works by itself.\n" +
			"If not, their request shows on the **Mod dashboard** post in #mod: select **Review**, or use `/mod restore list`, `resolve` and `dismiss`.\n" +
			"Not sure the save is theirs? `/mod restore check`. Given to the wrong save? `/mod restore undo`.", false},
	{"lookup", "Who is this player?", "Games, rating, matches, marks",
		"Also on the member: hold or right-click → **Apps → " + LookupMenuName + "**, or `/mod player lookup`.", true},
	{"account", "Wrong or new Discord account, unlink a game", "Move or unlink a game",
		"**Look up a player**, then **Move games to another account**, or `/mod bot transfer old:@old new:@new`. " +
			"Check first that both are the same person. It shows what moves; then select **Move it**.\n" +
			"Unlink: players do it themselves with `/settings unlink`. Left the server or lost the account? **Unlink a game…** in the lookup, or `/mod unlink-player`.", false},
	{"pairs", "Two accounts, one console or Wi-Fi", "Siblings, or one person",
		"Siblings or housemates: `/mod rating allow-pair`, so their matches are rated.\n" +
			"One person with two accounts: `/mod rating same-person`, then `/mod rating cancel-pair` cancels their recent matches.\n" +
			"Marked by mistake? Select **Remove**.", true},
	{"cheat", "Cheating, or someone should be banned", "What to send to whom",
		"Unusual matches show on the **Mod dashboard** post in #mod as **Suspicious matches: details**. One person with two accounts: `/mod rating same-person`.\n" +
			"Mods can't ban from the game server. Send @totomam the friend code (**Who is this player?** shows it) and what happened.\n" +
			"A player can look up their own ban: <" + bansURL(DefaultRestoreURL) + ">", false},
	{"board", "Someone shouldn't be on the board", "The Looking for a battle board", "", true},
	{"tournament", "Tournament", "Create, edit, players, sets",
		"One card has everything: create, edit, sets. **Players**: add, remove or put somebody back, also after the start.\n" +
			"No-show or time ran out: **Decide set** on the **Mod dashboard** post in #mod.\n" +
			"A result is wrong: **Change a result…** or `/mod tournament set-result`, any time. You see first what else changes, and **Undo** is in the mod log. " +
			"As files: `/mod tournament export`.", false},
	{"tiers", "Tier list changes", "A vivosaur's tier, the picture",
		"One vivosaur, as `/vivo` shows it: `/mod tier-set` or `/mod tier-remove`.\n" +
			"The `/tierlist` picture doesn't change by itself: upload a new one with `/mod tier-image`.", false},
	{"log", "A mod made a mistake, mod log", "Recent mod actions, with Undo",
		"**Undo** works for 24 hours (tournaments: any time), here or under the mod log line. It shows what changes back first. " +
			"No **Undo** there? Then the bot can't take it back, for example an unlinked game. An added match can be cancelled.", true},
	{"roles", "What do the bot's roles mean?", "Fighter, Ranked, levels",
		fmt.Sprintf("**Fighter**: linked a game. **Ranked** or **Casual**: their choice. **FFC Level 1–%d**: XP this season; levels start again at 1 each season.\n", MaxRank) +
			"You may rename the level roles. Keep all of them below the bot's own role.", false},
	{"setup", "The bot's channels and posts", "Panel, boards, channels",
		"This server's channels, panel and boards: `/mod setup channels` (nothing picked: it shows them).\n" +
			"New server, or a bot channel was deleted: `/mod setup create_channels`.\n" +
			"Who is a mod: `/admin mod-role`, only for " + adminWho + ".", false},
	{"bot", "Bot activity and error texts", "This week, regulars, /help error",
		"What the bot did in the last 7 days: the button, or `/mod bot stats`. Regulars who went quiet: `/mod bot regulars`.\n" +
			"The answers to error codes: `/mod bot error-list`. Change one: `/mod bot error-edit`.\n" +
			"Problems with the game server: ask @totomam.", false},
}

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
const ModMenuIntro = "**Mod tools**\nPick what happened. What waits for a mod also shows on the **Mod dashboard** post in #mod.\n" +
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

// withModMenu: comps with the menu below them, when a message still has room for it.
func withModMenu(comps []discordgo.MessageComponent, cur string) []discordgo.MessageComponent {
	if len(comps) >= 5 {
		return comps
	}
	return append(comps, ModMenu(cur))
}

// modTopicButtons: the tools under a page's text.
var modTopicButtons = map[string]struct{ Tool, Label string }{
	"account":    {"lookup", "Look up a player"},
	"tournament": {"tournament", "Open the tournament"},
	"bot":        {"activity", "The last 7 days"},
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
		if t, ok := modTopicButtons[value]; ok {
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
		b.showMatchPick(i, g, tool == "cancel")
	case "lookup":
		b.respondComps(i, LookupStartText+modHint("lookup"), withModMenu(LookupStartComps(i.Member.User.ID), "lookup"))
	case "board":
		b.deferPrivate(i)
		b.showBoard(i, g, "")
	case "pairs":
		b.deferPrivate(i)
		b.showPairs(i, g, 0, "", "")
	case "log":
		b.deferPrivate(i)
		b.showModLog(i)
	case "activity":
		b.deferPrivate(i)
		b.showActivity(i)
	case "tournament": // batch 59: the tournament card, step by step (tourn59.go)
		if !CanRunTournament(g, i.Member) {
			b.replyEphemeral(i, "Only this server's mods can do that.")
			return
		}
		b.showTCard(i, g, "")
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
	b.editReplyComps(i, text, withModMenu(nil, "bot"))
}

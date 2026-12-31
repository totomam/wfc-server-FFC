package main

import (
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Feature guides (owner 2026-12-15: "add a features section of the start here page? Then a separate one on the mod
// page for mod features"; batch 40: "it should be a button like the other ones"): shown privately by the panel's
// Features button (players) and the mod dashboard's How to mod button (mods only; batch 43). Plain text, no Unicode emoji (emoji_policy.go); each line names the command so it can be typed directly.

// The players' guide is the "What else can I do?" menu since batch 56 (U4: the 10-bullet wall became a menu like
// How to mod; players56.go WhatElsePage).

// How to mod (batch 50, owner: "This is a giant wall of text and some stuff is worded poorly"; the rewrite and the
// menu approved with "Yes"): a short guide with a "What happened?" menu. Picking a situation shows only its answer,
// with the menu kept below so another can be picked. Situations, not commands. "Mod dashboard" is always named as
// the post in #mod (owner: "What dashboard?"). Game-server matters are the owner's: "@totomam" as plain text (batch
// 54: the bot's own tools are every mod's, /mod bot and /mod setup).
// Shown privately, mods only.

// howToModPick: the menu's custom id (mod_dashboard.go routes it with the dashboard's other components).
const howToModPick = b17Prefix + "dh"

// howToModTopics: the menu, the most common situations first. Answer lines use {DNS} for the configured DNS.
var howToModTopics = []struct{ Value, Label, Answer string }{
	{"connect", "Player can't connect or has an error code",
		"`/help` → **Connection help** has the DNS ({DNS}) and the steps for each system.\nError code: `/help error:<code>`, or hold (phone) or right-click the message → **Apps → " + ExplainErrorMenu + "**."},
	{"link", "Player can't link",
		"They must have been online on our server once. Then: **Link my game** (or `/link`), their own friend code, and within 15 minutes the code from the bot goes into the game.\n\"Linked to another account\"? See **Game linked to the wrong account**."},
	{"missing", "A match is missing",
		"Both linked, both **Ranked** when it started, 2+ minutes? `/mod match enter` (up to 7 days old).\nEverybody starts as Casual: those matches aren't posted. A post pings a player only in their home server."},
	{"restore", "Someone lost their friend code",
		"Send them `/help error:60000` (the restore page). It usually works by itself.\nIf not, their request shows on the **Mod dashboard** post in #mod: select **Review**. Not sure the save is theirs? `/mod restore check`."},
	{"fix", "A score or tier is wrong",
		// Batch 58 (U12, M20, M24): the who-won card, from the post itself.
		"Battle post → **Apps → " + FixMatchMenu + "**, or `/mod match fix-score`.\nWrong tier: pick the tier, then the same winner."},
	{"cancel", "A match shouldn't count",
		"`/mod match cancel` and pick it (type a player's name). Results up to 7 days old."},
	{"scores", "Two players don't agree on a score",
		"This is rare: normally both confirm the score the game server saw.\nOn the **Mod dashboard** post in #mod, select **Decide score**. It shows the game server's score. **That's wrong** on a finished score comes here too."},
	{"lookup", "Who is this player?",
		"Hold or right-click the member → **Apps → " + LookupMenuName + "**, or `/mod player lookup` (also by name or friend code)."},
	// Batch 54: mods move games (/mod bot transfer), so these no longer say "ask @totomam". Batch 57 (U18): from the
	// player lookup.
	{"wrong", "Game linked to the wrong account",
		"Look up the account it's on (the member's **Apps → " + LookupMenuName + "**) and select **Move games to another account**, or `/mod bot transfer`."},
	{"move", "Move a game to a new account",
		"New Discord account? Look up the old one and select **Move games to another account**, or `/mod bot transfer old:@old new:@new`.\n" +
			"Check first that both are the same person. It shows what moves; then select **Move it**."},
	{"unlink", "Player wants to unlink",
		"They can do it themselves: `/settings unlink`.\nLeft the server or lost the account? `/mod unlink-player`."},
	{"pair", "Two accounts, one console or Wi-Fi",
		"Siblings or housemates: `/mod rating allow-pair` so their matches are rated.\nOne person with two accounts: `/mod rating same-person`, then `/mod rating cancel-pair` to cancel their recent matches."},
	{"pairs", "Which pairs are allowed or one player?",
		"`/mod player pairs` or **Mod tools → Pairs**, then select **Remove**."},
	// Batch 53 (wording audit M9): the missing situations.
	{"cheat", "Cheating or alt accounts",
		"Unusual matches show on the **Mod dashboard** post in #mod as **Suspicious matches: details**.\nOne person with two accounts: `/mod rating same-person`. Cheating: send @totomam the friend code and what happened."},
	{"ban", "Someone should be banned",
		"Mods can't ban from the game server. Send @totomam the friend code (**Who is this player?** says how to find it) and what happened.\n" +
			"A player can look up their own ban: <" + bansURL(DefaultRestoreURL) + ">"},
	{"board", "Someone shouldn't be on the board",
		"**Mod tools → Looking for a battle board** on the **Mod dashboard** post in #mod, or `/mod player board`. Select **Remove**."},
	{"tournament", "Tournament no-show or time ran out",
		"It shows on the **Mod dashboard** post in #mod. Select **Decide set**."},
	{"tset", "Tournament: a player leaves or a set is wrong",
		"Mod tools → **Tournament**: sets, players.\nWrong set result: `/mod tournament set-result`. Over the tier limit: a note in #mod."}, // batch 59, 177
	{"tiers", "Tier list changes",
		"One vivosaur, as `/vivo` shows it: `/mod tier-set` or `/mod tier-remove`.\nThe `/tierlist` picture doesn't change by itself: upload a new one with `/mod tier-image`."},
	{"roles", "What do the bot's roles mean?",
		fmt.Sprintf("**Fighter**: linked a game. **Ranked**: chose Ranked. **FFC Level 1–%d**: XP this season; levels start again at 1 each season.\n", MaxRank) +
			"You may rename the level roles. Keep all of them below the bot's own role."},
	// Batch 57 (M69, U25): a topic for each new tool; "Post this help for a player" (M68) is under connect, link,
	// restore and unlink.
	{"undo", "A mod made a mistake",
		"Select **Undo** under its mod log line (24 hours; also **Mod tools → Mod log**). It shows what changes back first.\n" +
			"No **Undo** there? Then the bot can't take it back, for example an unlinked game. An added match can be cancelled."},
}

// HowToModIntro: the guide's text above the menu.
const HowToModIntro = "**How to mod**\nPick what happened. Most things also show on the **Mod dashboard** post in #mod, with a button and the **Mod tools** menu.\n" +
	"Bot tools: `/mod bot`. This server's channels: `/mod setup`. Problems with the game server: ask @totomam."

// HowToModAnswer: the answer for a menu value (ok=false for an unknown one). dns: the configured DNS ("" = default).
func HowToModAnswer(value, dns string) (title, text string, ok bool) {
	for _, t := range howToModTopics {
		if t.Value == value {
			return t.Label, strings.ReplaceAll(t.Answer, "{DNS}", DNSPadded(dns)), true
		}
	}
	return "", "", false
}

// HowToModMenu: the "What happened?" menu (cur: the picked value, shown as selected).
func HowToModMenu(cur string) []discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	for _, t := range howToModTopics {
		opts = append(opts, discordgo.SelectMenuOption{Label: t.Label, Value: t.Value, Default: t.Value == cur})
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.SelectMenu{CustomID: howToModPick, Placeholder: "What happened?", Options: opts},
	}}}
}

// HowToModPage: the guide's message: the intro, or the picked answer, with the menu below.
func HowToModPage(value, dns string) *discordgo.InteractionResponseData {
	text := HowToModIntro
	if title, ans, ok := HowToModAnswer(value, dns); ok {
		text = "**" + title + "**\n" + ans
	}
	comps := HowToModMenu(value)
	if row := HelpPostRow(value); row != nil { // batch 57 (M68): tools57.go
		comps = append(comps, row)
	}
	return &discordgo.InteractionResponseData{Content: text, Components: comps, Embeds: []*discordgo.MessageEmbed{}}
}

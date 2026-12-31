package main

import "github.com/bwmarrin/discordgo"

// Batch 57 command layout: /mod player (lookup, pairs, board), the members' Apps menu item "FFC mod actions" (mods
// only by default; the bot checks again), and U25: every /mod description starts with the situation, so Discord's
// command list reads like the How to mod menu. This init runs after zmod_groups.go's (Go runs init functions in file
// name order), so the groups exist when the descriptions are set.

// modDescriptions57: "group sub" (or "sub", or "group") -> description (Discord: at most 100 characters).
var modDescriptions57 = map[string]string{
	"":                       "Mods: matches, players, restores, tournaments, tier list, bot and setup",
	"unlink-player":          "Player can't unlink: unlink one of their games",
	"tier-set":               "Tier list: set a vivosaur's tier",
	"tier-remove":            "Tier list: take a vivosaur off it",
	"tier-image":             "Tier list picture: upload what /tierlist shows (PNG, JPEG, WEBP, GIF, 8 MB)",
	"match":                  "Match problems: fix a score, cancel a match, add a missed one",
	"match enter":            "Match missing: add a match the server missed (up to 7 days old)",
	"match fix-score":        "Score or tier is wrong: fix a match's score",
	"match cancel":           "Match shouldn't count: cancel it (results up to 7 days old)",
	"restore":                "Lost friend code: restore requests (a player's new save)",
	"restore list":           "Lost friend code: the requests waiting for a mod",
	"restore resolve":        "Lost friend code: give the old code to the new save (asks first)",
	"restore dismiss":        "Not theirs: close a request, no code is given back",
	"restore undo":           "A code went to the wrong save: take it back (asks first)",
	"restore check":          "Not sure the save is theirs: the player proves it",
	"tournament":             "Tournament: create, start, set results, remove a player",
	"tournament create":      "New tournament: type the name, pick the rest on a short form (sign-ups open)",
	"tournament start":       "Sign-ups done: close them, seed and post the bracket (asks first)",
	"tournament manage":      "Tournament card: edit it, add or remove players, check in, decide or nudge a set",
	"tournament forfeit":     "A player leaves the tournament: remove them (asks first)",
	"tournament set-result":  "A set result is wrong: set or correct it",
	"tournament next-round":  "Round done (Swiss, round robin): only needed if the next round didn't start by itself",
	"tournament cancel":      "Tournament called off: cancel it (asks first)",
	"tournament export":      "Need the results: bracket and results as files (only you see them)",
	"setup":                  "Bot channels: this server's channels, panel and boards",
	"setup channels":         "Bot channels: set this server's channels, panel and boards (nothing picked: shows them)",
	"setup create_channels":  "New server: create #start-here, #battles and #mod (preview first)",
	"setup consolidate":      "Too many bot channels: move every setting to the 3 channels (preview first)",
	"bot":                    "Bot tools: activity, regulars, error texts, move an account",
	"bot stats":              "Bot activity: what the bot did in the last 7 days",
	"bot regulars":           "Regulars gone quiet: not seen for 5+ days, with their last day (private)",
	"bot error-edit":         "An error text is wrong: edit the /help error text of a code",
	"bot error-list":         "Error texts: the /help error table and who edited it",
	"bot transfer":           "New Discord account: move a player's games and history to it",
	"rating":                 "Two accounts, one console or Wi-Fi: allow, mark as one player, cancel matches",
	"rating allow-pair":      "Siblings on one console or Wi-Fi: let them play rated",
	"rating remove-pair":     "A pair was allowed by mistake: stop allowing it",
	"rating same-person":     "One person, two accounts: their matches are never rated",
	"rating not-same-person": "Marked as one player by mistake: take it back",
	"rating cancel-pair":     "One person's two accounts: cancel their matches of the last 7 days",
	playerGroup:              "Who is this player? Look up, pairs, the Looking for a battle board",
}

func init() {
	modCommand.Options = append(modCommand.Options, &discordgo.ApplicationCommandOption{
		Type: discordgo.ApplicationCommandOptionSubCommandGroup, Name: playerGroup, Options: playerSubcommands})
	commands = append(commands, &discordgo.ApplicationCommand{Type: discordgo.UserApplicationCommand, Name: LookupMenuName,
		DefaultMemberPermissions: &permModOnly})
	// Batch 58 (M20): the message Apps menu "Fix this match", hidden from non-mods like /mod (fix58.go).
	commands = append(commands, &discordgo.ApplicationCommand{Type: discordgo.MessageApplicationCommand, Name: FixMatchMenu,
		DefaultMemberPermissions: &permModOnly})
	applyModDescriptions57()
}

// applyModDescriptions57 sets the U25 descriptions on /mod's tree (copies of shared options, so the old commands'
// own option lists keep theirs).
func applyModDescriptions57() {
	modCommand.Description = modDescriptions57[""]
	for k, o := range modCommand.Options {
		c := *o
		if d, ok := modDescriptions57[c.Name]; ok {
			c.Description = d
		}
		if c.Type == discordgo.ApplicationCommandOptionSubCommandGroup {
			subs := make([]*discordgo.ApplicationCommandOption, len(c.Options))
			for j, s := range c.Options {
				cs := *s
				if d, ok := modDescriptions57[c.Name+" "+cs.Name]; ok {
					cs.Description = d
				}
				subs[j] = &cs
			}
			c.Options = subs
		}
		modCommand.Options[k] = &c
	}
}

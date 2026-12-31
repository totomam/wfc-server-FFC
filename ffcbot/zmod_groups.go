package main

import "github.com/bwmarrin/discordgo"

// Batch 29 (owner: "I like all your suggestions, but keep code and tierlist"): five mod commands become one. /mod gets
// subcommand groups for what were separate commands:
//
//	/mod match create|set-score|void          (was /match)
//	/mod restore list|resolve|dismiss|undo|check (was /restore)
//	/mod tournament create|manage|export          (was /tournament-admin)
//	/mod setup channels|create-channels|turn-off (was /setup; batch 43: /admin setup; batch 54: /mod again, without
//	                                          mod_role, admin43.go)
//	/mod bot stats|regulars|error-edit|error-list|transfer (batch 54: were /admin <sub>; they run as "/mod <sub>")
//
// next to the existing /mod subcommands. Discord allows 25 subcommands and groups per command and 25 per group; the
// default member permission stays Manage Messages, and the bot's own checks stay the real gate (CanModerate,
// CanRunTournament; batch 54: CanModerate for the bot and setup groups too, and only the owner changes mod_role).
//
// unwrapModGroup turns an interaction of a group back into the shape the old command had (name and options), before
// anything else reads it, so the handlers, the cooldowns and the autocomplete keys (pickers.go "restore resolve ref")
// stay as they were.
//
// This file's init must run after the other files' inits that add options (hooks17b.go adds setup options,
// tierlist.go and errorcodes_db.go add /mod subcommands): Go runs a package's init functions in file-name order, hence
// the "z" name.

// modGroupOld: a group's name and the old command it stands for.
var modGroupOld = map[string]string{"match": "match", "restore": "restore", "tournament": "tournament-admin", "setup": "setup",
	modGroupBot: "mod"} // batch 54: /mod bot <sub> runs as the old /mod <sub>

// modGroupBot: /mod bot (batch 54): the bot tools that were /admin's.
const modGroupBot = "bot"

// botSubcommands (batch 54): /mod bot's subcommands, in order (errorSubcommands17b: error-edit and error-list).
func botSubcommands() []*discordgo.ApplicationCommandOption {
	out := []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "stats", Description: "What the bot did in the last 7 days"},
		regularsSubcommand,
	}
	out = append(out, errorSubcommands17b...)
	return append(out, &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "transfer",
		Description: "Move a player's games and history to a new Discord account",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionUser, Name: "old", Description: "The old account", Required: true},
			{Type: discordgo.ApplicationCommandOptionUser, Name: "new", Description: "The new account", Required: true},
		}})
}

// setupChannelOptions (batch 54): /mod setup channels' options: the old /setup options without mod_role (who is a mod
// is chosen with /admin mod-role) and post_rules (batch 198: the help menu is always current, a posted copy isn't).
func setupChannelOptions() []*discordgo.ApplicationCommandOption {
	var out []*discordgo.ApplicationCommandOption
	for _, o := range setupCommand.Options {
		if o.Name != "mod_role" && o.Name != "head_mod_role" && o.Name != "post_rules" {
			out = append(out, o)
		}
	}
	return out
}

// /mod setup's subcommands.
const (
	setupSubChannels = "channels"
	setupSubCreate   = "create-channels"
	setupSubOff      = "turn-off"
	setupOldCreate   = "create_channels" // its name before batch 198, and the old /setup option it still runs as
)

func init() {
	group := func(name, desc string, subs []*discordgo.ApplicationCommandOption) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionSubCommandGroup, Name: name, Description: desc,
			Options: subs}
	}
	setupSubs := []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: setupSubChannels,
			Description: "Set this server's channels, panel and boards", Options: setupChannelOptions()},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: setupSubCreate,
			Description: "Create #start-here, #battles and #mod (preview first)"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: setupSubOff,
			Description: "Turn one of the bot's posts off: pick it from what is on"},
	}
	modCommand.Options = append(modCommand.Options,
		group("match", "Fix a score, cancel a match, or enter one the server missed", matchCommand.Options),
		group("restore", "Friend-code restore requests (a player's new save)", restoreCommand.Options),
		group("tournament", "Run this server's tournament", tournamentAdminCommand.Options),
		// Batch 54 (owner: "Mods should be able to do just about anything related to the discord bot"): were /admin's.
		group("setup", "This server's bot channels and settings", setupSubs),
		group(modGroupBot, "Bot stats, regulars, error texts, move a player's games", botSubcommands()),
	)
}

// unwrapModGroup: for "/mod <group> <sub> ..." the data the old command had; ok = it was a group.
func unwrapModGroup(d discordgo.ApplicationCommandInteractionData) (discordgo.ApplicationCommandInteractionData, bool) {
	if d.Name != "mod" || len(d.Options) != 1 || d.Options[0].Type != discordgo.ApplicationCommandOptionSubCommandGroup {
		return d, false
	}
	g := d.Options[0]
	old, ok := modGroupOld[g.Name]
	if !ok {
		return d, false
	}
	nd := d
	nd.Name = old
	nd.Options = g.Options
	if g.Name == "setup" { // the old /setup had options, not subcommands
		nd.Options = nil
		if len(g.Options) == 1 {
			switch sub := g.Options[0]; sub.Name {
			case setupSubChannels:
				nd.Options = sub.Options
			case setupSubCreate, setupOldCreate:
				nd.Options = []*discordgo.ApplicationCommandInteractionDataOption{{Name: setupOldCreate, Type: discordgo.ApplicationCommandOptionBoolean, Value: true}}
			case setupSubOff:
				nd.Options = []*discordgo.ApplicationCommandInteractionDataOption{{Name: setupSubOff, Type: discordgo.ApplicationCommandOptionBoolean, Value: true}}
			}
		}
	}
	return nd, true
}

// unwrapInteraction rewrites a /mod group command or autocomplete in place (onInteraction calls it first).
func unwrapInteraction(i *discordgo.InteractionCreate) {
	if i.Type != discordgo.InteractionApplicationCommand && i.Type != discordgo.InteractionApplicationCommandAutocomplete {
		return
	}
	if nd, ok := unwrapAdmin(i.ApplicationCommandData()); ok { // batch 43: admin43.go (batch 54: export, mod-role)
		i.Data = nd
		return
	}
	if nd, ok := unwrapModGroup(i.ApplicationCommandData()); ok {
		i.Data = nd
	}
}

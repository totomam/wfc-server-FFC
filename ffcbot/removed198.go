package main

import "github.com/bwmarrin/discordgo"

// The /mod commands that only did what a button does are gone since batch 198 (owner: yes). A Discord client can still show one
// for a while: it opens the entry of Mod tools that has the button.
var removedModCommands = map[string]string{ // "group sub" or "sub" -> entry (features_guide.go), or the tool behind it
	"player pairs": "pairs", "rating remove-pair": "pairs", "rating not-same-person": "pairs", "player board": "board",
	"bot stats": "activity", "stats": "activity", "bot transfer": "account", "transfer": "account", "unlink-player": "account",
	"restore resolve": "restore", "restore dismiss": "restore",
}

// modCommandPath: "group sub" or "sub" of a /mod command ("" = another command).
func modCommandPath(d discordgo.ApplicationCommandInteractionData) string {
	if d.Name != modCommand.Name || len(d.Options) != 1 {
		return ""
	}
	o := d.Options[0]
	if o.Type == discordgo.ApplicationCommandOptionSubCommandGroup && len(o.Options) == 1 {
		return o.Name + " " + o.Options[0].Name
	}
	return o.Name
}

// removedMod answers a removed /mod command; false = it is none.
func (b *Bot) removedMod(i *discordgo.InteractionCreate, g *GuildConfig) bool {
	if i.Type != discordgo.InteractionApplicationCommand && i.Type != discordgo.InteractionApplicationCommandAutocomplete {
		return false
	}
	entry, ok := removedModCommands[modCommandPath(i.ApplicationCommandData())]
	switch {
	case !ok:
		return false
	case i.Type == discordgo.InteractionApplicationCommandAutocomplete:
		b.respondChoices(i, nil)
	case !CanModerate(g, i.Member):
		b.replyEphemeral(i, onlyModsText(g))
	case entry == "activity":
		b.openModTool(i, g, entry)
	default:
		b.openModMenu(i, g, entry)
	}
	return true
}

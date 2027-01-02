package main

import (
	"context"
	"log"
	"slices"

	"github.com/bwmarrin/discordgo"
)

// /admin (batch 43; batch 54). Batch 54 (owner 2026-12-17: "Mods should be able to do just about anything related to
// the discord bot"; "There are no owner and head mods, just mods"): the bot tools moved to /mod (zmod_groups.go):
//
//	/mod bot regulars | error-edit | error-list (stats and transfer: buttons since batch 198, removed198.go)
//	/mod setup channels | create_channels
//
// Two things stay with the owner and the main server's Administrators under /admin:
//
//	/admin export     the full data dump (everyone's ratings and matches)
//	/admin mod-role   who is a mod (the old setup channels mod_role option)
//
// Batch 198 (owner: yes): every server's Administrators choose the mod role of their own server (canSetModRole); export
// stays with the main server's.
//
// Discord shows /admin only to members with Administrator (DefaultMemberPermissions); that is only what Discord
// SHOWS, so the bot checks again (isOwnerAdmin): Administrator in the main server, or that server's owner. The main
// server is the legacy "main" guild of the config (config.go pickMain; with none flagged, the first configured
// guild). The /admin interaction is checked before anything reads it (adminGate), and the handlers check again
// (requireOwnerAdmin for export; cmdSetup refuses a mod_role change), so an old /mod registration can't reach them.
//
// The handlers are the old ones: unwrapAdmin turns "/admin export" into "/mod export" and "/admin mod-role" into the
// old /setup with mod_role, the same way zmod_groups.go unwraps the /mod groups. An old /admin path of a moved tool
// (an old registration) answers where it is now (adminMovedText).

var permAdminOnly int64 = discordgo.PermissionAdministrator

var adminCommand = &discordgo.ApplicationCommand{
	Name: "admin", Description: "Who is a mod, and the full data export", DefaultMemberPermissions: &permAdminOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "export", Description: "Download all ratings and matches as CSV files"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: adminSubModRole, Description: "Who is a mod here: show, add or remove a mod role",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionRole, Name: "add", Description: "One more role whose members are mods"},
				{Type: discordgo.ApplicationCommandOptionRole, Name: "remove", Description: "A role whose members are no longer mods"},
			}},
	},
}

// adminSubModRole: /admin mod-role (batch 54).
const adminSubModRole = "mod-role"

// adminSubs: the /admin subcommands that run as "/mod <sub>".
var adminSubs = map[string]bool{"export": true}

// adminMovedSubs (batch 54): the old /admin subcommands now under /mod bot.
var adminMovedSubs = map[string]bool{"stats": true, "transfer": true, "regulars": true, "error-edit": true, "error-list": true}

// OwnerAdminText: the refusal for /admin export (isOwnerAdmin).
const OwnerAdminText = "Only " + DefaultOwnerContactName + " and Administrators of the main FFC server can use `/admin export`."

// ModRoleOwnerText: the refusal of a mod-role change (canSetModRole).
const ModRoleOwnerText = "Only an Administrator of this server can choose its mod role."

// EveryoneModText: @everyone picked as the mod role.
const EveryoneModText = "Pick a role that only your mods have. Mods can decide scores in every FFC server."

// BotRoleModText: one of the bot's own roles picked as the mod role.
const BotRoleModText = "The bot gives that role to players, so they would all be mods. Pick a role that only your mods have."

// ManagedModText: a role that Discord or another app gives, like Server Booster, picked as the mod role.
const ManagedModText = "Discord or another app gives that role by itself, for example for boosting. Pick a role that only your mods have."

// managedRole: Discord says that role, picked in this command, is given by an integration or for boosting.
func managedRole(i *discordgo.InteractionCreate, role string) bool {
	if i.Type != discordgo.InteractionApplicationCommand {
		return false
	}
	r := i.ApplicationCommandData().Resolved
	return r != nil && r.Roles[role] != nil && r.Roles[role].Managed
}

// isBotRole: the bot gives role to players of server guild (levels, linked, Ranked, Casual, pings, news, tournament, champion,
// rating roles).
func (b *Bot) isBotRole(ctx context.Context, guild, role string) bool {
	if b.store == nil || role == "" {
		return false
	}
	ids := append(b.givenRoles(ctx, guild), b.guildSettings(guild).ChampionRole)
	for _, key := range []string{"lfb_role:", "news_role:", "tournament_role:"} {
		id, _ := b.store.Meta(ctx, key+guild)
		ids = append(ids, id)
	}
	tiers, _ := b.store.TierRoles(ctx, guild)
	for _, id := range tiers {
		ids = append(ids, id)
	}
	return slices.Contains(ids, role)
}

// canSetModRole: member may choose the mod role of g: an Administrator there, or who may use /admin export.
func (b *Bot) canSetModRole(g *GuildConfig, member *discordgo.Member) bool {
	return g != nil && member != nil && member.Permissions&discordgo.PermissionAdministrator != 0 || b.isOwnerAdmin(g, member)
}

// adminMovedText (batch 54): the answer to an old /admin path of a tool that moved to /mod ("" = not moved).
func adminMovedText(d discordgo.ApplicationCommandInteractionData) string {
	if d.Name != adminCommand.Name || len(d.Options) != 1 {
		return ""
	}
	o := d.Options[0]
	switch {
	case o.Type == discordgo.ApplicationCommandOptionSubCommand && adminMovedSubs[o.Name]:
		if removedModCommands["bot "+o.Name] != "" { // a button since batch 198
			return "This is in **Mod tools** now, under `/help`."
		}
		return "This moved to `/mod bot " + o.Name + "`."
	case o.Type == discordgo.ApplicationCommandOptionSubCommandGroup && o.Name == "setup":
		sub := setupSubChannels
		if len(o.Options) == 1 && (o.Options[0].Name == setupSubCreate || o.Options[0].Name == setupOldCreate) {
			sub = setupSubCreate
		}
		text := "This moved to `/mod setup " + sub + "`."
		if sub == setupSubChannels {
			text += " The mod role: `/admin mod-role`."
		}
		return text
	}
	return ""
}

// requireBotMod (batch 54): true when the member is a mod (CanModerate) of server g; otherwise answers privately.
func (b *Bot) requireBotMod(i *discordgo.InteractionCreate, g *GuildConfig) bool {
	if CanModerate(g, i.Member) {
		return true
	}
	b.replyEphemeral(i, onlyModsText(g))
	return false
}

// adminHome: the server whose Administrators may use /admin: the legacy main server, else the first configured one.
func (b *Bot) adminHome() *GuildConfig {
	if m := b.legacyMain(); m != nil {
		return m
	}
	if gs := b.guildList(); len(gs) > 0 {
		return &gs[0]
	}
	return nil
}

// isOwnerAdmin: member (acting in server g) has Administrator in the main server or owns it. Unknown = no.
func (b *Bot) isOwnerAdmin(g *GuildConfig, member *discordgo.Member) bool {
	if g == nil || member == nil || member.User == nil || member.User.ID == "" {
		return false
	}
	home := b.adminHome()
	if home == nil {
		return false
	}
	if g.GuildID == home.GuildID && member.Permissions&discordgo.PermissionAdministrator != 0 {
		return true
	}
	if b.s == nil || b.s.State == nil {
		return false
	}
	if hg, err := b.s.State.Guild(home.GuildID); err == nil && hg != nil && hg.OwnerID != "" && hg.OwnerID == member.User.ID {
		return true
	}
	if g.GuildID == home.GuildID {
		return false // the interaction's own permissions said no
	}
	return b.adminIn(home.GuildID, member.User.ID)
}

// adminIn: user holds a role with Administrator in guild (read from Discord; any failure = no).
func (b *Bot) adminIn(guild, user string) bool {
	m, err := b.s.GuildMember(guild, user)
	if err != nil || m == nil {
		return false
	}
	var roles []*discordgo.Role
	if hg, err := b.s.State.Guild(guild); err == nil && hg != nil && len(hg.Roles) > 0 {
		roles = hg.Roles
	} else if rs, err := b.s.GuildRoles(guild); err == nil {
		roles = rs
	}
	has := map[string]bool{}
	for _, r := range m.Roles {
		has[r] = true
	}
	for _, r := range roles {
		if r != nil && (has[r.ID] || r.ID == guild) && r.Permissions&discordgo.PermissionAdministrator != 0 {
			return true // r.ID == guild: @everyone
		}
	}
	return false
}

// ownerLog: an /admin action (export) for the journal only (batch 43, owner: "Leave server stuff here between you
// and me"). Batch 54: the tools that moved to /mod (transfer, error-edit, setup) are mod actions again and go to the
// mod log. The dashboard still refreshes, as after a mod-log line.
func (b *Bot) ownerLog(text string) {
	log.Printf("owner action: %s", text)
	b.pokeDashboard()
}

// requireOwnerAdmin: true when the member may use /admin export; otherwise answers OwnerAdminText privately.
func (b *Bot) requireOwnerAdmin(i *discordgo.InteractionCreate, g *GuildConfig) bool {
	if b.isOwnerAdmin(g, i.Member) {
		return true
	}
	b.replyEphemeral(i, OwnerAdminText)
	return false
}

// adminGate (onInteraction, before the unwrap): an /admin command or autocomplete from someone who may not use it is
// answered here (refusal, or no choices); true = handled.
func (b *Bot) adminGate(i *discordgo.InteractionCreate, g *GuildConfig) bool {
	if i.Type != discordgo.InteractionApplicationCommand && i.Type != discordgo.InteractionApplicationCommandAutocomplete {
		return false
	}
	if i.ApplicationCommandData().Name != adminCommand.Name {
		return false
	}
	if moved := adminMovedText(i.ApplicationCommandData()); moved != "" { // batch 54: an old registration
		if i.Type == discordgo.InteractionApplicationCommandAutocomplete {
			b.respondChoices(i, nil)
		} else {
			b.replyEphemeral(i, moved)
		}
		return true
	}
	may, refusal := b.isOwnerAdmin, OwnerAdminText
	if d := i.ApplicationCommandData(); len(d.Options) == 1 && d.Options[0].Name == adminSubModRole {
		may, refusal = b.canSetModRole, ModRoleOwnerText
	}
	if may(g, i.Member) {
		return false
	}
	log.Printf("/admin refused for %s in %s", i.Member.User.ID, i.GuildID)
	if i.Type == discordgo.InteractionApplicationCommandAutocomplete {
		b.respondChoices(i, nil)
	} else {
		b.replyEphemeral(i, refusal)
	}
	return true
}

// unwrapAdmin: for "/admin ..." the data the old command had (ok = it was /admin): "/mod export", or the old /setup
// with only mod_role for "/admin mod-role".
func unwrapAdmin(d discordgo.ApplicationCommandInteractionData) (discordgo.ApplicationCommandInteractionData, bool) {
	if d.Name != adminCommand.Name || len(d.Options) != 1 {
		return d, false
	}
	switch o := d.Options[0]; {
	case o.Type == discordgo.ApplicationCommandOptionSubCommand && o.Name == adminSubModRole:
		nd := d
		nd.Name = "setup"
		nd.Options = nil
		for _, x := range o.Options {
			if name := map[string]string{"add": "mod_role", "role": "mod_role", "remove": modRoleRemove}[x.Name]; name != "" { // "role": before batch 199
				nd.Options = append(nd.Options, &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionRole, Value: x.Value})
			}
		}
		if len(nd.Options) == 0 {
			nd.Name = adminSubModRole
		}
		return nd, true
	case o.Type == discordgo.ApplicationCommandOptionSubCommand && adminSubs[o.Name]:
		nd := d
		nd.Name = "mod"
		return nd, true
	}
	return d, false
}

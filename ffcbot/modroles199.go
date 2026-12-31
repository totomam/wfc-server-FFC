package main

import (
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Batch 199: a server can have several mod roles. Config: mod_role and mod_roles (more of them); /admin mod-role add: and remove:
// (every Administrator of the server). Once changed there, the whole list is in guild_settings.mod_roles and wins over the file;
// mod_role keeps the first one, for an older version of the bot.

const schema199 = `ALTER TABLE guild_settings ADD COLUMN IF NOT EXISTS mod_roles text NOT NULL DEFAULT '';
`

// maxModRoles: how many mod roles a server can have.
const maxModRoles = 10

// OnlyModRoleText: the refusal to take away the last mod role.
const OnlyModRoleText = "That's the only mod role. Add another one first."

// AllModRoles: g's mod roles, each once.
func (g *GuildConfig) AllModRoles() []string {
	var out []string
	for _, r := range append([]string{g.ModRole}, g.ModRoles...) {
		if r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// setModRoles makes roles g's mod roles.
func (g *GuildConfig) setModRoles(roles []string) {
	g.ModRole, g.ModRoles = "", nil
	if len(roles) > 0 {
		g.ModRole, g.ModRoles = roles[0], slices.Clone(roles[1:])
	}
}

// changedModRoles: g's mod roles with add in and remove out; no = why not.
func changedModRoles(g *GuildConfig, add, remove string) (roles []string, no string) {
	roles = g.AllModRoles()
	if add != "" && !slices.Contains(roles, add) {
		if roles = append(roles, add); len(roles) > maxModRoles {
			return nil, "This server has 10 mod roles already. Remove one first."
		}
	}
	if remove != "" {
		if !slices.Contains(roles, remove) {
			return nil, "<@&" + remove + "> isn't a mod role."
		}
		if roles = slices.DeleteFunc(roles, func(r string) bool { return r == remove }); len(roles) == 0 {
			return nil, OnlyModRoleText
		}
	}
	return roles, ""
}

// roleMentions: "<@&1>, <@&2> or <@&3>".
func roleMentions(roles []string, last string) string {
	var out []string
	for _, r := range roles {
		out = append(out, "<@&"+r+">")
	}
	if n := len(out); n > 1 {
		return strings.Join(out[:n-1], ", ") + " " + last + " " + out[n-1]
	}
	return strings.Join(out, "")
}

// ModRolesText: /admin mod-role without a pick.
func ModRolesText(g *GuildConfig) string {
	roles := g.AllModRoles()
	if len(roles) == 0 {
		return "This server has no mod role yet, so only its Administrators are mods. Add one: `/admin mod-role add:`."
	}
	return "Mods here: " + roleMentions(roles, "and") + ", and Administrators.\nChange it with `/admin mod-role add:` or `remove:`."
}

// optRoleNamed: the role picked as option name ("" = none).
func optRoleNamed(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) string {
	for _, o := range opts {
		if o != nil && o.Name == name {
			return optID(o)
		}
	}
	return ""
}

// modRoleRemove: the setup option "/admin mod-role remove:" runs as.
const modRoleRemove = "mod_role_remove"

// savedGuild: g as saved: an interaction's copy leaves out deleted mod roles.
func (b *Bot) savedGuild(g *GuildConfig) *GuildConfig {
	if cg := b.guild(g.GuildID); cg != nil {
		return cg
	}
	return g
}

// withMoreModRoles: a new channel's overwrites with the other mod roles in a mod channel.
func withMoreModRoles(out []*discordgo.PermissionOverwrite, mod bool, roles []string) []*discordgo.PermissionOverwrite {
	for _, r := range roles {
		if mod {
			out = append(out, &discordgo.PermissionOverwrite{ID: r, Type: discordgo.PermissionOverwriteTypeRole, Allow: modAllow})
		}
	}
	return out
}

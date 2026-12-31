package main

import (
	"context"
	"log"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// What is wrong with a server's setup right now, for the answers of /mod setup and /admin mod-role: a deleted channel, one
// the bot can't post in, a mod channel that everybody can read or the mods can't, roles the bot can't give.

// serverView: a server's channels and roles as they are, and the bot's own roles.
type serverView struct {
	guildID, botID string
	channels       []*discordgo.Channel
	roles          map[string]*discordgo.Role
	botRoles       []string
}

// viewServer reads the server; nil when Discord doesn't answer (then nothing is said and no setting counts as deleted).
func (b *Bot) viewServer(guildID, botID string) *serverView {
	chs, err := b.s.GuildChannels(guildID)
	if err != nil || len(chs) == 0 {
		return nil
	}
	roles, err := b.s.GuildRoles(guildID)
	if err != nil {
		return nil
	}
	mem, err := b.s.GuildMember(guildID, botID)
	if err != nil {
		log.Printf("setup check %s: %v", guildID, err)
		return nil
	}
	v := &serverView{guildID: guildID, botID: botID, channels: chs, roles: map[string]*discordgo.Role{}, botRoles: mem.Roles}
	for _, r := range roles {
		v.roles[r.ID] = r
	}
	return v
}

func (v *serverView) channel(id string) *discordgo.Channel {
	for _, c := range v.channels {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// serverPerms: the server permissions of @everyone plus roles.
func (v *serverView) serverPerms(roles ...string) int64 {
	var p int64
	for _, id := range append([]string{v.guildID}, roles...) {
		if r := v.roles[id]; r != nil {
			p |= r.Permissions
		}
	}
	return effectivePerms(p)
}

// perms: what a member with roles can do in c (Discord's order: @everyone, the roles together, then the member itself).
func (v *serverView) perms(c *discordgo.Channel, userID string, roles ...string) int64 {
	p := v.serverPerms(roles...)
	if p == ^int64(0) { // Administrator
		return p
	}
	var allow, deny, mine, notMine int64
	for _, o := range c.PermissionOverwrites {
		switch {
		case o.Type == discordgo.PermissionOverwriteTypeRole && o.ID == v.guildID:
			p = p&^o.Deny | o.Allow
		case o.Type == discordgo.PermissionOverwriteTypeRole && slices.Contains(roles, o.ID):
			allow, deny = allow|o.Allow, deny|o.Deny
		case o.Type == discordgo.PermissionOverwriteTypeMember && userID != "" && o.ID == userID:
			mine, notMine = o.Allow, o.Deny
		}
	}
	p = p&^deny | allow
	return p&^notMine | mine
}

// postPerms: what the bot needs to post in a channel (Discord's names there).
var postPerms = []struct {
	Bit  int64
	Name string
}{
	{discordgo.PermissionViewChannel, "View Channel"},
	{discordgo.PermissionSendMessages, "Send Messages"},
	{discordgo.PermissionEmbedLinks, "Embed Links"},
}

// setupKeys: the settings that are a channel the bot posts in, in the order they are named.
func setupKeys() []string {
	var out []string
	for _, s := range createSlots {
		out = append(out, s.Key)
	}
	return append(out, "status_channel", "leaderboard_live")
}

func setupLabel(key string) string {
	switch key {
	case "status_channel":
		return "server status message"
	case "leaderboard_live":
		return "live leaderboard"
	}
	return slotByKey(key).Label
}

// withoutDeleted: cur (setting -> channel id) without the channels that aren't in the server any more; gone names those
// settings.
func (v *serverView) withoutDeleted(cur map[string]string) (left map[string]string, gone []string) {
	left = map[string]string{}
	for k, id := range cur {
		left[k] = id
	}
	for _, k := range setupKeys() {
		if id := cur[k]; id != "" && v.channel(id) == nil {
			left[k] = ""
			gone = append(gone, k)
		}
	}
	return left, gone
}

// channelNotes: the notes about the channels in cur ("" = all is well), one per line.
func (v *serverView) channelNotes(cur map[string]string, modRole string) []string {
	var out []string
	left, gone := v.withoutDeleted(cur)
	if len(gone) > 0 {
		var names []string
		for _, k := range gone {
			names = append(names, setupLabel(k))
		}
		out = append(out, "deleted channel: "+strings.Join(names, ", ")+". Set it again with `/mod setup channels`, or run `/mod setup create_channels`.")
	}
	seen := map[string]bool{"": true}
	for _, k := range setupKeys() {
		id := left[k]
		if seen[id] {
			continue
		}
		seen[id] = true
		have := v.perms(v.channel(id), v.botID, v.botRoles...)
		var missing []string
		for _, p := range postPerms {
			if have&p.Bit == 0 {
				missing = append(missing, p.Name)
			}
		}
		if len(missing) > 0 {
			out = append(out, "I can't post in <#"+id+">: give me **"+strings.Join(missing, "**, **")+"** there.")
		}
	}
	seen = map[string]bool{"": true}
	for _, s := range createSlots {
		id := left[s.Key]
		if !s.Mod || seen[id] {
			continue
		}
		seen[id] = true
		c := v.channel(id)
		if v.perms(c, "")&discordgo.PermissionViewChannel != 0 { // batch 168
			out = append(out, "<#"+id+"> looks readable for everyone. Mod posts name players and accounts, so hide it from @\u200beveryone.")
		} else if modRole != "" && v.roles[modRole] != nil && v.perms(c, "", modRole)&discordgo.PermissionViewChannel == 0 {
			out = append(out, "<@&"+modRole+"> can't see <#"+id+">: give that role **View Channel** there.")
		}
	}
	return out
}

// roleNote: why the bot can't give its roles ("" = it can, or it has none here). ours: the roles it gives.
func (v *serverView) roleNote(ours []string) string {
	const how = " (Server Settings > Roles)."
	if v.serverPerms(v.botRoles...)&discordgo.PermissionManageRoles == 0 {
		return "I can't give roles: give me **Manage Roles**" + how
	}
	top := 0
	for _, id := range v.botRoles {
		if r := v.roles[id]; r != nil && r.Position > top {
			top = r.Position
		}
	}
	for _, id := range ours {
		if r := v.roles[id]; r != nil && r.Position > top {
			return "I can't give <@&" + id + ">: move my own role above it" + how
		}
	}
	return ""
}

// givenRoles: the level, linked, Ranked and Casual roles of server guildID, as saved.
func (b *Bot) givenRoles(ctx context.Context, guildID string) []string {
	var out []string
	if ids, err := b.store.RankRoles(ctx, guildID); err == nil {
		for rank := 1; rank <= MaxRank; rank++ {
			out = append(out, ids[rank])
		}
	}
	for _, key := range []string{metaLinkedRole, rankedRoleKey, casualRoleKey} {
		id, _ := b.store.Meta(ctx, key+guildID)
		out = append(out, id)
	}
	return slices.DeleteFunc(out, func(id string) bool { return id == "" })
}

// setupNotes: everything setup_check.go finds in server g, as lines for a setup answer.
func (b *Bot) setupNotes(g *GuildConfig) string {
	if b.store == nil {
		return ""
	}
	v := b.viewServer(g.GuildID, b.botUserID(nil))
	if v == nil {
		return ""
	}
	ctx, cancel := b.ctx()
	defer cancel()
	notes := v.channelNotes(b.createState(ctx, g), g.ModRole)
	if n := v.roleNote(b.givenRoles(ctx, g.GuildID)); n != "" {
		notes = append(notes, n)
	}
	out := ""
	for _, n := range notes {
		out += "\n" + iconPrefix("ui_warn") + "Note: " + n
	}
	return out
}

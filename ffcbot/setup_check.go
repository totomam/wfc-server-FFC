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

// channelPerms: what the bot needs in a channel (Discord's names there). keys: only for these settings (nil = every channel it
// posts in).
var channelPerms = []struct {
	Bit  int64
	Name string
	Keys []string
}{
	{discordgo.PermissionViewChannel, "View Channel", nil},
	{discordgo.PermissionSendMessages, "Send Messages", nil},
	{discordgo.PermissionEmbedLinks, "Embed Links", nil},
	{discordgo.PermissionCreatePrivateThreads, "Create Private Threads", []string{"tournament_channel"}},
	{discordgo.PermissionSendMessagesInThreads, "Send Messages in Threads", []string{"tournament_channel"}},
}

// setupKeys: the settings that are a channel, in the order they are named.
func setupKeys() []string {
	var out []string
	for _, s := range createSlots {
		out = append(out, s.Key)
	}
	return append(out, "status_channel", "leaderboard_live", nameKey)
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

// nameKey: the channel whose name shows how many are online (the bot doesn't post there).
const nameKey = "status_channel_name"

// lostNotes: the notes about channels in cur that are gone, or where the bot can't do its work.
func (v *serverView) lostNotes(cur map[string]string, lost []string) []string {
	var out []string
	left, gone := v.withoutDeleted(cur)
	for _, k := range lost {
		if cur[k] == "" {
			gone = append(gone, k)
		}
	}
	var made, extra []string // create_channels makes the first ones again
	for _, k := range gone {
		if slotByKey(k).Key != "" {
			made = append(made, setupLabel(k))
		} else {
			extra = append(extra, setupLabel(k))
		}
	}
	if len(made) > 0 {
		out = append(out, "deleted channel: "+strings.Join(made, ", ")+". Set it again with `/mod setup channels`, or run `/mod setup create-channels`.")
	}
	if len(extra) > 0 {
		out = append(out, "deleted channel: "+strings.Join(extra, ", ")+". Set it again with `/mod setup channels`, or turn it off with `/mod setup turn-off`.")
	}
	seen := map[string]bool{"": true}
	for _, k := range setupKeys() {
		id := left[k]
		if seen[id] || k == nameKey {
			continue
		}
		seen[id] = true
		have := v.perms(v.channel(id), v.botID, v.botRoles...)
		var missing []string
		post := true
		for _, p := range channelPerms {
			if have&p.Bit != 0 || p.Keys != nil && !slices.ContainsFunc(p.Keys, func(k string) bool { return left[k] == id }) {
				continue
			}
			missing = append(missing, p.Name)
			post = post && p.Keys != nil
		}
		what := "post"
		if post {
			what = "open set threads"
		}
		if len(missing) > 0 {
			out = append(out, "I can't "+what+" in <#"+id+">: give me **"+strings.Join(missing, "**, **")+"** there.")
		}
	}
	if id := left[nameKey]; id != "" {
		if p := int64(discordgo.PermissionViewChannel | discordgo.PermissionManageChannels); v.perms(v.channel(id), v.botID, v.botRoles...)&p != p {
			out = append(out, "I can't put the online count in <#"+id+">'s name: give me **View Channel** and **Manage Channels** there.")
		}
	}
	return out
}

// channelNotes: the notes about the mod role and the channels in cur (none = all is well), one per line. pings: the server
// uses battle pings. lost: the settings whose channel the bot has forgotten because it was gone (lost198.go).
func (v *serverView) channelNotes(cur map[string]string, modRoles []string, pings bool, lost ...string) []string {
	var out []string
	there := slices.DeleteFunc(slices.Clone(modRoles), func(r string) bool { return v.roles[r] == nil })
	if len(modRoles) > 0 && len(there) == 0 {
		out = append(out, "the mod role was deleted, so only Administrators are mods here. Set a new one with `/admin mod-role`.")
	}
	for _, r := range there {
		if v.serverPerms(r)&discordgo.PermissionManageMessages == 0 {
			out = append(out, "<@&"+r+"> may not see `/mod`: give that role **Manage Messages** (Server Settings > Roles).")
		}
	}
	out = append(out, v.lostNotes(cur, lost)...)
	left, _ := v.withoutDeleted(cur)
	if id := left["lfb_channel"]; pings && id != "" && v.perms(v.channel(id), v.botID, v.botRoles...)&discordgo.PermissionMentionEveryone == 0 {
		out = append(out, "battle pings don't work yet: give me **Mention @everyone, @here, and All Roles** in <#"+id+">.")
	}
	if left["tournament_channel"] != "" && v.serverPerms(v.botRoles...)&discordgo.PermissionManageEvents == 0 {
		out = append(out, "I can't make Discord events for tournaments: give me **Manage Events** (Server Settings > Roles).")
	}
	seen := map[string]bool{"": true}
	for _, s := range createSlots {
		id := left[s.Key]
		if !s.Mod || seen[id] {
			continue
		}
		seen[id] = true
		c := v.channel(id)
		if v.perms(c, "")&discordgo.PermissionViewChannel != 0 { // batch 168
			out = append(out, "<#"+id+"> looks readable for everyone. Mod posts name players and accounts, so hide it from @\u200beveryone.")
		} else {
			for _, r := range there {
				if v.perms(c, "", r)&discordgo.PermissionViewChannel == 0 {
					out = append(out, "<@&"+r+"> can't see <#"+id+">: give that role **View Channel** there.")
				}
			}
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

// givenRoles: the level, linked, Ranked, Casual and 日本語 roles of server guildID, as saved.
func (b *Bot) givenRoles(ctx context.Context, guildID string) []string {
	var out []string
	if ids, err := b.store.RankRoles(ctx, guildID); err == nil {
		for rank := 1; rank <= MaxRank; rank++ {
			out = append(out, ids[rank])
		}
	}
	for _, key := range []string{metaLinkedRole, rankedRoleKey, casualRoleKey, jaRoleKey} {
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
	ctx, cancel := b.ctx()
	defer cancel()
	return b.setupNotesOf(ctx, g, b.viewServer(g.GuildID, b.botUserID(nil)), b.createState(ctx, g))
}

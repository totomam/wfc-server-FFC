package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Status additions (batch 17b, owner):
//   - The status embed (status.go) gets "Looking to battle: N" (the looking-for-battle board's entries, lfb.go).
//   - `/setup status_channel_name:#x` (Manage Server, any approved server): a voice or text channel renamed to
//     "N online" (Discord shows a text channel as "n-online"). Discord allows 2 renames of a channel per 10
//     minutes, so the bot renames at most once per StatusRenameEvery, and only when the number changed; nothing
//     while the game server doesn't answer (the old name stays).
// Meta keys: status_name_channel:<guild>, status_name_last:<guild> (the name last set), status_name_at:<guild> (unix
// time of the last attempt).

// StatusRenameEvery: the least time between two renames of the status channel.
const StatusRenameEvery = 10 * time.Minute

// StatusChannelName: the channel name for n players online.
func StatusChannelName(n int) string { return fmt.Sprintf("%d online", n) }

var statusNameOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionChannel, Name: "status_channel_name",
	Description:  "A channel renamed to \"N online\" (at most every 10 minutes)",
	ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildVoice, discordgo.ChannelTypeGuildText}}

// statusEmbed17b adds "Looking to battle: N" to the status embed (not when the game server isn't answering).
func (b *Bot) statusEmbed17b(e *discordgo.MessageEmbed) *discordgo.MessageEmbed {
	if b.store == nil || len(e.Fields) == 0 {
		return e
	}
	ctx, cancel := b.ctx()
	defer cancel()
	es, err := b.store.LFBEntries(ctx, b.now())
	if err != nil {
		return e
	}
	e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "Looking for a battle", Value: strconv.Itoa(len(es)), Inline: true})
	return e
}

// statusRename renames every configured status channel when the count changed and the last attempt is at least
// StatusRenameEvery old.
func (b *Bot) statusRename(n int, ok bool) {
	if b.store == nil || !ok {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	for _, g := range b.guildList() {
		b.statusRenameIn(ctx, g.GuildID, n)
	}
}

func (b *Bot) statusRenameIn(ctx context.Context, guildID string, n int) {
	ch, _ := b.store.Meta(ctx, "status_name_channel:"+guildID)
	if ch == "" {
		return
	}
	name := StatusChannelName(n)
	if last, _ := b.store.Meta(ctx, "status_name_last:"+guildID); last == name {
		return
	}
	if at, _ := b.store.Meta(ctx, "status_name_at:"+guildID); at != "" {
		if t, err := strconv.ParseInt(at, 10, 64); err == nil && b.now().Sub(time.Unix(t, 0)) < StatusRenameEvery {
			return
		}
	}
	// The attempt counts against Discord's limit whatever the answer, so its time is kept first.
	_ = b.store.SetMeta(ctx, "status_name_at:"+guildID, strconv.FormatInt(b.now().Unix(), 10))
	if _, err := b.s.ChannelEdit(ch, &discordgo.ChannelEdit{Name: name}); err != nil {
		log.Printf("status channel name in %s: %v", guildID, err)
		b.forgetGoneChannel(ctx, "status_name_channel:"+guildID, err)
		return
	}
	_ = b.store.SetMeta(ctx, "status_name_last:"+guildID, name)
}

// boardSetupLine and countSetupLine: the setup summary's lines about the Looking for a battle board and the online count.
func (b *Bot) boardSetupLine(g *GuildConfig) string {
	ctx, cancel := b.ctx()
	defer cancel()
	if ch, _ := b.store.Meta(ctx, "lfb_channel:"+g.GuildID); ch != "" {
		return "\nLooking for a battle board: <#" + ch + ">"
	}
	return "\nLooking for a battle board: not set"
}

func (b *Bot) countSetupLine(g *GuildConfig) string {
	ctx, cancel := b.ctx()
	defer cancel()
	if ch, _ := b.store.Meta(ctx, "status_name_channel:"+g.GuildID); ch != "" {
		return "\nOnline count in a channel's name: <#" + ch + ">"
	}
	return ""
}

// statusNameSetup (/setup status_channel_name): stores the channel; the next status poll names it (within a minute,
// or once StatusRenameEvery after the last rename). Returns the /setup reply line.
func (b *Bot) statusNameSetup(g *GuildConfig, ch string) string {
	if ch == "" {
		return "Online-count channel: pick a voice or text channel."
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if err := b.store.SetMeta(ctx, "status_name_channel:"+g.GuildID, ch); err != nil {
		return "Online-count channel: couldn't save that. Try again."
	}
	_ = b.store.SetMeta(ctx, "status_name_last:"+g.GuildID, "") // name the new channel at the next chance
	return "Online-count channel: <#" + ch + "> is renamed to \"N online\" at most every 10 minutes, when the number changes " +
		"(I need Manage Channels there)."
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Live status (batch 14, owner). Once a minute the bot asks the game server for counts (wwfc GET
// /api/ffc/bot/status: online, in battle, rooms, commit, db, uptime; an older server without that route: the
// public /api/ffc/online + /api/ffc/health, without rooms and uptime) and
//   - sets its presence to e.g. "5 online · 2 battling" (only when the text changes: gateway presence updates are
//     rate limited),
//   - keeps ONE status embed in the main server's status channel (/setup status_channel, main-server admins), edited
//     in place, and only when something shown changes (uptime is shown coarsely so it changes at most hourly). It
//     never posts a new message each minute: a new one only when there is none yet or the old one was deleted.
// The channel and message id are kept in the meta table (status_channel:<guild>, status_msg:<guild>): no schema
// change. Counts only; no names, ids or addresses.

const statusEvery = time.Minute

// ServerStatus is the game server's live counts.
type ServerStatus struct {
	Online      int    `json:"online"`
	Matchmaking int    `json:"matchmaking"`
	InBattle    int    `json:"in_battle"`
	Rooms       int    `json:"rooms"`
	Commit      string `json:"commit"`
	DB          bool   `json:"db"`
	UptimeS     int64  `json:"uptime_s"`
	Partial     bool   `json:"-"` // from the public routes: no rooms, no uptime
}

// Status: GET /api/ffc/bot/status; on a 404 (a server without it) the public counts and health instead.
func (a *ServerAPI) Status(ctx context.Context) (ServerStatus, error) {
	var st ServerStatus
	err := a.do(ctx, "GET", "/api/ffc/bot/status", nil, &st)
	var ae *APIError
	if err == nil || !errors.As(err, &ae) || ae.Status != http.StatusNotFound {
		return st, err
	}
	st = ServerStatus{Partial: true}
	if err := a.do(ctx, "GET", "/api/ffc/online", nil, &st); err != nil {
		return st, err
	}
	var h struct {
		DB     bool   `json:"db"`
		Commit string `json:"commit"`
	}
	if err := a.do(ctx, "GET", "/api/ffc/health", nil, &h); err != nil && !errors.As(err, &ae) {
		return st, err
	}
	st.DB, st.Commit = h.DB, h.Commit // a 503 health answer leaves db false
	return st, nil
}

// PresenceText: the bot's custom status.
func PresenceText(st ServerStatus, err error) string {
	if err != nil {
		return "Game server: no answer"
	}
	return fmt.Sprintf("%d online · %d battling", st.Online, st.InBattle)
}

// fmtUptime: coarse on purpose (hours, then days), so the embed changes at most once an hour.
func fmtUptime(s int64) string {
	h := s / 3600
	switch {
	case h < 1:
		return "under 1 h"
	case h < 48:
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d d %d h", h/24, h%24)
}

// StatusEmbed: the status channel's embed (without timestamp).
func StatusEmbed(st ServerStatus, err error) *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{Title: "FFC server status", Color: 0x2a7a3b,
		Footer: &discordgo.MessageEmbedFooter{Text: "Checked every minute · edited only when something changes"}}
	if err != nil {
		e.Color = 0xb3261e
		e.Description = "❌ The game server isn't answering right now."
		return e
	}
	health := "✅ OK"
	if !st.DB {
		health, e.Color = "⚠️ database not answering", 0xc77700
	}
	if !st.Partial {
		health += " · up " + fmtUptime(st.UptimeS)
	}
	version := "unknown"
	if len(st.Commit) >= 7 {
		version = st.Commit[:7]
	} else if st.Commit != "" {
		version = st.Commit
	}
	rooms := "—"
	if !st.Partial {
		rooms = fmt.Sprint(st.Rooms)
	}
	e.Fields = []*discordgo.MessageEmbedField{
		{Name: "Players online", Value: fmt.Sprint(st.Online), Inline: true},
		{Name: "In battle", Value: fmt.Sprint(st.InBattle), Inline: true},
		{Name: "Rooms", Value: rooms, Inline: true},
		{Name: "Server", Value: health, Inline: true},
		{Name: "Version", Value: "`" + version + "`", Inline: true},
	}
	return e
}

// kv is the meta table (Store; a map in tests).
type kv interface {
	Meta(ctx context.Context, key string) (string, error)
	SetMeta(ctx context.Context, key, value string) error
}

// statusState: what was last shown (in memory; a restart edits the embed once).
type statusState struct {
	mu       sync.Mutex
	presence string
	embed    string // JSON of the last embed sent
	meta     kv     // nil = b.store
}

func (b *Bot) statusKV() kv {
	if b.status.meta != nil {
		return b.status.meta
	}
	return b.store
}

// statusTick: one status round (statusEvery).
func (b *Bot) statusTick() {
	ctx, cancel := b.ctx()
	defer cancel()
	st, err := b.api.Status(ctx)
	if err != nil {
		log.Printf("status: %v", err)
	}
	b.status.mu.Lock()
	defer b.status.mu.Unlock()
	if p := PresenceText(st, err); p != b.status.presence {
		if uerr := b.s.UpdateCustomStatus(p); uerr != nil {
			log.Printf("presence: %v", uerr)
		} else {
			b.status.presence = p
		}
	}
	b.publishStatus(ctx, StatusEmbed(st, err))
}

// publishStatus edits the main server's status embed when it changed; posts it when there is none (or it was
// deleted). Caller holds b.status.mu.
func (b *Bot) publishStatus(ctx context.Context, e *discordgo.MessageEmbed) {
	var main *GuildConfig
	for _, g := range b.guildList() {
		if g.Main {
			g := g
			main = &g
		}
	}
	if main == nil {
		return
	}
	store := b.statusKV()
	ch, err := store.Meta(ctx, "status_channel:"+main.GuildID)
	if err != nil || ch == "" {
		return
	}
	msgID, _ := store.Meta(ctx, "status_msg:"+main.GuildID)
	raw, _ := json.Marshal(e)
	if msgID != "" && string(raw) == b.status.embed {
		return
	}
	e.Timestamp = b.now().UTC().Format(time.RFC3339)
	embeds := []*discordgo.MessageEmbed{e}
	empty := ""
	if msgID != "" {
		_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msgID, Channel: ch, Embeds: &embeds, Content: &empty, AllowedMentions: noMentions()})
		if err == nil {
			b.status.embed = string(raw)
			return
		}
		var re *discordgo.RESTError
		if !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusNotFound {
			log.Printf("status embed edit: %v", err) // retried next minute
			return
		}
		msgID = "" // deleted: post a new one
	}
	msg, err := b.s.ChannelMessageSendComplex(ch, &discordgo.MessageSend{Embeds: embeds, AllowedMentions: noMentions()})
	if err != nil {
		log.Printf("status embed post: %v", err)
		return
	}
	if err := store.SetMeta(ctx, "status_msg:"+main.GuildID, msg.ID); err != nil {
		log.Printf("status embed id: %v", err)
	}
	b.status.embed = string(raw)
}

var statusChannelOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionChannel, Name: "status_channel",
	Description: "Main server: the live server-status embed", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}

// setupStatusChannel (/setup status_channel, Manage Server already checked): main server only. Stores the channel,
// removes the old embed (best effort) and posts the new one right away. Returns a refusal text, "" when done.
func (b *Bot) setupStatusChannel(i *discordgo.InteractionCreate, g *GuildConfig, ch string) string {
	if !g.Main {
		return "The status embed is only for the main FFC server."
	}
	if ch == "" {
		return "Pick a text channel."
	}
	ctx, cancel := b.ctx()
	defer cancel()
	store := b.statusKV()
	b.status.mu.Lock()
	oldCh, _ := store.Meta(ctx, "status_channel:"+g.GuildID)
	oldMsg, _ := store.Meta(ctx, "status_msg:"+g.GuildID)
	err := store.SetMeta(ctx, "status_channel:"+g.GuildID, ch)
	if err == nil && oldCh != ch {
		err = store.SetMeta(ctx, "status_msg:"+g.GuildID, "")
		if oldMsg != "" && oldCh != "" {
			_ = b.s.ChannelMessageDelete(oldCh, oldMsg)
		}
	}
	b.status.embed = ""
	b.status.mu.Unlock()
	if err != nil {
		log.Printf("status channel: %v", err)
		return "Couldn't save that. Try again."
	}
	go b.statusTick()
	return ""
}

// statusSetupLine: the /setup reply line for the status channel (main server only).
func (b *Bot) statusSetupLine(g *GuildConfig) string {
	if !g.Main {
		return ""
	}
	ctx, cancel := b.ctx()
	defer cancel()
	ch, _ := b.statusKV().Meta(ctx, "status_channel:"+g.GuildID)
	if ch == "" {
		return "\nStatus embed: not set"
	}
	return "\nStatus embed: <#" + ch + ">"
}

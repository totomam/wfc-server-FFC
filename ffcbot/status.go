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
//   - keeps ONE status embed in each server's status channel (/setup status_channel, admins; batch 21: any approved
//     server, was the main server only), edited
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

// PresenceText: the bot's custom status. Batch 43: "Game server: offline" when it doesn't answer (players only ever
// see online or offline; the reason is in the journal).
func PresenceText(st ServerStatus, err error) string {
	if err != nil {
		return "Game server: offline"
	}
	return fmt.Sprintf("%d online · %d battling", st.Online, st.InBattle)
}

// StatusEmbed: the status channel's embed (without timestamp). Batch 43 (owner: nothing about the server's insides in
// Discord): players see whether the game server is online and how many play; the database state, uptime, version and
// room count are the journal's and ops' (/api/ffc/bot/status), not shown here.
func StatusEmbed(st ServerStatus, err error) *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{Title: "FFC server status", Color: 0x2a7a3b,
		Footer: &discordgo.MessageEmbedFooter{Text: "Checked every minute"}}
	if err != nil {
		e.Color = 0xb3261e
		e.Description = iconPrefix("ui_cross") + "Game server: offline"
		return e
	}
	e.Description = iconPrefix("ui_check") + "Game server: online"
	e.Fields = []*discordgo.MessageEmbedField{
		{Name: "Online", Value: fmt.Sprint(st.Online), Inline: true},
		{Name: "Battling", Value: fmt.Sprint(st.InBattle), Inline: true},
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
	mu        sync.Mutex
	presence  string
	panelLine string            // batch 29: the status line the panels show (panel.go)
	embed     map[string]string // guild -> JSON of the last embed sent there (batch 21: one per server)
	meta      kv                // nil = b.store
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
	b.status17b(st, err) // batch 17b: hooks17b.go
	b.status.mu.Lock()
	defer b.status.mu.Unlock()
	panelChanged := false
	if p := PresenceText(st, err); p != b.status.panelLine { // batch 29: the panel's live line
		b.status.panelLine, panelChanged = p, true
	}
	if p := PresenceText(st, err); p != b.status.presence {
		if uerr := b.s.UpdateCustomStatus(p); uerr != nil {
			log.Printf("presence: %v", uerr)
		} else {
			b.status.presence = p
		}
	}
	b.publishStatus(ctx, b.statusEmbed17b(StatusEmbed(st, err))) // batch 17b: + looking to battle (status17b.go)
	if panelChanged {
		line := b.status.panelLine
		go safely("panel refresh", func() { // the panel lock is taken there; not under b.status.mu
			ctx, cancel := b.ctx()
			defer cancel()
			b.refreshPanels(ctx, line)
		})
	}
}

// publishStatus edits every server's status embed when it changed; posts it when there is none (or it was
// deleted). Caller holds b.status.mu.
func (b *Bot) publishStatus(ctx context.Context, e *discordgo.MessageEmbed) {
	for _, g := range b.guildList() {
		cp := *e
		b.publishStatusIn(ctx, g.GuildID, &cp)
	}
}

// publishStatusIn: publishStatus for one server. Caller holds b.status.mu.
func (b *Bot) publishStatusIn(ctx context.Context, guildID string, e *discordgo.MessageEmbed) {
	store := b.statusKV()
	ch, err := store.Meta(ctx, "status_channel:"+guildID)
	if err != nil || ch == "" {
		return
	}
	if b.status.embed == nil {
		b.status.embed = map[string]string{}
	}
	msgID, _ := store.Meta(ctx, "status_msg:"+guildID)
	raw, _ := json.Marshal(e)
	if msgID != "" && string(raw) == b.status.embed[guildID] {
		return
	}
	e.Timestamp = b.now().UTC().Format(time.RFC3339)
	embeds := []*discordgo.MessageEmbed{e}
	empty := ""
	if msgID != "" {
		_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msgID, Channel: ch, Embeds: &embeds, Content: &empty, AllowedMentions: noMentions()})
		if err == nil {
			b.status.embed[guildID] = string(raw)
			return
		}
		var re *discordgo.RESTError
		if !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusNotFound {
			log.Printf("status embed edit in %s: %v", guildID, err) // retried next minute
			return
		}
		msgID = "" // deleted: post a new one
	}
	msg, err := b.postMessage(ch, &discordgo.MessageSend{Embeds: embeds, AllowedMentions: noMentions()})
	if err != nil {
		log.Printf("status embed post in %s: %v", guildID, err)
		b.forgetChannelIfGone(ctx, store, "status_channel:"+guildID, err) // batch 52 (bot audit UX-10)
		return
	}
	if err := store.SetMeta(ctx, "status_msg:"+guildID, msg.ID); err != nil {
		log.Printf("status embed id: %v", err)
	}
	b.status.embed[guildID] = string(raw)
}

var statusChannelOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionChannel, Name: "status_channel",
	Description: "A separate message with the server status (the Get started panel shows it too)", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}

// setupStatusChannel (/setup status_channel, Manage Server already checked): any approved server (batch 21). Stores
// the channel, removes the old embed (best effort) and posts the new one right away. Returns a refusal text, "" when
// done.
func (b *Bot) setupStatusChannel(i *discordgo.InteractionCreate, g *GuildConfig, ch string) string {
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
	delete(b.status.embed, g.GuildID)
	b.status.mu.Unlock()
	if err != nil {
		log.Printf("status channel: %v", err)
		return "Couldn't save that. Try again."
	}
	go safely("status refresh", b.statusTick)
	return ""
}

// statusSetupLine: the /setup reply line for the status channel.
func (b *Bot) statusSetupLine(g *GuildConfig) string {
	ctx, cancel := b.ctx()
	defer cancel()
	ch, _ := b.statusKV().Meta(ctx, "status_channel:"+g.GuildID)
	if ch == "" {
		return "" // optional: the panel shows the status
	}
	return "\nServer status message: <#" + ch + ">"
}

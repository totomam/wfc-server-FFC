package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Live leaderboard (batch 17a, owner): `/setup leaderboard_live:#channel` (Manage Server, any approved server) keeps
// ONE message there that edits itself when the board changes (results finalised, voids, names), at most once per
// liveEvery, with the same buttons and sort select as /leaderboard (every press there answers privately). Its scope
// follows the server's weekly scope (batch 21: everyone by default in every server, unless /setup
// weekly_scope says otherwise). The weekly post stays. Channel and message id in meta (lblive_channel:<guild>,
// lblive_msg:<guild>); a deleted message is posted again.

const (
	metaLiveChannel = "lblive_channel:"
	metaLiveMsg     = "lblive_msg:"
	liveEvery       = 5 * time.Minute
)

var liveBoardOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionChannel, Name: "leaderboard_live",
	Description: "A leaderboard message that keeps itself up to date", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}

// liveState: what a server's live message shows and when it was last edited.
type liveState struct {
	text string
	at   time.Time
}

// LiveDue: whether the live message gets an edit now: the board text changed and the last edit is liveEvery old.
func LiveDue(last liveState, text string, now time.Time) bool {
	return text != last.text && (last.at.IsZero() || now.Sub(last.at) >= liveEvery)
}

// liveTick: every server's live message (the minute loop).
func (b *Bot) liveTick(ctx context.Context) {
	for _, g := range b.guildList() {
		b.liveOne(ctx, g, false)
	}
}

// liveOne updates guild g's live message when due.
func (b *Bot) liveOne(ctx context.Context, g GuildConfig, force bool) {
	b.ux.postMu.Lock() // /setup and the minute loop: one post
	defer b.ux.postMu.Unlock()
	b.liveOneLocked(ctx, g, force)
}

// liveOneLocked is liveOne under b.ux.postMu (force = now, e.g. right after /setup).
func (b *Bot) liveOneLocked(ctx context.Context, g GuildConfig, force bool) {
	store := b.uxKV()
	if store == nil {
		return
	}
	ch, err := store.Meta(ctx, metaLiveChannel+g.GuildID)
	if err != nil || ch == "" {
		return
	}
	q := BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: noOwner}
	if g.EffectiveWeeklyScope() == ScopeServer {
		q.Scope = scopeHere
	}
	text, comps, err := b.boardMessage(ctx, g.GuildID, q, "", false)
	if err != nil {
		log.Printf("live leaderboard in %s: %v", g.GuildID, err)
		return
	}
	now := b.now()
	b.ux.mu.Lock()
	last := b.ux.live[g.GuildID]
	b.ux.mu.Unlock()
	msgID, _ := store.Meta(ctx, metaLiveMsg+g.GuildID)
	if msgID != "" && !force && !LiveDue(last, text, now) {
		return
	}
	// Batch 52 (bot audit UX-9): cut to Discord's 2000 after the heading (a longer edit failed every minute).
	shown := truncRunes("**Live leaderboard** · updated "+ts(now, "R")+"\n"+text, 2000)
	if msgID != "" {
		_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msgID, Channel: ch, Content: &shown, Components: &comps,
			AllowedMentions: noMentions()})
		if err == nil {
			b.setLive(g.GuildID, liveState{text: text, at: now})
			return
		}
		var re *discordgo.RESTError
		if !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusNotFound {
			log.Printf("live leaderboard edit in %s: %v", g.GuildID, err) // retried next minute
			return
		}
	}
	msg, err := b.postMessage(ch, &discordgo.MessageSend{Content: shown, Components: comps, AllowedMentions: noMentions()})
	if err != nil {
		log.Printf("live leaderboard post in %s: %v", g.GuildID, err)
		b.forgetChannelIfGone(ctx, store, metaLiveChannel+g.GuildID, err) // batch 52 (bot audit UX-10)
		return
	}
	if err := store.SetMeta(ctx, metaLiveMsg+g.GuildID, msg.ID); err != nil {
		log.Printf("live leaderboard id: %v", err)
	}
	b.setLive(g.GuildID, liveState{text: text, at: now})
}

func (b *Bot) setLive(guildID string, st liveState) {
	b.ux.mu.Lock()
	defer b.ux.mu.Unlock()
	if b.ux.live == nil {
		b.ux.live = map[string]liveState{}
	}
	b.ux.live[guildID] = st
}

// setupLiveBoard (/setup leaderboard_live, Manage Server already checked): stores the channel, removes the old
// message (best effort) and posts the new one. Returns a refusal text, "" when done.
func (b *Bot) setupLiveBoard(g *GuildConfig, ch string) string {
	store := b.uxKV()
	if ch == "" || store == nil {
		return "Pick a text channel."
	}
	ctx, cancel := b.ctx()
	defer cancel()
	b.ux.postMu.Lock()
	defer b.ux.postMu.Unlock()
	oldCh, _ := store.Meta(ctx, metaLiveChannel+g.GuildID)
	oldMsg, _ := store.Meta(ctx, metaLiveMsg+g.GuildID)
	if oldCh != "" && oldMsg != "" {
		_ = b.s.ChannelMessageDelete(oldCh, oldMsg)
	}
	if store.SetMeta(ctx, metaLiveMsg+g.GuildID, "") != nil || store.SetMeta(ctx, metaLiveChannel+g.GuildID, ch) != nil {
		return "Couldn't save that. Try again."
	}
	b.setLive(g.GuildID, liveState{})
	b.liveOneLocked(ctx, *g, true)
	return ""
}

// liveSetupLine: the /setup reply line for the live leaderboard.
func (b *Bot) liveSetupLine(g *GuildConfig) string {
	store := b.uxKV()
	if store == nil {
		return ""
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if ch, _ := store.Meta(ctx, metaLiveChannel+g.GuildID); ch != "" {
		return "\nLive leaderboard: <#" + ch + ">"
	}
	return ""
}

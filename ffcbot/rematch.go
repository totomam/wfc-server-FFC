package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Rematch button (batch 17b, owner). A finished battle post (final, any result) gets a **Rematch?** button (batch 55: "Ask for a rematch"). Only the
// two players can press it; it posts "@A wants a rematch with @B!" in that post's channel. It pings the other
// player only (never the one who pressed) and only in that player's home server (batch 21, replacing "battle
// reports ping only in the main server"); other copies ping nobody. One per post: once pressed, that post's button
// goes (table rematches). The button
// works for RematchFor after the match ended; an older press gets a private "too old".

const (
	rematchPrefix = "rematch:"
	RematchFor    = 24 * time.Hour
)

// RematchButton: the button for match id.
func RematchButton(id int64) discordgo.MessageComponent {
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Ask for a rematch", Style: discordgo.SecondaryButton, // batch 55 (U8): was "Rematch?"
			CustomID: rematchPrefix + strconv.FormatInt(id, 10)},
	}}
}

// RematchOffered: whether a finished post of m may carry the button (final, both players real accounts, recent).
func RematchOffered(m *Match, now time.Time) bool {
	return m.Report.State == StateFinal && !IsTombstone(m.A) && !IsTombstone(m.B) && now.Sub(m.EndedAt) < RematchFor
}

// withRematch adds the Rematch? row to a battle post's buttons in guildID when it is offered and not used there yet.
func (b *Bot) withRematch(ctx context.Context, m *Match, guildID string, comps []discordgo.MessageComponent) []discordgo.MessageComponent {
	if b.store == nil || !RematchOffered(m, b.now()) || len(comps) >= 5 {
		return comps
	}
	if used, err := b.store.RematchUsed(ctx, m.ID, guildID); err != nil || used {
		return comps
	}
	return append(comps, RematchButton(m.ID))
}

// RematchText: the rematch post (the presser first).
func RematchText(by, other string) string {
	return fmt.Sprintf("%s wants a rematch with %s.", mention(by), mention(other))
}

// onRematchButton: a player pressed Rematch? on a battle post.
func (b *Bot) onRematchButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	id, err := strconv.ParseInt(strings.TrimPrefix(customID, rematchPrefix), 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, "That match can't be found.")
		return
	}
	user := i.Member.User.ID
	side := SideOf(m, user)
	switch {
	case side == "":
		b.replyEphemeral(i, "Only the two players can ask for a rematch.")
		return
	case !RematchOffered(m, b.now()):
		b.replyEphemeral(i, "Too old for the rematch button. Ask in the chat.")
		return
	}
	// Batch 52 (bot audit M9): the rematch is posted in this server's battle post channel of the match (was: the
	// channel of whatever message the button came with, so a forged press could post and ping anywhere).
	postCh := ""
	if posts, err := b.store.Posts(ctx, m.ID); err == nil {
		for _, p := range posts {
			if p.Kind == "battle" && p.GuildID == g.GuildID {
				postCh = p.ChannelID
			}
		}
	}
	if postCh == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	ok, err := b.store.AddRematch(ctx, m.ID, g.GuildID, user, b.now())
	if err != nil {
		b.replyEphemeral(i, "Couldn't save that. Try again.")
		return
	}
	if !ok {
		b.replyEphemeral(i, "Someone already asked for a rematch on this post.")
		return
	}
	b.ackUpdate(i)
	other := OtherPlayer(m, side)
	var ping []string
	if b.homeOf(ctx, other) == g.GuildID && b.isMember(g.GuildID, other) {
		ping = []string{other} // batch 21: only in the other player's home server; never the player who pressed
	}
	if _, err := b.sendTo(postCh, RematchText(user, other), nil, ping); err != nil {
		log.Printf("rematch post %d: %v", m.ID, err)
	} else if ping == nil { // batch 198: say so, or the player waits for nothing
		b.followup(i, "**"+escapeName(b.displayName(g.GuildID, other))+"** gets no ping here. Ask them in the chat too.")
	}
	b.mu.Lock()
	// Batch 52 (bot audit M8): read again under the lock, so a void or fix made meanwhile isn't drawn over.
	if fresh, err := b.store.Match(ctx, m.ID); err == nil {
		m = fresh
	}
	b.render(ctx, m) // the button goes from this post
	b.mu.Unlock()
}

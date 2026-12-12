package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Reports waiting for a player (batch 16, owner): players who are only in offshoots never get pinged (offshoot
// copies of battle posts ping nobody), so they may not know a match waits for their score. /profile (your own),
// /link, /code and /reports tell them, with links to the posts: the copy in the server they asked in, else the
// main server's. A report waits for a player when it is still open and they haven't answered, or their answer
// differs from the other player's and they haven't stood by it yet (report.go ConfirmA/B).

// waitingShown: at most this many links in one line.
const waitingShown = 10

var reportsCommand = &discordgo.ApplicationCommand{Name: "reports", Description: "Matches that are waiting for your score"}

// WaitsFor: match m waits for player id's answer.
func WaitsFor(m *Match, id string) bool {
	r := m.Report
	if !r.Open() {
		return false
	}
	switch id {
	case m.A:
		return r.ClaimA == ClaimNone || (r.Mismatch() && !r.ConfirmA)
	case m.B:
		return r.ClaimB == ClaimNone || (r.Mismatch() && !r.ConfirmB)
	}
	return false
}

// postLink: a Discord message link.
func postLink(p Post) string {
	return fmt.Sprintf("https://discord.com/channels/%s/%s/%s", p.GuildID, p.ChannelID, p.MessageID)
}

// WaitingText: "You have N reports waiting: [#12](link) · …" ("" when none). links[match id] = the post's link
// ("" = no post to link: the number alone).
func WaitingText(ms []*Match, links map[int64]string) string {
	if len(ms) == 0 {
		return ""
	}
	var parts []string
	for k, m := range ms {
		if k == waitingShown {
			parts = append(parts, fmt.Sprintf("and %d more", len(ms)-k))
			break
		}
		if l := links[m.ID]; l != "" {
			parts = append(parts, fmt.Sprintf("[#%d](%s)", m.ID, l))
		} else {
			parts = append(parts, fmt.Sprintf("#%d", m.ID))
		}
	}
	word := "reports"
	if len(ms) == 1 {
		word = "report"
	}
	return fmt.Sprintf("📝 You have %d %s waiting for your score: %s", len(ms), word, strings.Join(parts, " · "))
}

// waitingLine: WaitingText for player id, linking the posts in guildID (else the main server's).
func (b *Bot) waitingLine(ctx context.Context, guildID, id string) string {
	if b.store == nil {
		return "" // tests without a database
	}
	open, err := b.store.OpenMatches(ctx)
	if err != nil {
		log.Printf("waiting reports: %v", err)
		return ""
	}
	var mine []*Match
	links := map[int64]string{}
	for _, m := range open {
		if !WaitsFor(m, id) {
			continue
		}
		mine = append(mine, m)
		posts, _ := b.store.Posts(ctx, m.ID)
		for _, p := range posts {
			if p.Kind != "battle" {
				continue
			}
			if g := b.guild(p.GuildID); p.GuildID == guildID || (links[m.ID] == "" && g != nil && g.Main) {
				links[m.ID] = postLink(p)
			}
		}
	}
	return WaitingText(mine, links)
}

// cmdReports: /reports, privately.
func (b *Bot) cmdReports(i *discordgo.InteractionCreate) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	t := b.waitingLine(ctx, i.GuildID, i.Member.User.ID)
	if t == "" {
		t = "Nothing is waiting for your score right now."
	}
	b.editReply(i, t)
}

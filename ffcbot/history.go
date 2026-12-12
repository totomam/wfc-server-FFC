package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Match history in /profile (batch 16, owner: /history was folded into /profile). /profile shows the viewer's own
// last historyFirst matches; a "More matches" button pages through the rest (historyPer a page), privately. Main-
// server mods who look at someone else's /profile get that player's last matches in a private followup (the old
// rule of /history: your own, or anyone's for main-server mods). Skipped sessions (too short, banned) aren't listed.

const (
	historyPrefix = "hist:"
	historyFirst  = 5
	historyPer    = 10
)

// HistoryLine: one match from player who's side, e.g. "`#123` · <date> · vs @B · won 3–2".
func HistoryLine(m *Match, who string) string {
	opp := m.B
	if m.B == who {
		opp = m.A
	}
	r := m.Report
	var what string
	switch r.State {
	case StatePending:
		what = "waiting for scores"
	case StateWaiting:
		what = "waiting for the second score"
	case StateDisputed:
		what = "with the mods (the scores differ)"
	case StateExpired:
		what = "nobody reported it (didn't count)"
	case StateVoid:
		what = "cancelled by a mod"
	case StateFinal:
		if r.Outcome == ClaimDNF {
			what = "didn't finish"
			break
		}
		sc, ok := ParseClaim(r.Outcome)
		if !ok {
			what = "done"
			break
		}
		my, their := sc.A, sc.B
		if m.A != who {
			my, their = sc.B, sc.A
		}
		switch {
		case my > their:
			what = fmt.Sprintf("won %d–%d", my, their)
		case my < their:
			what = fmt.Sprintf("lost %d–%d", my, their)
		default:
			what = fmt.Sprintf("drew %d–%d", my, their)
		}
		if !m.Rated {
			what += " (didn't count for rating)"
		}
	default:
		what = r.State
	}
	return fmt.Sprintf("`#%d` · %s · vs %s · %s", m.ID, ts(m.StartedAt, "d"), mention(opp), what)
}

// HistoryText: the lines of ms for player who, with a header; total = all their matches.
func HistoryText(head string, ms []*Match, who string) string {
	if len(ms) == 0 {
		return head + "\nNo matches yet."
	}
	lines := []string{head}
	for _, m := range ms {
		lines = append(lines, HistoryLine(m, who))
	}
	return truncRunes(strings.Join(lines, "\n"), 1900)
}

// historyButton: "More matches" for page (1 = the matches after the first historyFirst).
func historyButton(target string, page int) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "More matches", Style: discordgo.SecondaryButton, CustomID: historyPrefix + target + ":" + strconv.Itoa(page)},
	}}}
}

// historyBlock: the first historyFirst matches of target for /profile and whether there are more.
func (b *Bot) historyBlock(ctx context.Context, target string) (string, bool) {
	ms, total, err := b.store.HistoryPage(ctx, target, 0, historyFirst)
	if err != nil {
		log.Printf("history %s: %v", target, err)
		return "", false
	}
	return HistoryText("**Last matches**", ms, target), total > historyFirst
}

// onHistoryButton: the next page of a player's matches, privately; only that player or a main-server mod.
func (b *Bot) onHistoryButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	rest := strings.TrimPrefix(customID, historyPrefix)
	k := strings.LastIndex(rest, ":")
	if k <= 0 {
		return
	}
	target := rest[:k]
	page, err := strconv.Atoi(rest[k+1:])
	if err != nil || page < 1 {
		return
	}
	if target != i.Member.User.ID && !CanModerate(g, i.Member) {
		b.replyEphemeral(i, "Only that player (or a main-server mod) can page through their matches.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	off := historyFirst + (page-1)*historyPer
	ms, total, err := b.store.HistoryPage(ctx, target, off, historyPer)
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the matches. Try again.")
		return
	}
	head := fmt.Sprintf("**Matches of %s** (%d–%d of %d, newest first)", escapeName(b.displayName(g.GuildID, target)), off+1, off+len(ms), total)
	text := HistoryText(head, ms, target)
	comps := []discordgo.MessageComponent{}
	if off+len(ms) < total {
		comps = historyButton(target, page+1)
	}
	typ := discordgo.InteractionResponseChannelMessageWithSource // from the public /profile: a new private message
	if i.Message != nil && i.Message.Flags&discordgo.MessageFlagsEphemeral != 0 {
		typ = discordgo.InteractionResponseUpdateMessage // from a private page: turn the page
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: typ, Data: &discordgo.InteractionResponseData{
		Content: text, Components: comps, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions()}}); err != nil {
		log.Printf("history page: %v", err)
	}
}

// followupComps: an ephemeral followup with buttons.
func (b *Bot) followupComps(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if _, err := b.s.FollowupMessageCreate(i.Interaction, false, &discordgo.WebhookParams{
		Content: text, Components: comps, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(),
	}); err != nil {
		log.Printf("followup: %v", err)
	}
}

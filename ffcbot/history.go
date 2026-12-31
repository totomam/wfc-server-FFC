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
// last historyFirst matches; a "More matches" button pages through the rest (historyPer a page), privately. Mods
// (batch 21: of any approved server) who look at someone else's /profile get that player's last matches in a private followup (the old
// rule of /history: your own, or anyone's for mods of any approved server). Skipped sessions (too short, banned) aren't listed.

const (
	historyPrefix = "hist:"
	historyFirst  = 5
	historyPer    = 10
)

// HistoryLine: one match from player who's side, e.g. "`#123` · <date> · vs @B · won 3–2"; the number links to its post when link
// is set.
func HistoryLine(m *Match, who, link string) string {
	opp := m.B
	if m.B == who {
		opp = m.A
	}
	r := m.Report
	var what string
	switch r.State {
	case StateSkipped: // only casual ones are listed
		what = CasualLine(m, who)
	case StatePending:
		what = "waiting for scores"
	case StateWaiting:
		what = "waiting for the second score"
		if r.Mismatch() {
			what = "the scores differ"
		}
	case StateDisputed:
		what = "with the mods (the scores differ)"
		if r.DisputedBy != "" { // nobody gave another score: a player said the one that came by itself is wrong
			what = "with the mods (a player says the score is wrong)"
		}
	case StateExpired:
		what = "dropped: nobody answered"
	case StateVoid:
		what = "doesn't count"
	case StateFinal:
		if r.Outcome == ClaimDNF {
			what = "didn't finish"
			if m.Report.takenOut() {
				what = "doesn't count"
			}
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
			what += " (not rated)"
		}
	default:
		what = r.State
	}
	if r.ContestOpen() {
		what += " · contested"
	}
	num := fmt.Sprintf("`#%d`", m.ID)
	if link != "" {
		num = fmt.Sprintf("[#%d](%s)", m.ID, link)
	}
	return fmt.Sprintf("%s · %s · vs %s · %s", num, ts(m.StartedAt, "d"), mention(opp), what)
}

// takenOut: the match doesn't count because a player contested it or a mod said so (and not because the battle broke off).
func (r Report) takenOut() bool {
	return r.Outcome == ClaimDNF && (r.ContestState != "" || strings.HasPrefix(r.FinalBy, "mod:"))
}

// HistoryText: the lines of ms for player who, with a header; total = all their matches. links[match] = its post.
func HistoryText(head string, ms []*Match, who string, links map[int64]string) string {
	if len(ms) == 0 {
		return head + "\nNo matches yet."
	}
	lines := []string{head}
	for _, m := range ms {
		lines = append(lines, HistoryLine(m, who, links[m.ID]))
	}
	return fitLines(strings.Join(lines, "\n"), 1900)
}

// fitLines: s without the last lines that don't fit in n characters (a cut link would show as raw text).
func fitLines(s string, n int) string {
	for len([]rune(s)) > n {
		k := strings.LastIndex(s, "\n")
		if k < 0 {
			return truncRunes(s, n)
		}
		s = s[:k]
	}
	return s
}

// historyLinks: the posts of target's matches in ms that can still be contested or answered (the last 24 hours); older ones are
// only read about.
func (b *Bot) historyLinks(ctx context.Context, guildID, target string, ms []*Match) map[int64]string {
	var fresh []*Match
	for _, m := range ms {
		at := m.Report.FinalAt
		if at.IsZero() {
			at = m.EndedAt
		}
		if m.Report.State != StateSkipped && b.now().Sub(at) < AutoDisputeWindow {
			fresh = append(fresh, m)
		}
	}
	return b.matchLinks(ctx, guildID, target, fresh)
}

// historyButton: "More matches" for page (1 = the matches after the first historyFirst).
func historyButton(target string, page int) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "More matches", Style: discordgo.SecondaryButton, CustomID: historyPrefix + target + ":" + strconv.Itoa(page)},
	}}}
}

// historyBlock: the first historyFirst matches of target for /profile and My matches, and whether there are more.
func (b *Bot) historyBlock(ctx context.Context, guildID, target string) (string, bool) {
	ms, total, err := b.store.HistoryPage(ctx, target, 0, historyFirst)
	if err != nil {
		log.Printf("history %s: %v", target, err)
		return "", false
	}
	head := "**Last matches**"
	if r, err := b.store.CasualRecord(ctx, target); err != nil {
		log.Printf("casual record %s: %v", target, err)
	} else if l := CasualRecordLine(r); l != "" {
		head = l + "\n" + head
	}
	return HistoryText(head, ms, target, b.historyLinks(ctx, guildID, target, ms)), total > historyFirst
}

// onHistoryButton: the next page of a player's matches, privately; only that player or a mod.
func (b *Bot) onHistoryButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	rest := strings.TrimPrefix(customID, historyPrefix)
	k := strings.LastIndex(rest, ":")
	if k <= 0 {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	target := rest[:k]
	page, err := strconv.Atoi(rest[k+1:])
	if err != nil || page < 0 { // batch 56: page 0 = the newest (My matches' Last matches)
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	if target != i.Member.User.ID && !CanModerate(g, i.Member) {
		b.replyEphemeral(i, "Only that player (or a mod) can page through their matches.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	off, n := historyFirst+(page-1)*historyPer, historyPer
	if page == 0 {
		off, n = 0, historyFirst
	}
	ms, total, err := b.store.HistoryPage(ctx, target, off, n)
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the matches. Try again.")
		return
	}
	head := fmt.Sprintf("**Matches of %s** (%d–%d of %d, newest first)", escapeName(b.displayName(g.GuildID, target)), off+1, off+len(ms), total)
	if len(ms) == 0 {
		head = fmt.Sprintf("**Matches of %s**", escapeName(b.displayName(g.GuildID, target)))
	}
	text := HistoryText(head, ms, target, b.historyLinks(ctx, g.GuildID, target, ms))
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
	text, comps = b.say(i, text, comps)
	if _, err := b.s.FollowupMessageCreate(i.Interaction, false, &discordgo.WebhookParams{
		Content: text, Components: comps, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(),
	}); err != nil {
		log.Printf("followup: %v", err)
	}
}

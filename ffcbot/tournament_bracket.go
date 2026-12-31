package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

// `/tournament bracket` as an embed (batch 14). The bracket post in the tournament channel stays a code block; on a
// phone a fixed-width block wraps badly, so the command answers with an embed instead: one field per round (sets as
// proportional text lines, the winner in bold), then the standings for Swiss and round robin. Discord limits an embed
// to 25 fields of 1024 characters and 6000 characters in all; the oldest rounds are left out first. No HTTP server,
// no image: it is text Discord lays out for the screen.

const (
	embedFieldMax = 1024
	embedFields   = 25
	embedTotal    = 5800 // under Discord's 6000, with room for the title and footer
)

// bracketName: a player's name for an embed line.
func bracketName(names map[string]string, id string) string {
	switch id {
	case "":
		return "?"
	case ByeID:
		return "bye"
	}
	n := names[id]
	if n == "" {
		n = "(unknown)"
	}
	if utf8.RuneCountInString(n) > 24 {
		n = string([]rune(n)[:23]) + "…"
	}
	return escapeName(n)
}

// bracketLine: one set, e.g. "`3` **Ann** 2–1 Bob", "`1` **Ann** · no opponent, goes on", "`9` Ann vs ?".
func bracketLine(m *TMatch, names map[string]string) string {
	a, b := bracketName(names, m.A), bracketName(names, m.B)
	key := fmt.Sprintf("`%d` ", m.Key+1)
	if m.State != TMDone {
		return key + a + " vs " + b
	}
	if m.Winner == m.A {
		a = "**" + a + "**"
	} else if m.Winner == m.B {
		b = "**" + b + "**"
	}
	switch {
	case m.B == ByeID || m.A == ByeID || m.DecidedBy == "bye":
		if m.A == ByeID {
			return key + b + " · no opponent, goes on"
		}
		return key + a + " · no opponent, goes on"
	case m.Forfeit && m.DecidedBy == DecidedNoShow:
		return key + a + " vs " + b + " (no-show)"
	case m.Forfeit:
		return key + a + " vs " + b + " (not played)"
	}
	return fmt.Sprintf("%s%s %d–%d %s", key, a, m.AWins, m.BWins, b)
}

// fieldValue joins lines up to the field limit ("… n more" when cut).
func fieldValue(lines []string) string {
	out := ""
	for k, l := range lines {
		more := fmt.Sprintf("\n… %d more", len(lines)-k)
		if len(out)+len(l)+1+len(more) > embedFieldMax {
			return out + more
		}
		if out != "" {
			out += "\n"
		}
		out += l
	}
	return out
}

// TournamentEmbed: the bracket / rounds and standings of t as one embed within Discord's limits.
func TournamentEmbed(t *Tournament, ms []*TMatch, standings []Standing, names map[string]string, signedUp []string) *discordgo.MessageEmbed {
	state := map[string]string{TStateSignup: "sign-ups open", TStateCheckIn: "check-in", TStateRunning: "running",
		TStateFinished: "finished", TStateCancelled: "cancelled"}[t.State]
	if t.SignupsOver {
		state = "sign-ups closed"
	}
	if len(signedUp) > 0 && t.State == TStateSignup && t.Rules.MaxPlayers > 0 && len(signedUp) >= t.Rules.MaxPlayers {
		state = "full"
	}
	desc := fmt.Sprintf("%s · %s · %s", FormatLabel(t.Format), bestOfText(t.Format, t.BestOf, t.Rules), state)
	if t.TierLimit != "" {
		desc += "\nT" + tierLimitText(t.TierLimit)[1:] + " (a vivosaur's tier: `/vivo`)"
	}
	if t.Champion != "" {
		desc += "\n" + iconPrefix("ui_trophy") + "Champion: **" + bracketName(names, t.Champion) + "**"
	}
	if len(signedUp) > 0 {
		var who []string
		for _, id := range signedUp {
			who = append(who, bracketName(names, id))
		}
		desc += truncRunes(fmt.Sprintf("\nSigned up (%d): %s", len(signedUp), strings.Join(who, ", ")), 3000)
	}
	var fields []*discordgo.MessageEmbedField
	label, lines := "", []string(nil)
	flush := func() {
		if label != "" && len(lines) > 0 {
			fields = append(fields, &discordgo.MessageEmbedField{Name: label, Value: fieldValue(lines)})
		}
	}
	for _, m := range shownOrder(ms) {
		if hiddenSet(t, m) {
			continue
		}
		if l := RoundLabel(m); l != label {
			flush()
			label, lines = l, nil
		}
		lines = append(lines, bracketLine(m, names))
	}
	flush()
	var stand *discordgo.MessageEmbedField
	if len(standings) > 0 && (t.Format == FormatSwiss || t.Format == FormatRoundRobin) {
		var sl []string
		for k, s := range standings {
			if k >= 16 {
				sl = append(sl, fmt.Sprintf("… %d more", len(standings)-k))
				break
			}
			extra := fmt.Sprintf("battles won %d", s.Battles)
			if t.Format == FormatRoundRobin {
				extra = fmt.Sprintf("battles %+d", s.GameDiff)
			}
			sl = append(sl, fmt.Sprintf("%d. %s · %d pts · %s", k+1, bracketName(names, s.ID), s.Points, extra))
		}
		stand = &discordgo.MessageEmbedField{Name: "Standings", Value: fieldValue(sl)}
	}
	size := func() int {
		n := len(t.Name) + len(desc)
		for _, f := range fields {
			n += len(f.Name) + len(f.Value)
		}
		if stand != nil {
			n += len(stand.Name) + len(stand.Value)
		}
		return n
	}
	max := embedFields - 1
	if stand != nil {
		max--
	}
	cut := 0
	for len(fields) > 0 && (len(fields) > max || size() > embedTotal) {
		fields = fields[1:]
		cut++
	}
	if stand != nil {
		fields = append(fields, stand)
	}
	e := &discordgo.MessageEmbed{Title: truncRunes(t.Name, 250), Description: desc, Fields: fields}
	if cut > 0 {
		e.Footer = &discordgo.MessageEmbedFooter{Text: fmt.Sprintf("%d earlier round(s) not shown", cut)}
	}
	return e
}

// tournamentEmbed loads t's players and sets and builds its embed.
func (b *Bot) tournamentEmbed(ctx context.Context, t *Tournament) *discordgo.MessageEmbed {
	t.noteSignups(b.now())
	ps, _ := b.store.Players(ctx, t.ID)
	ms, _ := b.store.TMatches(ctx, t.ID)
	names := map[string]string{}
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		names[p.ID] = b.displayName(t.GuildID, p.ID)
		ids = append(ids, p.ID)
	}
	st := StandingsOf(t, ps, ms)
	var signed []string
	progress := ProgressLine(t, ms) // batch 17c: tournament_export.go
	if t.State == TStateSignup || t.State == TStateCheckIn {
		signed = ids
		progress += "\n" + ScheduleLine(t, b.startsAt(ctx, t))
	}
	e := TournamentEmbed(t, ms, st, names, signed)
	e.Description = truncRunes(progress+"\n"+e.Description, 4000)
	return e
}

// editReplyEmbed answers a deferred interaction with an embed (no pings).
func (b *Bot) editReplyEmbed(i *discordgo.InteractionCreate, e *discordgo.MessageEmbed) {
	empty := ""
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &empty,
		Embeds: &[]*discordgo.MessageEmbed{e}, AllowedMentions: noMentions()}); err != nil {
		log.Printf("edit reply (embed): %v", err)
	}
}

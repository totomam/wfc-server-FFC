package main

import (
	"fmt"
	"strconv"

	"github.com/bwmarrin/discordgo"
)

// Result cards (batch 36, owner): a finished battle's public result is a card (embed) with the game's Win or Draw
// banner as the thumbnail:
//
//	content: **@Nate vs @Tyra** · <time> · 12 min · `#7`     (the head line: the same mentions, so the same pings)
//	title:   #7 · rated
//	text:    Nate won **3–2** vs Tyra                         (batch 55: names, not mentions)
//	         Nate 1512 ↑12 · Tyra 1488 ↓12                   (ui_up/ui_down icons when uploaded)
//	thumb:   the Win banner (a draw: the Draw banner); none when the banner isn't uploaded
//
// Embeds never ping; the post's content keeps the head line and its allowed mentions as before (each player in
// their home server only). Pending, waiting, disputed, voided, expired, skipped and didn't-finish posts stay text
// (BattleText). The Lose banner is not used in public posts.

// resultCardColor: the card's side colour (the profile card's).
const resultCardColor = 0xC8873A

// BattlePost: the battle post's content and its result card (nil = none: the content is BattleText). nameA/nameB
// are the players' display names in that server (plain text in the rating line).
func BattlePost(m *Match, nameA, nameB string) (string, *discordgo.MessageEmbed) {
	if card := ResultCard(m, nameA, nameB); card != nil {
		return battleHead(m), card
	}
	return BattleText(m), nil
}

// ResultCard: the card of a final match with a score (nil otherwise).
func ResultCard(m *Match, nameA, nameB string) *discordgo.MessageEmbed {
	if m.Report.State != StateFinal || m.Report.Outcome == ClaimDNF {
		return nil
	}
	sc, ok := ParseClaim(m.Report.Outcome)
	if !ok {
		return nil
	}
	draws := ""
	if sc.D > 0 {
		draws = " (" + plural(sc.D, "draw", "draws") + ")"
	}
	plain := func(id, name string) string {
		if IsTombstone(id) || name == "" || name == "(left the server)" { // the mention reads better (no ping in an embed)
			return mention(id)
		}
		return escapeName(truncRunes(name, 32))
	}
	nA, nB := plain(m.A, nameA), plain(m.B, nameB)
	nw, nl, ww, lw, dw, dl, rw, rl := nA, nB, sc.A, sc.B, m.DeltaA, m.DeltaB, m.AfterA, m.AfterB
	if sc.B > sc.A {
		nw, nl, ww, lw, dw, dl, rw, rl = nB, nA, sc.B, sc.A, m.DeltaB, m.DeltaA, m.AfterB, m.AfterA
	}
	// Batch 55 (U20): names, not mentions, inside the card (on phones an embed mention of a member the app hasn't
	// loaded shows as "@unknown-user"); the head line above the card keeps the mentions (and the pings).
	var line, banner string
	if ww == lw {
		line, banner = fmt.Sprintf("%s drew **%d–%d** vs %s%s", nA, sc.A, sc.B, nB, draws), "card_draw"
	} else {
		line, banner = fmt.Sprintf("%s won **%d–%d** vs %s%s", nw, ww, lw, nl, draws), "card_win"
	}
	if !exactScore(m) { // "won 1–0" would be a score nobody gave
		if line = nw + " won vs " + nl; ww == lw {
			line = nA + " drew vs " + nB
		}
	}
	// Batch 53 (wording audit W29): the match number is in the head line above the card, not twice.
	title := "Result"
	tierTitle := ""
	if t := m.Tier(); t != "" { // batch 44: "Rated · A tier"
		tierTitle = " · " + TierName(t)
	}
	switch {
	case m.Rated:
		title = "Rated"
		line += fmt.Sprintf("\n%s %d %s · %s %d %s", nw, Shown(rw), ratingMove(dw), nl, Shown(rl), ratingMove(dl))
		switch m.NewSide { // batch 42: the established player's change was scaled down (rules42.go)
		case "a":
			line += "\n" + ReducedLine(nA, m.NewOpps, m.NewNeed)
		case "b":
			line += "\n" + ReducedLine(nB, m.NewOpps, m.NewNeed)
		}
		if l := TierLine(m, nA, nB, ratingMove); l != "" { // batch 44
			line += "\n" + l
		}
	case m.TID != 0 && !m.TRated:
		title = "Tournament"
		line += "\nTournament set: no rating change."
	case m.Capped:
		title = "Not rated"
		line += "\n" + CapText(m.CapKind)
	default:
		line += "\nRatings update in a minute."
	}
	title += tierTitle
	if n := finalNotes(m); n != "" {
		line += "\n" + n
	}
	e := &discordgo.MessageEmbed{Title: title, Description: line, Color: resultCardColor}
	if u := uiBannerURL(banner); u != "" {
		e.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: u}
	}
	return e
}

// exactScore: the final score of m is more than who won. The players' and mods' "won" is saved as 1–0.
func exactScore(m *Match) bool {
	r := m.Report
	if !onlyWinner(m, r.Outcome) || r.FinalBy == FinalByModded || r.FinalBy == FinalByServer || r.FinalBy == FinalByAgreed ||
		r.DisputedBy != "" { // a contest names an exact score
		return true
	}
	claim, ok := ServerClaim(m, "")
	return ok && SameScore(claim, r.Outcome)
}

// ratingMove: "↑12" / "↓12" (the game's up/down icons when uploaded) / "±0".
func ratingMove(d int) string {
	up, down := "↑", "↓"
	if ic := uiIcon("ui_up"); ic != "" {
		up = ic
	}
	if ic := uiIcon("ui_down"); ic != "" {
		down = ic
	}
	switch {
	case d > 0:
		return up + strconv.Itoa(d)
	case d < 0:
		return down + strconv.Itoa(-d)
	}
	return "±0"
}

// postEmbeds: the embeds of a battle post for a send or an edit: the card, or none (an edit with none removes a
// card shown before, e.g. after a mod voided a final match).
func postEmbeds(card *discordgo.MessageEmbed) []*discordgo.MessageEmbed {
	if card == nil {
		return []*discordgo.MessageEmbed{}
	}
	return []*discordgo.MessageEmbed{card}
}

// sendPost: sendTo with the result card (nil = none); the same allowed mentions (users = who may be pinged).
func (b *Bot) sendPost(channel, text string, card *discordgo.MessageEmbed, comps []discordgo.MessageComponent, users []string) (*discordgo.Message, error) {
	if card == nil {
		return b.sendTo(channel, text, comps, users)
	}
	if channel == "" {
		return nil, fmt.Errorf("no channel")
	}
	am := noMentions()
	if len(users) > 0 {
		am = &discordgo.MessageAllowedMentions{Users: users}
	}
	return b.postMessage(channel, &discordgo.MessageSend{Content: text, Embeds: postEmbeds(card), Components: comps, AllowedMentions: am})
}

// TierLine: a rated match with a tier, its tier ratings (batch 44): "A tier: Nate 1016 ↑16 · Tyra 984 ↓16", the
// winner first as in the combined line; move formats a change. "" for a match without a tier or not rated.
func TierLine(m *Match, nameA, nameB string, move func(int) string) string {
	t := m.Tier()
	sc, ok := ParseClaim(m.Report.Outcome)
	if t == "" || !ok || !m.Rated {
		return ""
	}
	nw, nl, dw, dl, rw, rl := nameA, nameB, m.TierDeltaA, m.TierDeltaB, m.TierAfterA, m.TierAfterB
	if sc.B > sc.A {
		nw, nl, dw, dl, rw, rl = nameB, nameA, m.TierDeltaB, m.TierDeltaA, m.TierAfterB, m.TierAfterA
	}
	return fmt.Sprintf("%s: %s %d %s · %s %d %s", TierName(t), nw, Shown(rw), move(dw), nl, Shown(rl), move(dl))
}

package main

import (
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// "Who won?" (batch 17a, owner): Report score (and Fix mine, and the Report buttons of /reports) first shows a
// private card with I won / They won / Even / Didn't finish; after a pick, an optional "Add battle counts" opens the
// usual score form. Tournament sets skip the card (their battle wins decide the set), so they get the form as before.
//
// A pick is an ordinary score claim, so the report state machine (report.go: answers, Agree, mismatch, Send to
// mods, the report window) is unchanged. The rating only uses who won MORE battles (elo.go SessionResult), so:
// I won = 1–0, They won = 0–1, Even = one draw (0.5, like an equal score). When the other player's answer already
// names the same winner (or both say even), the pick takes their claim with its battle counts, so the two answers
// agree at once. Without counts a pick also adds that one battle to the battle record.
//
// Batch 44 (tiers44.go): the card also has the tier select (No tier (combined only) and the 8 tiers). It starts
// with the player's own earlier tier, else the other player's reported tier, else the tier both were looking for on
// the board when the session started (matches.board_tier). Picking a tier redraws the card; the pick buttons and
// "Add battle counts" carry the tier ("ux:q:<match>:<pick>:<tier>"), so it is part of the claim. A pick adopts the
// other player's claim only when it has the same tier.

const (
	pickWon    = "won"
	pickLost   = "lost"
	pickEven   = "even"
	pickDNF    = "dnf"
	pickCounts = "counts"
	pickCard   = "card"  // /reports: open the card as a new private message (the list stays)
	pickAgree  = "agree" // batch 55 (U10): "That's right" = the other player's answer, as it is
)

// winner: 1 = A won more, -1 = B won more, 0 = even; ok=false for no score (none, didn't finish).
func winner(claim string) (int, bool) {
	sc, ok := ParseClaim(claim)
	if !ok {
		return 0, false
	}
	switch r := SessionResult(sc); r {
	case 1:
		return 1, true
	case 0:
		return -1, true
	}
	return 0, true
}

// SameWinner: two score claims name the same winner (or both even), whatever the battle counts.
func SameWinner(x, y string) bool {
	wx, okx := winner(x)
	wy, oky := winner(y)
	return okx && oky && wx == wy
}

// QuickClaim: the claim (A/B frame) for side's pick (pickWon, pickLost, pickEven), given the other player's claim
// (ClaimNone when they haven't answered). adopted = the other player's claim was taken. No tier: QuickClaimTier.
func QuickClaim(side, pick, other string) (claim string, adopted bool) {
	return QuickClaimTier(side, pick, other, "")
}

// QuickClaimTier is QuickClaim for a match played in tier ("" = none): the other player's claim is taken only
// when it names the same winner AND the same tier (batch 44).
func QuickClaimTier(side, pick, other, tier string) (claim string, adopted bool) {
	switch pick {
	case pickWon:
		claim = ScoreClaim(side, 1, 0, 0)
	case pickLost:
		claim = ScoreClaim(side, 0, 1, 0)
	case pickEven:
		claim = ScoreClaim(side, 0, 0, 1)
	default:
		return "", false
	}
	claim = ClaimWithTier(claim, tier)
	if other != claim && SameWinner(claim, other) && ClaimTier(other) == tier {
		return other, true
	}
	return claim, false
}

// ResultPicker: the private who-won card for match m, starting with the board's tier (batch 44).
func ResultPicker(m *Match) (string, []discordgo.MessageComponent) {
	return ResultPickerTier(m, m.BoardTier)
}

// ResultPickerTier: the who-won card with tier selected ("" = no tier): the pick buttons, then the tier select.
func ResultPickerTier(m *Match, tier string) (string, []discordgo.MessageComponent) {
	if t, known := m.TeamTier(); known { // batch 177: also for a card from before it was known
		tier = t
	}
	id := strconv.FormatInt(m.ID, 10)
	btn := func(label, pick string, style discordgo.ButtonStyle) discordgo.MessageComponent {
		return discordgo.Button{Label: label, Style: style, CustomID: uxPrefix + "q:" + id + ":" + pick + ":" + tierCode(tier)}
	}
	// Owner (batch 44): plain and short; the post the card belongs to already names the match.
	text := "**Who won?**\n"
	_, known := m.TeamTier()
	switch {
	case known: // batch 177: nothing to pick
		text += "Tier: **" + TierName(tier) + "** (from the teams)"
	case tier == "":
		text += "Tier: none yet (the teams set it; no teams seen? Pick one below)"
	case tier == m.BoardTier:
		text += "Tier: **" + tier + "** (from the board)"
	default:
		text += "Tier: **" + tier + "**"
	}
	text += "\n-# Optional: add the exact battle score after."
	comps := []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			btn("I won", pickWon, discordgo.SuccessButton),
			btn("They won", pickLost, discordgo.PrimaryButton),
			btn("Draw", pickEven, discordgo.SecondaryButton),
			btn("Didn't finish", pickDNF, discordgo.SecondaryButton),
		}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.StringSelectMenu, CustomID: uxPrefix + "qt:" + id, Placeholder: "Tier (optional)",
			Options: TierSelectOptions(tier),
		}}},
	}
	if known {
		comps = comps[:1]
	}
	return text, comps
}

// ResultPickerFor: the who-won card for side, with tier; when the other player (otherName) already answered something
// else, their answer comes first with **That's right** (batch 55, U10), so agreeing from the card is one tap.
func ResultPickerFor(m *Match, side, tier, otherName string) (string, []discordgo.MessageComponent) {
	text, comps := ResultPickerTier(m, tier)
	mine, other := m.Report.ClaimA, m.Report.ClaimB
	if side == ClaimB {
		mine, other = other, mine
	}
	if other == ClaimNone || other == mine || m.TID != 0 {
		return serverCard(m, side, tier, text, comps, false) // batch 172
	}
	head := "**" + otherName + " says: " + answerSays(side, other) + ".**\nRight? Select **That's right**. If not, pick who won."
	agree := discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "That's right", Style: discordgo.SuccessButton,
		CustomID: uxPrefix + "q:" + strconv.FormatInt(m.ID, 10) + ":" + pickAgree + ":" + tierCode(tier) + ":" + other}}}
	return serverCard(m, side, tier, head+"\n"+strings.TrimPrefix(text, "**Who won?**\n"), append([]discordgo.MessageComponent{agree}, comps...), true)
}

// answerSays is saysText for a player's answer: without a score when it only says who won.
func answerSays(side, claim string) string {
	t := saysText(side, claim)
	if sc, ok := ParseClaim(claim); !ok || sc.Total() != 1 {
		return t
	}
	return strings.NewReplacer("you won 1–0", "you won", "you lost 0–1", "you lost", "a draw 0–0, 1 draw", "a draw").Replace(t)
}

// saysText: another player's claim as side reads it: "you won 3–1", "you lost 1–3", "a draw 2–2" (with draws and
// the tier: "you won 3–1, 1 draw · A tier"), or "it didn't finish".
func saysText(side, claim string) string {
	sc, ok := ParseClaim(claim)
	if !ok {
		return "it didn't finish"
	}
	my, their := sc.A, sc.B
	if side == ClaimB {
		my, their = sc.B, sc.A
	}
	t := fmt.Sprintf("a draw %d–%d", my, their)
	switch {
	case my > their:
		t = fmt.Sprintf("you won %d–%d", my, their)
	case my < their:
		t = fmt.Sprintf("you lost %d–%d", my, their)
	}
	if sc.D > 0 {
		t += ", " + plural(sc.D, "draw", "draws")
	}
	if tr := ClaimTier(claim); tr != "" {
		t += " · " + TierName(tr)
	}
	return t
}

// countsButtonTier: "Add battle counts" for match id played in tier (batch 44).
func countsButtonTier(id int64, tier string) discordgo.MessageComponent {
	return discordgo.Button{Label: "Add exact score", Style: discordgo.SecondaryButton,
		CustomID: uxPrefix + "q:" + strconv.FormatInt(id, 10) + ":" + pickCounts + ":" + tierCode(tier)}
}

// ReportTier: the tier side's who-won card starts with (batch 44): their own earlier score's tier, else the other
// player's reported tier, else the board's (matches.board_tier). Tournament sets: none.
func ReportTier(m *Match, side string) string {
	if m.TID != 0 {
		return ""
	}
	if t, known := m.TeamTier(); known { // batch 177
		return t
	}
	mine, other := m.Report.ClaimA, m.Report.ClaimB
	if side == ClaimB {
		mine, other = other, mine
	}
	if _, ok := ParseClaim(mine); ok {
		return ClaimTier(mine)
	}
	if _, ok := ParseClaim(other); ok {
		return ClaimTier(other)
	}
	return m.BoardTier
}

// openResultPicker: the who-won card, privately (it replaces the private message it was opened from, e.g. Fix mine).
func (b *Bot) openResultPicker(i *discordgo.InteractionCreate, m *Match) {
	side := SideOf(m, i.Member.User.ID)
	text, comps := ResultPickerFor(m, side, ReportTier(m, side), escapeName(b.quickName(i.GuildID, OtherPlayer(m, side))))
	if err := b.respondPrivate(i, &discordgo.InteractionResponseData{Content: text, Components: comps}); err != nil {
		log.Printf("who-won card %d: %v", m.ID, err)
	}
}

// onQuickTier: "ux:qt:<match>", a tier picked on the who-won card: the card is drawn again with it (batch 44).
func (b *Bot) onQuickTier(i *discordgo.InteractionCreate, rest string) {
	id, err := strconv.ParseInt(rest, 10, 64)
	v := i.MessageComponentData().Values
	if err != nil || len(v) != 1 {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	tier, ok := parseTierCode(v[0])
	if !ok {
		b.replyEphemeral(i, StaleCardText) // Batch 52 (bot audit M14): e.g. a tier no longer offered
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, "That match can't be found.")
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, NotYourMatchText(m))
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, ClosedText(m.Report))
		return
	}
	text, comps := ResultPickerFor(m, side, tier, escapeName(b.quickName(i.GuildID, OtherPlayer(m, side))))
	if err := b.respondPrivate(i, &discordgo.InteractionResponseData{Content: text, Components: comps}); err != nil {
		log.Printf("who-won card tier %d: %v", m.ID, err)
	}
}

// onQuickPick: "ux:q:<match>:<pick>[:<tier>]" from the who-won card (no tier part: a card from before batch 44,
// which starts with ReportTier).
func (b *Bot) onQuickPick(i *discordgo.InteractionCreate, rest string) {
	ids, pick, _ := strings.Cut(rest, ":")
	pick, code, hasTier := strings.Cut(pick, ":")
	id, err := strconv.ParseInt(ids, 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	code, shown, _ := strings.Cut(code, ":") // batch 168: the answer the card showed ("" on older cards)
	tier := ""
	if hasTier {
		t, ok := parseTierCode(code)
		if !ok {
			b.replyEphemeral(i, StaleCardText) // Batch 52 (bot audit M14): e.g. a tier no longer offered
			return
		}
		tier = t
	}
	switch pick {
	case pickWon, pickLost, pickEven, pickDNF, pickCounts, pickCard, pickAgree, pickSaw:
	default:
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
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, NotYourMatchText(m))
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, ClosedText(m.Report))
		return
	}
	mine := m.Report.ClaimA
	if side == ClaimB {
		mine = m.Report.ClaimB
	}
	if !hasTier {
		tier = ReportTier(m, side)
	}
	if m.TID != 0 {
		tier = "" // tournament sets have no tier
	}
	if pick == pickCard && m.TID == 0 {
		text, comps := ResultPickerFor(m, side, tier, escapeName(b.quickName(i.GuildID, OtherPlayer(m, side))))
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{Content: text, Components: comps, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions()},
		}); err != nil {
			log.Printf("who-won card %d: %v", m.ID, err)
		}
		return
	}
	if pick == pickCounts || pick == pickCard { // a tournament set's card: the form at once
		prev := mine
		if _, ok := ParseClaim(prev); !ok {
			prev = b.moddedSuggestion(m)
		}
		form := ScoreModal(m.ID, side, prev)
		if m.TID == 0 {
			form = ScoreModalTier(m.ID, side, prev, tier) // batch 44
		}
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseModal, Data: form,
		}); err != nil {
			log.Printf("score form %d: %v", id, err)
		}
		return
	}
	if pick == pickSaw && shown == "" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	claim, adopted, changed, exact := ClaimDNF, false, false, false
	b.ackUpdate(i)       // the card is updated with the result below
	if pick == pickSaw { // batch 172
		b.pickServerScore(i, id, side, tier, shown)
		return
	}
	// Batch 52 (bot audit M15): the other player's claim is read under b.mu, with the save (was: from the read
	// above, which may be stale by then).
	if !b.applyClaimWith(i, id, side, func(fresh *Match) string {
		if pick == pickAgree { // batch 55 (U10): their answer as it is now (none any more: nothing changes)
			claim, adopted = fresh.Report.ClaimB, true
			if side == ClaimB {
				claim = fresh.Report.ClaimA
			}
			if shown != "" && claim != shown {
				changed = true
				return claimKeep
			}
			return claim
		}
		if pick != pickDNF {
			other := fresh.Report.ClaimB
			if side == ClaimB {
				other = fresh.Report.ClaimA
			}
			claim, adopted = QuickClaimTier(side, pick, other, tier)
		}
		return claim
	}) {
		if changed {
			cctx, ccancel := b.ctx()
			defer ccancel()
			if fresh, err := b.store.Match(cctx, id); err == nil {
				text, comps := ResultPickerFor(fresh, side, tier, escapeName(b.quickName(i.GuildID, OtherPlayer(fresh, side))))
				b.editReplyComps(i, "Their answer changed in the meantime. Nothing was saved for you.\n"+text, comps)
			}
		}
		return
	}
	actx, acancel := b.ctx() // Batch 51 (bot audit B2): fresh; ctx may have run out while applyClaim waited for b.mu
	defer acancel()
	if fresh, err := b.store.Match(actx, id); err == nil { // batch 177: as it was saved (fitClaim)
		was := claim
		claim = fresh.Report.ClaimA
		if side == ClaimB {
			claim = fresh.Report.ClaimB
		}
		exact = !SameScore(was, claim) && claim != ClaimDNF
	}
	saved := QuickSavedText(side, pick, claim, adopted, mention(OtherPlayer(m, side)))
	if exact && !adopted {
		saved = "Saved: " + claimFromSide(side, claim) + " (the exact score, from the game server)."
	}
	if t := ClaimTier(claim); t != "" { // batch 44: "Saved: you won, A tier."
		saved = strings.TrimSuffix(saved, ".") + ", " + TierName(t) + "."
	}
	text, comps := b.answerReply(actx, id, side, saved)
	if fresh, err := b.store.Match(actx, id); err == nil && fresh.Report.Open() && claim != ClaimDNF {
		comps = withButton(comps, countsButtonTier(id, ClaimTier(claim)))
	}
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	b.editReplyComps(i, text, comps)
}

// QuickSavedText: what was saved for a pick.
func QuickSavedText(side, pick, claim string, adopted bool, otherName string) string {
	if adopted {
		return "Saved: " + claimFromSide(side, claim) + " (the same as " + otherName + "'s answer)."
	}
	switch pick {
	case pickWon:
		return "Saved: you won."
	case pickLost:
		return "Saved: they won."
	case pickEven:
		return "Saved: draw."
	}
	return "Saved: it didn't finish."
}

// withButton adds a button to the first row (a new row when there is none).
func withButton(comps []discordgo.MessageComponent, btn discordgo.MessageComponent) []discordgo.MessageComponent {
	if len(comps) > 0 {
		if row, ok := comps[0].(discordgo.ActionsRow); ok && len(row.Components) < 5 {
			row.Components = append(append([]discordgo.MessageComponent(nil), row.Components...), btn)
			return append([]discordgo.MessageComponent{row}, comps[1:]...)
		}
	}
	return append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{btn}})
}

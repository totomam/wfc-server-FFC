package main

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 172: the players of a match see the score the game server saw and confirm it with one press. A press saves that
// score as the player's own answer (also in place of an earlier one), so every rule of report.go stays. Since batch 198 a clear
// score makes the match final by itself (serverfinal.go), so the buttons here are only for server_finals "off" and "auto".
//
// With a battle the server could not tell there is no score to confirm.

const schema172 = `
-- server_shown: the server_saw the players are shown. It follows once the newest result has settled (serverResultsSettle), so
-- half a match is never offered.
ALTER TABLE matches ADD COLUMN IF NOT EXISTS server_shown text NOT NULL DEFAULT '';
`

const (
	pickSaw   = "saw" // the who-won card's "That's right" for the server's score: "ux:q:<match>:saw:<tier>:<claim>"
	sawAnswer = "saw" // the same on the post: "rep:<match>:saw<claim>"

	// SawUpdatedText: the score on the button isn't the server's any more.
	SawUpdatedText = "The server's score was updated. Nothing was saved. Look again in a few minutes."
	// SawAnsweredText: a press by a player whose answer has that score already.
	SawAnsweredText = "That's your answer already. Nothing was changed."
	// SawOtherText: the other player said who won since the button was shown, and the server's score says the same.
	SawOtherText = "The other player answered in the meantime. Nothing was saved for you. Look at their answer first."
)

// ServerClaim is the claim of the score the server saw, in tier. ok=false when
// there is none to confirm: nothing seen, new results that haven't settled, or a battle without a result.
func ServerClaim(m *Match, tier string) (claim string, ok bool) {
	s, seen := ParseServerSaw(m.ServerSaw)
	if !seen || m.ServerShown != m.ServerSaw || s.Unclear > 0 {
		return "", false
	}
	claim = s.Score.Claim()
	if _, ok := ParseClaim(claim); !ok { // no battle, or more battles than a claim holds
		return "", false
	}
	if t, known := m.TeamTier(); known { // batch 177
		tier = t
	}
	return ClaimWithTier(claim, tier), true
}

// saidWinner: the other player's answer theirs only says who won ("I won" is saved as 1–0) and the server's claim names the
// same winner. Batch 177: the answer has become that score then (fitClaim). A tournament set has no such card: a 1–0 there is a score.
func saidWinner(m *Match, theirs, claim string) bool {
	sc, ok := ParseClaim(theirs)
	return ok && m.TID == 0 && sc.Total() == 1 && SameWinner(theirs, claim)
}

// offered: whether the server's claim gets a button of its own. Not when an answer has the same score: it is that player's
// already, or Agree is the button.
func offered(m *Match, claim string) bool {
	r := m.Report
	return !SameScore(claim, r.ClaimA) && !SameScore(claim, r.ClaimB) && !saidWinner(m, r.ClaimA, claim) && !saidWinner(m, r.ClaimB, claim)
}

// serverOffer: the server's claim for the post's button.
func serverOffer(m *Match) (claim string, ok bool) {
	if !m.Report.Open() {
		return "", false
	}
	silent := ClaimB
	if m.Report.ClaimA == ClaimNone {
		silent = ClaimA
	}
	claim, ok = ServerClaim(m, ReportTier(m, silent))
	return claim, ok && offered(m, claim)
}

// serverOfferLine: the post's line with the server's score ("" = none). Also once both have answered, and with the mods.
func serverOfferLine(m *Match) string {
	claim, ok := ServerClaim(m, "")
	if !ok {
		return ""
	}
	sc, _ := ParseClaim(claim)
	return "\nThe game server saw: " + scoreText(m, sc)
}

// serverOfferLabel: "That's right" while nobody has answered; next to an Agree button it says whose score it is.
func serverOfferLabel(m *Match) string {
	if m.Report.State == StatePending {
		return "That's right"
	}
	return "Server's score is right"
}

// serverOfferButton: the post's button (ok=false = none).
func serverOfferButton(m *Match) (discordgo.Button, bool) {
	claim, ok := serverOffer(m)
	return discordgo.Button{Label: serverOfferLabel(m), Style: discordgo.SuccessButton,
		CustomID: "rep:" + strconv.FormatInt(m.ID, 10) + ":" + sawAnswer + claim}, ok
}

// serverCard adds the server's score to side's who-won card (text and comps as ResultPickerFor made them; other: the card
// starts with the other player's answer).
func serverCard(m *Match, side, tier, text string, comps []discordgo.MessageComponent, other bool) (string, []discordgo.MessageComponent) {
	claim, ok := ServerClaim(m, tier)
	if !ok || m.TID != 0 {
		return text, comps
	}
	line := "The game server saw: " + saysText(side, claim) + "."
	if !offered(m, claim) {
		return line + "\n" + text, comps
	}
	btn := sawCardButton(m.ID, "That's right", tier, claim)
	if other {
		btn.Label = "Server's score is right"
		row := comps[0].(discordgo.ActionsRow)
		row.Components = append(row.Components, btn)
		return line + "\n" + text, append([]discordgo.MessageComponent{row}, comps[1:]...)
	}
	return "**" + line + "**\nRight? Select **That's right**. If not, pick who won.\n" + strings.TrimPrefix(text, "**Who won?**\n"),
		append([]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{btn}}}, comps...)
}

// sawCardButton: a private card's button for the server's score.
func sawCardButton(id int64, label, tier, claim string) discordgo.Button {
	return discordgo.Button{Label: label, Style: discordgo.SuccessButton,
		CustomID: uxPrefix + "q:" + strconv.FormatInt(id, 10) + ":" + pickSaw + ":" + tierCode(tier) + ":" + claim}
}

// sawClaim is applyClaimWith's claimOf for a press on the server's score: shown is saved only while it is still what the
// server says, also in place of the player's earlier answer. note is what the player is told otherwise.
func sawClaim(side, shown string, note *string) func(m *Match) string {
	return func(m *Match) string {
		mine, theirs := m.Report.ClaimA, m.Report.ClaimB
		if side == ClaimB {
			mine, theirs = theirs, mine
		}
		claim, ok := ServerClaim(m, ClaimTier(shown))
		switch {
		case !m.Report.Open():
			return shown // Answer refuses it and says so
		case !ok || claim != shown && !SameScore(claim, shown):
			*note = SawUpdatedText
		case SameScore(claim, mine):
			*note = SawAnsweredText
		case !SameScore(claim, theirs) && saidWinner(m, theirs, claim):
			*note = SawOtherText
		default:
			return claim
		}
		return claimKeep
	}
}

// savedSaw: "Saved: you 3, them 2, A tier."
func savedSaw(side, claim string) string {
	t := "Saved: " + claimFromSide(side, claim)
	if tier := ClaimTier(claim); tier != "" {
		t += ", " + TierName(tier)
	}
	return t + "."
}

// onSawButton: the post's button.
func (b *Bot) onSawButton(i *discordgo.InteractionCreate, id int64, side, shown string) {
	b.ackUpdate(i)
	note := ""
	if b.applyClaimWith(i, id, side, sawClaim(side, shown, &note)) {
		b.afterAnswer(i, id, side, savedSaw(side, shown))
	} else if note != "" {
		b.followup(i, note)
	}
}

// pickServerScore: the who-won card's button. The card shows what was saved, or itself again with why nothing was.
func (b *Bot) pickServerScore(i *discordgo.InteractionCreate, id int64, side, tier, shown string) {
	note := ""
	saved := b.applyClaimWith(i, id, side, sawClaim(side, shown, &note))
	if !saved && note == "" {
		return // told already
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if saved {
		text, comps := b.answerReply(ctx, id, side, savedSaw(side, shown))
		if comps == nil {
			comps = []discordgo.MessageComponent{}
		}
		b.editReplyComps(i, text, comps)
		return
	}
	m, err := b.store.Match(ctx, id)
	if err != nil || m.TID != 0 { // a tournament set has no who-won card
		b.editReplyComps(i, note, []discordgo.MessageComponent{})
		return
	}
	text, comps := ResultPickerFor(m, side, tier, escapeName(b.quickName(i.GuildID, OtherPlayer(m, side))))
	b.editReplyComps(i, note+"\n"+text, comps)
}

// SettledSaw: matches whose newest server score isn't handled yet (settleSaw) and is settled (settledSQL). Not those a mod or
// both players have decided. finals: also the ones still open although the whole score is known, from while server_finals was off.
func (s *Store) SettledSaw(ctx context.Context, settled time.Time, finals bool) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE (server_saw <> server_shown AND (state IN ('pending', 'waiting', 'disputed')
			OR state = 'final' AND final_by NOT LIKE 'mod:%' AND final_by <> $3)
		OR $2 AND state IN ('pending', 'waiting', 'disputed') AND disputed_by = '' AND server_shown ~ '^\d+-\d+-\d+-0-')
		AND `+settledSQL+` ORDER BY id LIMIT 100`, settled, finals, FinalByAgreed)
}

// showSettledSaw puts settled server scores on the posts of matches: an edit, so no new ping.
func (b *Bot) showSettledSaw() {
	ctx, cancel := b.ctx()
	ms, err := b.store.SettledSaw(ctx, b.now().Add(-serverResultsSettle), b.serverFinalsOn(ctx))
	cancel()
	if err != nil {
		log.Printf("server results: to show: %v", err)
		return
	}
	for _, m := range ms {
		b.settleSaw(m.ID, m.ServerSaw, m.ServerShown != m.ServerSaw)
		if !m.Posted { // it waited for this (holdPost)
			pctx, pcancel := b.ctx()
			b.postMatch(pctx, m)
			pcancel()
		}
	}
}

// settleSaw takes over the settled server score saw of match id: the teams' tier (teamtier.go), the
// score itself when it is clear (serverfinal.go), then the post. isNew: the players haven't seen it yet.
func (b *Bot) settleSaw(id int64, saw string, isNew bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	tier, err := b.teamsTier(ctx, id)
	if err != nil {
		log.Printf("server results: tier of %d: %v", id, err)
		return // the next poll tries again
	}
	if _, err := b.store.pool.Exec(ctx, `UPDATE matches SET server_shown = $2, server_tier = $3 WHERE id = $1 AND server_saw = $2`, id, saw, tier); err != nil {
		log.Printf("server results: show %d: %v", id, err)
		return
	}
	m, err := b.store.Match(ctx, id)
	if err != nil || m.ServerShown != saw {
		return
	}
	b.checkTierLimit(ctx, m) // batch 177: a tournament set
	if m.Decided() {
		return
	}
	prev, was := m.Report.State, m.Report
	m.fitReport(b.now())
	if b.serverFinal(ctx, m) && prev != StateFinal { // batch 177: serverfinal.go
		b.event(ctx, EventServerFinal, m.ID, "")
	}
	if m.Report == was {
		if isNew && (m.Report.Open() || m.Report.State == StateDisputed) {
			b.render(ctx, m)
		}
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		log.Printf("server results: save %d: %v", id, err)
		return
	}
	b.afterChangeForce(ctx, m, prev, prev == StateFinal)
}

// Decided: a mod or both players (a contest) decided m, or it never counts (skipped, void, expired): the server's results change nothing.
func (m *Match) Decided() bool {
	switch m.Report.State {
	case StatePending, StateWaiting, StateDisputed:
		return false
	case StateFinal:
		return strings.HasPrefix(m.Report.FinalBy, "mod:") || m.Report.FinalBy == FinalByAgreed
	}
	return true
}

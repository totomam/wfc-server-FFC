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

// Batch 198: contesting a result that came by itself (the game server's score, or the modded ROM's). Its post has one button for
// the two players, Contest, for AutoDisputeWindow (24 h). The player says what is right: another score, or that the match doesn't
// count. The post then shows it to the other player:
//
//	Agree                     it applies at once (FinalByAgreed)
//	No, or 24 h of silence    the mods decide; they see both views and the server's score
//	No by the one who asked   it is taken back
//
// Until it is decided the result stands: ratings, XP and brackets go on with it. Who takes a contest back can contest that match once
// more in the same 24 hours (each player for themselves, so nobody can use up the other's). How often a player did it in the last 30 days is shown to the mods, so somebody who contests every loss stands out.

const schema198 = `
ALTER TABLE matches ADD COLUMN IF NOT EXISTS contest_by text NOT NULL DEFAULT '';
ALTER TABLE matches ADD COLUMN IF NOT EXISTS contest_claim text NOT NULL DEFAULT '';
ALTER TABLE matches ADD COLUMN IF NOT EXISTS contest_at timestamptz;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS contest_state text NOT NULL DEFAULT '';
-- contest_backs: who took a contest back, one side (a | b) each time.
ALTER TABLE matches ADD COLUMN IF NOT EXISTS contest_backs text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS matches_contest_by_idx ON matches (contest_by) WHERE contest_by <> '';
-- no_record: the server has no recording of the session, so there is nothing to wait for. server_quit: the player (a | b) whose
-- console vanished in the last battle.
ALTER TABLE matches ADD COLUMN IF NOT EXISTS no_record boolean NOT NULL DEFAULT false;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS server_quit text NOT NULL DEFAULT '';
-- total: how many battles the server's record has (NULL = an older server doesn't say).
ALTER TABLE server_games ADD COLUMN IF NOT EXISTS total int;
-- A give-up names its winner itself: it is no guess (checked 2026-12-31 with every recorded one).
UPDATE server_games SET guessed = false WHERE guessed AND end_type = 'giveup';
`

const (
	ContestOpen   = "open"   // the other player is asked
	ContestAgreed = "agreed" // they agreed, or the server's newer results say the same
	ContestNo     = "no"     // they said no: with the mods
	ContestSilent = "silent" // they said nothing for ContestWindow: with the mods
	ContestBack   = "back"   // taken back
	ContestMod    = "mod"    // a mod decided the match while the other player was asked

	ContestWindow = 24 * time.Hour
	contestTries  = 2  // how often a player can contest one match, when they take it back in between
	contestDays   = 30 // the mods see how often a player contested in this many days
	contestMany   = 3  // from this many on

	contestLabel       = "Contest"
	contestModalPrefix = "contest:"
	contestOther       = "other"

	EventContest       = "contest"
	EventContestAgreed = "contest_agreed"
)

// ---------------------------------------------------------------- rules (pure)

// ContestOpen: the other player is asked now.
func (r *Report) ContestOpen() bool { return r.State == StateFinal && r.ContestState == ContestOpen }

// contestLeftFor: nobody's contest is open or settled, and side has a try left.
func (r *Report) contestLeftFor(side string) bool {
	return (r.ContestState == "" || r.ContestState == ContestBack) && strings.Count(r.ContestBacks, side) < contestTries
}

// contestLeft: contestLeftFor one of the players: the post keeps its button.
func (r *Report) contestLeft() bool { return r.contestLeftFor(ClaimA) || r.contestLeftFor(ClaimB) }

// CanContest: side can contest the result at now.
func (r *Report) CanContest(side string, now time.Time) bool {
	return r.CanDisputeAuto(now) && r.contestLeftFor(side)
}

// Contest: player user, who is side, says the result should be claim.
func (r *Report) Contest(side, user, claim string, now time.Time) bool {
	if _, ok := ParseClaim(claim); !ok && claim != ClaimDNF || !r.CanContest(side, now) || claim == r.Outcome || SameScore(claim, r.Outcome) {
		return false
	}
	r.ContestBy, r.ContestClaim, r.ContestAt, r.ContestState = user, claim, now, ContestOpen
	return true
}

// AgreeContest: the other player agrees: what the contest says is the result now. FinalAt stays: the match isn't newer.
func (r *Report) AgreeContest() bool {
	if !r.ContestOpen() {
		return false
	}
	r.Outcome, r.FinalBy, r.ContestState = r.ContestClaim, FinalByAgreed, ContestAgreed
	return true
}

// ContestToMods: the contest goes to the mods because of why (ContestNo, ContestSilent): claim A is the result that stands, claim B
// what the player says instead.
func (r *Report) ContestToMods(why string, now time.Time) bool {
	if !r.ContestOpen() {
		return false
	}
	r.ClaimA, r.ClaimB, r.ContestState = r.Outcome, r.ContestClaim, why
	r.State, r.DisputedAt, r.DisputedBy = StateDisputed, now, r.ContestBy
	r.Outcome, r.FinalBy, r.FinalAt = "", "", time.Time{}
	return true
}

// closeContest: a mod decided the match.
func (r *Report) closeContest() {
	if r.ContestState == ContestOpen {
		r.ContestState = ContestMod
	}
}

// contestDNFLabel: the button for a match that has no result, for players and mods.
const contestDNFLabel = "It doesn't count"

// contestText: what a contest says, on posts: "the score was @A 1–2 @B" or "it doesn't count".
func contestText(m *Match, claim string) string {
	if claim == ClaimDNF {
		return "it doesn't count"
	}
	return "the score was " + claimText(m, claim)
}

// contestSays: the same as side reads it: "you lost 1–2", "it was a draw 2–2" or "it doesn't count". No tier: a contest never changes it.
func contestSays(side, claim string) string {
	sc, ok := ParseClaim(claim)
	if !ok {
		return "it doesn't count"
	}
	t := saysText(side, sc.Claim())
	if sc.A == sc.B {
		t = "it was " + t
	}
	return t
}

// ContestLine: the post's lines while the other player is asked.
func ContestLine(m *Match) string {
	r := m.Report
	return fmt.Sprintf("**%s says %s.**\n%s: select **Agree** or **No**. Without an answer the mods decide %s. Until then this result stands.",
		mention(r.ContestBy), contestText(m, r.ContestClaim), mention(OtherPlayer(m, SideOf(m, r.ContestBy))), ts(r.ContestAt.Add(ContestWindow), "R"))
}

// contestNr: which contest of the match this is; every one after the first follows one that was taken back. The answer buttons carry
// it, so an answer is only taken for the contest it was shown with.
func (r *Report) contestNr() int { return len(r.ContestBacks) }

func contestAnswerID(m *Match, act string) string {
	return fmt.Sprintf("rep:%d:%s%d", m.ID, act, m.Report.contestNr())
}

// parseContestAnswer: "cyes0" -> "cyes", 0. An id without a number is answered as an outdated one (-1). ok = false: something else.
func parseContestAnswer(answer string) (act string, nr int, ok bool) {
	for _, act := range []string{"cyes", "cno"} {
		if n, found := strings.CutPrefix(answer, act); found {
			if n == "" {
				return act, -1, true
			}
			nr, err := strconv.Atoi(n)
			return act, nr, err == nil && nr >= 0
		}
	}
	return "", 0, false
}

// ContestButtons: Agree and No on the post.
func ContestButtons(m *Match) []discordgo.MessageComponent {
	return buttonRow(
		discordgo.Button{Label: "Agree", Style: discordgo.SuccessButton, CustomID: contestAnswerID(m, "cyes")},
		discordgo.Button{Label: "No", Style: discordgo.SecondaryButton, CustomID: contestAnswerID(m, "cno")})
}

func takeBackButton(m *Match) []discordgo.MessageComponent {
	return buttonRow(discordgo.Button{Label: "Take it back", Style: discordgo.SecondaryButton, CustomID: contestAnswerID(m, "cno")})
}

// ContestScores: the scores side can pick: every other way the same battles can have ended, their own wins first.
func ContestScores(m *Match, side string) []discordgo.SelectMenuOption {
	var out []discordgo.SelectMenuOption
	now, _ := ParseClaim(m.Report.Outcome)
	for n, won := now.A+now.B, now.A+now.B; won >= 0 && n < 24; won-- {
		claim := ScoreClaim(side, won, n-won, now.D)
		if _, ok := ParseClaim(claim); !ok || SameScore(claim, m.Report.Outcome) {
			continue
		}
		t := saysText(side, claim)
		out = append(out, discordgo.SelectMenuOption{Label: label(strings.ToUpper(t[:1]) + t[1:]), Value: claim})
	}
	return append(out, discordgo.SelectMenuOption{Label: "Another score…", Value: contestOther})
}

// ContestCard: the private card behind Contest, for side; otherName: the other player.
func ContestCard(m *Match, side, otherName string) (string, []discordgo.MessageComponent) {
	ids := strconv.FormatInt(m.ID, 10)
	tries := "You can take it back once and contest again."
	if strings.Contains(m.Report.ContestBacks, side) {
		tries = "This is your last try for this match."
	}
	return fmt.Sprintf("**What's wrong with match `#%d`?**\nThe %s score: %s.\nPick what's right. %s has to agree, or the mods decide.\n"+
			"-# %s", m.ID, autoScoreBy(m), saysText(side, m.Report.Outcome), otherName, tries),
		[]discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
				CustomID: "rep:" + ids + ":cpick", Placeholder: "The right score", Options: ContestScores(m, side)}}},
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: contestDNFLabel, Style: discordgo.DangerButton, CustomID: "rep:" + ids + ":cvoid"},
				discordgo.Button{Label: "Never mind", Style: discordgo.SecondaryButton, CustomID: "rep:" + ids + ":disputekeep"},
			}},
		}
}

// ContestedText: a press on Contest when that player can't contest it again. ContestOpenText: … while the other one is asked.
const (
	ContestedText   = "You can't contest this result again."
	ContestOpenText = "This result is contested already. Look at the post."
)

// ContestTooLateText: Contest after the 24 hours.
const ContestTooLateText = "The 24 hours to contest this result are over. A mod can still fix it: ask one."

// contestRefusedText: why the result can't be contested.
func contestRefusedText(r Report, now time.Time) string {
	switch {
	case r.ContestOpen():
		return ContestOpenText
	case r.State == StateFinal && r.ContestState != "" && r.ContestState != ContestBack && !strings.HasPrefix(r.FinalBy, "mod:"),
		r.State == StateFinal && r.ContestState == ContestBack && now.Before(r.FinalAt.Add(AutoDisputeWindow)) && !strings.HasPrefix(r.FinalBy, "mod:"):
		return ContestedText
	case r.State == StateFinal && !strings.HasPrefix(r.FinalBy, "mod:"):
		return ContestTooLateText
	}
	return ClosedText(r)
}

// ---------------------------------------------------------------- presses

// onContest: the buttons and the menu of a contest, for a player of m (side). answer: dispute (the Contest button, also on posts
// from before), cpick, cvoid, cyes, cno (nr: contestNr of the button).
func (b *Bot) onContest(i *discordgo.InteractionCreate, m *Match, side, answer string, nr int) {
	switch answer {
	case "cyes", "cno":
		b.answerContest(i, m.ID, side, answer == "cyes", nr)
		return
	}
	if !m.Report.CanContest(side, b.now()) {
		b.replyEphemeral(i, contestRefusedText(m.Report, b.now()))
		return
	}
	switch answer {
	case "dispute":
		text, comps := ContestCard(m, side, mention(OtherPlayer(m, side)))
		b.replyEphemeralComps(i, text, comps)
	case "cvoid":
		b.updateComponentMessage(i, "Saving…", nil) // the buttons go at once
		text, comps := b.startContest(m.ID, side, ClaimDNF)
		b.editComponentMessage(i, text, comps)
	case "cpick":
		v := i.MessageComponentData().Values
		if len(v) != 1 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		if v[0] == contestOther {
			form := ScoreModal(m.ID, side, m.Report.Outcome)
			form.CustomID, form.Title = contestModalPrefix+strconv.FormatInt(m.ID, 10), "The right score"
			if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal, Data: b.sayData(i, form)}); err != nil {
				log.Printf("contest form %d: %v", m.ID, err)
			}
			return
		}
		if _, ok := ParseClaim(v[0]); !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.updateComponentMessage(i, "Saving…", nil)
		text, comps := b.startContest(m.ID, side, v[0])
		b.editComponentMessage(i, text, comps)
	}
}

// onContestForm: the form behind "Another score…".
func (b *Bot) onContestForm(i *discordgo.InteractionCreate, d discordgo.ModalSubmitInteractionData) {
	id, err := strconv.ParseInt(strings.TrimPrefix(d.CustomID, contestModalPrefix), 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	v := ModalValues(d.Components)
	mine, theirs, draws, msg := ParseScoreForm(v[fieldMine], v[fieldTheirs], v[fieldDraws])
	if msg != "" {
		b.replyEphemeral(i, msg+" Select **"+contestLabel+"** again to fix it.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, matchReadText(err))
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, NotYourMatchText(m))
		return
	}
	b.ackUpdate(i)
	text, comps := b.startContest(id, side, ScoreClaim(side, mine, theirs, draws))
	b.editReplyComps(i, text, comps)
}

// startContest saves side's contest of match id and tells the other player; the answer for the player who contests, with **Take it
// back** while the other one is asked.
func (b *Bot) startContest(id int64, side, claim string) (string, []discordgo.MessageComponent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return matchReadText(err), nil
	}
	if _, ok := ParseClaim(claim); ok {
		if SameScore(claim, m.Report.Outcome) {
			return "That's the score it has already. Nothing was changed.", nil
		}
		claim = ClaimWithTier(claim, m.Tier())
	}
	me, other, now := m.A, OtherPlayer(m, side), b.now()
	if side == ClaimB {
		me = m.B
	}
	if !m.Report.Contest(side, me, claim, now) {
		return contestRefusedText(m.Report, now), nil
	}
	prev := m.Report.State
	if IsTombstone(other) { // nobody there to agree
		m.Report.ContestToMods(ContestSilent, now)
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		log.Printf("contest %d: %v", id, err)
		return "Couldn't save that. Try again.", nil
	}
	b.event(ctx, EventContest, m.ID, "")
	if m.Report.State != prev {
		b.afterChange(ctx, m, prev)
		return "Sent to the mods. Until they decide, the result stands.", nil
	}
	b.render(ctx, m)
	b.contestPing(ctx, m, me, other)
	return fmt.Sprintf("Sent. %s can agree on the post. If not, the mods decide. Until then the result stands.", mention(other)),
		takeBackButton(m)
}

// ContestPingText: the reply under the post for the other player.
func ContestPingText(m *Match, other, meName string) string {
	says := contestSays(SideOf(m, other), m.Report.ContestClaim) + fmt.Sprintf(" in match `#%d`", m.ID)
	if m.Report.ContestClaim == ClaimDNF {
		says = fmt.Sprintf("match `#%d` doesn't count", m.ID)
	}
	return fmt.Sprintf("%s: %s says %s. Select **Agree** or **No** on the post. Without an answer the mods decide %s.",
		mention(other), meName, says, ts(m.Report.ContestAt.Add(ContestWindow), "R"))
}

// contestPing tells other, once, that their match is contested: a reply under the post in their home server.
func (b *Bot) contestPing(ctx context.Context, m *Match, me, other string) {
	home := b.homeOf(ctx, other)
	posts, err := b.store.Posts(ctx, m.ID)
	if err != nil {
		log.Printf("contest %d: posts: %v", m.ID, err)
		return
	}
	for _, p := range posts {
		if p.Kind != "battle" || p.GuildID != home || p.MessageID == "" {
			continue
		}
		if _, err := b.postMessage(p.ChannelID, &discordgo.MessageSend{Content: ContestPingText(m, other, escapeName(b.displayName(home, me))) + b.jaLine(jaPostLines.asked, other),
			AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{other}},
			Reference:       &discordgo.MessageReference{MessageID: p.MessageID, ChannelID: p.ChannelID, GuildID: home, FailIfNotExists: boolPtr(false)}}); err != nil {
			log.Printf("contest %d: ping: %v", m.ID, err)
		}
		return
	}
}

// answerContest: Agree or No on the post, or on a private card (from My matches, or **Take it back**), which then shows the answer.
func (b *Bot) answerContest(i *discordgo.InteractionCreate, id int64, side string, yes bool, nr int) {
	if fromEphemeral(i) {
		b.updateComponentMessage(i, "Saving…", nil)
		text, comps := b.applyContestAnswer(id, side, yes, nr)
		b.editComponentMessage(i, text, comps)
		return
	}
	b.ackUpdate(i)
	text, comps := b.applyContestAnswer(id, side, yes, nr)
	if comps == nil {
		b.followup(i, text)
		return
	}
	b.followupComps(i, text, comps)
}

// contestChanged: the answer to a press on a button of another contest than the open one: nothing was saved, and what is asked now.
func contestChanged(m *Match, side string) (string, []discordgo.MessageComponent) {
	comps := ContestButtons(m)
	if SideOf(m, m.Report.ContestBy) == side {
		comps = takeBackButton(m)
	}
	return truncRunes("**That changed in the meantime.** Nothing was saved. Now it is:\n"+BattleText(m), 1990), comps
}

// openContestAnswer: "ux:ans:<match>" on My matches: what the post says, with Agree and No, as a new private message (the list stays).
func (b *Bot) openContestAnswer(i *discordgo.InteractionCreate, rest string) {
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	switch {
	case err != nil:
		b.replyEphemeral(i, matchReadText(err))
	case SideOf(m, i.Member.User.ID) == "":
		b.replyEphemeral(i, NotYourMatchText(m))
	case !ContestAsks(m, i.Member.User.ID):
		b.replyEphemeral(i, "That was decided already.")
	default:
		b.replyEphemeralComps(i, truncRunes(BattleText(m), 1990), ContestButtons(m))
	}
}

// applyContestAnswer saves side's answer to contest nr of match id. The buttons it returns are only there when another contest is open.
func (b *Bot) applyContestAnswer(id int64, side string, yes bool, nr int) (string, []discordgo.MessageComponent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return matchReadText(err), nil
	}
	r := &m.Report
	switch {
	case r.State == StateFinal && r.ContestState == ContestBack:
		return "That was taken back already. The result stands.", nil
	case r.State == StateFinal && !r.ContestOpen():
		return "That was decided already. Look at the post.", nil
	case !r.ContestOpen():
		return ClosedText(*r), nil
	case nr != r.contestNr():
		return contestChanged(m, side)
	}
	mine, prev, text := SideOf(m, r.ContestBy) == side, r.State, ""
	switch {
	case mine && yes:
		return "You said that yourself. " + mention(OtherPlayer(m, side)) + " has to agree.", nil
	case mine:
		r.ContestState = ContestBack
		r.ContestBacks += side
		text = "Taken back. The result stands."
		if r.CanContest(side, b.now()) {
			text += " You can contest it once more. It closes " + ts(r.FinalAt.Add(AutoDisputeWindow), "R") + "."
		}
	case yes:
		r.AgreeContest()
		text = "The result was changed."
	default:
		r.ContestToMods(ContestNo, b.now())
		text = "The mods decide now. Until then the result stands. You'll see their decision on the post."
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		log.Printf("contest %d: %v", id, err)
		return "Couldn't save that. Try again.", nil
	}
	switch {
	case mine:
		b.render(ctx, m)
	case yes:
		b.event(ctx, EventContestAgreed, m.ID, "")
		b.afterChangeForce(ctx, m, prev, true)
	default:
		b.afterChange(ctx, m, prev)
	}
	return text, nil
}

// ---------------------------------------------------------------- time, and what the mods see

// OpenContests: the contests the other player didn't answer since before.
func (s *Store) OpenContests(ctx context.Context, before time.Time) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' AND contest_state = $1 AND contest_at <= $2 ORDER BY id`, ContestOpen, before)
}

// tickContests sends the unanswered contests to the mods.
func (b *Bot) tickContests(now time.Time) {
	ctx, cancel := b.ctx()
	ms, err := b.store.OpenContests(ctx, now.Add(-ContestWindow))
	cancel()
	if err != nil {
		log.Printf("contests: %v", err)
		return
	}
	for _, m := range ms {
		b.contestOver(m.ID, now)
	}
}

func (b *Bot) contestOver(id int64, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil || now.Before(m.Report.ContestAt.Add(ContestWindow)) {
		return
	}
	prev := m.Report.State
	if !m.Report.ContestToMods(ContestSilent, now) {
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		log.Printf("contest %d: %v", id, err)
		return
	}
	b.afterChange(ctx, m, prev)
}

// Contests: how many results player id contested since then (not the ones taken back), and how many of their matches got a
// result by themselves in that time.
func (s *Store) Contests(ctx context.Context, id string, since time.Time) (contested, all int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE contest_by = $1 AND contest_state <> $3), count(*) FROM matches
		WHERE (a_discord = $1 OR b_discord = $1) AND ended_at >= $2 AND (final_by IN ($4, $5) OR contest_by <> '')`,
		id, since, ContestBack, FinalByServer, FinalByModded).Scan(&contested, &all)
	return contested, all, err
}

// contestNote: a line for the mods about a player who contests a lot ("" = not).
func (b *Bot) contestNote(ctx context.Context, m *Match) string {
	who := m.Report.ContestBy
	if !m.Report.Contested() || who == "" || b.store == nil {
		return ""
	}
	n, all, err := b.store.Contests(ctx, who, b.now().AddDate(0, 0, -contestDays))
	if err != nil {
		log.Printf("contests of a player: %v", err)
		return ""
	}
	if n < contestMany {
		return ""
	}
	return fmt.Sprintf("\n• %s contested %d of their %s in the last %d days", mention(who), n, plural(all, "result", "results"), contestDays)
}

// contestViews: what both players say, for the mods.
func contestViews(m *Match) string {
	r := m.Report
	t := fmt.Sprintf("\n• %s says %s", mention(r.DisputedBy), contestText(m, r.ClaimB))
	if r.ClaimB == ClaimNone { // from before batch 198
		return fmt.Sprintf("\n• %s says it's wrong", mention(r.DisputedBy))
	}
	other := mention(OtherPlayer(m, SideOf(m, r.DisputedBy)))
	switch r.ContestState {
	case ContestNo:
		t += "\n• " + other + " says no"
	case ContestSilent:
		t += "\n• " + other + " didn't answer"
	}
	return t
}

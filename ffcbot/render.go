package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bwmarrin/discordgo"
)

// Text and buttons for posts. Pure (render_test.go).

func mention(id string) string {
	if IsTombstone(id) {
		return "(deleted player)"
	}
	return "<@" + id + ">"
}

func ts(t time.Time, style string) string { return fmt.Sprintf("<t:%d:%s>", t.Unix(), style) }

// signed: "+16" / "−16" (U+2212, as in the owner's example) / "±0".
func signed(n int) string {
	switch {
	case n > 0:
		return "+" + strconv.Itoa(n)
	case n < 0:
		return "−" + strconv.Itoa(-n)
	}
	return "±0"
}

func minutes(s int) string {
	m := (s + 30) / 60
	if m < 1 {
		return "under a minute"
	}
	if m == 1 {
		return "1 min"
	}
	return strconv.Itoa(m) + " min"
}

// plural: "1 draw" / "2 draws".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// scoreText: "@A 3–2 @B (1 draw)" in the session's A/B frame.
func scoreText(m *Match, sc Score) string {
	t := fmt.Sprintf("%s %d–%d %s", mention(m.A), sc.A, sc.B, mention(m.B))
	if sc.D > 0 {
		t += " (" + plural(sc.D, "draw", "draws") + ")"
	}
	return t
}

// claimText: what a claim says, for the waiting line and the mod queue (batch 44: with its tier, "… (A tier)").
func claimText(m *Match, claim string) string {
	return claimTextVs(m, claim, ClaimNone)
}

// resultText: claimText of a decided match's result, "it doesn't count" when it was taken out.
func resultText(m *Match) string {
	if m.Report.State == StateVoid || m.Report.takenOut() {
		return "it doesn't count"
	}
	return claimText(m, m.Report.Outcome)
}

// claimTextVs is claimText next to the other player's claim: when only the other one has a tier, this one says
// "(no tier)" so the difference shows (batch 44).
func claimTextVs(m *Match, claim, other string) string {
	if claim == ClaimDNF {
		return "it didn't finish"
	}
	if sc, ok := ParseClaim(claim); ok {
		return scoreText(m, sc) + tierNote(claim, other)
	}
	return "nothing yet"
}

// onlyWinner: an answer that only says who won ("I won" is saved as 1–0): nobody gave an exact score. A tournament set
// has no such answer.
func onlyWinner(m *Match, claim string) bool {
	sc, ok := ParseClaim(claim)
	return ok && m.TID == 0 && sc.Total() == 1
}

// reportedText is claimTextVs for what a player answered: "@A won" when they only said who won.
func reportedText(m *Match, claim, other string) string {
	if !onlyWinner(m, claim) {
		return claimTextVs(m, claim, other)
	}
	t := "a draw"
	switch w, _ := winner(claim); w {
	case 1:
		t = mention(m.A) + " won"
	case -1:
		t = mention(m.B) + " won"
	}
	return t + tierNote(claim, other)
}

// pendingText: what to do while nobody has answered.
func pendingText(m *Match) string {
	const report = "Select **Report score**: who won more battles?"
	if l := serverOfferLine(m); l != "" { // batch 172
		return l + "\nSelect **That's right**, or **Report score** if it's wrong."
	}
	switch s, seen := ParseServerSaw(m.ServerSaw); {
	case seen && m.ServerShown == m.ServerSaw && s.Total() > 0:
		return "\nThe game server saw " + scoreText(m, s.Score) + ", but not who won " + plural(s.Unclear, "more battle", "more battles") + ". " + report
	case seen && m.ServerShown == m.ServerSaw:
		return "\nThe game server can't tell who won. " + report
	case m.NoRecord:
		return "\nThe game server has no recording of this match. " + report
	case m.Reminder == ReminderStale:
		return "\n" + report
	}
	return "\nThe game server's score shows here by itself, usually by " + ts(m.EndedAt.Add(serverScoreWithin), "t") + ". Not here by then? " + report
}

// tierNote: " (A tier)" for a claim with a tier; " (no tier)" when only other has one; "" otherwise.
func tierNote(claim, other string) string {
	if t := ClaimTier(claim); t != "" {
		return " (" + TierName(t) + ")"
	}
	if ClaimTier(other) != "" {
		return " (no tier)"
	}
	return ""
}

// BattleText renders a #battle-reports post for one session.
func BattleText(m *Match) string {
	vs := mention(m.A) + " vs " + mention(m.B)
	ref := fmt.Sprintf(" · `#%d`", m.ID)
	r := m.Report
	// Batch 20: the head line carries the match number; the next line is the action; why comes last, if at all.
	head := battleHead(m)
	switch r.State {
	case StatePending:
		t := head + pendingText(m)
		if m.Reminder == ReminderStale {
			t += "\n" + iconPrefix("ui_timer") + "Nobody has answered yet. This match is dropped " + ts(r.ExpiresAt(), "R") + "."
		}
		return t
	case StateWaiting:
		if r.Mismatch() {
			// Batch 53 (wording audit W16-W18): "final", not "counts"; a mod decides only if they still differ.
			return fmt.Sprintf("%s\n%s says %s · %s says %s%s\nScores differ. Agree with one, or fix yours. "+
				"A mod decides %s if they still differ.", head, mention(m.A), reportedText(m, r.ClaimA, r.ClaimB), mention(m.B), reportedText(m, r.ClaimB, r.ClaimA),
				serverOfferLine(m), ts(r.FirstAt.Add(r.Window()), "R"))
		}
		who, silent, claim := m.A, m.B, r.ClaimA
		if r.ClaimA == ClaimNone {
			who, silent, claim = m.B, m.A, r.ClaimB
		}
		return fmt.Sprintf("%s\n%s says %s.\n%s: select "+iconText("ui_check", "**Agree**")+", or **Report score** if it's wrong. Otherwise it becomes final %s.", head,
			mention(who), reportedText(m, claim, ClaimNone), mention(silent), ts(r.FirstAt.Add(r.Window()), "R")) + serverOfferLine(m)
	case StateDisputed:
		if r.DisputedBy != "" {
			return iconPrefix("ui_warn") + vs + " · " + mention(r.DisputedBy) + " says the " + autoScoreBy(m) + " score is wrong: waiting for a mod" + ref +
				"\nUntil then " + reportedResult(m) + " stands."
		}
		return iconPrefix("ui_warn") + vs + " · scores differ: waiting for a mod" + ref + serverOfferLine(m)
	case StateExpired:
		return iconPrefix("ui_timer") + vs + " · dropped: nobody answered" + ref
	case StateVoid:
		return vs + " · doesn't count · no rating change" + ref
	case StateSkipped:
		return vs + " · not posted" + ref // never shown: a skipped match has no post
	case StateFinal:
		if r.Outcome == ClaimDNF {
			what := "didn't finish"
			switch {
			case noBattlePlayed(m):
				what = "no battle was played"
			case m.Report.takenOut():
				what = "doesn't count"
			}
			t := vs + " · " + what + " · no rating change" + ref
			if n := finalNotes(m); n != "" {
				t += "\n" + n
			}
			return t
		}
		sc, ok := ParseClaim(r.Outcome)
		if !ok {
			return vs + ref
		}
		t := FinalLine(m, sc) + ref
		if l := TierLine(m, mention(m.A), mention(m.B), signed); l != "" { // batch 44
			t += "\n" + l
		}
		if n := finalNotes(m); n != "" {
			t += "\n" + n
		}
		return t
	}
	return vs + ref
}

// reportedResult: the result of a contested match that stands until a mod decides.
func reportedResult(m *Match) string {
	claim, _ := m.Result()
	return claimText(m, claim)
}

// finalNotes: how a final score came about, when not from the players' answers: the game server or the modded ROM (with how long it
// can be contested, or the contest itself), a contest both agreed on, or a mod who entered it. "" otherwise.
func finalNotes(m *Match) string {
	r := m.Report
	var notes []string
	switch {
	case noBattlePlayed(m):
	case r.FinalBy == FinalByServer || r.FinalBy == FinalByModded:
		if m.ServerQuit != "" && r.FinalBy == FinalByServer {
			left, won := m.A, m.B
			if m.ServerQuit == ClaimB {
				left, won = m.B, m.A
			}
			notes = append(notes, fmt.Sprintf("%s left the last battle, so %s won it.", mention(left), mention(won)))
		}
		if r.ContestOpen() {
			notes = append(notes, ContestLine(m))
			break
		}
		t := "Score from the " + autoScoreBy(m) + "."
		if !m.AutoWindowDone && r.contestLeft() {
			t += " Wrong? Select **" + contestLabel + "**. It closes " + ts(r.FinalAt.Add(AutoDisputeWindow), "R") + "."
		}
		notes = append(notes, t)
	case r.FinalBy == FinalByAgreed:
		notes = append(notes, "Changed: both players agreed.")
	}
	if strings.HasPrefix(r.FinalBy, "mod:") && r.Outcome == ClaimDNF {
		notes = append(notes, "Decided by a mod.")
	} else if strings.HasPrefix(r.FinalBy, "mod:") && r.ClaimA == ClaimNone && r.ClaimB == ClaimNone {
		notes = append(notes, "Entered by a mod.")
	}
	return strings.Join(notes, "\n")
}

// battleHead: the post's head line, "**@A vs @B** · <time> · 12 min · `#7`" (both players mentioned: the post's
// pings, batch 21: each in their home server only).
func battleHead(m *Match) string {
	// Batch 55 (U22): the short time ("8:15 PM", in each reader's own zone; the post itself carries the date), so
	// the head line fits on a phone.
	return iconPrefix("ui_vs") + fmt.Sprintf("**%s vs %s** · %s · %s · `#%d`", mention(m.A), mention(m.B), ts(m.StartedAt, "t"), minutes(m.DurationS), m.ID)
}

// FinalLine: "@W won 3–2 vs @L (1 draw) · @W 1032 (+16) · @L 984 (−16)" for a decided session (winner = more
// battle wins), "@A drew 2–2 vs @B (1 draw) · @A … · @B …" for a drawn one. Not rated (batch 16: plain words): a tournament
// set, a daily cap (which one: CapKind), or the replay that hasn't run yet (it is retried every minute).
func FinalLine(m *Match, sc Score) string {
	draws := ""
	if sc.D > 0 {
		draws = " (" + plural(sc.D, "draw", "draws") + ")"
	}
	w, l, ww, lw, dw, dl, rw, rl := m.A, m.B, sc.A, sc.B, m.DeltaA, m.DeltaB, m.AfterA, m.AfterB
	if sc.B > sc.A {
		w, l, ww, lw, dw, dl, rw, rl = m.B, m.A, sc.B, sc.A, m.DeltaB, m.DeltaA, m.AfterB, m.AfterA
	}
	var line string
	if ww == lw {
		line = fmt.Sprintf("%s drew %d–%d vs %s%s", mention(m.A), sc.A, sc.B, mention(m.B), draws)
	} else {
		line = fmt.Sprintf("%s won %d–%d vs %s%s", mention(w), ww, lw, mention(l), draws)
	}
	if !m.Rated {
		switch {
		case m.TID != 0 && !m.TRated:
			return line + " (tournament set: no rating change)"
		case m.Capped:
			return line + " " + CapText(m.CapKind)
		}
		return line + " (ratings update in a minute)"
	}
	return line + fmt.Sprintf(" · %s %d (%s) · %s %d (%s)", mention(w), Shown(rw), signed(dw), mention(l), Shown(rl), signed(dl))
}

// BattleButtons: the post's buttons. nameA/nameB (display names in that server) label the Agree buttons (batch 16):
// once a player reported, the other can agree with that score in one press ("agreea" = agree with A's answer, only
// B can press it; "agreeb" the other way round).
// CapText: why a final match didn't count for rating (a daily limit), in plain words.
func CapText(kind string) string {
	// Batch 20: the limits themselves are explained in /help Rating only.
	switch kind {
	case CapPair:
		// Batch 53 (wording audit W26): one short form, "Not rated: …".
		return "(not rated: daily limit for you two)"
	case CapPlayer:
		return "(not rated: one of you reached today's limit)"
	case CapPairWeek: // batch 42
		return "(not rated: weekly limit for you two)"
	case CapOrigin: // batch 42
		return "(not rated; a mod can tell you why)"
	case CapSamePerson: // batch 48
		return "(not rated; a mod can tell you why)"
	}
	return "(not rated: daily limit)"
}

func BattleButtons(m *Match, nameA, nameB string) []discordgo.MessageComponent {
	id := strconv.FormatInt(m.ID, 10)
	if m.Report.ContestOpen() {
		return ContestButtons(m.ID)
	}
	if by := m.Report.FinalBy; m.Report.State == StateFinal && (by == FinalByModded || by == FinalByServer) && !m.AutoWindowDone && m.Report.contestLeft() &&
		!noBattlePlayed(m) {
		return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: contestLabel, Style: discordgo.SecondaryButton, CustomID: "rep:" + id + ":dispute"},
		}}}
	}
	if !m.Report.Open() {
		return []discordgo.MessageComponent{}
	}
	row := []discordgo.MessageComponent{}
	r := m.Report
	both := r.ClaimA != ClaimNone && r.ClaimB != ClaimNone
	if r.ClaimA != ClaimNone && r.ClaimA != r.ClaimB {
		row = append(row, discordgo.Button{Label: AgreeLabel(r.ClaimA, nameA, nameB, nameA, both, onlyWinner(m, r.ClaimA)), Style: discordgo.SuccessButton, CustomID: "rep:" + id + ":agreea"})
	}
	if r.ClaimB != ClaimNone && r.ClaimA != r.ClaimB {
		row = append(row, discordgo.Button{Label: AgreeLabel(r.ClaimB, nameA, nameB, nameB, both, onlyWinner(m, r.ClaimB)), Style: discordgo.SuccessButton, CustomID: "rep:" + id + ":agreeb"})
	}
	if btn, ok := serverOfferButton(m); ok { // batch 172
		row = append(row, btn)
	}
	// Batch 55 (U8): "Didn't finish" is on the who-won card (Report score), so the post keeps only Agree and Report
	// score. A tournament set has no card (Report score opens the battle form), so its post keeps the button.
	row = append(row, discordgo.Button{Label: "Report score", Style: discordgo.PrimaryButton, CustomID: "rep:" + id + ":score"})
	if m.TID != 0 {
		row = append(row, discordgo.Button{Label: "Didn't finish", Style: discordgo.SecondaryButton, CustomID: "rep:" + id + ":dnf"})
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
}

// AgreeLabel: "✓ Agree: Nate 3–2 Tyra" (the claim in the A/B frame, plain names); with both answers on the post,
// "✓ Agree with Tyra: Nate 2–3 Tyra" says whose answer it is. The check mark is part of the label (a button's emoji
// must be a real emoji). At most 80 characters (Discord's limit), the check mark included.
//
// Batch 44: Agree means the score AND the tier: a claim with a tier ends in " · A tier", which is never cut (long
// names are): "✓ Agree: Nate 3–1 Tyra · A tier".
//
// winnerOnly (onlyWinner): "✓ Agree: Nate won", as nobody gave a score.
func AgreeLabel(claim, nameA, nameB, by string, both, winnerOnly bool) string {
	what := "didn't finish"
	nameA, nameB, by = truncRunes(nameA, 20), truncRunes(nameB, 20), truncRunes(by, 20)
	if sc, ok := ParseClaim(claim); ok {
		what = fmt.Sprintf("%s %d–%d %s", nameA, sc.A, sc.B, nameB)
		if sc.D > 0 {
			what += " (" + plural(sc.D, "draw", "draws") + ")"
		}
		switch {
		case !winnerOnly:
		case sc.A > sc.B:
			what = nameA + " won"
		case sc.B > sc.A:
			what = nameB + " won"
		default:
			what = "a draw"
		}
	}
	text := "Agree: " + what
	if both {
		text = "Agree with " + by + ": " + what
	}
	if t := ClaimTier(claim); t != "" {
		tail := " · " + TierName(t)
		return truncRunes(uiButtonLabel("ui_check", text), 80-len([]rune(tail))) + tail
	}
	return uiButtonLabel("ui_check", text)
}

// Score form (Discord modal): custom ids, so the submit handler can find the match and the three boxes.
const (
	scoreModalPrefix = "score:"
	fieldMine        = "mine"
	fieldTheirs      = "theirs"
	fieldDraws       = "draws"
)

// ScoreModal is the form a player fills in after pressing Report score. prev pre-fills it with the player's own
// earlier claim, else the modded ROM's suggestion (both in the A/B frame, shown from the player's point of view).
// No tier (a tournament set); ScoreModalTier is the form from the who-won card, with the tier picked there.
func ScoreModal(matchID int64, side, prev string) *discordgo.InteractionResponseData {
	return scoreModal(matchID, side, prev, "", false)
}

// ScoreModalTier: the score form for a match played in tier ("" = no tier); the tier rides in the form's custom
// id ("score:<match>:<tier>") and shows in its title (batch 44).
func ScoreModalTier(matchID int64, side, prev, tier string) *discordgo.InteractionResponseData {
	return scoreModal(matchID, side, prev, tier, true)
}

// ParseScoreModalID: the match and, for a form from the who-won card, its tier (tiered=false: an old form or a
// tournament set's: no tier). ok=false for a malformed id.
func ParseScoreModalID(id string) (match int64, tier string, ok bool) {
	rest := strings.TrimPrefix(id, scoreModalPrefix)
	ids, code, tiered := strings.Cut(rest, ":")
	n, err := strconv.ParseInt(ids, 10, 64)
	if err != nil {
		return 0, "", false
	}
	if !tiered {
		return n, "", true
	}
	t, okT := parseTierCode(code)
	return n, t, okT
}

func scoreModal(matchID int64, side, prev, tier string, tiered bool) *discordgo.InteractionResponseData {
	var mine, theirs, draws string
	if sc, ok := ParseClaim(prev); ok {
		m, t := sc.A, sc.B
		if side == ClaimB {
			m, t = t, m
		}
		mine, theirs, draws = strconv.Itoa(m), strconv.Itoa(t), strconv.Itoa(sc.D)
	}
	box := func(id, lbl, val string) discordgo.MessageComponent {
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{
			CustomID: id, Label: lbl, Style: discordgo.TextInputShort, Placeholder: "0", Value: val,
			Required: false, MaxLength: 2,
		}}}
	}
	id, title := scoreModalPrefix+strconv.FormatInt(matchID, 10), "Battles won in this set"
	if tiered { // the form from "Add battle counts"
		title = "Exact score"
		id += ":" + tierCode(tier)
		if tier != "" {
			title = "Exact score (" + TierName(tier) + ")" // owner: short (Discord: at most 45)
		}
	}
	return &discordgo.InteractionResponseData{
		CustomID: id,
		Title:    title,
		Components: []discordgo.MessageComponent{
			box(fieldMine, "My wins", mine),
			box(fieldTheirs, "Their wins", theirs),
			box(fieldDraws, "Draws", draws),
		},
	}
}

// ModalValues collects text-input values by custom id from a modal submit's components.
func ModalValues(comps []discordgo.MessageComponent) map[string]string {
	out := map[string]string{}
	var walk func([]discordgo.MessageComponent)
	walk = func(cs []discordgo.MessageComponent) {
		for _, c := range cs {
			switch v := c.(type) {
			case *discordgo.ActionsRow:
				walk(v.Components)
			case discordgo.ActionsRow:
				walk(v.Components)
			case *discordgo.TextInput:
				out[v.CustomID] = v.Value
			case discordgo.TextInput:
				out[v.CustomID] = v.Value
			}
		}
	}
	walk(comps)
	return out
}

// ModQueueText: the #mod-queue post for a disputed session.
func ModQueueText(m *Match) string { return ModQueueTextIn(m, "") }

// ModQueueTextIn is ModQueueText naming the server whose mod decided it (batch 21: the same dispute is in several
// servers' queues; where = "" leaves it out). Batch 43 (owner: plain words): "Score disagreement", "Decided by",
// "Cancelled by"; no match number (the buttons say what each choice does).
func ModQueueTextIn(m *Match, where string) string {
	base := fmt.Sprintf("**Score disagreement:** %s vs %s · played %s · %s\n• %s reported %s\n• %s reported %s", mention(m.A), mention(m.B),
		ts(m.StartedAt, "f"), minutes(m.DurationS), mention(m.A), reportedText(m, m.Report.ClaimA, m.Report.ClaimB), mention(m.B),
		reportedText(m, m.Report.ClaimB, m.Report.ClaimA))
	if m.Report.DisputedBy != "" {
		base = fmt.Sprintf("**A player says this result is wrong:** %s vs %s · played %s · %s\n• The %s score: %s",
			mention(m.A), mention(m.B), ts(m.StartedAt, "f"), minutes(m.DurationS), autoScoreBy(m), claimText(m, m.Report.ClaimA))
		if m.ServerQuit != "" {
			left := m.A
			if m.ServerQuit == ClaimB {
				left = m.B
			}
			base += fmt.Sprintf(" (%s left the last battle)", mention(left))
		}
		base += contestViews(m)
	}
	if claim, ok := ServerClaim(m, ""); m.Report.DisputedBy == "" || !ok || !SameScore(claim, m.Report.ClaimA) { // else it's there already
		base += ServerSawLine(m)
	}
	in := ""
	if where != "" {
		in = " in " + where
	}
	switch m.Report.State {
	case StateDisputed:
		if m.Report.DisputedBy != "" {
			return base + "\nWho is right?"
		}
		return base + "\nWhich score is right?"
	case StateFinal:
		return base + "\n" + iconPrefix("ui_check") + "Decided by " + decidedBy(m.Report.FinalBy) + in + ": " + resultText(m)
	case StateVoid:
		return base + "\n" + iconPrefix("ui_check") + "Decided by " + mention(m.Report.VoidedBy) + in + ": " + resultText(m)
	}
	return base
}

// modQueuePost: the mod queue's copy (note: contestNote), with how to set a score that isn't on the buttons.
func modQueuePost(m *Match, where, note, nameA, nameB string) (string, []discordgo.MessageComponent) {
	text, comps := ModQueueTextIn(m, where)+note, ModQueueButtons(m, nameA, nameB)
	if m.Report.State != StateDisputed {
		return text, comps
	}
	if btn, ok := serverScoreButton(m, nameA, nameB); ok {
		comps = withButton(comps, btn)
	}
	return text + "\n-# Another score: Mod tools → **A score or tier is wrong**.", comps
}

// serverScoreButton: the clear score the game server saw, for the mods, when no answer has it (ok=false = none).
func serverScoreButton(m *Match, nameA, nameB string) (discordgo.Button, bool) {
	claim, ok := ServerClaim(m, "")
	if !ok || SameScore(claim, m.Report.ClaimA) || SameScore(claim, m.Report.ClaimB) {
		return discordgo.Button{}, false
	}
	sc, _ := ParseClaim(claim)
	what := fmt.Sprintf("The server's score is right: %s %d–%d %s", truncRunes(nameA, 16), sc.A, sc.B, truncRunes(nameB, 16))
	return discordgo.Button{Label: label(what), Style: discordgo.SuccessButton, CustomID: "mod:" + strconv.FormatInt(m.ID, 10) + ":" + pickSaw}, true
}

// decidedBy: who decided a match, in the mods' texts.
func decidedBy(finalBy string) string {
	switch finalBy {
	case FinalByServer:
		return "the game server's score"
	case FinalByAgreed:
		return "both players"
	}
	return modOf(finalBy)
}

func modOf(finalBy string) string {
	if id, ok := strings.CutPrefix(finalBy, "mod:"); ok {
		return mention(id)
	}
	return finalBy
}

// claimShort: a claim as the buttons show it, "3–1" (A's wins first, as reported), "3–1, 1 draw" or "didn't finish".
func claimShort(claim string) string {
	if claim == ClaimDNF {
		return "didn't finish"
	}
	sc, ok := ParseClaim(claim)
	if !ok {
		return "none"
	}
	t := fmt.Sprintf("%d–%d", sc.A, sc.B)
	if sc.D > 0 {
		t += ", " + plural(sc.D, "draw", "draws")
	}
	return t
}

// ModQueueButtons: the mod-queue choices while m is disputed; once decided (batch 21: maybe in another server's
// queue) the same buttons, disabled; none for a match that was never disputed. Batch 43 (owner): plain choices,
// "Nate's score (3–1) is right" / "It doesn't count" (batch 198; not next to an answer that says the same).
func ModQueueButtons(m *Match, nameA, nameB string) []discordgo.MessageComponent {
	off := m.Report.State != StateDisputed
	if off && m.Report.State != StateFinal && m.Report.State != StateVoid {
		return []discordgo.MessageComponent{}
	}
	id := strconv.FormatInt(m.ID, 10)
	out := discordgo.Button{Label: contestDNFLabel, Style: discordgo.SecondaryButton, CustomID: "mod:" + id + ":void", Disabled: off}
	if m.Report.DisputedBy != "" {
		row := []discordgo.MessageComponent{
			discordgo.Button{Label: label("The " + autoScoreBy(m) + " score is right"), Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":a", Disabled: off}}
		by := nameA
		if m.Report.DisputedBy == m.B {
			by = nameB
		}
		if sc, ok := ParseClaim(m.Report.ClaimB); ok {
			row = append(row, discordgo.Button{Label: label(fmt.Sprintf("%s is right: %s", truncRunes(by, 16), namesScore(truncRunes(nameA, 16), truncRunes(nameB, 16), sc))),
				Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":b", Disabled: off})
		}
		if m.Report.ClaimB == ClaimDNF { // what the player says is the same
			out.Label = label(truncRunes(by, 16) + " is right: it doesn't count")
		}
		return []discordgo.MessageComponent{discordgo.ActionsRow{Components: append(row, out)}}
	}
	// Batch 44: with a tier in either report, the choice names it. Batch 53 (wording audit M25): the score names both
	// players ("Nate's score is right: Nate 3–1 Tyra · A tier"), so a player B's claim no longer reads as a win.
	tiered := ClaimTier(m.Report.ClaimA) != "" || ClaimTier(m.Report.ClaimB) != ""
	right := func(name, claim string) string {
		what := claimShort(claim)
		if sc, ok := ParseClaim(claim); ok {
			what = fmt.Sprintf("%s %d–%d %s", truncRunes(nameA, 16), sc.A, sc.B, truncRunes(nameB, 16))
			if sc.D > 0 {
				what += ", " + plural(sc.D, "draw", "draws")
			}
			if tiered {
				tn := "no tier"
				if t := ClaimTier(claim); t != "" {
					tn = TierName(t)
				}
				what += " · " + tn
			}
		}
		return label(fmt.Sprintf("%s's score is right: %s", truncRunes(name, 16), what))
	}
	row := []discordgo.MessageComponent{
		discordgo.Button{Label: right(nameA, m.Report.ClaimA), Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":a", Disabled: off},
		discordgo.Button{Label: right(nameB, m.Report.ClaimB), Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":b", Disabled: off},
	}
	if m.Report.ClaimA != ClaimDNF && m.Report.ClaimB != ClaimDNF {
		row = append(row, out)
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
}

func label(s string) string {
	s = plainLabel(s)
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}

// plainLabel takes escapeName's backslashes out again: labels of buttons and menus show no markdown.
func plainLabel(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		if esc {
			if !strings.ContainsRune(escapedRunes, r) {
				b.WriteRune('\\')
			}
			esc = false
		} else if r == '\\' {
			esc = true
			continue
		}
		b.WriteRune(r)
	}
	if esc {
		b.WriteRune('\\')
	}
	return b.String()
}

const escapedRunes = "\\*_`~|>#-[]()<@:"

// escapeName: a display name as plain text (no markdown, no mentions).
func escapeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return ' '
		}
		if unicode.Is(unicode.Cf, r) { // red team 2026-12-14: bidi overrides / zero-width chars reorder or hide text
			return -1
		}
		return r
	}, s)
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(escapedRunes, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	out := b.String()
	if out == "" {
		return "(unknown)"
	}
	return out
}

// LeaderboardText: board rows with names already resolved (names[discord id], plain text; igns[discord id] is shown
// after it when it differs). Record = rated sessions W–L–D. Shows page (1-based) of BoardPage rows; footer for the
// viewer's own place (own = 0: not on the board).
func LeaderboardText(board []*PlayerRating, names map[string]string, limit int) string {
	return LeaderboardPage(board, names, nil, 1, limit, "", 0)
}

// LeaderboardPage is LeaderboardText with in-game names, a page and the viewer's place.
func LeaderboardPage(board []*PlayerRating, names, igns map[string]string, page, per int, viewer string, own int) string {
	return LeaderboardPageOf(board, names, igns, page, per, viewer, own, BoardView{Days: DefaultInactiveDays})
}

// BoardView: the configured inactivity days for the footer (batch 14). The Elo is the single rating (the season
// rating of batch 14 was removed before it went live, batch 16).
type BoardView struct {
	Days int
	Top  bool // batch 31: a post without page buttons (the weekly post): "top N of M" and where the rest is
	// TierTops (batch 44, the weekly post): one short line per tier with rated matches that week, "A tier: #1 Nate",
	// above the footer.
	TierTops []string
}

// LeaderboardPageOf is LeaderboardPage for a BoardView.
func LeaderboardPageOf(board []*PlayerRating, names, igns map[string]string, page, per int, viewer string, own int, v BoardView) string {
	if len(board) == 0 {
		return "Nobody on the leaderboard yet. How to get on it: " + HelpRef(HelpRating) + "."
	}
	pages := (len(board) + per - 1) / per
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	var b strings.Builder
	b.WriteString("**FFC leaderboard** · rating · W–L–D")
	switch {
	case pages > 1 && v.Top:
		fmt.Fprintf(&b, " · top %d of %d", per, len(board))
	case pages > 1:
		fmt.Fprintf(&b, " · page %d/%d", page, pages)
	}
	b.WriteString("\n")
	for i := (page - 1) * per; i < len(board) && i < page*per; i++ {
		p := board[i]
		name := escapeName(names[p.DiscordID])
		if ign := strings.TrimSpace(igns[p.DiscordID]); ign != "" && !strings.EqualFold(ign, strings.TrimSpace(names[p.DiscordID])) {
			name += " (" + escapeName(ign) + ")"
		}
		fmt.Fprintf(&b, "%d. %s · %d · %d–%d–%d\n", i+1, name, Shown(p.Rating), p.Wins, p.Losses, p.Draws)
	}
	if viewer != "" {
		if own > 0 {
			fmt.Fprintf(&b, "You are #%d.\n", own)
		} else {
			b.WriteString("You're not on this board yet.\n")
		}
	}
	if len(v.TierTops) > 0 { // left out rather than cut when the rows are long (the footer must fit)
		if block := strings.Join(v.TierTops, "\n") + "\n"; len([]rune(b.String()+block))+120 <= 1990 {
			b.WriteString(block)
		}
	}
	if pages > 1 && v.Top {
		b.WriteString("-# Everyone: `/leaderboard`. Not listed? See " + HelpRef(HelpRating) + ".")
	} else {
		b.WriteString("-# Not listed? See " + HelpRef(HelpRating) + ".")
	}
	return truncRunes(b.String(), 1990)
}

// truncRunes cuts s to at most n characters (runes, never in the middle of one), with "…" when it was cut.
func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// TopSeason: results by season XP, highest first (ties by id), at most n.
func TopSeason(rs []SeasonResult, n int) []SeasonResult {
	out := append([]SeasonResult(nil), rs...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].XP != out[j].XP {
			return out[i].XP > out[j].XP
		}
		return out[i].DiscordID < out[j].DiscordID
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// SeasonEndText: the season-end post (Discord names as plain text; players with 0 XP are left out). best: BestMoments.
func SeasonEndText(season int, rs []SeasonResult, names, best map[string]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Season %d ended** · top 10 by season XP:\n", season)
	n := 0
	for _, r := range TopSeason(rs, 10) {
		if r.XP <= 0 {
			continue
		}
		n++
		fmt.Fprintf(&b, "%d. %s · Level %d · %d XP", n, escapeName(names[r.DiscordID]), r.Rank, r.XP)
		if m := best[r.DiscordID]; m != "" {
			b.WriteString(" · " + m)
		}
		b.WriteString("\n")
	}
	if n == 0 {
		b.WriteString("Nobody earned XP this season.\n")
	}
	foot := fmt.Sprintf("-# Season %d has started: levels began again at 1. Ratings stay.", season+1)
	return fitLines(strings.TrimSuffix(b.String(), "\n"), 1989-runeLen(foot)) + "\n" + foot // Discord's limit; the last places go first
}

// eventLabels: plain-English names for /stats.
var eventLabels = map[string]string{
	EventLinkStarted: "Link attempts started", EventLinkDone: "Links completed", EventLinkExpired: "Link codes expired",
	EventReportPosted: "Battle posts", EventReportAnswered: "Score reports", EventFinal: "Matches made final",
	EventDisputed: "Score disagreements", EventExpired: "Matches dropped (nobody answered)", EventVoided: "Taken out by mods",
	EventServerFinal: "Made final by the game server's score", EventContest: "Results contested", EventContestAgreed: "Contests both players agreed on",
	EventAutoFinal: "Made final by the modded ROM", EventModCreated: "Entered by mods", EventModScore: "Scores corrected by mods",
	EventServerAgree: "Final scores the same as the game server's", EventServerDiffer: "Final scores that differ from the game server's",
}

// StatsText renders /mod bot stats: the event kinds that happened, in a fixed order.
func StatsText(counts map[string]int) string {
	var b strings.Builder
	b.WriteString("**Bot activity, last 7 days**\n")
	n := 0
	for _, k := range EventKinds {
		if counts[k] > 0 {
			fmt.Fprintf(&b, "%s: %d\n", eventLabels[k], counts[k])
			n++
		}
	}
	if n == 0 {
		b.WriteString("Nothing happened.")
	}
	return strings.TrimRight(b.String(), "\n")
}

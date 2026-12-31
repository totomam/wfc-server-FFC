package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Tournament texts and buttons. Pure (tournament_test.go).

// RoundLabel: "Winners R1", "Losers R3", "Grand final", "Second grand final", "Round 2".
func RoundLabel(m *TMatch) string {
	switch m.Bracket {
	case BracketWinners:
		return fmt.Sprintf("Winners R%d", m.Round)
	case BracketLosers:
		return fmt.Sprintf("Losers R%d", m.Round)
	case BracketFinal:
		return "Grand final"
	case BracketReset:
		return "Second grand final"
	}
	return fmt.Sprintf("Round %d", m.Round)
}

// roundLabelLong: RoundLabel for players, "Winners round 1" (batch 53, wording audit W85; RoundLabel stays short
// for the bracket's code block and the pickers).
func roundLabelLong(m *TMatch) string {
	return strings.Replace(RoundLabel(m), " R", " round ", 1)
}

// FormatLabel: "Double elimination" / "Swiss" / "Round robin" (batch 53, wording audit W87: capitalised).
func FormatLabel(f string) string {
	switch f {
	case FormatSwiss:
		return "Swiss"
	case FormatRoundRobin:
		return "Round robin"
	}
	return "Double elimination"
}

// MatchLabel: the tournament line on a battle-report post. server (the tournament's server name, "" if unknown) is
// shown because battle reports are posted in other servers too, while the bracket lives in its own server.
func MatchLabel(t *Tournament, m *TMatch, server string) string {
	name := "**" + escapeName(t.Name) + "**"
	if server != "" {
		name += " (" + escapeName(server) + ")"
	}
	return fmt.Sprintf("Tournament set %d: %s · %s · best of %d", m.Key+1, name, roundLabelLong(m), t.bo(m)) // batch 53 (wording audit W86)
}

// codeName: a display name for a code block (no backticks, fixed width).
func codeName(names map[string]string, id string, width int) string {
	n := ""
	switch id {
	case "":
		n = "?"
	case ByeID:
		n = "(bye)"
	default:
		n = names[id]
		if n == "" {
			n = "(unknown)"
		}
	}
	n = strings.Map(func(r rune) rune {
		if r == '`' || r == '\n' || r == '\r' {
			return '\''
		}
		return r
	}, n)
	rs := []rune(n)
	if len(rs) > width {
		rs = append(rs[:width-1], '…')
	}
	return fmt.Sprintf("%-*s", width, string(rs))
}

// hiddenSet: a set the bracket leaves out: not needed, a round robin round that isn't open yet, a losers-bracket set with a
// bye, or the second grand final until it is known to be played.
func hiddenSet(t *Tournament, m *TMatch) bool {
	switch m.Bracket {
	case BracketSwiss:
		return m.NotNeeded || m.A == "" // a round that was taken back
	case BracketRoundRobin:
		return m.NotNeeded || m.Round > t.Round
	case BracketLosers:
		return m.NotNeeded || m.A == ByeID || m.B == ByeID
	case BracketReset:
		return m.NotNeeded || m.A == "" || m.B == ""
	}
	return m.NotNeeded
}

// shownOrder: the sets by round. Sets made for a late entry have the last numbers but belong to an early round.
func shownOrder(ms []*TMatch) []*TMatch {
	at := map[string]int{BracketWinners: 1, BracketLosers: 2, BracketFinal: 3, BracketReset: 4}
	out := append([]*TMatch(nil), ms...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if at[a.Bracket] != at[b.Bracket] {
			return at[a.Bracket] < at[b.Bracket]
		}
		return a.Round < b.Round
	})
	return out
}

// ScheduleLine: when sign-ups close, when tournament t starts and how long a set may take (before the start). startsAt: the
// start a mod gave (zero = none).
func ScheduleLine(t *Tournament, startsAt time.Time) string {
	var parts []string
	switch {
	case t.State == TStateCheckIn:
		parts = append(parts, "Check-in until "+ts(t.CheckInEnds, "f")+", then it starts")
	case t.SignupDeadline.IsZero():
		if t.Rules.AutoStart && !startsAt.IsZero() {
			parts = append(parts, "Sign-ups are open until it starts")
		} else {
			parts = append(parts, "Sign-ups are open until a mod starts it")
		}
	case t.SignupsOver:
		parts = append(parts, "Sign-ups closed "+ts(t.SignupDeadline, "f"))
	default:
		parts = append(parts, "Sign-ups close "+ts(t.SignupDeadline, "f"))
	}
	if t.State != TStateCheckIn {
		if !startsAt.IsZero() {
			parts = append(parts, "starts "+ts(startsAt, "f"))
		} else if !t.SignupDeadline.IsZero() {
			if t.Rules.AutoStart {
				parts = append(parts, "then it starts")
			} else {
				parts = append(parts, "then a mod starts it")
			}
		}
		if t.CheckInMinutes > 0 {
			parts = append(parts, minutesText(t.CheckInMinutes, "")+" to check in before the start")
		}
	}
	if t.RoundHours > 0 {
		parts = append(parts, hoursText(t.RoundHours)+" per set")
	} else {
		parts = append(parts, "no time limit per set")
	}
	if t.NoShowMinutes > 0 {
		parts = append(parts, minutesText(t.NoShowMinutes, "")+" to select **Ready**")
	}
	if s := openRulesText(confOf(t, startsAt), true); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, " · ") + "."
}

// SetGoal: what decides a best-of-bo set that stands at aw–bw.
func SetGoal(bo, aw, bw int) string {
	if SetTie(bo, aw, bw) || Need(bo) == 1 {
		return "The next win takes the set."
	}
	return fmt.Sprintf("First to %d battle wins takes the set.", Need(bo))
}

func lowerFirst(s string) string { return strings.ToLower(s[:1]) + s[1:] }

// readyCounts: whether selecting Ready decides anything in set m.
func readyCounts(t *Tournament, m *TMatch) bool {
	return !m.Deadline.IsZero() || t.NoShowMinutes > 0 && m.MoreTime == 0
}

// setScoreHow: where a set's score comes from, for its players.
const setScoreHow = "The result counts by itself when you leave. Wrong? Select **Contest** on the match post."

// TournamentText: the bracket post (batch 59, U21): plain lines that read well on a phone, no fixed-width block.
// One line per set ("`3` **Nate** 2–1 Tyra", the winner in bold), grouped by round under a bold round title; Swiss
// and round robin add the standings. Names are plain text. Kept under Discord's 2000 characters: rounds with no set
// to play are cut first (fitBlocks), so the round being played stays.
func TournamentText(t *Tournament, ms []*TMatch, standings []Standing, names map[string]string) string {
	head := tournamentHead(t)
	var blocks []textBlock
	cur, label, active, done := []string{}, "", false, true
	flush := func() {
		if label != "" {
			blocks = append(blocks, textBlock{lines: append([]string{"**" + label + "**"}, cur...), active: active, done: done})
		}
	}
	for _, m := range shownOrder(ms) {
		if hiddenSet(t, m) {
			continue
		}
		if l := roundLabelLong(m); l != label {
			flush()
			label, cur, active, done = l, nil, false, true
		}
		if m.State == TMPlayable {
			active = true
		}
		if m.State != TMDone {
			done = false
		}
		cur = append(cur, bracketLine(m, names))
	}
	flush()
	if (t.Format == FormatSwiss || t.Format == FormatRoundRobin) && len(standings) > 0 {
		lines := []string{"**Standings** (points · battles won; " + tiesText(t.Format, t.Rules.Ties) + ")"}
		if t.Format == FormatRoundRobin {
			lines[0] = fmt.Sprintf("**Standings** · round %d of %d (points · battles won minus lost; %s)", t.Round, RoundRobinRounds(ms), tiesText(t.Format, t.Rules.Ties))
		}
		for k, s := range standings {
			if k >= 16 {
				lines = append(lines, fmt.Sprintf("… %d more", len(standings)-k))
				break
			}
			extra := fmt.Sprintf("%d", s.Battles)
			if t.Format == FormatRoundRobin {
				extra = fmt.Sprintf("%+d", s.GameDiff)
			}
			lines = append(lines, fmt.Sprintf("%d. %s · %d · %s", k+1, bracketName(names, s.ID), s.Points, extra))
		}
		blocks = append(blocks, textBlock{lines: lines, active: true})
	}
	body := fitBlocks(blocks, 1900-len(head)-2)
	if body == "" {
		return head
	}
	return head + "\n" + body
}

// tournamentHead: the first line(s) of the bracket post: name, format, best of, not rated, state,
// and the champion.
func tournamentHead(t *Tournament) string {
	// Batch 52 (bot audit T5): check-in had no entry (the header showed an empty state).
	state := map[string]string{TStateSignup: "sign-ups open", TStateCheckIn: "check-in", TStateRunning: "running", TStateFinished: "finished",
		TStateCancelled: "cancelled"}[t.State]
	if t.SignupsOver {
		state = "sign-ups closed"
	} else if t.SignupsFull && t.State == TStateSignup {
		state = "full"
	}
	head := fmt.Sprintf("**%s** · %s · %s · not rated · %s", escapeName(t.Name), FormatLabel(t.Format), bestOfText(t.Format, t.BestOf, t.Rules), state)
	if t.TierLimit != "" { // batch 177
		head += "\nT" + tierLimitText(t.TierLimit)[1:] + " (a vivosaur's tier: `/vivo`)"
	}
	if t.Champion != "" {
		head += "\n" + iconPrefix("ui_trophy") + "Champion: " + mention(t.Champion)
	}
	return head
}

// TournamentGrid: the bracket (double elimination) or rounds and standings (Swiss, round robin) as a fixed-width code block,
// within budget bytes for the sets (budget <= 0: no limit, the export's whole grid).
func TournamentGrid(t *Tournament, ms []*TMatch, standings []Standing, names map[string]string, budget int) string {
	head := tournamentHead(t)
	// Batch 51 (bot audit T2): each block (a round, or the standings) knows whether it has a set being played, so
	// the cut below keeps the round being played (was: whole blocks cut from the front, which in a double
	// elimination dropped the winners rounds being played and kept the empty losers rounds).
	var blocks []textBlock
	cur, label, active, done := []string{}, "", false, true
	flush := func() {
		if label != "" {
			blocks = append(blocks, textBlock{lines: append([]string{label}, cur...), active: active, done: done})
		}
	}
	for _, m := range shownOrder(ms) {
		if hiddenSet(t, m) {
			continue
		}
		if l := RoundLabel(m); l != label {
			flush()
			label, cur, active, done = l, nil, false, true
		}
		mid := "vs "
		result := ""
		if m.State == TMDone {
			if m.A != ByeID && m.B != ByeID && !m.Forfeit && m.DecidedBy != "bye" {
				mid = fmt.Sprintf("%d–%d", m.AWins, m.BWins)
			}
			result = "→ " + strings.TrimSpace(codeName(names, m.Winner, 12))
			if m.Forfeit {
				result += " (not played)"
			}
		}
		if m.State == TMPlayable {
			active = true
		}
		if m.State != TMDone {
			done = false
		}
		cur = append(cur, fmt.Sprintf("%-3d %s %-3s %s %s", m.Key+1, codeName(names, m.A, 12), mid, codeName(names, m.B, 12), result))
	}
	flush()
	if t.Format == FormatSwiss && len(standings) > 0 {
		lines := []string{"Standings (points · battles won)"}
		for k, s := range standings {
			if k >= 16 {
				lines = append(lines, fmt.Sprintf("… %d more", len(standings)-k))
				break
			}
			lines = append(lines, fmt.Sprintf("%2d. %s %2d · %d", k+1, codeName(names, s.ID, 14), s.Points, s.Battles))
		}
		blocks = append(blocks, textBlock{lines: lines, active: true})
	}
	if t.Format == FormatRoundRobin && len(standings) > 0 {
		lines := []string{fmt.Sprintf("Standings · round %d of %d (points · battles ±)", t.Round, RoundRobinRounds(ms))}
		for k, s := range standings {
			if k >= 16 {
				lines = append(lines, fmt.Sprintf("… %d more", len(standings)-k))
				break
			}
			lines = append(lines, fmt.Sprintf("%2d. %s %2d · %+d", k+1, codeName(names, s.ID, 14), s.Points, s.GameDiff))
		}
		blocks = append(blocks, textBlock{lines: lines, active: true})
	}
	if budget <= 0 {
		budget = 1 << 30
	}
	body := fitBlocks(blocks, budget)
	if body == "" {
		return head
	}
	return head + "\n```\n" + body + "\n```"
}

// textBlock is one round (or the standings) of the bracket code block: a label line, then one line per set.
// active: a set in it can be played now (always true for standings); done: every set in it is decided.
type textBlock struct {
	lines        []string
	active, done bool
}

func (k textBlock) text() string { return strings.Join(k.lines, "\n") }

// fitBlocks joins the blocks (blank line between) within budget bytes (batch 51, bot audit T2). Too long: rounds
// with no set to play are left out first: the finished rounds, the oldest first, then the waiting rounds, the
// furthest first, with a "(… rounds cut)" line; if the rounds being played are still too long, their last lines
// go, with "… N more".
func fitBlocks(blocks []textBlock, budget int) string {
	join := func(bs []textBlock, note string) string {
		parts := make([]string, 0, len(bs)+1)
		if note != "" {
			parts = append(parts, note)
		}
		for _, k := range bs {
			parts = append(parts, k.text())
		}
		return strings.Join(parts, "\n\n")
	}
	body := join(blocks, "")
	if len(body) <= budget || len(blocks) == 0 {
		return body
	}
	keep := make([]bool, len(blocks))
	for k := range keep {
		keep[k] = true
	}
	var order []int
	for k := 0; k < len(blocks); k++ {
		if !blocks[k].active && blocks[k].done {
			order = append(order, k)
		}
	}
	for k := len(blocks) - 1; k >= 0; k-- {
		if !blocks[k].active && !blocks[k].done {
			order = append(order, k)
		}
	}
	kept := func() ([]textBlock, string) {
		var out []textBlock
		earlierOnly, cut, seenKept := true, false, false
		for k, bl := range blocks {
			if keep[k] {
				out = append(out, bl)
				seenKept = true
			} else {
				cut = true
				if seenKept {
					earlierOnly = false
				}
			}
		}
		switch {
		case !cut:
			return out, ""
		case earlierOnly:
			return out, "(earlier rounds cut)"
		}
		return out, "(other rounds cut)"
	}
	for _, k := range order {
		if bs, note := kept(); len(join(bs, note)) <= budget && len(bs) > 0 {
			return join(bs, note)
		}
		keep[k] = false
	}
	bs, note := kept()
	if len(bs) == 0 { // nothing being played and everything cut: the last round alone
		keep[len(blocks)-1] = true
		bs, note = kept()
	}
	// Still too long: lines go from the end of the longest kept block, replaced by "… N more".
	cutN := make([]int, len(bs))
	for len(join(bs, note)) > budget {
		long := -1
		for k := range bs {
			if len(bs[k].lines) > 2 && (long < 0 || len(bs[k].text()) > len(bs[long].text())) {
				long = k
			}
		}
		if long < 0 {
			break
		}
		lines := bs[long].lines
		if cutN[long] > 0 {
			lines = lines[:len(lines)-1] // the old "… N more"
		}
		lines = lines[:len(lines)-1]
		cutN[long]++
		bs[long].lines = append(append([]string(nil), lines...), fmt.Sprintf("… %d more", cutN[long]))
	}
	return truncRunes(join(bs, note), budget)
}

// PairingText: the post that tells two players to play their set.
func PairingText(t *Tournament, m *TMatch, codes map[string]string) string {
	head := fmt.Sprintf("**%s** · %s · set %d", escapeName(t.Name), roundLabelLong(m), m.Key+1) // batch 53 (wording audit W85)
	if t.State == TStateCancelled && m.State != TMDone {
		return head + "\nThe tournament was cancelled. This set won't be played."
	}
	if m.State == TMDone {
		if m.Forfeit && m.DecidedBy == DecidedNoShow {
			return fmt.Sprintf("%s\n%s%s wins the set: %s didn't select **Ready** within %d minutes (no-show). Wrong? Tell a mod.",
				head, iconPrefix("ui_check"), mention(m.Winner), mention(m.Loser), t.NoShowMinutes)
		}
		if m.Forfeit && m.DecidedBy == "deadline" {
			return fmt.Sprintf("%s\n%s%s wins the set: time ran out and only they were ready. Wrong? Tell a mod.", head, iconPrefix("ui_check"), mention(m.Winner))
		}
		if m.Forfeit {
			return fmt.Sprintf("%s\n%s%s wins the set: %s is out of the tournament.", head, iconPrefix("ui_check"), mention(m.Winner), mention(m.Loser))
		}
		w, l, ww, lw := m.A, m.B, m.AWins, m.BWins
		if m.Winner == m.B {
			w, l, ww, lw = m.B, m.A, m.BWins, m.AWins
		}
		return fmt.Sprintf("%s\n%s%s beat %s %d–%d", head, iconPrefix("ui_check"), mention(w), mention(l), ww, lw)
	}
	line := fmt.Sprintf("%s vs %s · best of %d", mention(m.A), mention(m.B), t.bo(m))
	if t.TierLimit != "" {
		line += " · " + tierLimitText(t.TierLimit)
	}
	if !m.Deadline.IsZero() {
		line += " · play by " + ts(m.Deadline, "f")
	}
	if ca, cb := codes[m.A], codes[m.B]; ca != "" || cb != "" {
		fc := func(c string) string {
			if c == "" {
				return "not linked"
			}
			return "`" + fmtFC(c) + "`"
		}
		// Batch 152: each code as the other player needs it.
		line += "\nAdd each other's friend code: " + mention(m.A) + " " + fc(codeFor(cb, ca)) + " · " + mention(m.B) + " " + fc(codeFor(ca, cb))
	}
	switch {
	case m.RemindHour && t.Rules.RemindHours > 0:
		line += "\n" + iconPrefix("ui_timer") + "Not much time left (" + ts(m.Deadline, "R") + ")."
	case m.RemindHour:
		line += "\n" + iconPrefix("ui_timer") + "Under an hour left (" + ts(m.Deadline, "R") + ")."
	case m.RemindHalf:
		line += "\n" + iconPrefix("ui_timer") + "Half the time is gone. Deadline " + ts(m.Deadline, "R") + "."
	}
	late := "a ready opponent wins the set"
	if t.Rules.TimeOut == TimeOutMods {
		late = "a mod decides the set"
	}
	ready := ""
	switch {
	case !readyCounts(t, m): // batch 198: no Ready without a time limit
	case m.ReadyA && m.ReadyB:
		ready = "\nBoth players are ready."
	case m.ReadyA:
		ready = "\n" + mention(m.A) + " is ready."
	case m.ReadyB:
		ready = "\n" + mention(m.B) + " is ready."
	}
	switch {
	case m.NoShowFlagged && m.ReadyA != m.ReadyB:
		ready += "\n" + iconPrefix("ui_timer") + "The time to select **Ready** is up. A mod decides."
	case m.NoShowFlagged:
		ready += "\n" + iconPrefix("ui_timer") + fmt.Sprintf("Neither player selected **Ready** within %d minutes. The mods were told.", t.NoShowMinutes)
	case t.NoShowMinutes > 0 && m.MoreTime == 0 && !m.PlayableAt.IsZero() && !(m.ReadyA && m.ReadyB) && m.SessionID == 0 && m.AWins+m.BWins == 0:
		ready += "\n" + iconPrefix("ui_timer") + fmt.Sprintf("Select **Ready** by %s, or %s.",
			ts(NoShowAt(m, t.NoShowMinutes), "f"), late) // batch 52 (bot audit T12): with the date (up to 1440 min away)
	case !m.Deadline.IsZero() && !m.Flagged && !(m.ReadyA && m.ReadyB) && m.SessionID == 0 && m.AWins+m.BWins == 0:
		ready += "\n" + iconPrefix("ui_timer") + "Select **Ready** before the time is up, or " + late + "."
	}
	progress := ""
	if m.AWins+m.BWins > 0 {
		progress = fmt.Sprintf("\nSo far: %d–%d.", m.AWins, m.BWins)
	} else if !m.PlayableAt.IsZero() {
		progress = "\n-# Only battles started after " + ts(m.PlayableAt, "f") + " count."
	}
	// Batch 20: the action first.
	do := "\nSelect **Ready**, then battle. "
	switch {
	case !readyCounts(t, m):
		do = "\nBattle any time. "
	case m.ReadyA && m.ReadyB:
		do = "\nBattle now. "
	}
	return head + "\n" + line + do + SetGoal(t.bo(m), m.AWins, m.BWins) + " " + setScoreHow + progress + ready
}

// PairingButtons: Ready (only while the set is open, Ready decides something and somebody still has to select it).
func PairingButtons(t *Tournament, m *TMatch) []discordgo.MessageComponent {
	if m.State != TMPlayable || !readyCounts(t, m) || m.ReadyA && m.ReadyB {
		return []discordgo.MessageComponent{}
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Ready", Style: discordgo.SuccessButton, CustomID: fmt.Sprintf("trn:%d:%d", t.ID, m.Key)},
	}}}
}

// CheckInText: the check-in post (who has checked in so far).
func CheckInText(t *Tournament, ps []TPlayer) string {
	var in, out []string
	for _, p := range ps {
		if p.CheckedIn {
			in = append(in, mention(p.ID))
		} else {
			out = append(out, mention(p.ID))
		}
	}
	text := fmt.Sprintf("**%s** check-in", escapeName(t.Name))
	if t.State == TStateCheckIn {
		text += ": select **Check in** by " + ts(t.CheckInEnds, "t") + " (" + ts(t.CheckInEnds, "R") + ") to keep your spot." // batch 53 (wording audit W90)
	} else {
		text += " is closed."
	}
	text += fmt.Sprintf("\nChecked in (%d): %s", len(in), orNone(in))
	if t.State == TStateCheckIn {
		text += fmt.Sprintf("\nNot yet (%d): %s", len(out), orNone(out))
	}
	return truncRunes(text, 1950)
}

func orNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

// CheckInButtons: the Check in button while check-in is open.
func CheckInButtons(t *Tournament) []discordgo.MessageComponent {
	if t.State != TStateCheckIn {
		return []discordgo.MessageComponent{}
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Check in", Style: discordgo.SuccessButton, CustomID: fmt.Sprintf("tci:%d", t.ID)},
	}}}
}

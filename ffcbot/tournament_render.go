package main

import (
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Tournament texts and buttons. Pure (tournament_test.go).

// RoundLabel: "Winners R1", "Losers R3", "Grand final", "Grand final reset", "Round 2".
func RoundLabel(m *TMatch) string {
	switch m.Bracket {
	case BracketWinners:
		return fmt.Sprintf("Winners R%d", m.Round)
	case BracketLosers:
		return fmt.Sprintf("Losers R%d", m.Round)
	case BracketFinal:
		return "Grand final"
	case BracketReset:
		return "Grand final reset"
	}
	return fmt.Sprintf("Round %d", m.Round)
}

// FormatLabel: "double elimination" / "Swiss" / "round robin".
func FormatLabel(f string) string {
	switch f {
	case FormatSwiss:
		return "Swiss"
	case FormatRoundRobin:
		return "round robin"
	}
	return "double elimination"
}

// MatchLabel: the tournament line on a battle-report post. server (the tournament's server name, "" if unknown) is
// shown because battle reports are posted in the main server too, while the bracket lives in its own server.
func MatchLabel(t *Tournament, m *TMatch, server string) string {
	name := "**" + escapeName(t.Name) + "**"
	if server != "" {
		name += " (" + escapeName(server) + ")"
	}
	return fmt.Sprintf("🏟️ Tournament match: %s · %s · match %d (Bo%d)", name, RoundLabel(m), m.Key+1, t.BestOf)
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

// TournamentText: the bracket (double elimination) or rounds + standings (Swiss) as a code block, edited in place.
// standings is used for Swiss only. Kept under Discord's 2000 characters (older rounds are cut first).
func TournamentText(t *Tournament, ms []*TMatch, standings []Standing, names map[string]string) string {
	rated := "rating changes"
	if !t.Rated {
		rated = "ratings don't change"
	}
	state := map[string]string{TStateSignup: "sign-ups open", TStateRunning: "running", TStateFinished: "finished", TStateCancelled: "cancelled"}[t.State]
	head := fmt.Sprintf("🏟️ **%s** · %s · Bo%d · %s · %s", escapeName(t.Name), FormatLabel(t.Format), t.BestOf, rated, state)
	if t.Champion != "" {
		head += "\n🏆 Champion: " + mention(t.Champion)
	}
	var blocks []string
	cur, label := []string{}, ""
	flush := func() {
		if label != "" {
			blocks = append(blocks, label+"\n"+strings.Join(cur, "\n"))
		}
	}
	for _, m := range ms {
		if m.NotNeeded || (m.Bracket == BracketRoundRobin && m.Round > t.Round) {
			continue // round robin: rounds not open yet aren't shown
		}
		if l := RoundLabel(m); l != label {
			flush()
			label, cur = l, nil
		}
		mid := "vs "
		result := ""
		if m.State == TMDone {
			if m.A != ByeID && m.B != ByeID && !m.Forfeit && m.DecidedBy != "bye" {
				mid = fmt.Sprintf("%d–%d", m.AWins, m.BWins)
			}
			result = "→ " + strings.TrimSpace(codeName(names, m.Winner, 12))
			if m.Forfeit {
				result += " (forfeit)"
			}
		}
		cur = append(cur, fmt.Sprintf("#%-3d %s %-3s %s %s", m.Key+1, codeName(names, m.A, 12), mid, codeName(names, m.B, 12), result))
	}
	flush()
	if t.Format == FormatSwiss && len(standings) > 0 {
		lines := []string{"Standings (points · Buchholz)"}
		for k, s := range standings {
			if k >= 16 {
				lines = append(lines, fmt.Sprintf("… %d more", len(standings)-k))
				break
			}
			lines = append(lines, fmt.Sprintf("%2d. %s %2d · %d", k+1, codeName(names, s.ID, 14), s.Points, s.Buchholz))
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	if t.Format == FormatRoundRobin && len(standings) > 0 {
		lines := []string{fmt.Sprintf("Standings · round %d of %d (points · games ±)", t.Round, RoundRobinRounds(ms))}
		for k, s := range standings {
			if k >= 16 {
				lines = append(lines, fmt.Sprintf("… %d more", len(standings)-k))
				break
			}
			lines = append(lines, fmt.Sprintf("%2d. %s %2d · %+d", k+1, codeName(names, s.ID, 14), s.Points, s.GameDiff))
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	body := strings.Join(blocks, "\n\n")
	for len(head)+len(body)+10 > 1900 && len(blocks) > 1 {
		blocks = blocks[1:]
		body = "(earlier rounds cut)\n\n" + strings.Join(blocks, "\n\n")
	}
	if body == "" {
		return head
	}
	return head + "\n```\n" + body + "\n```"
}

// PairingText: the post that tells two players to play their set.
func PairingText(t *Tournament, m *TMatch, codes map[string]string) string {
	head := fmt.Sprintf("🏟️ **%s** · %s · match %d", escapeName(t.Name), RoundLabel(m), m.Key+1)
	if m.State == TMDone {
		if m.Forfeit && m.DecidedBy == DecidedNoShow {
			return fmt.Sprintf("%s\n✅ %s advances: %s didn't press **Ready** within %d minutes (no-show). A mod can change this with `/tournament-admin set-result`.",
				head, mention(m.Winner), mention(m.Loser), t.NoShowMinutes)
		}
		if m.Forfeit {
			return fmt.Sprintf("%s\n✅ %s advances: %s forfeited", head, mention(m.Winner), mention(m.Loser))
		}
		w, l, ww, lw := m.A, m.B, m.AWins, m.BWins
		if m.Winner == m.B {
			w, l, ww, lw = m.B, m.A, m.BWins, m.AWins
		}
		return fmt.Sprintf("%s\n✅ %s beat %s %d–%d", head, mention(w), mention(l), ww, lw)
	}
	line := fmt.Sprintf("%s vs %s · best of %d", mention(m.A), mention(m.B), t.BestOf)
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
		line += "\nFriend codes: " + mention(m.A) + " " + fc(ca) + " · " + mention(m.B) + " " + fc(cb)
	}
	switch {
	case m.RemindHour:
		line += "\n⏰ Less than an hour left (" + ts(m.Deadline, "R") + ")."
	case m.RemindHalf:
		line += "\n⏰ Half the time is gone: the deadline is " + ts(m.Deadline, "R") + "."
	}
	ready := ""
	switch {
	case m.ReadyA && m.ReadyB:
		ready = "\nBoth players are ready."
	case m.ReadyA:
		ready = "\n" + mention(m.A) + " is ready."
	case m.ReadyB:
		ready = "\n" + mention(m.B) + " is ready."
	}
	switch {
	case m.NoShowFlagged:
		ready += fmt.Sprintf("\n⏰ Neither player pressed **Ready** within %d minutes; the mods were told.", t.NoShowMinutes)
	case t.NoShowMinutes > 0 && !m.PlayableAt.IsZero() && !(m.ReadyA && m.ReadyB) && m.SessionID == 0 && m.AWins+m.BWins == 0:
		ready += fmt.Sprintf("\nPress **Ready** by %s: if only your opponent is ready by then, the set is theirs (no-show).",
			ts(NoShowAt(m, t.NoShowMinutes), "t"))
	}
	progress := ""
	if m.AWins+m.BWins > 0 {
		progress = fmt.Sprintf("\nSo far: %d–%d (first to %d).", m.AWins, m.BWins, Need(t.BestOf))
	}
	return head + "\n" + line + "\nDo a friend battle; report the match's score in its battle-report post as usual. First to " +
		fmt.Sprintf("%d wins takes the set. Press **Ready** when you can play.", Need(t.BestOf)) + progress + ready
}

// PairingButtons: Ready (only while the set is open).
func PairingButtons(t *Tournament, m *TMatch) []discordgo.MessageComponent {
	if m.State != TMPlayable {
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
	text := fmt.Sprintf("🏟️ **%s** check-in", escapeName(t.Name))
	if t.State == TStateCheckIn {
		text += " is open until " + ts(t.CheckInEnds, "t") + " (" + ts(t.CheckInEnds, "R") + "). Press **Check in** to play; players who don't check in are left out."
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

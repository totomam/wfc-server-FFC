package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Text and buttons for posts. Pure (render_test.go).

func mention(id string) string { return "<@" + id + ">" }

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

// claimText: what a claim says, for the waiting line.
func claimText(m *Match, claim string) string {
	switch claim {
	case ClaimA:
		return mention(m.A) + " won"
	case ClaimB:
		return mention(m.B) + " won"
	case ClaimDNF:
		return "it didn't finish"
	}
	return ""
}

// BattleText renders a #battle-reports post.
func BattleText(m *Match) string {
	vs := mention(m.A) + " vs " + mention(m.B)
	ref := fmt.Sprintf(" · `#%d`", m.ID)
	r := m.Report
	switch r.State {
	case StatePending:
		return fmt.Sprintf("⚔️ **%s** · %s · %s\nWho won? Only the two players can answer.%s", vs, ts(m.StartedAt, "f"), minutes(m.DurationS), ref)
	case StateWaiting:
		who, silent, claim := m.A, m.B, r.ClaimA
		if r.ClaimA == ClaimNone {
			who, silent, claim = m.B, m.A, r.ClaimB
		}
		return fmt.Sprintf("⚔️ **%s** · %s · %s\n%s says %s. Counts %s unless %s disagrees.%s", vs, ts(m.StartedAt, "f"), minutes(m.DurationS),
			mention(who), claimText(m, claim), ts(r.FirstAt.Add(ReportWindow), "R"), mention(silent), ref)
	case StateDisputed:
		return "⚠️ " + vs + " · the answers disagree, sent to the mods" + ref
	case StateExpired:
		return "⌛ " + vs + " · no answer within 7 days, not counted" + ref
	case StateVoid:
		return "🚫 " + vs + " · voided by a mod" + ref
	case StateFinal:
		switch r.Outcome {
		case ClaimDNF:
			return "➖ " + vs + " · didn't finish · no rating change" + ref
		case ClaimA, ClaimB:
			w, l, dw, dl, rw, rl := m.A, m.B, m.DeltaA, m.DeltaB, m.AfterA, m.AfterB
			if r.Outcome == ClaimB {
				w, l, dw, dl, rw, rl = m.B, m.A, m.DeltaB, m.DeltaA, m.AfterB, m.AfterA
			}
			if !m.Rated {
				return fmt.Sprintf("🏆 %s beat %s · not rated (only %d rated matches per pair per day)%s", mention(w), mention(l), PairDailyRated, ref)
			}
			return fmt.Sprintf("🏆 %s beat %s · %s %d (%s) · %s %d (%s)%s", mention(w), mention(l), mention(w), int(rw+0.5), signed(dw),
				mention(l), int(rl+0.5), signed(dl), ref)
		}
	}
	return vs + ref
}

func BattleButtons(m *Match) []discordgo.MessageComponent {
	if !m.Report.Open() {
		return []discordgo.MessageComponent{}
	}
	id := strconv.FormatInt(m.ID, 10)
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "I won", Style: discordgo.SuccessButton, CustomID: "rep:" + id + ":won"},
		discordgo.Button{Label: "I lost", Style: discordgo.DangerButton, CustomID: "rep:" + id + ":lost"},
		discordgo.Button{Label: "Didn't finish", Style: discordgo.SecondaryButton, CustomID: "rep:" + id + ":dnf"},
	}}}
}

// ModQueueText: the #mod-queue post for a disputed match.
func ModQueueText(m *Match) string {
	base := fmt.Sprintf("Disputed match `#%d`: %s vs %s · %s · %s\n%s says %s · %s says %s", m.ID, mention(m.A), mention(m.B),
		ts(m.StartedAt, "f"), minutes(m.DurationS), mention(m.A), claimText(m, m.Report.ClaimA), mention(m.B), claimText(m, m.Report.ClaimB))
	switch m.Report.State {
	case StateDisputed:
		return base + "\nPick the result:"
	case StateFinal:
		return base + "\n✅ Settled by " + modOf(m.Report.FinalBy) + ": " + claimText(m, m.Report.Outcome)
	case StateVoid:
		return base + "\n🚫 Voided by " + mention(m.Report.VoidedBy)
	}
	return base
}

func modOf(finalBy string) string {
	if id, ok := strings.CutPrefix(finalBy, "mod:"); ok {
		return mention(id)
	}
	return finalBy
}

func ModQueueButtons(m *Match, nameA, nameB string) []discordgo.MessageComponent {
	if m.Report.State != StateDisputed {
		return []discordgo.MessageComponent{}
	}
	id := strconv.FormatInt(m.ID, 10)
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: label(nameA + " won"), Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":a"},
		discordgo.Button{Label: label(nameB + " won"), Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":b"},
		discordgo.Button{Label: "Void", Style: discordgo.SecondaryButton, CustomID: "mod:" + id + ":void"},
	}}}
}

func label(s string) string {
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}

// escapeName: a display name as plain text (no markdown, no mentions).
func escapeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s)
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\*_`~|>#-[]()<@:", r) {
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

// LeaderboardText: board rows with names already resolved (names[discord id], plain text).
func LeaderboardText(board []*PlayerRating, names map[string]string, limit int) string {
	if len(board) == 0 {
		return fmt.Sprintf("No one on the board yet: it takes %d rated matches, with one in the last 30 days.", LeaderboardMinN)
	}
	var b strings.Builder
	b.WriteString("**FFC leaderboard** (Elo)\n")
	for i, p := range board {
		if i >= limit {
			break
		}
		fmt.Fprintf(&b, "%d. %s · %d · %d–%d\n", i+1, escapeName(names[p.DiscordID]), int(p.Rating+0.5), p.Wins, p.Losses)
	}
	fmt.Fprintf(&b, "-# %d rated matches and one in the last 30 days to appear.", LeaderboardMinN)
	return b.String()
}

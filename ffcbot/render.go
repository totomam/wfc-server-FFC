package main

import (
	"fmt"
	"sort"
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

// claimText: what a claim says, for the waiting line and the mod queue.
func claimText(m *Match, claim string) string {
	if claim == ClaimDNF {
		return "it didn't finish"
	}
	if sc, ok := ParseClaim(claim); ok {
		return scoreText(m, sc)
	}
	return "nothing yet"
}

// BattleText renders a #battle-reports post for one session.
func BattleText(m *Match) string {
	vs := mention(m.A) + " vs " + mention(m.B)
	ref := fmt.Sprintf(" · `#%d`", m.ID)
	r := m.Report
	head := fmt.Sprintf("⚔️ **%s** · %s · %s", vs, ts(m.StartedAt, "f"), minutes(m.DurationS))
	switch r.State {
	case StatePending:
		return head + "\nReport the score for the **whole session**: every battle you two played before disconnecting. " +
			"Only the two players can answer." + ref
	case StateWaiting:
		who, silent, claim := m.A, m.B, r.ClaimA
		if r.ClaimA == ClaimNone {
			who, silent, claim = m.B, m.A, r.ClaimB
		}
		return fmt.Sprintf("%s\n%s reported %s. Counts %s unless %s reports something different.%s", head,
			mention(who), claimText(m, claim), ts(r.FirstAt.Add(ReportWindow), "R"), mention(silent), ref)
	case StateDisputed:
		return "⚠️ " + vs + " · the two reports differ, sent to the mods" + ref
	case StateExpired:
		return "⌛ " + vs + " · no report within 7 days, not counted" + ref
	case StateVoid:
		return "🚫 " + vs + " · voided by a mod" + ref
	case StateSkipped:
		return "⏭️ " + vs + " · under 2 minutes, not posted" + ref
	case StateFinal:
		if r.Outcome == ClaimDNF {
			return "➖ " + vs + " · didn't finish · no rating change" + ref
		}
		sc, ok := ParseClaim(r.Outcome)
		if !ok {
			return vs + ref
		}
		return FinalLine(m, sc) + ref
	}
	return vs + ref
}

// FinalLine: "🏆 @W won 3–2 vs @L (1 draw) · @W 1032 (+16) · @L 984 (−16)" for a decided session (winner = more
// battle wins), "🤝 @A 2–2 @B (1 draw) · @A … · @B …" for a drawn one, "(unrated: daily limit)" when capped.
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
		line = fmt.Sprintf("🤝 %s %d–%d %s%s", mention(m.A), sc.A, sc.B, mention(m.B), draws)
	} else {
		line = fmt.Sprintf("🏆 %s won %d–%d vs %s%s", mention(w), ww, lw, mention(l), draws)
	}
	if !m.Rated {
		return line + " (unrated: daily limit)"
	}
	return line + fmt.Sprintf(" · %s %d (%s) · %s %d (%s)", mention(w), int(rw+0.5), signed(dw), mention(l), int(rl+0.5), signed(dl))
}

func BattleButtons(m *Match) []discordgo.MessageComponent {
	if !m.Report.Open() {
		return []discordgo.MessageComponent{}
	}
	id := strconv.FormatInt(m.ID, 10)
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Report score", Style: discordgo.PrimaryButton, CustomID: "rep:" + id + ":score"},
		discordgo.Button{Label: "Didn't finish", Style: discordgo.SecondaryButton, CustomID: "rep:" + id + ":dnf"},
	}}}
}

// Score form (Discord modal): custom ids, so the submit handler can find the match and the three boxes.
const (
	scoreModalPrefix = "score:"
	fieldMine        = "mine"
	fieldTheirs      = "theirs"
	fieldDraws       = "draws"
)

// ScoreModal is the form a player fills in after pressing Report score. prev pre-fills it with the player's own
// earlier claim (from their point of view), if any.
func ScoreModal(matchID int64, side, prev string) *discordgo.InteractionResponseData {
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
	return &discordgo.InteractionResponseData{
		CustomID: scoreModalPrefix + strconv.FormatInt(matchID, 10),
		Title:    "Score for the whole session",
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
func ModQueueText(m *Match) string {
	base := fmt.Sprintf("Disputed session `#%d`: %s vs %s · %s · %s\n%s reported %s\n%s reported %s", m.ID, mention(m.A), mention(m.B),
		ts(m.StartedAt, "f"), minutes(m.DurationS), mention(m.A), claimText(m, m.Report.ClaimA), mention(m.B), claimText(m, m.Report.ClaimB))
	switch m.Report.State {
	case StateDisputed:
		return base + "\nPick which report to use:"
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
		discordgo.Button{Label: label("Use " + nameA + "'s score"), Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":a"},
		discordgo.Button{Label: label("Use " + nameB + "'s score"), Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":b"},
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

// LeaderboardText: board rows with names already resolved (names[discord id], plain text). Record = rated sessions W–L–D.
func LeaderboardText(board []*PlayerRating, names map[string]string, limit int) string {
	if len(board) == 0 {
		return fmt.Sprintf("No one on the board yet: it takes %d rated sessions, with one in the last 30 days.", LeaderboardMinN)
	}
	var b strings.Builder
	b.WriteString("**FFC leaderboard** (Elo · sessions W–L–D)\n")
	for i, p := range board {
		if i >= limit {
			break
		}
		fmt.Fprintf(&b, "%d. %s · %d · %d–%d–%d\n", i+1, escapeName(names[p.DiscordID]), int(p.Rating+0.5), p.Wins, p.Losses, p.Draws)
	}
	fmt.Fprintf(&b, "-# %d rated sessions and one in the last 30 days to appear.", LeaderboardMinN)
	return b.String()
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

// SeasonEndText: the season-end post (Discord names as plain text; players with 0 XP are left out).
func SeasonEndText(season int, rs []SeasonResult, names map[string]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Season %d ended** — final levels, top 10 by season XP:\n", season)
	n := 0
	for _, r := range TopSeason(rs, 10) {
		if r.XP <= 0 {
			continue
		}
		n++
		fmt.Fprintf(&b, "%d. %s · Level %d · %d XP\n", n, escapeName(names[r.DiscordID]), r.Rank, r.XP)
	}
	if n == 0 {
		b.WriteString("Nobody earned XP this season.\n")
	}
	fmt.Fprintf(&b, "-# Season %d has started: everyone is back to Level 1. Elo ratings carry over.", season+1)
	return b.String()
}

// eventLabels: plain-English names for /stats.
var eventLabels = map[string]string{
	EventLinkStarted: "Link attempts started", EventLinkDone: "Links completed", EventLinkExpired: "Link codes expired",
	EventReportPosted: "Battle posts", EventReportAnswered: "Score reports", EventFinal: "Sessions settled",
	EventDisputed: "Disputes", EventExpired: "Sessions expired (no reports)", EventVoided: "Voided by mods",
}

// StatsText renders /stats: every event kind, zeros included, in a fixed order.
func StatsText(counts map[string]int) string {
	var b strings.Builder
	b.WriteString("**Bot activity, last 7 days**\n")
	for _, k := range EventKinds {
		fmt.Fprintf(&b, "%s: %d\n", eventLabels[k], counts[k])
	}
	return strings.TrimRight(b.String(), "\n")
}

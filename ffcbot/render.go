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
		t := head + "\nReport the score for the **whole match**: every battle you two played before disconnecting. " +
			"Only the two players can answer." + ref
		if m.Reminder == ReminderStale {
			t += "\n⏳ No score yet: if neither of you reports it " + ts(r.EndedAt.Add(ExpireAfter), "R") + ", this match won't count."
		}
		return t
	case StateWaiting:
		if r.Mismatch() {
			t := fmt.Sprintf("%s\n%s says %s; %s says %s. These don't match: fix yours with **Report score**, or press ✅ Agree. "+
				"Still different %s = the mods decide.%s", head, mention(m.A), claimText(m, r.ClaimA), mention(m.B), claimText(m, r.ClaimB),
				ts(r.FirstAt.Add(r.Window()), "R"), ref)
			if m.Reminder == ReminderWindow {
				t += "\n⏳ About 6 h left to agree before the mods decide."
			}
			return t
		}
		who, silent, claim := m.A, m.B, r.ClaimA
		if r.ClaimA == ClaimNone {
			who, silent, claim = m.B, m.A, r.ClaimB
		}
		t := fmt.Sprintf("%s\n%s reported %s. Counts %s unless %s reports something different.%s", head,
			mention(who), claimText(m, claim), ts(r.FirstAt.Add(r.Window()), "R"), mention(silent), ref)
		if m.Reminder == ReminderWindow {
			name := "the other player"
			if m.ReminderNamed {
				name = mention(silent)
			}
			t += "\n⏳ This counts in about 6 h unless " + name + " disagrees."
		}
		return t
	case StateDisputed:
		if r.DisputedBy != "" {
			return "⚠️ " + vs + " · " + mention(r.DisputedBy) + " says the automatic score is wrong: the mods decide" + ref
		}
		return "⚠️ " + vs + " · the scores differ: the mods decide" + ref
	case StateExpired:
		return "⌛ " + vs + " · nobody reported the score within 7 days, so it doesn't count" + ref
	case StateVoid:
		return "🚫 " + vs + " · cancelled by a mod, so it doesn't count" + ref
	case StateSkipped:
		if m.SkipReason == "banned" {
			return "⏭️ " + vs + " · not posted (a player is banned)" + ref
		}
		return "⏭️ " + vs + " · under 2 minutes, not posted" + ref
	case StateFinal:
		if r.Outcome == ClaimDNF {
			return "➖ " + vs + " · didn't finish · no rating change" + ref
		}
		sc, ok := ParseClaim(r.Outcome)
		if !ok {
			return vs + ref
		}
		t := FinalLine(m, sc) + ref
		if r.FinalBy == FinalByModded {
			t += "\n🎮 Score filled in automatically (your games reported each battle)."
			if !m.AutoWindowDone {
				t += " Wrong? Either player can press **Dispute** until " + ts(r.FinalAt.Add(AutoDisputeWindow), "f") + "."
			}
		}
		if strings.HasPrefix(r.FinalBy, "mod:") && r.ClaimA == ClaimNone && r.ClaimB == ClaimNone {
			t += "\n🛠️ Entered by a mod."
		}
		return t
	}
	return vs + ref
}

// FinalLine: "🏆 @W won 3–2 vs @L (1 draw) · @W 1032 (+16) · @L 984 (−16)" for a decided session (winner = more
// battle wins), "🤝 @A 2–2 @B (1 draw) · @A … · @B …" for a drawn one. Not rated (batch 16: plain words): a tournament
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
		line = fmt.Sprintf("🤝 %s %d–%d %s%s", mention(m.A), sc.A, sc.B, mention(m.B), draws)
	} else {
		line = fmt.Sprintf("🏆 %s won %d–%d vs %s%s", mention(w), ww, lw, mention(l), draws)
	}
	if !m.Rated {
		switch {
		case m.TID != 0 && !m.TRated:
			return line + " (tournament match: ratings don't change)"
		case m.Capped:
			return line + " " + CapText(m.CapKind)
		}
		return line + " (ratings update in a minute)"
	}
	return line + fmt.Sprintf(" · %s %d (%s) · %s %d (%s)", mention(w), Shown(rw), signed(dw), mention(l), Shown(rl), signed(dl))
}

// BattleButtons: the post's buttons. nameA/nameB (display names in that server) label the ✅ Agree buttons (batch 16):
// once a player reported, the other can agree with that score in one press ("agreea" = agree with A's answer, only
// B can press it; "agreeb" the other way round).
// CapText: why a final match didn't count for rating (a daily limit), in plain words.
func CapText(kind string) string {
	switch kind {
	case CapPair:
		return fmt.Sprintf("(didn't count for rating: you two already played %d matches that counted today)", PairDailyRated)
	case CapPlayer:
		return fmt.Sprintf("(didn't count for rating: one of you already played %d matches that counted today)", PlayerDailyRated)
	}
	return fmt.Sprintf("(didn't count for rating: daily limit of %d matches per opponent, %d in total)", PairDailyRated, PlayerDailyRated)
}

func BattleButtons(m *Match, nameA, nameB string) []discordgo.MessageComponent {
	id := strconv.FormatInt(m.ID, 10)
	if m.Report.State == StateFinal && m.Report.FinalBy == FinalByModded && !m.AutoWindowDone {
		return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Dispute", Style: discordgo.DangerButton, CustomID: "rep:" + id + ":dispute"},
		}}}
	}
	if !m.Report.Open() {
		return []discordgo.MessageComponent{}
	}
	row := []discordgo.MessageComponent{}
	r := m.Report
	both := r.ClaimA != ClaimNone && r.ClaimB != ClaimNone
	if r.ClaimA != ClaimNone && r.ClaimA != r.ClaimB {
		row = append(row, discordgo.Button{Label: AgreeLabel(r.ClaimA, nameA, nameB, nameA, both), Style: discordgo.SuccessButton, CustomID: "rep:" + id + ":agreea"})
	}
	if r.ClaimB != ClaimNone && r.ClaimA != r.ClaimB {
		row = append(row, discordgo.Button{Label: AgreeLabel(r.ClaimB, nameA, nameB, nameB, both), Style: discordgo.SuccessButton, CustomID: "rep:" + id + ":agreeb"})
	}
	row = append(row,
		discordgo.Button{Label: "Report score", Style: discordgo.PrimaryButton, CustomID: "rep:" + id + ":score"},
		discordgo.Button{Label: "Didn't finish", Style: discordgo.SecondaryButton, CustomID: "rep:" + id + ":dnf"})
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
}

// AgreeLabel: "✅ Agree: Nate 3–2 Tyra" (the claim in the A/B frame, plain names); with both answers on the post,
// "✅ Agree with Tyra: Nate 2–3 Tyra" says whose answer it is. At most 80 characters (Discord's limit).
func AgreeLabel(claim, nameA, nameB, by string, both bool) string {
	what := "didn't finish"
	nameA, nameB, by = truncRunes(nameA, 20), truncRunes(nameB, 20), truncRunes(by, 20)
	if sc, ok := ParseClaim(claim); ok {
		what = fmt.Sprintf("%s %d–%d %s", nameA, sc.A, sc.B, nameB)
		if sc.D > 0 {
			what += " (" + plural(sc.D, "draw", "draws") + ")"
		}
	}
	if both {
		return label("✅ Agree with " + by + ": " + what)
	}
	return label("✅ Agree: " + what)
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
		Title:    "Score for the whole match",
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
	if m.Report.DisputedBy != "" {
		base = fmt.Sprintf("Disputed modded-ROM result `#%d`: %s vs %s · %s · %s\nThe modded ROM reported %s\n%s says that's wrong.",
			m.ID, mention(m.A), mention(m.B), ts(m.StartedAt, "f"), minutes(m.DurationS), claimText(m, m.Report.ClaimA), mention(m.Report.DisputedBy))
	}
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
	if m.Report.DisputedBy != "" {
		return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Keep the modded result", Style: discordgo.PrimaryButton, CustomID: "mod:" + id + ":a"},
			discordgo.Button{Label: "Void", Style: discordgo.SecondaryButton, CustomID: "mod:" + id + ":void"},
		}}}
	}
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
}

// LeaderboardPageOf is LeaderboardPage for a BoardView.
func LeaderboardPageOf(board []*PlayerRating, names, igns map[string]string, page, per int, viewer string, own int, v BoardView) string {
	if len(board) == 0 {
		return fmt.Sprintf("No one on the board yet: it takes %d matches that counted for rating, with one in the last %d days.", LeaderboardMinN, v.Days)
	}
	pages := (len(board) + per - 1) / per
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	var b strings.Builder
	b.WriteString("**FFC leaderboard** (rating · matches won–lost–drawn)")
	if pages > 1 {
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
	fmt.Fprintf(&b, "-# You appear after %d matches that counted for rating, with one in the last %d days.", LeaderboardMinN, v.Days)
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
	fmt.Fprintf(&b, "-# Season %d has started: everyone is back to Level 1. Ratings carry over.", season+1)
	return b.String()
}

// eventLabels: plain-English names for /stats.
var eventLabels = map[string]string{
	EventLinkStarted: "Link attempts started", EventLinkDone: "Links completed", EventLinkExpired: "Link codes expired",
	EventReportPosted: "Battle posts", EventReportAnswered: "Score reports", EventFinal: "Sessions settled",
	EventDisputed: "Disputes", EventExpired: "Sessions expired (no reports)", EventVoided: "Voided by mods",
	EventAutoFinal: "Settled by the modded ROM", EventModCreated: "Entered by mods", EventModScore: "Scores corrected by mods",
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

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

// Weekly integrity summary (batch 14, owner): once a week, at the weekly_post time (or Monday 13:00
// America/New_York when the weekly post is off), the main server's mod log gets COUNTS ONLY over the sessions that
// started in the last 7 days (skipped sessions left out): pairs who played many sessions together, one-sided pair
// records, players whose sessions were mostly against one opponent, and report bursts (many sessions first
// reported within a short time). Players are shown as mentions, which never ping (the mod log allows no mentions).
// Nothing is decided automatically: it is a list for the mods to look at. Thresholds are config
// (integrity_summary), every one with a default:
//
//	"integrity_summary": {"enabled": true, "pair_sessions": 12, "one_sided_min": 6, "one_sided_pct": 90,
//	                      "focus_min": 10, "focus_pct": 75, "burst_count": 6, "burst_minutes": 30, "dispute_min": 2}
//
// Batch 16 (owner): also players in many disputes and players who lose disputes most (a mod used the other
// player's report), counts only.
type IntegritySummary struct {
	Enabled      *bool `json:"enabled,omitempty"`       // default true
	PairSessions int   `json:"pair_sessions,omitempty"` // a pair with at least this many sessions in the week
	OneSidedMin  int   `json:"one_sided_min,omitempty"` // a pair with at least this many decided final sessions...
	OneSidedPct  int   `json:"one_sided_pct,omitempty"` // ...where one side won at least this % of them
	FocusMin     int   `json:"focus_min,omitempty"`     // a player with at least this many sessions...
	FocusPct     int   `json:"focus_pct,omitempty"`     // ...at least this % of them against one opponent
	BurstCount   int   `json:"burst_count,omitempty"`   // at least this many of a player's sessions first reported...
	BurstMinutes int   `json:"burst_minutes,omitempty"` // ...within this many minutes
	DisputeMin   int   `json:"dispute_min,omitempty"`   // batch 16: a player in at least this many disputes / lost ones
}

// IntegrityThresholds: IntegritySummary with its defaults filled in.
type IntegrityThresholds struct {
	PairSessions, OneSidedMin, OneSidedPct, FocusMin, FocusPct, BurstCount, DisputeMin int
	Burst                                                                              time.Duration
}

func (c IntegritySummary) On() bool { return c.Enabled == nil || *c.Enabled }

func (c IntegritySummary) Thresholds() IntegrityThresholds {
	def := func(v, d int) int {
		if v == 0 {
			return d
		}
		return v
	}
	return IntegrityThresholds{PairSessions: def(c.PairSessions, 12), OneSidedMin: def(c.OneSidedMin, 6), OneSidedPct: def(c.OneSidedPct, 90),
		FocusMin: def(c.FocusMin, 10), FocusPct: def(c.FocusPct, 75), BurstCount: def(c.BurstCount, 6), DisputeMin: def(c.DisputeMin, 2),
		Burst: time.Duration(def(c.BurstMinutes, 30)) * time.Minute}
}

func (c IntegritySummary) validate() []error {
	for _, v := range []int{c.PairSessions, c.OneSidedMin, c.FocusMin, c.BurstCount, c.BurstMinutes, c.DisputeMin} {
		if v < 0 || v > 1000 {
			return []error{errors.New("integrity_summary: counts and minutes must be 0..1000 (0 = default)")}
		}
	}
	for _, v := range []int{c.OneSidedPct, c.FocusPct} {
		if v < 0 || v > 100 {
			return []error{errors.New("integrity_summary: percentages must be 0..100 (0 = default)")}
		}
	}
	return nil
}

// IntegrityRow is one flagged pair or player: A (and B for pairs), N of Of.
type IntegrityRow struct {
	A, B  string
	N, Of int
}

// IntegrityReport is the week's flags. Disputes: players in DisputeMin+ disputes (N, of Of sessions);
// LostDisputes: players whose report a mod didn't use in DisputeMin+ settled disputes (N, of Of they were in).
type IntegrityReport struct {
	Pairs, OneSided, Focus, Bursts []IntegrityRow
	Disputes, LostDisputes         []IntegrityRow
	Sessions                       int
}

// DisputeSides: who disputed session m (both players for a disagreement; only the disputer of a modded result) and
// who lost the dispute once a mod settled it (the player whose report the mod didn't use; nobody on a void or
// while it is open). Batch 16, for the integrity summary.
func DisputeSides(m *Match) (in, lost []string) {
	r := m.Report
	if r.DisputedAt.IsZero() {
		return nil, nil
	}
	in = []string{m.A, m.B}
	if r.DisputedBy != "" {
		in = []string{r.DisputedBy}
	}
	if r.State != StateFinal || !strings.HasPrefix(r.FinalBy, "mod:") {
		return in, nil
	}
	if r.DisputedBy != "" { // a modded-ROM result: the mod kept it (ClaimA) = the disputer lost
		if r.Outcome == r.ClaimA {
			lost = []string{r.DisputedBy}
		}
		return in, lost
	}
	switch {
	case r.Outcome == r.ClaimA && r.ClaimB != r.ClaimA:
		lost = []string{m.B}
	case r.Outcome == r.ClaimB && r.ClaimA != r.ClaimB:
		lost = []string{m.A}
	}
	return in, lost
}

// Integrity computes the flags over sessions ms (already limited to the week; skipped ones are ignored).
func Integrity(ms []*Match, th IntegrityThresholds) IntegrityReport {
	var r IntegrityReport
	type pairRec struct {
		a, b          string
		n, aWon, bWon int
	}
	pairs := map[string]*pairRec{}
	opp := map[string]map[string]int{}
	total := map[string]int{}
	reported := map[string][]time.Time{}
	disputes, lost := map[string]int{}, map[string]int{}
	for _, m := range ms {
		if m.Report.State == StateSkipped || m.A == m.B || IsTombstone(m.A) || IsTombstone(m.B) {
			continue
		}
		r.Sessions++
		in, lo := DisputeSides(m)
		for _, id := range in {
			disputes[id]++
		}
		for _, id := range lo {
			lost[id]++
		}
		k := pairKey(m.A, m.B)
		p := pairs[k]
		if p == nil {
			a, b := m.A, m.B
			if a > b {
				a, b = b, a
			}
			p = &pairRec{a: a, b: b}
			pairs[k] = p
		}
		p.n++
		if sc, ok := ParseClaim(m.Report.Outcome); ok && m.Report.State == StateFinal {
			winner := ""
			switch {
			case sc.A > sc.B:
				winner = m.A
			case sc.B > sc.A:
				winner = m.B
			}
			switch winner {
			case p.a:
				p.aWon++
			case p.b:
				p.bWon++
			}
		}
		for _, x := range [][2]string{{m.A, m.B}, {m.B, m.A}} {
			if opp[x[0]] == nil {
				opp[x[0]] = map[string]int{}
			}
			opp[x[0]][x[1]]++
			total[x[0]]++
			if !m.Report.FirstAt.IsZero() {
				reported[x[0]] = append(reported[x[0]], m.Report.FirstAt)
			}
		}
	}
	for _, p := range pairs {
		if p.n >= th.PairSessions {
			r.Pairs = append(r.Pairs, IntegrityRow{A: p.a, B: p.b, N: p.n, Of: p.n})
		}
		decided := p.aWon + p.bWon
		if decided >= th.OneSidedMin {
			switch {
			case p.aWon*100 >= th.OneSidedPct*decided:
				r.OneSided = append(r.OneSided, IntegrityRow{A: p.a, B: p.b, N: p.aWon, Of: decided})
			case p.bWon*100 >= th.OneSidedPct*decided:
				r.OneSided = append(r.OneSided, IntegrityRow{A: p.b, B: p.a, N: p.bWon, Of: decided})
			}
		}
	}
	for id, n := range total {
		if n < th.FocusMin {
			continue
		}
		top, topN := "", 0
		for o, c := range opp[id] {
			if c > topN || (c == topN && o < top) {
				top, topN = o, c
			}
		}
		if topN*100 >= th.FocusPct*n {
			r.Focus = append(r.Focus, IntegrityRow{A: id, B: top, N: topN, Of: n})
		}
	}
	for id, ts := range reported {
		sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
		best := 0
		for i, j := 0, 0; j < len(ts); j++ {
			for ts[j].Sub(ts[i]) > th.Burst {
				i++
			}
			if j-i+1 > best {
				best = j - i + 1
			}
		}
		if best >= th.BurstCount {
			r.Bursts = append(r.Bursts, IntegrityRow{A: id, N: best, Of: total[id]})
		}
	}
	for id, n := range disputes {
		if n >= th.DisputeMin {
			r.Disputes = append(r.Disputes, IntegrityRow{A: id, N: n, Of: total[id]})
		}
	}
	for id, n := range lost {
		if n >= th.DisputeMin {
			r.LostDisputes = append(r.LostDisputes, IntegrityRow{A: id, N: n, Of: disputes[id]})
		}
	}
	for _, rows := range [][]IntegrityRow{r.Pairs, r.OneSided, r.Focus, r.Bursts, r.Disputes, r.LostDisputes} {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].N != rows[j].N {
				return rows[i].N > rows[j].N
			}
			return rows[i].A+rows[i].B < rows[j].A+rows[j].B
		})
	}
	return r
}

// integrityMaxRows: per section, the rest is "…and N more".
const integrityMaxRows = 5

// IntegrityText: the mod-log post (mentions render as names and never ping there).
func IntegrityText(r IntegrityReport, th IntegrityThresholds, from, to time.Time) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔎 **Weekly integrity summary** · sessions started %s – %s (%d) · counts only, nothing was changed\n",
		ts(from, "d"), ts(to, "d"), r.Sessions)
	section := func(title string, rows []IntegrityRow, line func(IntegrityRow) string) {
		if len(rows) == 0 {
			return
		}
		sb.WriteString(title + "\n")
		for k, row := range rows {
			if k == integrityMaxRows {
				fmt.Fprintf(&sb, "• …and %d more\n", len(rows)-k)
				break
			}
			sb.WriteString("• " + line(row) + "\n")
		}
	}
	section(fmt.Sprintf("**Many sessions together** (%d+):", th.PairSessions), r.Pairs, func(x IntegrityRow) string {
		return fmt.Sprintf("%s & %s: %d sessions", mention(x.A), mention(x.B), x.N)
	})
	section(fmt.Sprintf("**One-sided pairs** (%d+ decided sessions, one side %d%%+):", th.OneSidedMin, th.OneSidedPct), r.OneSided, func(x IntegrityRow) string {
		return fmt.Sprintf("%s won %d of %d vs %s", mention(x.A), x.N, x.Of, mention(x.B))
	})
	section(fmt.Sprintf("**Mostly one opponent** (%d+ sessions, %d%%+ vs one player):", th.FocusMin, th.FocusPct), r.Focus, func(x IntegrityRow) string {
		return fmt.Sprintf("%s: %d of %d vs %s", mention(x.A), x.N, x.Of, mention(x.B))
	})
	section(fmt.Sprintf("**Report bursts** (%d+ sessions first reported within %d min):", th.BurstCount, int(th.Burst/time.Minute)), r.Bursts, func(x IntegrityRow) string {
		return fmt.Sprintf("%s: %d sessions (of %d this week)", mention(x.A), x.N, x.Of)
	})
	section(fmt.Sprintf("**Most disputes** (%d+):", th.DisputeMin), r.Disputes, func(x IntegrityRow) string {
		return fmt.Sprintf("%s: %d disputes (of %d sessions)", mention(x.A), x.N, x.Of)
	})
	section(fmt.Sprintf("**Lost most disputes** (%d+ where a mod used the other report):", th.DisputeMin), r.LostDisputes, func(x IntegrityRow) string {
		return fmt.Sprintf("%s: lost %d of %d disputes", mention(x.A), x.N, x.Of)
	})
	if len(r.Pairs)+len(r.OneSided)+len(r.Focus)+len(r.Bursts)+len(r.Disputes)+len(r.LostDisputes) == 0 {
		sb.WriteString("Nothing over the thresholds this week.")
	}
	return sb.String()
}

// SplitLines cuts text into parts of at most n characters at line ends (a single longer line is cut by truncRunes).
func SplitLines(text string, n int) []string {
	var out []string
	cur := ""
	for _, line := range strings.Split(text, "\n") {
		line = truncRunes(line, n)
		switch {
		case cur == "":
			cur = line
		case len([]rune(cur))+1+len([]rune(line)) <= n:
			cur += "\n" + line
		default:
			out = append(out, cur)
			cur = line
		}
	}
	return append(out, cur)
}

// MatchesStartedSince: every session that started at or after since (any state), oldest first.
func (s *Store) MatchesStartedSince(ctx context.Context, since time.Time) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE started_at >= $1 ORDER BY started_at, id`, since)
}

// integritySchedule: the weekly_post time, or Monday 13:00 America/New_York when the weekly post is off.
func (c *Config) integritySchedule() WeeklyPost {
	if c.WeeklyPost.Enabled && c.WeeklyPost.loc != nil {
		return c.WeeklyPost
	}
	loc, err := time.LoadLocation(DefaultWeeklyZone)
	if err != nil {
		loc = time.UTC
	}
	return WeeklyPost{Enabled: true, Weekday: "Monday", loc: loc, hour: DefaultWeeklyHour}
}

// integrityWeekly posts the summary once a week (meta integrity_last = that local date, saved after the post).
func (b *Bot) integrityWeekly() {
	cfg := b.cfg()
	if !cfg.Integrity.On() {
		return
	}
	sched := cfg.integritySchedule()
	today, due := sched.Due(b.now())
	if !due {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if last, err := b.store.Meta(ctx, "integrity_last"); err != nil || last == today {
		return
	}
	to := b.now()
	from := to.Add(-7 * 24 * time.Hour)
	ms, err := b.store.MatchesStartedSince(ctx, from)
	if err != nil {
		log.Printf("integrity summary: %v", err)
		return
	}
	th := cfg.Integrity.Thresholds()
	for _, part := range SplitLines(IntegrityText(Integrity(ms, th), th, from, to), 1900) { // batch 16: six sections can need two posts
		b.modLogMain(ctx, part)
	}
	_ = b.store.SetMeta(ctx, "integrity_last", today)
}

package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

// Daily-limit warnings before a match counts (batch 17a, owner). /profile (your own) shows how many rated matches
// are left today and the players you can't play a rated match against any more today; a battle post says up front
// that the match won't count for rating when a cap is already full for that server day (elo.go: PairDailyRated per
// pair, PlayerDailyRated per player). Counted from the rated final matches of the same server day; the replay stays
// the authority (a mod's void can free a cap, a later dispute result can take one).

// DayCount: a player's rated matches on one server day: in total, and per opponent the pair's rated matches in the
// 7 server days ending with that day (batch 47: the pair counters with the comeback rule, paircap47.go). WeekCap =
// the weekly pair cap (rules42.go; 0 = none).
type DayCount struct {
	ID      string
	Day     string
	Total   int
	Pairs   map[string][]pairEvent
	WeekCap int
}

// RatedOnDay: player id's rated matches (from finals, any order) of server day `day` (Total) and of that day and the
// 6 before (Pairs), leaving out match skip (the match being posted).
func RatedOnDay(finals []*Match, id, day string, dayOf DayFunc, skip int64) DayCount {
	c := DayCount{ID: id, Day: day, Pairs: map[string][]pairEvent{}, WeekCap: DefaultPairWeeklyRated}
	week := daySet(weekDays(day)...)
	for _, m := range finals {
		if m.ID == skip || !m.Rated || m.Report.State != StateFinal || (m.A != id && m.B != id) || (m.TID != 0 && m.TRated) {
			continue
		}
		d := dayOf(m.StartedAt)
		if !week[d] {
			continue
		}
		in := ratedInputs([]*Match{m})[0]
		var w, l string // no readable score: counted like a draw
		if sc, ok := ParseClaim(in.Outcome); ok {
			w, l = winnerLoser(in, SessionResult(sc))
		}
		opp := OtherPlayer(m, SideOf(m, id))
		c.Pairs[opp] = append(c.Pairs[opp], pairEvent{At: m.StartedAt, ID: m.ID, Day: d, Winner: w, Loser: l, Tier: pairTier(in.Tier)})
		if d == day {
			c.Total++
		}
	}
	return c
}

// DayPairCount / WeekPairCount: the pair counters vs opp (today; the 7 server days up to today).
func (c DayCount) DayPairCount(opp string) int {
	d, _ := pairWindows(c.Pairs[opp], c.Day)
	return d.Count
}

func (c DayCount) WeekPairCount(opp string) int {
	_, ws := pairWindows(c.Pairs[opp], c.Day)
	return ws[0].Count
}

// pairCap: the pair cap vs opp that holds back a match no matter who wins ("" = none), the player whose win would
// still count ("" = nobody: the counter is full with wins level, or no cap is full) and the tiers that win must be
// in ("" = no tier picked; the comeback rule counts wins per tier, paircap47.go).
func (c DayCount) pairCap(opp string) (kind, onlyIf string, tiers []string) {
	dayW, weekWs := pairWindows(c.Pairs[opp], c.Day)
	// A win that is no comeback (a tier nobody won in): the cap that holds it back. A draw always counts.
	kind = pairCapKind(dayW, weekWs, c.WeekCap, c.ID, opp, "\x00")
	if kind == "" {
		return "", "", nil
	}
	for _, who := range []string{c.ID, opp} {
		other := opp
		if who == opp {
			other = c.ID
		}
		var ts []string
		for _, t := range append([]string{""}, FormatTiers...) {
			if pairCapKind(dayW, weekWs, c.WeekCap, who, other, t) == "" {
				ts = append(ts, t)
			}
		}
		if len(ts) == 0 {
			continue
		}
		if onlyIf != "" { // both can still come back (in different tiers): no names
			return kind, pairCapBoth, nil
		}
		onlyIf, tiers = who, ts
	}
	return kind, onlyIf, tiers
}

// pairCapBoth: pairCap's onlyIf when either player's win (each in a tier they are behind in) would still count.
const pairCapBoth = "\x00both"

// CapsLeftText: "Rated matches left today: 17 (none left vs Tyra, Max)". names = display names of opponents.
func CapsLeftText(c DayCount, names func(id string) string) string {
	return CapsLeftTextReset(c, names, time.Time{})
}

// CapsLeftTextReset is CapsLeftText with the time of the next server-day reset (batch 52, bot audit R9: the text
// said "6 AM Eastern" whatever rating_day was set to); zero = the default wording.
func CapsLeftTextReset(c DayCount, names func(id string) string, reset time.Time) string {
	left := PlayerDailyRated - c.Total
	if left < 0 {
		left = 0
	}
	t := fmt.Sprintf("Rated matches left today: %d", left)
	if left == 0 {
		if !reset.IsZero() {
			// Batch 53 (wording audit W50): a Discord timestamp, so each player reads it in their own time zone.
			return t + " (resets " + ts(reset, "t") + ", " + ts(reset, "R") + ")"
		}
		return t + " (" + DailyResetText(time.Now()) + ")" // batch 55 (U22): a Discord time
	}
	full := map[string][]string{} // by when the limit ends
	seen := map[string]bool{}
	for opp := range c.Pairs {
		seen[opp] = true
	}
	for opp := range seen {
		switch k, _, _ := c.pairCap(opp); {
		case k == "" || IsTombstone(opp):
		case k == CapPairWeek:
			full["for this week"] = append(full["for this week"], opp)
		default:
			full["for today"] = append(full["for today"], opp)
		}
	}
	for _, when := range []string{"for today", "for this week"} {
		if len(full[when]) == 0 {
			continue
		}
		sort.Strings(full[when])
		var ns []string
		for _, id := range full[when] {
			ns = append(ns, escapeName(names(id)))
		}
		// Batch 53 (wording audit W49): the rule itself (a comeback or a draw still counts) lives in /help Rating.
		t += "\n-# Rating limit reached vs " + strings.Join(ns, ", ") + " " + when + " (" + HelpRef(HelpRating) + ")."
	}
	return t
}

// SameOriginNote (batch 42): the battle post's first line for a same console / same home connection session that
// mods haven't allowed. The post is public, so it doesn't say why (batch 168); mods see it.
func SameOriginNote() string {
	return iconPrefix("ui_warn") + "**Won't be rated** for you two right now. A mod can tell you why and may allow it."
}

// CapNote: the battle post's first line when a cap is already full for the match's day ("" = it can still count).
// name: a player's display name. Batch 47: when a pair cap is full but a comeback win would still count, it says so.
func CapNote(a, b DayCount, bID string, name func(id string) string) string {
	if a.Total >= PlayerDailyRated || b.Total >= PlayerDailyRated {
		return iconPrefix("ui_warn") + fmt.Sprintf("**Won't be rated:** one of you already played %d rated matches today (", PlayerDailyRated) + HelpRef(HelpRating) + ")."
	}
	kind, onlyIf, tiers := a.pairCap(bID)
	if kind == "" {
		return ""
	}
	// Batch 53 (wording audit W45, W46): "Rating limit for you two today: only … still changes ratings."
	when, period := "today", "today's"
	if kind == CapPairWeek {
		when, period = "this week", "this week's"
	}
	if onlyIf == pairCapBoth {
		return iconPrefix("ui_warn") + "**Rating limit for you two " + when + ":** only a draw, or a win by whoever won fewer of " + period +
			" matches in that tier, still changes ratings (" + HelpRef(HelpRating) + ")."
	}
	if onlyIf != "" { // batch 20: the limits are explained in /help Rating only
		return iconPrefix("ui_warn") + "**Rating limit for you two " + when + ":** only a win by **" +
			name(onlyIf) + "**" + tierText(tiers) + " or a draw still changes ratings (" + HelpRef(HelpRating) + ")."
	}
	return iconPrefix("ui_warn") + "**Rating limit for you two " + when + ":** only a draw still changes ratings (" + HelpRef(HelpRating) + ")."
}

// capNote: CapNote for an open, non-tournament match m ("" otherwise; a tournament match has its own label instead).
func (b *Bot) capNote(ctx context.Context, m *Match) string {
	if b.store == nil || m.TID != 0 || !m.Report.Open() {
		return ""
	}
	fa, err := b.store.FinalOf(ctx, m.A)
	if err != nil {
		log.Printf("cap note %d: %v", m.ID, err)
		return ""
	}
	fb, err := b.store.FinalOf(ctx, m.B)
	if err != nil {
		log.Printf("cap note %d: %v", m.ID, err)
		return ""
	}
	if rules, err := b.ratingRules(ctx); err == nil {
		if rules.samePerson(m.A, m.B) { // batch 48
			return SamePersonNote()
		}
		if m.SameOrigin && !rules.allowed(m.A, m.B) { // batch 42: rules42.go
			return SameOriginNote()
		}
	}
	dayOf := b.cfg().DayOf()
	day := dayOf(m.StartedAt)
	ca, cb := RatedOnDay(fa, m.A, day, dayOf, m.ID), RatedOnDay(fb, m.B, day, dayOf, m.ID)
	ca.WeekCap, cb.WeekCap = b.cfg().RatingRules().PairWeekly, b.cfg().RatingRules().PairWeekly
	return CapNote(ca, cb, m.B, func(id string) string { // names per post: fillNoteNames
		if id == m.A {
			return noteNameA
		}
		return noteNameB
	})
}

// capsLine: the /profile line for player id today ("" without data).
func (b *Bot) capsLine(ctx context.Context, guildID, id string) string {
	if b.store == nil || b.cfg().RatingModes && !b.isRanked(ctx, id) { // a Casual player's matches are never rated
		return ""
	}
	fin, err := b.store.FinalOf(ctx, id)
	if err != nil {
		return ""
	}
	dayOf := b.cfg().DayOf()
	c := RatedOnDay(fin, id, dayOf(b.now()), dayOf, 0)
	c.WeekCap = b.cfg().RatingRules().PairWeekly
	return CapsLeftTextReset(c, func(o string) string { return b.displayName(guildID, o) }, b.cfg().NextDayReset(b.now()))
}

// Batch 47: the cap note is made once per match and shown in every server's post, so it names the players with
// these markers and each post fills in that server's names (fillNoteNames).
const (
	noteNameA = "\x00A\x00"
	noteNameB = "\x00B\x00"
)

// fillNoteNames: label with the markers replaced by the players' names in this server.
func fillNoteNames(label, nameA, nameB string) string {
	return strings.NewReplacer(noteNameA, escapeName(nameA), noteNameB, escapeName(nameB)).Replace(label)
}

// tierText: "" when the win counts with no tier picked only, else " (S tier or no tier)".
func tierText(tiers []string) string {
	if len(tiers) == 1 && tiers[0] == "" {
		return ""
	}
	var ns []string
	for _, t := range tiers {
		if t == "" {
			t = "no tier"
		} else {
			t += " tier"
		}
		ns = append(ns, t)
	}
	return " (" + strings.Join(ns, " or ") + ")"
}

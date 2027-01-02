package main

import (
	"context"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Achievements (batch 17b, owner). Badges are COMPUTED FROM HISTORY (the bot's final matches, finished tournaments,
// link requests and the game server's current links) and stored in the achievements table with INSERT ... ON
// CONFLICT DO NOTHING, so a run is idempotent and can be repeated any time (hourly from tick, and right before the
// weekly post). A badge, once earned, is kept: a later void doesn't take it back. Deleted (forgotten) accounts earn
// none; /forget-me deletes a member's badges, /mod bot transfer moves them (memberRewriteHooks).
//
// /profile shows them as emoji + name (standard Unicode emoji: application emojis would need uploading images, not
// simple). New badges are announced only in the weekly post (highlights.go), never as separate pings. The first run
// over old history stores what was already earned without announcing it (announce=false), so the first weekly post
// after the install isn't flooded.

// Badge ids (stored) in display order.
const (
	BadgeFirstMatch  = "first_match"
	BadgeMatches10   = "matches_10"
	BadgeMatches50   = "matches_50"
	BadgeMatches100  = "matches_100"
	BadgeBeatNo1     = "beat_no1" // owner 2026-12-12: replaces "beat_top10" (never released)
	BadgeStreak5     = "streak_5"
	BadgeEveryWeek   = "every_week"
	BadgeFinalist    = "t_finalist"
	BadgeChampion    = "t_champion"
	BadgeFirstLink   = "first_link"
	BadgeOpponents10 = "opponents_10"
)

// Badge is one achievement's look.
type Badge struct {
	ID, Name string
	Icon     string // in-game UI icon key (ui_icons.go), "" = none
}

// Badges: every badge, in display order.
var Badges = []Badge{
	{BadgeFirstLink, "Linked a friend code", ""},
	{BadgeFirstMatch, "First match", ""},
	{BadgeMatches10, "10 matches", ""},
	{BadgeMatches50, "50 matches", ""},
	{BadgeMatches100, "100 matches", ""},
	{BadgeOpponents10, "10 different opponents", ""},
	{BadgeStreak5, "5 wins in a row", ""},
	{BadgeBeatNo1, "Beat the #1 player", ""},
	{BadgeEveryWeek, "Played every week of a season", ""},
	{BadgeFinalist, "Tournament finalist", "ui_second"},
	{BadgeChampion, "Tournament champion", "ui_trophy"},
}

// BadgeByID: the look of a stored badge id (ok=false for an unknown one).
func BadgeByID(id string) (Badge, bool) {
	for _, bd := range Badges {
		if bd.ID == id {
			return bd, true
		}
	}
	return Badge{}, false
}

// AchTournament: a finished tournament's finalists (the two players of the final; Swiss and round robin: the top two
// who didn't drop) and champion.
type AchTournament struct {
	Champion   string
	Finalists  []string
	FinishedAt time.Time
}

// AchInputs: the history badges are computed from.
type AchInputs struct {
	Finals      []*Match             // final matches (any order)
	Links       map[string]time.Time // Discord id -> first link
	Tournaments []AchTournament      // finished tournaments
	Seasons     []Season             // ENDED seasons (Season 1's Start may be zero: then it starts at the first match)
	// Rules: who counts as #1 (batch 42: established players only, rules42.go); zero = the defaults.
	Rules *RatingRules
}

// Earned: player -> badge -> when the history shows it was reached.
type Earned map[string]map[string]time.Time

func (e Earned) add(id, badge string, at time.Time) {
	if IsTombstone(id) || id == "" || id == ByeID {
		return
	}
	if e[id] == nil {
		e[id] = map[string]time.Time{}
	}
	if old, ok := e[id][badge]; !ok || at.Before(old) {
		e[id][badge] = at
	}
}

// ComputeAchievements: every badge the history shows. Pure, so the same history always gives the same badges.
func ComputeAchievements(in AchInputs) Earned {
	out := Earned{}
	for id, at := range in.Links {
		out.add(id, BadgeFirstLink, at)
	}
	// Scored final matches (not "didn't finish"), in match order.
	var ms []*Match
	for _, m := range in.Finals {
		if m.Report.State != StateFinal {
			continue
		}
		if _, ok := ParseClaim(m.Report.Outcome); ok {
			ms = append(ms, m)
		}
	}
	sort.Slice(ms, func(i, j int) bool {
		if !ms[i].StartedAt.Equal(ms[j].StartedAt) {
			return ms[i].StartedAt.Before(ms[j].StartedAt)
		}
		return ms[i].ID < ms[j].ID
	})
	count := map[string]int{}
	streak := map[string]int{}
	opps := map[string]map[string]bool{}
	rating := map[string]float64{} // the Elo after each player's last rated match so far
	rules := DefaultRatingRules(nil)
	if in.Rules != nil {
		rules = *in.Rules
	}
	est := OpponentSet{} // batch 42: qualifying opponents so far (rules42.go)
	for _, m := range ms {
		sc, _ := ParseClaim(m.Report.Outcome)
		at := m.EndedAt
		// The #1 BEFORE this match: the highest rating among established players (batch 42).
		no1 := numberOne(rating, est, rules)
		// Batch 48: the skill badges (opponents, streak, Beat #1) come only from rated matches.
		noBadge := noBadgeMatch(m, rules)
		for _, side := range []struct {
			me, other string
			won, lost int
		}{{m.A, m.B, sc.A, sc.B}, {m.B, m.A, sc.B, sc.A}} {
			if noBadge {
				break
			}
			count[side.me]++
			switch count[side.me] {
			case 1:
				out.add(side.me, BadgeFirstMatch, at)
			case 10:
				out.add(side.me, BadgeMatches10, at)
			case 50:
				out.add(side.me, BadgeMatches50, at)
			case 100:
				out.add(side.me, BadgeMatches100, at)
			}
			if !m.Rated {
				continue // batch 48: an unrated match neither builds nor breaks a skill badge
			}
			if !IsTombstone(side.other) {
				if opps[side.me] == nil {
					opps[side.me] = map[string]bool{}
				}
				opps[side.me][side.other] = true
				if len(opps[side.me]) == 10 {
					out.add(side.me, BadgeOpponents10, at)
				}
			}
			switch {
			case side.won > side.lost:
				streak[side.me]++
				if streak[side.me] == 5 {
					out.add(side.me, BadgeStreak5, at)
				}
				if no1 != "" && side.other == no1 {
					out.add(side.me, BadgeBeatNo1, at)
				}
			default: // a loss or a drawn match ends a streak
				streak[side.me] = 0
			}
		}
		if m.Rated {
			rating[m.A], rating[m.B] = m.AfterA, m.AfterB
			if rules.Counts(m.DurationS) {
				est.Add(m.A, m.B)
			}
		}
	}
	// Every week of an ended season: the season split into 7-day weeks from its start, at least one scored match started
	// in each. A quarter isn't a whole number of weeks: the days left over belong to the last week, or a season of 13 weeks
	// and 1 day would ask for a match on that day.
	first := time.Time{}
	if len(ms) > 0 {
		first = ms[0].StartedAt
	}
	for _, s := range in.Seasons {
		start := s.Start
		if start.IsZero() {
			start = first
		}
		if start.IsZero() || !start.Before(s.End) {
			continue
		}
		weeks := max(int(s.End.Sub(start)/(7*24*time.Hour)), 1)
		played := map[string]map[int]bool{}
		for _, m := range ms {
			if m.StartedAt.Before(start) || !m.StartedAt.Before(s.End) || noBadgeMatch(m, rules) {
				continue
			}
			w := min(int(m.StartedAt.Sub(start)/(7*24*time.Hour)), weeks-1)
			for _, id := range []string{m.A, m.B} {
				if played[id] == nil {
					played[id] = map[int]bool{}
				}
				played[id][w] = true
			}
		}
		for id, ws := range played {
			if len(ws) == weeks {
				out.add(id, BadgeEveryWeek, s.End)
			}
		}
	}
	for _, t := range in.Tournaments {
		for _, id := range t.Finalists {
			out.add(id, BadgeFinalist, t.FinishedAt)
		}
		if t.Champion != "" {
			out.add(t.Champion, BadgeFinalist, t.FinishedAt)
			out.add(t.Champion, BadgeChampion, t.FinishedAt)
		}
	}
	return out
}

// noBadgeMatch (batch 48, ideas 1.4): no badge at all from a same console / network match mods haven't allowed or a
// "same person" pair.
func noBadgeMatch(m *Match, r RatingRules) bool {
	return r.samePerson(m.A, m.B) || (m.SameOrigin && !r.allowed(m.A, m.B))
}

// numberOne: the id holding the #1 rating among the established players (batch 42, rules42.go; ties by id; "" when
// nobody is established yet).
func numberOne(rating map[string]float64, est OpponentSet, r RatingRules) string {
	best := ""
	for id := range rating {
		if !r.Established(est.Count(id)) {
			continue
		}
		if best == "" || rating[id] > rating[best] || (rating[id] == rating[best] && id < best) {
			best = id
		}
	}
	return best
}

// TournamentFinalists: the two players of the final of a finished tournament: double elimination = the grand
// final's players; Swiss and round robin = the top two of the standings who didn't drop.
func TournamentFinalists(t *Tournament, ps []TPlayer, ms []*TMatch) []string {
	if t.Format == FormatDoubleElim {
		for _, m := range ms {
			if m.Bracket == BracketFinal && m.State == TMDone {
				var out []string
				for _, id := range []string{m.A, m.B} {
					if id != "" && id != ByeID {
						out = append(out, id)
					}
				}
				return out
			}
		}
		return nil
	}
	ids := make([]string, 0, len(ps))
	rating, dropped := map[string]float64{}, map[string]bool{}
	for _, p := range ps {
		ids = append(ids, p.ID)
		rating[p.ID], dropped[p.ID] = p.Rating, p.Dropped
	}
	var st []Standing
	if t.Format == FormatRoundRobin {
		st = RoundRobinStandings(ids, rating, ms, t.Rules.Ties)
	} else {
		st = SwissStandings(ids, rating, ms, t.Rules.Ties)
	}
	var out []string
	for _, s := range st {
		if !dropped[s.ID] && len(out) < 2 {
			out = append(out, s.ID)
		}
	}
	return out
}

// ---------------------------------------------------------------- running it

// achievementsEvery: how often tick recomputes the badges.
const achievementsEvery = time.Hour

// achievementsTick: the hourly recompute (meta ach_last).
func (b *Bot) achievementsTick(ctx context.Context) {
	last, _ := b.store.Meta(ctx, "ach_last")
	if t, err := strconv.ParseInt(last, 10, 64); err == nil && b.now().Sub(time.Unix(t, 0)) < achievementsEvery {
		return
	}
	if err := b.updateAchievements(ctx); err != nil {
		log.Printf("achievements: %v", err)
		return
	}
	_ = b.store.SetMeta(ctx, "ach_last", strconv.FormatInt(b.now().Unix(), 10))
}

// updateAchievements computes every badge from history and stores the new ones. The very first run stores them
// without announcing (meta achievements_seeded).
func (b *Bot) updateAchievements(ctx context.Context) error {
	in, err := b.achievementInputs(ctx)
	if err != nil {
		return err
	}
	seeded, err := b.store.Meta(ctx, "achievements_seeded")
	if err != nil {
		return err
	}
	n, err := b.store.AddAchievements(ctx, ComputeAchievements(in), seeded != "", b.now())
	if err != nil {
		return err
	}
	if seeded == "" {
		log.Printf("achievements: first run stored %d badge(s) from history (not announced)", n)
		return b.store.SetMeta(ctx, "achievements_seeded", strconv.FormatInt(b.now().Unix(), 10))
	}
	return nil
}

// achievementInputs reads the history: final matches, finished tournaments, ended seasons, link times (the bot's
// finished link requests; accounts linked through the game server without one count from now).
func (b *Bot) achievementInputs(ctx context.Context) (AchInputs, error) {
	rules, rerr := b.ratingRules(ctx) // batch 48: with the mods' lists (badges skip what they rule out)
	if rerr != nil {
		rules = b.cfg().RatingRules()
	}
	in := AchInputs{Rules: &rules}
	var err error
	if in.Finals, err = b.store.FinalMatches(ctx); err != nil {
		return in, err
	}
	if in.Links, err = b.store.FirstLinks(ctx); err != nil {
		return in, err
	}
	if ids, err := b.linkedPlayers(ctx); err == nil { // the game server not answering only delays these
		for _, id := range ids {
			if _, ok := in.Links[id]; !ok {
				in.Links[id] = b.now()
			}
		}
	}
	ts, err := b.store.tournamentsWhere(ctx, `WHERE state = $1 ORDER BY id`, TStateFinished)
	if err != nil {
		return in, err
	}
	for _, t := range ts {
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			return in, err
		}
		ms, err := b.store.TMatches(ctx, t.ID)
		if err != nil {
			return in, err
		}
		in.Tournaments = append(in.Tournaments, AchTournament{Champion: t.Champion, Finalists: TournamentFinalists(t, ps, ms), FinishedAt: t.FinishedAt})
	}
	rule := b.cfg().SeasonRule()
	for n := 1; n < rule.At(b.now()).N; n++ {
		in.Seasons = append(in.Seasons, rule.ByNumber(n))
	}
	return in, nil
}

// BadgesLine: "Badges: Linked a friend code · First match" in display order ("" without badges).
func BadgesLine(have map[string]bool) string {
	var parts []string
	for _, bd := range Badges {
		if have[bd.ID] {
			parts = append(parts, iconText(bd.Icon, bd.Name))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "Badges: " + strings.Join(parts, " · ")
}

// profileBadgesLine: the /profile hook (one line with a newline, "" when none or on error).
func (b *Bot) profileBadgesLine(ctx context.Context, id string) string {
	if b.store == nil {
		return ""
	}
	as, err := b.store.AchievementsOf(ctx, id)
	if err != nil {
		return ""
	}
	have := map[string]bool{}
	for _, a := range as {
		have[a.Badge] = true
	}
	if l := BadgesLine(have); l != "" {
		return l + "\n"
	}
	return ""
}

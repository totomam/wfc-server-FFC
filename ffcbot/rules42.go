package main

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Batch 42 (owner @totomam, "Do 1-4" of the anti-alt-account options): rating protection on top of the daily caps
// (elo.go). Every rule is part of the replay, so a void or a late result is simply replayed.
//
//   - Same console / same home connection (option 2): the game server flags a session whose two profiles share a
//     console device id or an IPv4 /24 (IPv6 /64) at reservation (ffc_battles.same_console / same_network, booleans
//     only). Such a session posts and can be reported but is unrated (CapOrigin), unless mods allowed the pair
//     (/mod rating allow-pair; rating_allowed_pairs). The allow-list only lifts this rule, never a cap.
//   - Weekly pair cap (option 3): a pair gets at most PairWeekly rated sessions in 7 server days (the session's server
//     day and the 6 before it; the daily caps count per server day too). Over it: unrated (CapPairWeek).
//   - Established players (options 1 and 4): a player is established once they have rated sessions of at least
//     EstMinS seconds against EstOpponents different players (Established, OpponentSet: one helper for both rules).
//     Option 4: only established players are on the leaderboard (every view: /leaderboard, the live board, the
//     weekly post), get a rating-tier role, or count as #1 for the Beat #1 badge. Option 1: when an established player
//     meets one who isn't, the established player's change is scaled by NewFactor (gains and losses); the new
//     player's own change stays whole; two new players: both whole. Established status is counted from the whole
//     history, so players who already qualify are established at once. The scaling only applies to sessions that
//     started at or after ScaleFrom (the first replay after the batch 42 deploy, meta "rules42_scale_from"), so no
//     rating change players already saw is rewritten.
//
// Config (top level of ffcbot.json; 0 or absent = default):
//
//	"pair_weekly_rated": 5                 pair counter cap in 7 server days (batch 47: comebacks lower it)
//	"established_opponents": 5             different opponents to be established
//	"established_min_minutes": 10          minimum session length that counts towards it (one full battle is ~14 min)
//	"unestablished_opponent_factor": 0.25  the established player's share of the change vs a new player (0..1)
type Batch42 struct {
	PairWeeklyRated             int      `json:"pair_weekly_rated,omitempty"`
	EstablishedOpponents        int      `json:"established_opponents,omitempty"`
	EstablishedMinMinutes       int      `json:"established_min_minutes,omitempty"`
	UnestablishedOpponentFactor *float64 `json:"unestablished_opponent_factor,omitempty"`
}

const (
	DefaultPairWeeklyRated       = 5 // batch 47: was 8
	DefaultEstablishedOpponents  = 5
	DefaultEstablishedMinMinutes = 10
	DefaultUnestablishedFactor   = 0.25
)

func (c *Config) validateBatch42() []error {
	var errs []error
	if v := c.PairWeeklyRated; v < 0 || v > 1000 {
		errs = append(errs, errors.New("pair_weekly_rated must be 0..1000 (0 = default 5)"))
	}
	if v := c.EstablishedOpponents; v < 0 || v > 100 {
		errs = append(errs, errors.New("established_opponents must be 0..100 (0 = default 5)"))
	}
	if v := c.EstablishedMinMinutes; v < 0 || v > 180 {
		errs = append(errs, errors.New("established_min_minutes must be 0..180 (0 = default 10)"))
	}
	if f := c.UnestablishedOpponentFactor; f != nil && (*f < 0 || *f > 1) {
		errs = append(errs, errors.New("unestablished_opponent_factor must be 0..1 (default 0.25)"))
	}
	return errs
}

// RatingRules: the configurable replay rules (elo.go ReplayRules).
type RatingRules struct {
	DayOf        DayFunc
	PairWeekly   int     // rated sessions per pair in 7 server days (0 = no weekly cap)
	EstOpponents int     // different opponents to be established
	EstMinS      int     // minimum session length (seconds) that counts towards it
	NewFactor    float64 // the established player's share vs a player who isn't established
	ScaleFrom    time.Time
	// Allowed: mods' allow-list for the same console / same network rule (nil = nobody).
	Allowed func(a, b string) bool
	// Batch 48 (batch48.go): mods' "same person" list (nil = nobody), and the start of gains-only scaling.
	SamePerson    func(a, b string) bool
	GainsOnlyFrom time.Time
}

// DefaultRatingRules: every batch 42 default, scaling from the start of history (tests).
func DefaultRatingRules(dayOf DayFunc) RatingRules {
	return RatingRules{DayOf: dayOf, PairWeekly: DefaultPairWeeklyRated, EstOpponents: DefaultEstablishedOpponents,
		EstMinS: DefaultEstablishedMinMinutes * 60, NewFactor: DefaultUnestablishedFactor}
}

// RatingRules: the configured rules (ScaleFrom and Allowed are the bot's, see Bot.ratingRules).
func (c *Config) RatingRules() RatingRules {
	r := DefaultRatingRules(c.DayOf())
	if c.PairWeeklyRated > 0 {
		r.PairWeekly = c.PairWeeklyRated
	}
	if c.EstablishedOpponents > 0 {
		r.EstOpponents = c.EstablishedOpponents
	}
	if c.EstablishedMinMinutes > 0 {
		r.EstMinS = c.EstablishedMinMinutes * 60
	}
	if c.UnestablishedOpponentFactor != nil {
		r.NewFactor = *c.UnestablishedOpponentFactor
	}
	return r
}

// Counts: a rated session of durationS seconds counts towards being established.
func (r RatingRules) Counts(durationS int) bool { return durationS >= r.EstMinS }

// Established: a player with opponents qualifying opponents is established (THE helper of options 1 and 4).
func (r RatingRules) Established(opponents int) bool { return opponents >= r.EstOpponents }

// EstablishedPlayer: Established for a replayed player (nil = no rating yet).
func (r RatingRules) EstablishedPlayer(p *PlayerRating) bool {
	return p != nil && r.Established(p.Opponents)
}

func (r RatingRules) scales(at time.Time) bool {
	return r.ScaleFrom.IsZero() || !at.Before(r.ScaleFrom)
}

func (r RatingRules) allowed(a, b string) bool {
	return r.Allowed != nil && r.Allowed(a, b) && !r.samePerson(a, b) // batch 48: the "same person" list wins
}

// OpponentSet: each player's different qualifying opponents (a repeat opponent counts once).
type OpponentSet map[string]map[string]bool

// Add records a qualifying session between a and b (both directions).
func (o OpponentSet) Add(a, b string) {
	if a == b {
		return
	}
	for _, x := range [][2]string{{a, b}, {b, a}} {
		if o[x[0]] == nil {
			o[x[0]] = map[string]bool{}
		}
		o[x[0]][x[1]] = true
	}
}

// Count: id's different qualifying opponents.
func (o OpponentSet) Count(id string) int { return len(o[id]) }

// weekDays: day ("2006-01-02") and the 6 server days before it.
func weekDays(day string) []string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return []string{day}
	}
	out := make([]string, 7)
	for i := range out {
		out[i] = t.AddDate(0, 0, -i).Format("2006-01-02")
	}
	return out
}

// ratingRules: the configured rules with the bot's ScaleFrom (meta rules42_scale_from, set to now at the first call:
// the batch 42 deploy) and the mods' allow-list.
func (b *Bot) ratingRules(ctx context.Context) (RatingRules, error) {
	r := b.cfg().RatingRules()
	if b.store == nil {
		return r, nil
	}
	v, err := b.store.Meta(ctx, rules42ScaleFromKey)
	if err != nil {
		return r, err
	}
	from, perr := time.Parse(time.RFC3339Nano, v)
	if v == "" || perr != nil {
		from = b.now().UTC()
		if err := b.store.SetMeta(ctx, rules42ScaleFromKey, from.Format(time.RFC3339Nano)); err != nil {
			return r, err
		}
	}
	r.ScaleFrom = from
	allowed, err := b.store.AllowedPairs(ctx)
	if err != nil {
		return r, err
	}
	r.Allowed = func(a, b string) bool { return allowed[pairKey(a, b)] }
	// Batch 48: the "same person" list and gains-only scaling from the first replay after the deploy.
	same, err := b.store.SamePersonPairs(ctx)
	if err != nil {
		return r, err
	}
	r.SamePerson = func(a, b string) bool { return same[pairKey(a, b)] }
	if r.GainsOnlyFrom, err = b.metaTime(ctx, rules48GainsFromKey); err != nil {
		return r, err
	}
	return r, nil
}

// NewPlayerLine: the /profile line of a player who isn't established yet, with the NEW icon: "New: on the
// leaderboard after rated games vs 5 different players (3/5)" ("" once established).
// minS: how long a match must last to count for it (0 = not said).
func NewPlayerLine(opponents, need, minS int) string {
	if (RatingRules{EstOpponents: need}).Established(opponents) { // batch 43: the one helper (the board's mark too)
		return ""
	}
	return fmt.Sprintf("%sNew player: on the leaderboard after rated matches%s vs %d different players (%d of %d so far)", iconPrefix("ui_new"), minLengthText(minS), need, opponents, need)
}

// minLengthText: " (10+ min)", how long a match must last to count towards being established ("" for 0).
func minLengthText(seconds int) string {
	if seconds <= 0 {
		return ""
	}
	return fmt.Sprintf(" (%d+ min)", seconds/60)
}

// ReducedLine: the result card's line when the established player's change was scaled down (batch 42 option 1):
// "Rating change reduced: Tyra is still new (vs 3/5 different players)". name: the new player's shown name.
func ReducedLine(name string, opps, need int) string {
	return fmt.Sprintf("Smaller change: %s is new (%d of %d different opponents played)", name, opps, need)
}

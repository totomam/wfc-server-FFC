package main

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/bwmarrin/discordgo"
)

// XP, ranks and seasons (owner decisions 2026-12-07).
//
// XP, earned per SEASON:
//   - playtime XP: 36 XP per hour of ACTIVE playtime (1 XP per SecondsPerXP = 100 s; the server already leaves idle
//     menu time out), at most XPPerDayCap (144 = 4 hours) per server day. A day is one of the game server's ffc_playtime_daily rows (server
//     days from the 2026-12-07 server batch; older rows are UTC days);
//   - match XP per RATED session, the same whatever the result (owner 2026-12-12, batch 16: "give everyone the same
//     amount"; was win 100, draw 30, loss 10): XPMatch (50) for a win, draw or loss alike. XPWin/XPDraw/XPLoss stay
//     as names (all XPMatch). Unrated sessions (over a daily
//     cap, voided, expired, didn't finish) give none, so match XP has the same daily limits as rating (the pair
//     caps, 20 per player per server day); a void takes the XP back on the next replay.
//
// Levels 1-5 (batch 195, a server mod and the owner; 10 before; called "rank" in the code) by XP earned in the current season (RankXP; config "rank_xp" overrides the
// table); every linked player is at least Level 1. One Discord role per level, "FFC Level 1" .. "FFC Level 5",
// created by the bot below its own role
// and ordered so Rank 5 is highest; each linked member holds exactly the role of their current rank.
//
// Basis of the top level (owner, 2026-12-07, then Rank 10; kept for the top one of five): Rank 10 = "2 hours a day, every day, for the whole season".
// 2 active hours = 72 XP, plus the ~3 rated sessions played in them; with the 2026-12-07 match XP a player who wins
// half averaged (100+10)/2 = 55 XP a session = 165; ~237 XP a day x ~91 days = ~21,600 -> Rank 10 at 21,500.
// Batch 16 (owner 2026-12-12) made match XP 50 for any result (close to the old average (100+10)/2 = 55) and KEPT
// these thresholds: the same day is now 72 + 3 x 50 = 222 XP, ~20,200 a season (Level 9, just short of 10). The
// thresholds get retuned after Season 1, from real
// data ("rank_xp" in the config; no code change needed).
//
// Seasons: quarters starting Jan 1, Apr 1, Jul 1 and Oct 1 at the server day's reset (06:00 America/New_York,
// rating_day), except Season 1, which runs from launch to first_season_end (default 2027-04-01: the Jan 1 2027 reset
// is skipped once). At a season start XP and ranks go back to 0 / Rank 1 and the bot posts the ended season's top 10.
// Elo is NOT reset by seasons.
const (
	XPMatch        = 50 // per rated session, whatever the result (batch 16)
	XPWin          = XPMatch
	XPDraw         = XPMatch
	XPLoss         = XPMatch
	XPPerDayCap    = 144          // 4 h at 36 XP/h
	SecondsPerXP   = 100          // 36 XP per active hour
	RankRolePrefix = "FFC Level " // shown to players as levels (owner 2026-12-07); code keeps the name "rank"
	MaxRank        = 5
)

// DefaultRankXP[i] is the season XP needed for rank i+1 (see the basis above). Kept in batch 16 when match XP went to
// 50 for any result; they get retuned after Season 1. Batch 195: five levels, the top one as hard to reach as before.
var DefaultRankXP = [MaxRank]int{0, 300, 1500, 6000, 21500}

// RankXP is the table in use (main sets it from the config's "rank_xp" before anything runs).
var RankXP = DefaultRankXP

// ValidRankXP: MaxRank values, starting at 0, strictly increasing.
func ValidRankXP(v []int) error {
	if len(v) != MaxRank {
		return fmt.Errorf("rank_xp needs %d values (Rank 1..%d), got %d", MaxRank, MaxRank, len(v))
	}
	if v[0] != 0 {
		return fmt.Errorf("rank_xp must start at 0 (Rank 1 is every linked player)")
	}
	for i := 1; i < len(v); i++ {
		if v[i] <= v[i-1] {
			return fmt.Errorf("rank_xp must be strictly increasing (Rank %d)", i+1)
		}
	}
	return nil
}

// RankFor: the rank (1..MaxRank) for season XP.
func RankFor(xp int) int {
	r := 1
	for r < MaxRank && xp >= RankXP[r] {
		r++
	}
	return r
}

// XPToNext: XP still needed for the next rank (0 at MaxRank).
func XPToNext(xp int) int {
	r := RankFor(xp)
	if r >= MaxRank {
		return 0
	}
	return RankXP[r] - xp
}

// Season is one XP season. Start is zero for Season 1 (from launch).
type Season struct {
	N          int
	Start, End time.Time
}

// SeasonRule computes seasons: quarter starts at ResetHour:00 in Loc, Season 1 ending at FirstEnd.
type SeasonRule struct {
	Loc       *time.Location
	ResetHour int
	FirstEnd  time.Time
}

// NewSeasonRule: firstEnd is "YYYY-MM-DD", which must be a quarter start (the 1st of Jan, Apr, Jul or Oct).
func NewSeasonRule(zone string, resetHour int, firstEnd string) (SeasonRule, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return SeasonRule{}, fmt.Errorf("season zone %q: %w", zone, err)
	}
	d, err := time.Parse("2006-01-02", firstEnd)
	if err != nil || d.Day() != 1 || (d.Month()-1)%3 != 0 {
		return SeasonRule{}, fmt.Errorf("first_season_end %q must be the 1st of Jan, Apr, Jul or Oct (YYYY-MM-DD)", firstEnd)
	}
	if resetHour < 0 || resetHour > 23 {
		return SeasonRule{}, fmt.Errorf("reset hour %d must be 0..23", resetHour)
	}
	return SeasonRule{Loc: loc, ResetHour: resetHour, FirstEnd: time.Date(d.Year(), d.Month(), 1, resetHour, 0, 0, 0, loc)}, nil
}

func (r SeasonRule) nextQuarter(q time.Time) time.Time {
	l := q.In(r.Loc)
	n := time.Date(l.Year(), l.Month()+3, 1, r.ResetHour, 0, 0, 0, r.Loc)
	return n
}

// At: the season containing t.
func (r SeasonRule) At(t time.Time) Season {
	if t.Before(r.FirstEnd) {
		return Season{N: 1, End: r.FirstEnd}
	}
	q, n := r.FirstEnd, 2
	for {
		next := r.nextQuarter(q)
		if t.Before(next) {
			return Season{N: n, Start: q, End: next}
		}
		q, n = next, n+1
	}
}

// ByNumber: season n (1-based).
func (r SeasonRule) ByNumber(n int) Season {
	if n <= 1 {
		return Season{N: 1, End: r.FirstEnd}
	}
	q := r.FirstEnd
	for i := 2; i < n; i++ {
		q = r.nextQuarter(q)
	}
	return Season{N: n, Start: q, End: r.nextQuarter(q)}
}

// dayKeys: the server-day date range [from, to) of s, as "2006-01-02" keys ("" from = no lower bound).
func (s Season) dayKeys(loc *time.Location) (from, to string) {
	if !s.Start.IsZero() {
		from = s.Start.In(loc).Format("2006-01-02")
	}
	return from, s.End.In(loc).Format("2006-01-02")
}

// PlayXP: playtime XP from per-day active seconds, each day capped at XPPerDayCap, counting only days in [from, to)
// ("" from = no lower bound; "" to = no upper bound).
func PlayXP(days map[string]int64, from, to string) int {
	xp := 0
	for day, s := range days {
		if (from != "" && day < from) || (to != "" && day >= to) {
			continue
		}
		d := int(s / SecondsPerXP)
		if d > XPPerDayCap {
			d = XPPerDayCap
		}
		if d > 0 {
			xp += d
		}
	}
	return xp
}

// SeasonXP: a player's XP in season s from their playtime days and the match XP of their rated sessions started in s.
func (r SeasonRule) SeasonXP(s Season, days map[string]int64, matchXP int) int {
	from, to := s.dayKeys(r.Loc)
	return PlayXP(days, from, to) + matchXP
}

// SessionXP: match XP for one rated session from the player's side: battles won vs battles lost.
func SessionXP(won, lost int) int {
	switch {
	case won > lost:
		return XPWin
	case won < lost:
		return XPLoss
	}
	return XPDraw
}

// MatchXP: match XP from a player's rated session record.
func MatchXP(p *PlayerRating) int {
	if p == nil {
		return 0
	}
	return p.Wins*XPWin + p.Draws*XPDraw + p.Losses*XPLoss
}

// RankRoleName: "FFC Level 3".
func RankRoleName(rank int) string { return RankRolePrefix + strconv.Itoa(rank) }

// OldLevelRoles: the ids of the roles of the FIRST level system that the bot stored, to delete once. Matched by
// stored id only, never by name: the current level roles are also called "FFC Level N" (owner renamed ranks back to
// levels, 2026-12-07) and must never be deleted.
func OldLevelRoles(guildRoles []*discordgo.Role, stored map[int]string) []string {
	known := map[string]bool{}
	for _, id := range stored {
		known[id] = true
	}
	var out []string
	for _, r := range guildRoles {
		if known[r.ID] {
			out = append(out, r.ID)
		}
	}
	sort.Strings(out)
	return out
}

// RankRoleOrder: new positions for the rank roles so the top rank is highest among them. It reuses the positions the
// rank roles already hold (so they stay where they are relative to every other role, below the bot's own role) and
// only reorders them among themselves. nil when already in order.
func RankRoleOrder(guildRoles []*discordgo.Role, rankRoles map[int]string) []*discordgo.Role {
	byID := map[string]*discordgo.Role{}
	for _, r := range guildRoles {
		byID[r.ID] = r
	}
	var ranks []int
	var positions []int
	for rank, id := range rankRoles {
		if r := byID[id]; r != nil {
			ranks = append(ranks, rank)
			positions = append(positions, r.Position)
		}
	}
	sort.Ints(ranks)
	sort.Ints(positions)
	// Positions can repeat right after creation (several roles at 1): make them strictly increasing.
	for i := 1; i < len(positions); i++ {
		if positions[i] <= positions[i-1] {
			positions[i] = positions[i-1] + 1
		}
	}
	var out []*discordgo.Role
	inOrder := true
	for i, rank := range ranks {
		id := rankRoles[rank]
		if byID[id].Position != positions[i] {
			inOrder = false
		}
		out = append(out, &discordgo.Role{ID: id, Position: positions[i]})
	}
	if inOrder {
		return nil
	}
	return out
}

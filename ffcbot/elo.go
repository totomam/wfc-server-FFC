package main

import (
	"math"
	"sort"
	"time"
)

// Elo (owner decisions 2026-12-06): one rating per Discord account, start 1000; K = 40 for a player's first 10 rated
// matches, then 20 (each side uses its own K, so the two changes can differ); "didn't finish" changes nothing; only the
// first 3 decided matches of a pair per UTC day (by battle start) are rated, later ones are recorded but not rated; the
// same Discord account on both sides is never rated (the bot never posts such a battle). Ratings are a chronological
// replay of every final decided match, so a mod void simply drops a match and replays.
const (
	StartRating     = 1000.0
	KNew            = 40.0
	KSettled        = 20.0
	ProvisionalN    = 10
	PairDailyRated  = 3
	LeaderboardMinN = 5
	ActiveWindow    = 30 * 24 * time.Hour
)

// RatedInput is one final match for the replay.
type RatedInput struct {
	ID        int64
	A, B      string // Discord ids
	Outcome   string // ClaimA / ClaimB (anything else is skipped)
	StartedAt time.Time
}

// MatchDelta is the replay result for one match.
type MatchDelta struct {
	Rated          bool
	DeltaA, DeltaB int     // rounded change shown to players
	AfterA, AfterB float64 // ratings after this match
}

// PlayerRating is a player's state after the replay.
type PlayerRating struct {
	DiscordID   string
	Rating      float64
	Rated       int // rated matches played
	Wins        int // rated wins
	Losses      int // rated losses
	LastRatedAt time.Time
}

func expected(ra, rb float64) float64 { return 1 / (1 + math.Pow(10, (rb-ra)/400)) }

func kFor(rated int) float64 {
	if rated < ProvisionalN {
		return KNew
	}
	return KSettled
}

func pairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + ":" + b
}

// Replay rates matches in battle-start order (ties by id).
func Replay(in []RatedInput) (map[string]*PlayerRating, map[int64]MatchDelta) {
	ms := append([]RatedInput(nil), in...)
	sort.Slice(ms, func(i, j int) bool {
		if !ms[i].StartedAt.Equal(ms[j].StartedAt) {
			return ms[i].StartedAt.Before(ms[j].StartedAt)
		}
		return ms[i].ID < ms[j].ID
	})
	players := map[string]*PlayerRating{}
	get := func(id string) *PlayerRating {
		p := players[id]
		if p == nil {
			p = &PlayerRating{DiscordID: id, Rating: StartRating}
			players[id] = p
		}
		return p
	}
	perPairDay := map[string]int{}
	deltas := map[int64]MatchDelta{}
	for _, m := range ms {
		if m.A == m.B || (m.Outcome != ClaimA && m.Outcome != ClaimB) {
			continue
		}
		key := pairKey(m.A, m.B) + "@" + m.StartedAt.UTC().Format("2006-01-02")
		perPairDay[key]++
		pa, pb := get(m.A), get(m.B)
		if perPairDay[key] > PairDailyRated {
			deltas[m.ID] = MatchDelta{AfterA: pa.Rating, AfterB: pb.Rating}
			continue
		}
		sa := 0.0
		if m.Outcome == ClaimA {
			sa = 1
		}
		ea := expected(pa.Rating, pb.Rating)
		da := kFor(pa.Rated) * (sa - ea)
		db := kFor(pb.Rated) * ((1 - sa) - (1 - ea))
		pa.Rating += da
		pb.Rating += db
		pa.Rated++
		pb.Rated++
		if sa == 1 {
			pa.Wins++
			pb.Losses++
		} else {
			pb.Wins++
			pa.Losses++
		}
		pa.LastRatedAt, pb.LastRatedAt = m.StartedAt, m.StartedAt
		deltas[m.ID] = MatchDelta{Rated: true, DeltaA: int(math.Round(da)), DeltaB: int(math.Round(db)), AfterA: pa.Rating, AfterB: pb.Rating}
	}
	return players, deltas
}

// Board is the leaderboard order: >= LeaderboardMinN rated matches and one in the last ActiveWindow, by rating.
func Board(players map[string]*PlayerRating, now time.Time) []*PlayerRating {
	var out []*PlayerRating
	for _, p := range players {
		if p.Rated >= LeaderboardMinN && now.Sub(p.LastRatedAt) <= ActiveWindow {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rating != out[j].Rating {
			return out[i].Rating > out[j].Rating
		}
		return out[i].DiscordID < out[j].DiscordID
	})
	return out
}

// RankOf: 1-based board rank, 0 when not on the board.
func RankOf(board []*PlayerRating, id string) int {
	for i, p := range board {
		if p.DiscordID == id {
			return i + 1
		}
	}
	return 0
}

package main

import (
	"math"
	"sort"
	"time"
)

// Elo (owner decisions 2026-12-06/07): one rating per Discord account, start 1000. Every BATTLE is its own rated game
// (a session score of 3-2 with 1 draw is six games, in the order score.go's Battles gives): win 1, draw 0.5, loss 0;
// K = 40 for a player's first 10 rated battles, then 20 (each side uses its own K, so the two changes can differ).
// "Didn't finish" changes nothing. Only the first 3 battles of a pair per UTC day (by session start, then session id,
// then battle order) are rated; later ones are recorded but not rated. The same Discord account on both sides is
// never rated (the bot never posts such a session). Ratings are a chronological replay of every final session, so a
// mod void simply drops a session and replays.
const (
	StartRating     = 1000.0
	KNew            = 40.0
	KSettled        = 20.0
	ProvisionalN    = 10
	PairDailyRated  = 3 // rated battles per pair per UTC day
	LeaderboardMinN = 5 // rated battles to appear on the board
	ActiveWindow    = 30 * 24 * time.Hour
)

// RatedInput is one final session for the replay.
type RatedInput struct {
	ID        int64
	A, B      string // Discord ids
	Outcome   string // a score claim (score.go); anything else (dnf) is skipped
	StartedAt time.Time
}

// MatchDelta is the replay result for one session.
type MatchDelta struct {
	Rated          bool    // at least one battle of the session was rated
	RatedN         int     // battles rated
	UnratedN       int     // battles over the pair's daily limit (recorded, not rated)
	DeltaA, DeltaB int     // total rounded change over the session's rated battles
	AfterA, AfterB float64 // ratings after the session
}

// PlayerRating is a player's state after the replay (W/L/D count rated battles).
type PlayerRating struct {
	DiscordID   string
	Rating      float64
	Rated       int // rated battles played
	Wins        int
	Losses      int
	Draws       int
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

// Replay rates sessions in start order (ties by id), each session battle by battle.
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
		sc, ok := ParseClaim(m.Outcome)
		if m.A == m.B || !ok {
			continue
		}
		key := pairKey(m.A, m.B) + "@" + m.StartedAt.UTC().Format("2006-01-02")
		pa, pb := get(m.A), get(m.B)
		var d MatchDelta
		var sumA, sumB float64
		for _, res := range Battles(sc) {
			perPairDay[key]++
			if perPairDay[key] > PairDailyRated {
				d.UnratedN++
				continue
			}
			sa := 0.5
			switch res {
			case BattleA:
				sa = 1
				pa.Wins++
				pb.Losses++
			case BattleB:
				sa = 0
				pb.Wins++
				pa.Losses++
			default:
				pa.Draws++
				pb.Draws++
			}
			ea := expected(pa.Rating, pb.Rating)
			da := kFor(pa.Rated) * (sa - ea)
			db := kFor(pb.Rated) * ((1 - sa) - (1 - ea))
			pa.Rating += da
			pb.Rating += db
			sumA += da
			sumB += db
			pa.Rated++
			pb.Rated++
			d.RatedN++
		}
		if d.RatedN > 0 {
			d.Rated = true
			pa.LastRatedAt, pb.LastRatedAt = m.StartedAt, m.StartedAt
		}
		d.DeltaA, d.DeltaB = int(math.Round(sumA)), int(math.Round(sumB))
		d.AfterA, d.AfterB = pa.Rating, pb.Rating
		deltas[m.ID] = d
	}
	return players, deltas
}

// Board is the leaderboard order: >= LeaderboardMinN rated battles and one in the last ActiveWindow, by rating.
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

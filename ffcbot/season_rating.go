package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Season rating next to the all-time Elo (batch 14, owner). The stored rating (ratings table, elo.go) is the
// all-time Elo and is never reset. The SEASON rating is derived, not stored: the same replay run again over only
// the sessions that started in the current season (ranks.go seasons: quarterly, Season 1 ends 2027-04-01), everyone
// starting at 1000 with the usual K (40 for a player's first 10 rated sessions of the season, then 20). Which
// sessions are rated is taken from the all-time replay (each session keeps its rated / capped status there), so the
// daily caps and tournament rules are applied once and both views always agree on what counted. The season peak is
// the highest season rating after a rated session this season (PlayerRating.Peak).

// ratedInputs: the replay input for final sessions (tournament sets unrated; frozen rated status, elo.go).
func ratedInputs(finals []*Match) []RatedInput {
	in := make([]RatedInput, 0, len(finals))
	for _, m := range finals {
		in = append(in, RatedInput{ID: m.ID, A: m.A, B: m.B, Outcome: m.Report.Outcome, StartedAt: m.StartedAt,
			Unrated: m.TID != 0 && !m.TRated, NoCap: m.TID != 0 && m.TRated, Frozen: m.Frozen, FrozenRated: m.Rated})
	}
	return in
}

// SeasonRatings replays the sessions of season s with the rated status the all-time replay gave them (all).
// Sessions all doesn't know (not rated there, e.g. no valid score) are left out.
func SeasonRatings(in []RatedInput, all map[int64]MatchDelta, s Season, dayOf DayFunc) map[string]*PlayerRating {
	var sub []RatedInput
	for _, m := range in {
		if m.StartedAt.Before(s.Start) || !m.StartedAt.Before(s.End) {
			continue
		}
		d, ok := all[m.ID]
		if !ok {
			continue
		}
		// Frozen with the all-time status: the season replay never re-applies the caps.
		m.Frozen, m.FrozenRated, m.NoCap = true, d.Rated, false
		sub = append(sub, m)
	}
	players, _ := ReplayWith(sub, dayOf)
	return players
}

// RatingViews: the all-time and current-season ratings from one replay of the final sessions.
type RatingViews struct {
	All    map[string]*PlayerRating
	Season map[string]*PlayerRating
	S      Season
}

// ratingViews replays every final session in memory (a few thousand sessions: milliseconds). nil on a read error.
func (b *Bot) ratingViews(ctx context.Context) *RatingViews {
	finals, err := b.store.FinalMatches(ctx)
	if err != nil {
		log.Printf("rating views: %v", err)
		return nil
	}
	cfg := b.cfg()
	in := ratedInputs(finals)
	all, deltas := ReplayRules(in, cfg.DayOf(), cfg.Decay())
	s := cfg.SeasonRule().At(b.now())
	return &RatingViews{All: all, Season: SeasonRatings(in, deltas, s, cfg.DayOf()), S: s}
}

const (
	RatingSeason  = "season"
	RatingAllTime = "all-time"
)

var leaderboardRatingOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "rating",
	Description: "All-time Elo (default) or this season's rating",
	Choices:     []*discordgo.ApplicationCommandOptionChoice{{Name: "All-time", Value: RatingAllTime}, {Name: "This season", Value: RatingSeason}}}

// leaderboardOf: the visible board for /leaderboard: all-time (stored ratings) or the current season's.
func (b *Bot) leaderboardOf(ctx context.Context, guildID string, serverOnly bool, rating string) ([]*PlayerRating, BoardView, error) {
	view := BoardView{Days: b.cfg().InactiveDays()}
	if rating != RatingSeason {
		board, err := b.visibleBoard(ctx, guildID, serverOnly)
		return board, view, err
	}
	v := b.ratingViews(ctx)
	if v == nil {
		return nil, view, fmt.Errorf("season ratings unavailable")
	}
	view.Season = v.S.N
	return b.visibleBoardFrom(ctx, guildID, serverOnly, v.Season), view, nil
}

// profileRatingText: the /profile rating lines: all-time Elo with its board place, the season rating and peak with
// the season board place, the inactive note. p = the stored all-time rating; board = the visible all-time board.
func (b *Bot) profileRatingText(ctx context.Context, guildID, target string, p *PlayerRating, board []*PlayerRating, v *RatingViews) string {
	cfg := b.cfg()
	var sb strings.Builder
	if p == nil || p.Rated == 0 {
		sb.WriteString("Rating: 1000 (no rated sessions yet)\n")
		return sb.String()
	}
	rankText := fmt.Sprintf("not on the board (%d rated sessions, one in the last %d days)", LeaderboardMinN, cfg.InactiveDays())
	if rank := RankOf(board, target); rank > 0 {
		rankText = "#" + strconv.Itoa(rank)
	}
	fmt.Fprintf(&sb, "Rating (all-time): %d · Rank: %s\nSessions (W–L–D): %d–%d–%d (%d rated)\n", Shown(p.Rating), rankText,
		p.Wins, p.Losses, p.Draws, p.Rated)
	if v != nil {
		if sp := v.Season[target]; sp != nil && sp.Rated > 0 {
			srank := ""
			if r := RankOf(b.visibleBoardFrom(ctx, guildID, false, v.Season), target); r > 0 {
				srank = " · Season rank: #" + strconv.Itoa(r)
			}
			fmt.Fprintf(&sb, "Season %d rating: %d (peak %d)%s · %d–%d–%d\n", v.S.N, Shown(sp.Rating), Shown(sp.Peak), srank,
				sp.Wins, sp.Losses, sp.Draws)
		} else {
			fmt.Fprintf(&sb, "Season %d rating: 1000 (no rated sessions this season yet)\n", v.S.N)
		}
	}
	if t := InactiveText(p, b.now(), cfg.InactiveWindow(), cfg.Decay()); t != "" {
		sb.WriteString(t + "\n")
	}
	return sb.String()
}

package main

import (
	"context"
	"fmt"
	"sort"
)

// Best moments (batch 17b, owner; since batch 198 part of the season-end post, which was two posts: the top 10 and a recap of
// everybody). The first that applies: won a tournament; finalist of a tournament; the biggest upset won (a rated match against a
// player rated higher before it); the longest win streak (3+); battles won.

// RecapInputs: the ended season's history.
type RecapInputs struct {
	Finals    []*Match          // final matches that started in the season
	Champions map[string]string // player -> name of a tournament they won in the season
	Finalists map[string]string // player -> name of a tournament they reached the final of
}

// BestMoments: each player's best moment of the season (nothing for a player without one).
func BestMoments(in RecapInputs) map[string]string {
	type acc struct {
		battlesWon, streak, best, upset int
	}
	st := map[string]*acc{}
	var ms []*Match
	for _, m := range in.Finals {
		if _, ok := ParseClaim(m.Report.Outcome); ok && m.Report.State == StateFinal {
			ms = append(ms, m)
		}
	}
	sort.Slice(ms, func(i, j int) bool {
		if !ms[i].StartedAt.Equal(ms[j].StartedAt) {
			return ms[i].StartedAt.Before(ms[j].StartedAt)
		}
		return ms[i].ID < ms[j].ID
	})
	for _, m := range ms {
		sc, _ := ParseClaim(m.Report.Outcome)
		for _, side := range []struct {
			me              string
			won, lost       int
			before, oBefore float64
		}{{m.A, sc.A, sc.B, m.AfterA - float64(m.DeltaA), m.AfterB - float64(m.DeltaB)},
			{m.B, sc.B, sc.A, m.AfterB - float64(m.DeltaB), m.AfterA - float64(m.DeltaA)}} {
			a := st[side.me]
			if a == nil {
				a = &acc{}
				st[side.me] = a
			}
			a.battlesWon += side.won
			if side.won > side.lost {
				a.streak++
				if a.streak > a.best {
					a.best = a.streak
				}
				if m.Rated {
					if gap := Shown(side.oBefore) - Shown(side.before); gap > a.upset {
						a.upset = gap
					}
				}
			} else {
				a.streak = 0
			}
		}
	}
	out := map[string]string{}
	for id, a := range st {
		switch {
		case a.upset > 0:
			out[id] = fmt.Sprintf("beat a player rated %d higher", a.upset)
		case a.best >= 3:
			out[id] = fmt.Sprintf("%d wins in a row", a.best)
		case a.battlesWon > 0:
			out[id] = plural(a.battlesWon, "battle won", "battles won")
		}
	}
	for id, name := range in.Finalists {
		out[id] = iconPrefix("ui_second") + "finalist in " + escapeName(name)
	}
	for id, name := range in.Champions {
		out[id] = iconPrefix("ui_trophy") + "won " + escapeName(name)
	}
	return out
}

// recapInputs reads an ended season's matches and tournaments.
func (b *Bot) recapInputs(ctx context.Context, n int) (RecapInputs, error) {
	s := b.cfg().SeasonRule().ByNumber(n)
	in := RecapInputs{Champions: map[string]string{}, Finalists: map[string]string{}}
	var err error
	if in.Finals, err = b.store.FinalsBetween(ctx, s.Start, s.End); err != nil {
		return in, err
	}
	ts, err := b.store.tournamentsWhere(ctx, `WHERE state = $1 AND finished_at >= $2 AND finished_at < $3 ORDER BY id`, TStateFinished, s.Start, s.End)
	if err != nil {
		return in, err
	}
	for _, t := range ts {
		if t.Champion != "" {
			in.Champions[t.Champion] = t.Name
		}
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			return in, err
		}
		ms, err := b.store.TMatches(ctx, t.ID)
		if err != nil {
			return in, err
		}
		for _, id := range TournamentFinalists(t, ps, ms) {
			in.Finalists[id] = t.Name
		}
	}
	return in, nil
}

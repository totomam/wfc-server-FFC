package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Season recap (batch 17b, owner). At a season rollover (bot.go seasonRollover queues it), every server with a
// leaderboard channel gets ONE recap message, after the season's top 10: each active player (at least one final
// match with a score in the season) with the level reached, their matches and their best moment. Names are plain
// text and allowed_mentions is empty: nobody is pinged. Hidden, banned and deleted players are left out
// (boardShown); a server whose weekly post shows only its members gets only its members. Like the top 10, a failed
// post is retried every seasonPostRetry for seasonPostGiveUp (meta season_recap_pending, season_recap:<guild>).
//
// Best moment, the first that applies: won a tournament; finalist of a tournament; the biggest upset won (a rated
// match against a player rated higher before it); the longest win streak (3+); battles won; "played this season".

const metaSeasonRecap = "season_recap_pending"

// RecapLine is one player's recap.
type RecapLine struct {
	ID      string
	Level   int
	Matches int
	Best    string
}

// RecapInputs: the ended season's history.
type RecapInputs struct {
	Finals    []*Match          // final matches that started in the season
	Levels    map[string]int    // final level per player (season_results)
	Champions map[string]string // player -> name of a tournament they won in the season
	Finalists map[string]string // player -> name of a tournament they reached the final of
}

// SeasonRecap: the lines for the players keep accepts, by level, then matches, then id.
func SeasonRecap(in RecapInputs, keep func(id string) bool) []RecapLine {
	type acc struct {
		matches, battlesWon, streak, best, upset int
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
			if !keep(side.me) {
				continue
			}
			a := st[side.me]
			if a == nil {
				a = &acc{}
				st[side.me] = a
			}
			a.matches++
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
	var out []RecapLine
	for id, a := range st {
		l := RecapLine{ID: id, Level: in.Levels[id], Matches: a.matches}
		if l.Level < 1 {
			l.Level = 1
		}
		switch {
		case in.Champions[id] != "":
			l.Best = iconPrefix("ui_trophy") + "won " + escapeName(in.Champions[id])
		case in.Finalists[id] != "":
			l.Best = iconPrefix("ui_second") + "finalist in " + escapeName(in.Finalists[id])
		case a.upset > 0:
			l.Best = fmt.Sprintf("beat a player rated %d higher", a.upset)
		case a.best >= 3:
			l.Best = fmt.Sprintf("%d wins in a row", a.best)
		case a.battlesWon > 0:
			l.Best = plural(a.battlesWon, "battle won", "battles won")
		default:
			l.Best = "played this season"
		}
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level > out[j].Level
		}
		if out[i].Matches != out[j].Matches {
			return out[i].Matches > out[j].Matches
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// RecapMessage: the recap post: a title line and the players in embeds (Discord: at most 10 embeds, 4096 characters
// each and 6000 in all), the rest as "…and N more players".
func RecapMessage(season int, lines []RecapLine, names map[string]string) *discordgo.MessageSend {
	head := fmt.Sprintf("**Season %d recap** · everyone with a counted match. Thanks for playing!", season)
	if len(lines) == 0 {
		return &discordgo.MessageSend{Content: head + "\nNo matches counted this season.", AllowedMentions: noMentions()}
	}
	var embeds []*discordgo.MessageEmbed
	var cur strings.Builder
	curLen, total := 0, 0
	const budget = 5800 // under the 6000 total, with room for the "more" line
	flush := func() {
		if curLen > 0 {
			embeds = append(embeds, &discordgo.MessageEmbed{Color: 0x2a7a3b, Description: strings.TrimRight(cur.String(), "\n")})
			cur.Reset()
			curLen = 0
		}
	}
	for k, l := range lines {
		row := fmt.Sprintf("**%s** · Level %d · %s · %s\n", escapeName(names[l.ID]), l.Level, plural(l.Matches, "match", "matches"), l.Best)
		n := len([]rune(row))
		newEmbed := curLen > 0 && curLen+n > 4000
		after := len(embeds) + 1 // the embed this row lands in
		if newEmbed {
			after++
		}
		if total+n > budget || after > 9 { // the 10th embed is kept for the "more" line
			flush()
			embeds = append(embeds, &discordgo.MessageEmbed{Description: fmt.Sprintf("…and %d more players", len(lines)-k)})
			break
		}
		if newEmbed {
			flush()
		}
		cur.WriteString(row)
		curLen += n
		total += n
	}
	flush()
	return &discordgo.MessageSend{Content: head, Embeds: embeds, AllowedMentions: noMentions()}
}

// queueSeasonRecap: called by seasonRollover once the ended season's results are saved; since = when it may be posted.
func (b *Bot) queueSeasonRecap(ctx context.Context, season int, since time.Time) {
	_ = b.store.SetMeta(ctx, metaSeasonRecap, SeasonPostsPending{Season: season, Since: since}.String())
}

// seasonRecapPosts posts the pending recap in every server with a leaderboard channel that doesn't have it yet
// (tick; retried every seasonPostRetry until seasonPostGiveUp after the rollover).
func (b *Bot) seasonRecapPosts(ctx context.Context) {
	v, err := b.store.Meta(ctx, metaSeasonRecap)
	if err != nil {
		return
	}
	pend, ok := ParseSeasonPosts(v)
	if !ok || !b.seasonSettle(ctx) {
		return
	}
	b.seasonEndPosts(ctx) // batch 144: the top 10 goes first (both wait for the same moment)
	if last, _ := b.store.Meta(ctx, "season_recap_try"); last != "" {
		if t, err := strconv.ParseInt(last, 10, 64); err == nil && b.now().Unix()-t < int64(seasonPostRetry.Seconds()) {
			return
		}
	}
	_ = b.store.SetMeta(ctx, "season_recap_try", strconv.FormatInt(b.now().Unix(), 10))
	in, err := b.recapInputs(ctx, pend.Season)
	if err != nil {
		log.Printf("season %d recap: %v", pend.Season, err)
		return
	}
	shown, err := b.boardShown(ctx)
	if err != nil {
		return // batch 51 (bot audit R1): who is hidden is unknown; retried after seasonPostRetry
	}
	missing := 0
	for _, g := range b.guildList() {
		if g.LeaderboardChannel == "" {
			continue
		}
		key := "season_recap:" + g.GuildID
		done, err := b.store.Meta(ctx, key) // batch 51 (bot audit B4): a failed read skips the round
		if err != nil {
			log.Printf("season recap in %s: %v (skipped this round)", g.GuildID, err)
			return
		}
		if done == strconv.Itoa(pend.Season) {
			continue
		}
		keep := shown
		if g.EffectiveWeeklyScope() == ScopeServer {
			gid := g.GuildID
			keep = func(id string) bool { return shown(id) && b.isMember(gid, id) }
		}
		lines := SeasonRecap(in, keep)
		names := map[string]string{}
		for _, l := range lines {
			names[l.ID] = b.displayName(g.GuildID, l.ID)
		}
		if _, err := b.postMessage(g.LeaderboardChannel, RecapMessage(pend.Season, lines, names)); err != nil {
			log.Printf("season recap in %s: %v (retried)", g.GuildID, err)
			missing++
			continue
		}
		_ = b.store.SetMeta(ctx, key, strconv.Itoa(pend.Season))
	}
	if missing > 0 && b.now().Sub(pend.Since) < seasonPostGiveUp {
		return
	}
	if missing > 0 {
		log.Printf("season %d recap: gave up on %d server(s) after %v", pend.Season, missing, seasonPostGiveUp)
	}
	_ = b.store.SetMeta(ctx, metaSeasonRecap, "")
}

// recapInputs reads an ended season's matches, final levels and tournaments.
func (b *Bot) recapInputs(ctx context.Context, n int) (RecapInputs, error) {
	s := b.cfg().SeasonRule().ByNumber(n)
	in := RecapInputs{Levels: map[string]int{}, Champions: map[string]string{}, Finalists: map[string]string{}}
	var err error
	if in.Finals, err = b.store.FinalsBetween(ctx, s.Start, s.End); err != nil {
		return in, err
	}
	rs, err := b.store.SeasonResults(ctx, n)
	if err != nil {
		return in, err
	}
	for _, r := range rs {
		in.Levels[r.DiscordID] = r.Rank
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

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

// Weekly highlights (batch 17b, owner): an embed on the weekly leaderboard post (bot.go weekly) with the last 7 days'
// most active player, biggest upset (the largest rating gap won: the winner's rating before the match below the
// loser's), longest win streak, new players (linked this week) and new badges (achievements.go). Players appear as
// mentions, which never ping: they are in an embed and the post's allowed_mentions is empty. Hidden, banned and
// deleted players are left out (boardShown, like the leaderboard); a server whose weekly post shows only its own
// members gets only its members' highlights.

// WeekBefore: the same local clock time 7 days before now in loc (DST audit 2026-12-15). now-168 h is an hour off in
// the week of a DST change: the weekly post's window then overlapped the previous one by an hour (spring) or left an
// hour out (fall). nil loc = 168 h.
func WeekBefore(now time.Time, loc *time.Location) time.Time {
	if loc == nil {
		return now.Add(-7 * 24 * time.Hour)
	}
	return now.In(loc).AddDate(0, 0, -7)
}

// weeklyAtKey + server: when the last weekly post's highlights ended (Unix time).
const weeklyAtKey = "weekly_at:"

// highlightsFrom: where this week's highlights start (batch 148): where the last post's ended, so a post that went out late leaves
// no hole and counts nothing twice. week (7 days ago) when there is no last post, or it was not about a week ago.
func highlightsFrom(last string, week, now time.Time) time.Time {
	n, err := strconv.ParseInt(last, 10, 64)
	if err != nil {
		return week
	}
	at := time.Unix(n, 0)
	if at.Before(week.AddDate(0, 0, -3)) || at.After(now.AddDate(0, 0, -3)) {
		return week
	}
	return at
}

// highlightsMaxNames: names listed per line before "and N more".
const highlightsMaxNames = 15

// WeekStats: the highlights of a week.
type WeekStats struct {
	Active        string // most matches (ties: lower id)
	ActiveN       int
	ActiveTied    []string // everybody with ActiveN matches, when that is more than one player
	UpsetW        string   // the biggest upset's winner and loser, and the rating gap
	UpsetL        string
	UpsetGap      int
	Streak        string // longest win streak in the week (2+)
	StreakN       int
	NewPlayers    []string
	NewBadges     map[string][]string // player -> badge ids
	NewBadgeOrder []string            // players in the order their first new badge was stored
}

// WeeklyStats computes the week's highlights from that week's final matches (any order), the accounts linked in
// it and the badges stored in it; keep filters players (shown on rankings, and in scope).
func WeeklyStats(ms []*Match, newPlayers []string, badges []Achievement, keep func(id string) bool) WeekStats {
	var w WeekStats
	var scored []*Match
	for _, m := range ms {
		if _, ok := ParseClaim(m.Report.Outcome); ok && m.Report.State == StateFinal {
			scored = append(scored, m)
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if !scored[i].StartedAt.Equal(scored[j].StartedAt) {
			return scored[i].StartedAt.Before(scored[j].StartedAt)
		}
		return scored[i].ID < scored[j].ID
	})
	count, streak := map[string]int{}, map[string]int{}
	for _, m := range scored {
		sc, _ := ParseClaim(m.Report.Outcome)
		for _, side := range []struct {
			me, other string
			won, lost int
			before    float64
			oBefore   float64
		}{{m.A, m.B, sc.A, sc.B, m.AfterA - float64(m.DeltaA), m.AfterB - float64(m.DeltaB)},
			{m.B, m.A, sc.B, sc.A, m.AfterB - float64(m.DeltaB), m.AfterA - float64(m.DeltaA)}} {
			if !keep(side.me) {
				continue
			}
			count[side.me]++
			if side.won > side.lost {
				streak[side.me]++
				if streak[side.me] > w.StreakN || (streak[side.me] == w.StreakN && side.me < w.Streak) {
					w.Streak, w.StreakN = side.me, streak[side.me]
				}
				if m.Rated && keep(side.other) {
					if gap := Shown(side.oBefore) - Shown(side.before); gap > w.UpsetGap {
						w.UpsetW, w.UpsetL, w.UpsetGap = side.me, side.other, gap
					}
				}
			} else {
				streak[side.me] = 0
			}
		}
	}
	for id, n := range count {
		if n > w.ActiveN || (n == w.ActiveN && id < w.Active) {
			w.Active, w.ActiveN = id, n
		}
	}
	for id, n := range count {
		if n == w.ActiveN {
			w.ActiveTied = append(w.ActiveTied, id)
		}
	}
	sort.Strings(w.ActiveTied)
	if len(w.ActiveTied) < 2 {
		w.ActiveTied = nil
	}
	if w.StreakN < 2 {
		w.Streak, w.StreakN = "", 0
	}
	seen := map[string]bool{}
	for _, id := range newPlayers {
		if keep(id) && !seen[id] {
			seen[id] = true
			w.NewPlayers = append(w.NewPlayers, id)
		}
	}
	w.NewBadges = map[string][]string{}
	for _, a := range badges {
		if !keep(a.DiscordID) || a.Badge == BadgeFirstLink { // the New players line says it already
			continue
		}
		if _, ok := w.NewBadges[a.DiscordID]; !ok {
			w.NewBadgeOrder = append(w.NewBadgeOrder, a.DiscordID)
		}
		w.NewBadges[a.DiscordID] = append(w.NewBadges[a.DiscordID], a.Badge)
	}
	return w
}

// HighlightsEmbed: the weekly post's highlights embed with mentions; nil when the week had nothing to show.
func HighlightsEmbed(w WeekStats) *discordgo.MessageEmbed { return HighlightsEmbedNames(w, mention) }

// HighlightsEmbedNames is HighlightsEmbed with each player shown by who (batch 55, U20: display names, since an
// embed mention of a member the phone app hasn't loaded shows as "@unknown-user").
func HighlightsEmbedNames(w WeekStats, who func(id string) string) *discordgo.MessageEmbed {
	mention := who
	mentionList := func(ids []string) string { return nameList(ids, who) }
	var lines []string
	if len(w.ActiveTied) > 1 {
		lines = append(lines, fmt.Sprintf("**Most active:** %s · %s each", mentionList(w.ActiveTied), plural(w.ActiveN, "match", "matches")))
	} else if w.ActiveN > 0 {
		lines = append(lines, fmt.Sprintf("**Most active:** %s · %s", mention(w.Active), plural(w.ActiveN, "match", "matches")))
	}
	if w.UpsetGap > 0 {
		lines = append(lines, fmt.Sprintf("**Biggest upset:** %s beat %s (rated %d higher)", mention(w.UpsetW), mention(w.UpsetL), w.UpsetGap))
	}
	if w.StreakN > 0 {
		lines = append(lines, fmt.Sprintf("**Longest win streak:** %s · %d wins in a row", mention(w.Streak), w.StreakN))
	}
	if len(w.NewPlayers) > 0 {
		lines = append(lines, "**New players:** "+mentionList(w.NewPlayers))
	}
	if len(w.NewBadgeOrder) > 0 {
		var parts []string
		for k, id := range w.NewBadgeOrder {
			if k == highlightsMaxNames {
				parts = append(parts, fmt.Sprintf("…and %d more", len(w.NewBadgeOrder)-k))
				break
			}
			var bs []string
			for _, badge := range w.NewBadges[id] {
				if bd, ok := BadgeByID(badge); ok {
					bs = append(bs, iconText(bd.Icon, bd.Name))
				}
			}
			parts = append(parts, mention(id)+": "+strings.Join(bs, ", "))
		}
		lines = append(lines, "**New badges:**\n"+strings.Join(parts, "\n"))
	}
	if len(lines) == 0 {
		return nil
	}
	return &discordgo.MessageEmbed{Title: "This week's highlights", Color: 0x2a7a3b, Description: truncRunes(strings.Join(lines, "\n"), 4000)}
}

// mentionList: "<@1>, <@2> …and N more".
func mentionList(ids []string) string { return nameList(ids, mention) }

// nameList: "Nate, Tyra …and N more", each id shown by who.
func nameList(ids []string, who func(id string) string) string {
	var parts []string
	for k, id := range ids {
		if k == highlightsMaxNames {
			return strings.Join(parts, ", ") + fmt.Sprintf(" …and %d more", len(ids)-k)
		}
		parts = append(parts, who(id))
	}
	return strings.Join(parts, ", ")
}

// weeklyEmbeds17b: the highlights embed for a server's weekly post (nil = none). The badges are brought up to date
// first, so this week's are in. Batch 51 (bot audit R1): an error when who is hidden can't be read (the weekly
// post then waits for the next round instead of naming players who hid themselves).
func (b *Bot) weeklyEmbeds17b(ctx context.Context, g GuildConfig, now time.Time) ([]*discordgo.MessageEmbed, error) {
	if b.store == nil {
		return nil, nil
	}
	from := WeekBefore(now, b.cfg().integritySchedule().loc) // DST audit: same clock time a week ago (was now-168 h)
	if at, err := b.store.Meta(ctx, weeklyAtKey+g.GuildID); err != nil {
		log.Printf("weekly highlights: %v", err)
	} else {
		from = highlightsFrom(at, from, now)
	}
	if err := b.updateAchievements(ctx); err != nil {
		log.Printf("weekly highlights: achievements: %v", err)
	}
	ms, err := b.store.FinalizedBetween(ctx, from, now)
	if err != nil {
		log.Printf("weekly highlights: %v", err)
		return nil, nil
	}
	newPlayers, _ := b.store.LinkedBetween(ctx, from, now)
	badges, _ := b.store.NewAchievements(ctx, from, now)
	shown, err := b.boardShown(ctx)
	if err != nil {
		return nil, err
	}
	keep := shown
	if g.EffectiveWeeklyScope() == ScopeServer {
		keep = func(id string) bool { return shown(id) && b.isMember(g.GuildID, id) }
	}
	// batch 38: + "Busiest: 9–11 PM ET" when the bot has enough online samples (batch38_besttime.go)
	who := func(id string) string { // batch 55 (U20): names in the card
		if n := b.displayName(g.GuildID, id); n != "" && n != "(left the server)" && !IsTombstone(id) {
			return escapeName(n)
		}
		return mention(id)
	}
	e := HighlightsEmbedNames(WeeklyStats(ms, newPlayers, badges, keep), who)
	if e == nil { // the busiest hours alone are no reason to post
		return nil, nil
	}
	return []*discordgo.MessageEmbed{WithBestTime(e, b.bestTimeLine())}, nil
}

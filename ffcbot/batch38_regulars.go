package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 38 item 8 (owner-approved, data-ideas insight "Regulars not seen 5+ days"): a regular is a linked player
// (Discord account) with playtime on 3+ different server days (the game server's playtime rows, as for XP); one not
// seen for 5+ days is "gone quiet". The mod dashboard shows the count only. `/mod bot regulars` (mods, private)
// lists them with the day they were last seen, so mods can nudge them in the server. The bot never DMs them.
//
// Read from the game server (one playtime call per linked player) at most once per regularsEvery; the last answer is
// kept in memory only.

const (
	RegularMinDays = 3
	QuietDays      = 5
	regularsEvery  = time.Hour
	regularsShown  = 24 // names in /mod bot regulars (3 lines of 8)
)

// QuietRegular: a regular not seen for QuietDays+ days.
type QuietRegular struct {
	ID       string
	LastSeen string // server day "2006-01-02"
	Away     int    // whole days from LastSeen to today
}

type regularsState struct {
	mu    sync.Mutex
	run   sync.Mutex // one refresh at a time
	at    time.Time
	quiet []QuietRegular
	ok    bool
}

// QuietRegulars: the regulars among days (Discord id -> server day -> active seconds) not seen for QuietDays+ days
// before today, longest away first.
func QuietRegulars(days map[string]map[string]int64, today string) []QuietRegular {
	t, err := time.Parse("2006-01-02", today)
	if err != nil {
		return nil
	}
	var out []QuietRegular
	for id, ds := range days {
		played, last := 0, ""
		for d, s := range ds {
			if s <= 0 {
				continue
			}
			played++
			if d > last {
				last = d
			}
		}
		if played < RegularMinDays {
			continue
		}
		l, err := time.Parse("2006-01-02", last)
		if err != nil {
			continue
		}
		if away := int(t.Sub(l).Hours() / 24); away >= QuietDays {
			out = append(out, QuietRegular{ID: id, LastSeen: last, Away: away})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Away != out[j].Away {
			return out[i].Away > out[j].Away
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// quietRegulars: the cached list, refreshed from the game server when older than regularsEvery. ok false = never
// read (the game server didn't answer).
func (b *Bot) quietRegulars(ctx context.Context) ([]QuietRegular, bool) {
	st := &b.regs
	st.run.Lock()
	defer st.run.Unlock()
	st.mu.Lock()
	fresh := st.ok && b.now().Sub(st.at) < regularsEvery
	q, ok := st.quiet, st.ok
	st.mu.Unlock()
	if fresh {
		return q, true
	}
	ids, err := b.linkedPlayers(ctx)
	if err != nil {
		log.Printf("regulars: %v", err)
		return q, ok
	}
	days := map[string]map[string]int64{}
	for _, id := range ids {
		pt, err := b.api.Playtime(ctx, id)
		if err != nil {
			log.Printf("regulars: playtime: %v", err)
			return q, ok
		}
		days[id] = pt.Days
	}
	q = QuietRegulars(days, b.cfg().DayOf()(b.now()))
	st.mu.Lock()
	st.quiet, st.ok, st.at = q, true, b.now()
	st.mu.Unlock()
	return q, true
}

// RegularsText: the private /mod bot regulars answer (at most 5 lines).
func RegularsText(q []QuietRegular) string {
	if len(q) == 0 {
		return fmt.Sprintf("**Regulars not seen %d+ days: 0**\nA regular is a linked player who played on %d+ days. None has been away that long, or there are no regulars yet.", QuietDays, RegularMinDays)
	}
	lines := []string{fmt.Sprintf("**Regulars not seen %d+ days: %d** (played on %d+ days; longest away first)", QuietDays, len(q), RegularMinDays)}
	var row []string
	for k, r := range q {
		if k == regularsShown {
			more := fmt.Sprintf("…and %d more", len(q)-k)
			if len(row) == 0 {
				lines[len(lines)-1] += " · " + more
			} else {
				row = append(row, more)
			}
			break
		}
		day := r.LastSeen
		if t, err := time.Parse("2006-01-02", r.LastSeen); err == nil {
			day = t.Format("Jan 2")
		}
		row = append(row, fmt.Sprintf("%s %s", mention(r.ID), day))
		if len(row) == 8 {
			lines = append(lines, strings.Join(row, " · "))
			row = nil
		}
	}
	if len(row) > 0 {
		lines = append(lines, strings.Join(row, " · "))
	}
	lines = append(lines, "-# Last seen = last day with playtime. Nudge them in the server; the bot never DMs.")
	return strings.Join(lines, "\n")
}

var regularsSubcommand = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "regulars",
	Description: "Regulars not seen for 5+ days, with their last day (private)"}

// regularsSubcommand is /mod bot regulars (batch 54, zmod_groups.go).

// cmdRegulars: /mod bot regulars (batch 54: every mod; batch 43 had it /admin; private; never pings).
func (b *Bot) cmdRegulars(i *discordgo.InteractionCreate, g *GuildConfig) {
	if !b.requireBotMod(i, g) { // batch 54: every mod (was /admin, admin43.go)
		return
	}
	b.defer_(i, true)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	q, ok := b.quietRegulars(ctx)
	if !ok {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	b.editReply(i, RegularsText(q))
}

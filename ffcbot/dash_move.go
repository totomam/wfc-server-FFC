package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// When something new needs a mod, the dashboard moves to the bottom of its channel (batch 198). What it has shown is kept in
// meta (`dashboard_items:<guild>`), so a restart doesn't take old things for new. The move is the sticky one (sticky.go): a
// minute after the last news or post, at most once a minute, and silent; also when it is the last message already, because an edit
// doesn't make the channel unread.

// The kinds of thing a mod has to do, as the first letters of dashKeys.
const (
	dashKeyScore   = "d"
	dashKeySet     = "s"
	dashKeyRestore = "r"
	dashKeyLost    = "l" // the setup, whatever is wrong with it: one key, so it moves the dashboard once
)

const (
	metaDashItems = "dashboard_items:"
	// metaDashDue: "1" = something new is on the dashboard and its move hasn't happened yet (kept, so a restart doesn't lose it).
	metaDashDue = "dashboard_due:"
)

// dashRetry: how long after a move that Discord refused the next try comes.
const dashRetry = 5 * time.Minute

// dashKeys: one key for each thing that needs a mod.
func dashKeys(d DashData) []string {
	var out []string
	for _, m := range d.Disputes {
		out = append(out, fmt.Sprintf("%s%d", dashKeyScore, m.ID))
	}
	for _, s := range d.Sets {
		out = append(out, fmt.Sprintf("%s%d:%d", dashKeySet, s.T.ID, s.M.Key))
	}
	for _, r := range d.Reviews {
		out = append(out, fmt.Sprintf("%s%d", dashKeyRestore, r.ID))
	}
	if len(d.Lost) > 0 {
		out = append(out, dashKeyLost)
	}
	return out
}

// dashNews saves what guild's dashboard shows and, when something in it is new, asks for the move. posted: it was posted just now,
// so it is at the bottom already.
func (b *Bot) dashNews(ctx context.Context, guild, ch string, d DashData, posted bool) {
	if posted {
		if due, err := b.store.Meta(ctx, metaDashDue+guild); err != nil || due != "" {
			if err := b.store.SetMeta(ctx, metaDashDue+guild, ""); err != nil {
				log.Printf("mod dashboard of %s: %v", guild, err)
			}
		}
	}
	was, err := b.store.Meta(ctx, metaDashItems+guild)
	if err != nil {
		return
	}
	known := strings.Split(strings.TrimPrefix(was, "."), ",")
	now := dashKeys(d)
	news := slices.ContainsFunc(now, func(k string) bool { return !slices.Contains(known, k) })
	for _, k := range known {
		if k != "" && slices.Contains(d.Unread, k[:1]) && !slices.Contains(now, k) {
			now = append(now, k)
		}
	}
	slices.Sort(now)
	is := "." + strings.Join(now, ",") // never empty: "" = this server has no list yet, so nothing counts as new
	if is == was {
		return
	}
	if news && was != "" && !posted {
		if err := b.store.SetMeta(ctx, metaDashDue+guild, "1"); err != nil {
			log.Printf("mod dashboard of %s: %v", guild, err)
			return // still new at the next refresh
		}
		b.stickyMark(ch, b.now())
	}
	if err := b.store.SetMeta(ctx, metaDashItems+guild, is); err != nil {
		log.Printf("mod dashboard items in %s: %v", guild, err)
	}
}

// dashDue: r is a dashboard with something new that hasn't moved yet (asked again later when that can't be read now).
func (b *Bot) dashDue(ctx context.Context, r stickyRef) bool {
	due, err := b.store.Meta(ctx, metaDashDue+r.guildID)
	if err != nil {
		b.stickyMark(r.channel, b.now().Add(dashRetry))
	}
	return due != ""
}

// sweepAtStart: sweepDashboards for guild when the bot starts. Under the dashboard's lock and with the id read again: the first
// refresh runs at the same time and may just have posted a new one.
func (b *Bot) sweepAtStart(guild string) {
	b.dash.run.Lock()
	defer b.dash.run.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	ch, err := b.store.Meta(ctx, "dashboard_channel:"+guild)
	if err != nil || ch == "" {
		return
	}
	if id, err := b.store.Meta(ctx, "dashboard_msg:"+guild); err == nil {
		b.sweepDashboards(ch, id)
	}
}

// sweepDashboards deletes copies of the dashboard in ch other than keep: a crash or a lost answer from Discord can leave one.
func (b *Bot) sweepDashboards(ch, keep string) {
	ms, err := b.s.ChannelMessages(ch, 50, "", "", "")
	if err != nil || keep == "" {
		return
	}
	me := b.botUserID(nil)
	for _, m := range ms {
		if m.ID == keep || m.Author == nil || m.Author.ID != me || !hasModMenu(m.Components) {
			continue
		}
		if err := b.s.ChannelMessageDelete(ch, m.ID); err != nil {
			log.Printf("old mod dashboard %s in %s: %v", m.ID, ch, err)
		}
	}
}

// hasModMenu: the Mod tools menu is in comps; of the bot's public posts only the dashboard has it.
func hasModMenu(comps []discordgo.MessageComponent) bool {
	for _, c := range comps {
		if row, ok := c.(*discordgo.ActionsRow); ok {
			for _, x := range row.Components {
				if m, ok := x.(*discordgo.SelectMenu); ok && m.CustomID == ModToolsMenuID {
					return true
				}
			}
		}
	}
	return false
}

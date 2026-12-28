package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Batch 177 (bot overhaul step 7): a tournament can have a tier limit, the highest tier allowed. When the game server's results
// of a set's match have settled, the teams that battled are compared with it by the mods' tier list. A team above it, or with
// a vivosaur that isn't in the list, is told to that server's mods, once per match. Nothing else happens: the mods decide.

// tierLimitText: "tier limit: B tier and lower", or "no tier limit".
func tierLimitText(limit string) string {
	if limit == "" {
		return "no tier limit"
	}
	return "tier limit: " + TierName(limit) + " and lower"
}

// tierLimitOptions: the create card's select.
func tierLimitOptions(current string) []discordgo.SelectMenuOption {
	out := []discordgo.SelectMenuOption{{Label: "No tier limit", Value: tierNone, Default: current == ""}}
	for _, t := range FormatTiers {
		out = append(out, discordgo.SelectMenuOption{Label: "Limit: " + TierName(t) + " and lower", Value: t, Default: t == current})
	}
	return out
}

// OverLimit: the vivosaurs of rows above limit, as "Name (S tier)", or not in list ("Name (not in the tier list)"), each once.
// Nigo and other labels outside the format tiers are above every limit.
func OverLimit(rows []int32, r *Roster, list map[string]string, limit string) []string {
	max := slices.Index(FormatTiers, limit)
	if max < 0 {
		return nil
	}
	var out []string
	for _, row := range rows {
		name := r.shortOf(row)
		label, listed := list[strings.ToLower(name)]
		t, format := formatTierOf(label)
		why := ""
		switch {
		case name == "":
			name, why = fmt.Sprintf("Vivosaur %d", row), "not in the tier list"
		case !listed:
			why = "not in the tier list"
		case !format:
			why = label
		case slices.Index(FormatTiers, t) < max:
			why = TierName(t)
		}
		if s := escapeName(name) + " (" + why + ")"; why != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// checkTierLimit tells the mods when a team of m, a match of a tournament set, broke the tournament's limit. Under b.mu.
func (b *Bot) checkTierLimit(ctx context.Context, m *Match) {
	if m.TID == 0 {
		return
	}
	t, err := b.store.Tournament(ctx, m.TID)
	if err != nil || t.TierLimit == "" {
		return
	}
	x, y, _, err := b.store.GameTeams(ctx, m.ID) // a missing team: the other one is still checked
	if err != nil {
		log.Printf("tier limit of %d: %v", m.ID, err)
		return
	}
	list, err := b.tierListMap(ctx)
	if err != nil {
		log.Printf("tier limit of %d: %v", m.ID, err)
		return
	}
	var lines []string
	for _, p := range []struct {
		who  string
		rows []int32
	}{{m.A, x}, {m.B, y}} {
		if over := OverLimit(p.rows, roster, list, t.TierLimit); len(over) > 0 {
			lines = append(lines, "• "+mention(p.who)+": "+strings.Join(over, ", "))
		}
	}
	if len(lines) == 0 {
		return
	}
	tag, err := b.store.pool.Exec(ctx, `UPDATE matches SET tier_flagged = true WHERE id = $1 AND NOT tier_flagged`, m.ID)
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	b.modQueueNote(ctx, t.GuildID, iconPrefix("ui_warn")+fmt.Sprintf("**%s** set %d (%s vs %s), match `#%d`: T%s, but the game server saw:\n%s\nNothing was changed. You decide (`/mod tournament set-result`).",
		escapeName(t.Name), m.TKey+1, mention(m.A), mention(m.B), m.ID, tierLimitText(t.TierLimit)[1:], strings.Join(lines, "\n")))
}

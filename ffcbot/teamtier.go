package main

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Batch 177 (bot overhaul step 5): the tier of a match is that of the highest-tier vivosaur on either team. Once the game
// server's results of a match have settled, the match's tier comes from the teams that battled, by the mods' tier list. It
// takes the place of the tier the players pick, so two answers with the same score and another tier are the same answer.
// Without the server's results everything is as before. A mod's own choice (fix a score) always stays.

const schemaTeamTier = `
-- server_tier: '' = not known, 'none' = no format tier, else the tier (tiers44.go FormatTiers).
ALTER TABLE matches ADD COLUMN IF NOT EXISTS server_tier text NOT NULL DEFAULT '';
-- tier_flagged: the mods were told that a team broke the tournament's tier limit (tierlimit.go).
ALTER TABLE matches ADD COLUMN IF NOT EXISTS tier_flagged boolean NOT NULL DEFAULT false;
`

// TeamTier: the tier of the teams the server saw in m ("" = no format tier); known=false: the players' pick counts. A
// tournament set has no tier.
func (m *Match) TeamTier() (tier string, known bool) {
	if m.ServerTier == "" || m.TID != 0 {
		return "", false
	}
	t, ok := parseTierCode(m.ServerTier)
	return t, ok
}

// fitClaim is claim with the teams' tier when it is known, and with the exact score when it only says who won (or a draw) and
// the server's clear score says the same.
func (m *Match) fitClaim(claim string) string {
	if exact, ok := ServerClaim(m, ClaimTier(claim)); ok && saidWinner(m, claim, exact) {
		return exact
	}
	if t, known := m.TeamTier(); known {
		return ClaimWithTier(claim, t)
	}
	return claim
}

// fitReport brings the answers and the result m has in line with fitClaim. Answers that only had different tiers agree then.
func (m *Match) fitReport(now time.Time) {
	r := &m.Report
	if r.Contested() { // what a player says in a contest is an exact score
		return
	}
	r.ClaimA, r.ClaimB = m.fitClaim(r.ClaimA), m.fitClaim(r.ClaimB)
	switch {
	case r.State == StateFinal:
		r.Outcome = m.fitClaim(r.Outcome)
	case r.State == StateDisputed && r.DisputedBy == "" && r.ClaimA == r.ClaimB:
		r.finish(r.ClaimA, "players", now)
	default:
		r.Tick(now)
	}
}

// formatTierOf: the format tier of a tier-list label: D* counts as D. ok=false for anything else (Nigo, a label of the
// mods' own): a team with one has no format tier.
func formatTierOf(label string) (string, bool) {
	if strings.TrimSpace(label) == "D*" {
		return "D", true
	}
	return NormalizeFormatTier(label)
}

// HighestTier: the highest format tier among the vivosaurs rows, by list (short name in lower case -> tier label); tierNone
// when one of them has none. "" for no vivosaurs.
func HighestTier(rows []int32, r *Roster, list map[string]string) string {
	best := -1
	for _, row := range rows {
		t, ok := formatTierOf(list[strings.ToLower(r.shortOf(row))])
		if !ok {
			return tierNone
		}
		if k := slices.Index(FormatTiers, t); best < 0 || k < best {
			best = k
		}
	}
	if best < 0 {
		return ""
	}
	return FormatTiers[best]
}

// shortOf: the short name of roster row ("" = not in the roster).
func (r *Roster) shortOf(row int32) string {
	for _, v := range r.List {
		if v.Row == int(row) {
			return v.Short
		}
	}
	return ""
}

// tierListMap: the mods' tier list as HighestTier takes it.
func (b *Bot) tierListMap(ctx context.Context) (map[string]string, error) {
	vs, err := b.store.VivoTiers(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(vs))
	for _, v := range vs {
		out[strings.ToLower(v.Name)] = v.Tier
	}
	return out, nil
}

// GameTeams: both teams of every battle the server saw of match id; ok=false when there is none or a team is missing.
func (s *Store) GameTeams(ctx context.Context, id int64) (a, b []int32, ok bool, err error) {
	rows, err := s.pool.Query(ctx, `SELECT team_a, team_b FROM server_games WHERE match_id = $1`, id)
	if err != nil {
		return nil, nil, false, err
	}
	defer rows.Close()
	ok = true
	n := 0
	for rows.Next() {
		var x, y []int32
		if err := rows.Scan(&x, &y); err != nil {
			return nil, nil, false, err
		}
		n++
		ok = ok && len(x) > 0 && len(y) > 0
		a, b = append(a, x...), append(b, y...)
	}
	return a, b, ok && n > 0, rows.Err()
}

// teamsTier: match id's server_tier by the tier list as it is now.
func (b *Bot) teamsTier(ctx context.Context, id int64) (string, error) {
	x, y, ok, err := b.store.GameTeams(ctx, id)
	if err != nil || !ok {
		return "", err
	}
	list, err := b.tierListMap(ctx)
	if err != nil {
		return "", err
	}
	return HighestTier(append(x, y...), roster, list), nil
}

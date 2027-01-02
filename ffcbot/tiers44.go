package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 44 (owner @totomam: "Can we make separate elo leaderboards for each tier and one combined one?"; "the tier
// letters, the achievement for being the top of the leaderboard is only for the combined leaderboard"): a match can
// be played in one vivosaur tier. Every rated match moves the combined rating as before; a match with a tier also
// moves that tier's own rating (elo.go ReplayRules), and each tier has its own leaderboard.
//
// The tier is part of the score CLAIM (score.go): "s3-1-0/A" = 3–1 in A tier, "s3-1-0" = no tier (combined only).
// So "two claims agree exactly when their strings are equal" still holds: Agree takes the other player's score AND
// tier, and the same score with a different tier is a mismatch that goes the usual way (Fix mine, Send to mods,
// the window, the mods' Decide). The final outcome carries the match's tier; matches.tier mirrors it for queries.
//
// The odd tier-list value D* is a vivosaur tier, not a format: FormatTiers is the one list.

// FormatTiers: the tiers a match can be played in, best first (batch 44, owner-approved).
var FormatTiers = []string{"S+", "S", "A", "B", "C", "D", "E", "F"}

// claimTierSep separates a score claim from its tier ("s3-1-0/A").
const claimTierSep = "/"

// tierNone: the select value / custom-id part for "No tier".
const tierNone = "none"

// ValidFormatTier: t is one of FormatTiers (exact spelling).
func ValidFormatTier(t string) bool {
	for _, f := range FormatTiers {
		if f == t {
			return true
		}
	}
	return false
}

// NormalizeFormatTier reads a tier as people write it ("a", "A tier", " s+ "); ok=false for anything that isn't a
// format tier (D*, Any tier, typed text).
func NormalizeFormatTier(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if low := strings.ToLower(s); strings.HasSuffix(low, " tier") {
		s = strings.TrimSpace(s[:len(s)-len(" tier")])
	}
	for _, f := range FormatTiers {
		if strings.EqualFold(f, s) {
			return f, true
		}
	}
	return "", false
}

// TierName: "A tier"; "" = "No tier".
func TierName(t string) string {
	if t == "" {
		return "No tier"
	}
	return t + " tier"
}

// ClaimTier: the tier of a claim ("" = none, didn't finish or malformed).
func ClaimTier(c string) string {
	if _, ok := ParseClaim(c); !ok {
		return ""
	}
	_, t, _ := strings.Cut(c, claimTierSep)
	return t
}

// ClaimWithTier: the score claim c with tier t ("" = no tier); didn't finish and empty claims stay as they are.
func ClaimWithTier(c, t string) string {
	sc, ok := ParseClaim(c)
	if !ok {
		return c
	}
	if t == "" || !ValidFormatTier(t) {
		return sc.Claim()
	}
	return sc.Claim() + claimTierSep + t
}

// SameScore: two claims with the same score part (tiers aside).
func SameScore(x, y string) bool {
	sx, okx := ParseClaim(x)
	sy, oky := ParseClaim(y)
	return okx && oky && sx == sy
}

// tierCode: a tier in a custom id (tierNone for none); parseTierCode reads it back (ok=false = not a tier code).
func tierCode(t string) string {
	if t == "" {
		return tierNone
	}
	return t
}

func parseTierCode(s string) (string, bool) {
	if s == tierNone {
		return "", true
	}
	if ValidFormatTier(s) {
		return s, true
	}
	return "", false
}

// TierSelectOptions: the who-won card's tier select, short labels: "No tier", then "S+" … "F" (9 options), current
// marked.
func TierSelectOptions(current string) []discordgo.SelectMenuOption {
	opts := []discordgo.SelectMenuOption{{Label: "No tier", Value: tierNone, Default: current == ""}}
	for _, t := range FormatTiers {
		opts = append(opts, discordgo.SelectMenuOption{Label: t, Value: t, Default: current == t})
	}
	return opts
}

// tierChoices: the slash-command choices of a tier option (mods' fix-score / enter, /leaderboard uses its own).
func tierChoices(noneName string) []*discordgo.ApplicationCommandOptionChoice {
	out := []*discordgo.ApplicationCommandOptionChoice{{Name: noneName, Value: tierNone}}
	for _, t := range FormatTiers {
		out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: TierName(t), Value: t})
	}
	return out
}

// BoardTierPrefill: the tier both players were looking for on the board (each entry's stored tier, "A tier" or a
// typed "a"), when it is the same format tier for both; "" otherwise (any tier, Other… text, D*, different).
func BoardTierPrefill(a, b string) string {
	ta, oka := NormalizeFormatTier(a)
	tb, okb := NormalizeFormatTier(b)
	if oka && okb && ta == tb {
		return ta
	}
	return ""
}

// boardTierAt: the tier both players of m were looking for on the board when it started ("" = none, or the board
// couldn't be read: the card then starts with no tier).
func (b *Bot) boardTierAt(ctx context.Context, m *Match) string {
	if m.A == "" || m.B == "" || m.A == m.B {
		return ""
	}
	ts, err := b.store.LFBTiersAt(ctx, m.StartedAt, m.A, m.B)
	if err != nil {
		log.Printf("board tier of %d: %v", m.ID, err)
		return ""
	}
	if _, okA := ts[m.A]; !okA {
		return ""
	}
	if _, okB := ts[m.B]; !okB {
		return ""
	}
	return BoardTierPrefill(ts[m.A], ts[m.B])
}

// leaderboardTierChoices: /leaderboard's tier option: all tiers (the default), then the 8 tiers.
func leaderboardTierChoices() []*discordgo.ApplicationCommandOptionChoice {
	out := []*discordgo.ApplicationCommandOptionChoice{{Name: "All tiers", Value: boardCombined}}
	for _, t := range FormatTiers {
		out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: TierName(t), Value: t})
	}
	return out
}

// PlayedSince: someone in ratings had a rated match at or after since.
func PlayedSince(ratings map[string]*PlayerRating, since time.Time) bool {
	for _, p := range ratings {
		if !p.LastRatedAt.Before(since) {
			return true
		}
	}
	return false
}

// TierTopLine: "A tier: #1 Nate" (name as plain text, at most 32 characters).
func TierTopLine(tier, name string) string {
	return TierName(tier) + ": #1 " + escapeName(truncRunes(name, 32))
}

// TiersLine: /profile's tier ratings, best tier first, for each tier with a rated match: "Tiers: A 1032 · B 1010
// (new 2/5)" ("new k/need" while not established in that tier: on its board after rated matches vs need different
// players there). "" = no tier match yet.
func TiersLine(p *PlayerRating, need int) string {
	if p == nil {
		return ""
	}
	var parts []string
	for _, t := range FormatTiers {
		tp := p.Tiers[t]
		if tp == nil || tp.Rated == 0 {
			continue
		}
		part := fmt.Sprintf("%s %d", t, Shown(tp.Rating))
		if !(RatingRules{EstOpponents: need}).Established(tp.Opponents) {
			part += fmt.Sprintf(" (%d of %d opponents)", tp.Opponents, need)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return ""
	}
	return "Tier ratings: " + strings.Join(parts, " · ")
}

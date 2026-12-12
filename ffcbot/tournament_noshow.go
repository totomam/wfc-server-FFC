package main

import (
	"context"
	"fmt"
	"log"
	"time"
)

// No-show auto-forfeit (batch 14, owner): `/tournament-admin create … noshow_minutes:N` (0 = off). When a set has been
// playable for N minutes and exactly one player pressed Ready, the other forfeits; when neither did, it's a double
// no-show: flagged once to the mods, never decided automatically. The result is shown by editing the pairing post
// (no pings), logged in the mod log; a mod undoes it with `/tournament-admin set-result`.

// DecidedNoShow is the DecidedBy of a set lost by a no-show.
const DecidedNoShow = "noshow"

// NoShowAction: what to do with set m at now with a no-show time of minutes: "a"/"b" = that player advances (the
// only one Ready), "flag" = neither pressed Ready (tell the mods once), "" = nothing (off, not playable, time not up,
// both ready, already flagged, or the players already played: a session is attached or being reported).
func NoShowAction(m *TMatch, now time.Time, minutes int, busy bool) string {
	if minutes <= 0 || m.State != TMPlayable || m.PlayableAt.IsZero() || busy || m.NoShowFlagged ||
		m.SessionID != 0 || m.AWins+m.BWins > 0 || now.Before(NoShowAt(m, minutes)) {
		return ""
	}
	switch {
	case m.ReadyA && !m.ReadyB:
		return ClaimA
	case m.ReadyB && !m.ReadyA:
		return ClaimB
	case !m.ReadyA && !m.ReadyB:
		return "flag"
	}
	return ""
}

// NoShowAt: when the no-show time of a playable set is up.
func NoShowAt(m *TMatch, minutes int) time.Time {
	return m.PlayableAt.Add(time.Duration(minutes) * time.Minute)
}

// noShow applies NoShowAction to one set during the tournament tick. It reports whether the set changed (the caller
// saves, advances the bracket and edits the pairing post). Caller holds b.mu.
func (b *Bot) noShow(ctx context.Context, t *Tournament, m *TMatch, now time.Time, busy bool) bool {
	switch act := NoShowAction(m, now, t.NoShowMinutes, busy); act {
	case ClaimA, ClaimB:
		w, l := m.A, m.B
		if act == ClaimB {
			w, l = m.B, m.A
		}
		m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, w, l, true, DecidedNoShow
		log.Printf("tournament %d: match %d no-show, %s advances", t.ID, m.Key+1, w)
		b.modLog(ctx, t.GuildID, fmt.Sprintf("⏰ **%s** match %d (%s): %s advances; %s didn't press Ready within %d minutes (no-show). Undo with `/tournament-admin set-result`.",
			escapeName(t.Name), m.Key+1, RoundLabel(m), mention(w), mention(l), t.NoShowMinutes))
		return true
	case "flag":
		m.NoShowFlagged = true
		b.modQueueNote(ctx, t.GuildID, fmt.Sprintf("⏰ **%s** match %d (%s): neither %s nor %s pressed Ready within %d minutes (double no-show). Not decided automatically: use `/tournament-admin set-result` or `/tournament-admin forfeit`.",
			escapeName(t.Name), m.Key+1, RoundLabel(m), mention(m.A), mention(m.B), t.NoShowMinutes))
		return true
	}
	return false
}

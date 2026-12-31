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
// both ready, already flagged, the players already played: a session is attached or being reported, or a mod gave
// the set more time: batch 59, M43).
func NoShowAction(m *TMatch, now time.Time, minutes int, busy bool) string {
	if minutes <= 0 || m.MoreTime != 0 || m.State != TMPlayable || m.PlayableAt.IsZero() || busy || m.NoShowFlagged ||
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
	act := NoShowAction(m, now, t.NoShowMinutes, busy)
	if act != "" && t.Rules.TimeOut == TimeOutMods {
		act = "flag"
	}
	switch act {
	case ClaimA, ClaimB:
		w, l := m.A, m.B
		if act == ClaimB {
			w, l = m.B, m.A
		}
		m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, w, l, true, DecidedNoShow
		log.Printf("tournament %d: set %d no-show, %s wins", t.ID, m.Key+1, w)
		b.eventData(ctx, EventTNoShow, 0, t.GuildID, map[string]any{"tournament": t.ID, "set": m.Key, "double": false}) // batch 38
		b.modLogC(ctx, t.GuildID, iconPrefix("ui_timer")+fmt.Sprintf("**%s** set %d (%s): %s wins the set; %s didn't select **Ready** within %d minutes.",
			escapeName(t.Name), m.Key+1, RoundLabel(m), mention(w), mention(l), t.NoShowMinutes), decideSetRow(t.ID, m.Key))
		return true
	case "flag":
		m.NoShowFlagged = true
		b.eventData(ctx, EventTNoShow, 0, t.GuildID, map[string]any{"tournament": t.ID, "set": m.Key, "double": true}) // batch 38
		what := "neither %s nor %s selected **Ready** within %d minutes."
		if only := readyNote(m); only != "" {
			what = "%s vs %s didn't both select **Ready** within %d minutes." + only
		}
		b.modQueueNote(ctx, t.GuildID, iconPrefix("ui_timer")+fmt.Sprintf("**%s** set %d (%s): "+what,
			escapeName(t.Name), m.Key+1, RoundLabel(m), mention(m.A), mention(m.B), t.NoShowMinutes), decideSetRow(t.ID, m.Key))
		return true
	}
	return false
}

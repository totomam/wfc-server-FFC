package main

import "time"

// Session report state machine (owner decisions 2026-12-06/07). Pure: no I/O; store.go persists, render.go renders.
//
// One report covers a whole session (everything two friends played between connecting and leaving, see score.go).
//   - Each of the two players may submit a score (my wins / their wins / draws) or press Didn't finish. That is the
//     player's CLAIM, stored in the A/B frame (score.go). A player may change it until the session is final.
//   - Both answered and the claims are identical -> final with that claim as the outcome.
//   - Both answered and they differ (different scores, or a score against Didn't finish) -> disputed: a mod picks
//     "use A's score" / "use B's score" / void in #mod-queue.
//   - One answered and the other said nothing for ReportWindow (24 h) after the first answer -> the answer counts.
//   - Nobody answered within ExpireAfter (7 days) of the session's end -> expired, nothing counts.
//   - A final session can be voided by a mod within VoidWindow (7 days) of becoming final.
//   - Sessions shorter than MinSessionS are stored as skipped and never posted.

const (
	ReportWindow = 24 * time.Hour
	ExpireAfter  = 7 * 24 * time.Hour
	VoidWindow   = 7 * 24 * time.Hour
	MinSessionS  = 120 // shorter sessions are skipped (no post): a 30 s connect-and-drop is not a battle
)

// Sides and the non-score claim values (score claims: score.go).
const (
	ClaimNone = ""    // no answer yet
	ClaimA    = "a"   // side A (the session's host)
	ClaimB    = "b"   // side B (the guest)
	ClaimDNF  = "dnf" // didn't finish: no result, no rating change
)

// Match states.
const (
	StatePending  = "pending"  // no answer yet
	StateWaiting  = "waiting"  // one answer, waiting for the other or the 24 h window
	StateDisputed = "disputed" // answers disagree, waiting for a mod
	StateFinal    = "final"    // outcome decided (Outcome: a, b or dnf)
	StateExpired  = "expired"  // nobody answered in 7 days
	StateVoid     = "void"     // a mod voided it
	StateSkipped  = "skipped"  // session shorter than MinSessionS: stored, never posted
)

// Report is one match's report data (store.go's matches row).
type Report struct {
	EndedAt   time.Time
	ClaimA    string // what player A said (ClaimA/ClaimB/ClaimDNF or "")
	ClaimB    string // what player B said
	FirstAt   time.Time
	State     string
	Outcome   string // the final claim: a score claim ("s3-2-1") or ClaimDNF
	FinalAt   time.Time
	FinalBy   string // "players", "timeout", "mod:<discord id>"
	VoidedBy  string
	CreatedAt time.Time
}

// Open: still accepting player answers.
func (r *Report) Open() bool {
	return r.State == StatePending || r.State == StateWaiting
}

// Answer records player side's claim at now and re-evaluates. ok=false when the match no longer takes answers.
func (r *Report) Answer(side, claim string, now time.Time) bool {
	if !r.Open() || (side != ClaimA && side != ClaimB) || claim == ClaimNone {
		return false
	}
	if side == ClaimA {
		r.ClaimA = claim
	} else {
		r.ClaimB = claim
	}
	if r.FirstAt.IsZero() {
		r.FirstAt = now
	}
	r.evaluate(now)
	return true
}

// Tick applies the time rules at now. changed reports a state change.
func (r *Report) Tick(now time.Time) (changed bool) {
	before := r.State
	r.evaluate(now)
	return r.State != before
}

func (r *Report) evaluate(now time.Time) {
	if !r.Open() {
		return
	}
	a, b := r.ClaimA, r.ClaimB
	switch {
	case a != ClaimNone && b != ClaimNone:
		if a == b {
			r.finish(a, "players", now)
		} else {
			r.State = StateDisputed
		}
	case a != ClaimNone || b != ClaimNone:
		r.State = StateWaiting
		if !now.Before(r.FirstAt.Add(ReportWindow)) {
			claim := a
			if claim == ClaimNone {
				claim = b
			}
			r.finish(claim, "timeout", r.FirstAt.Add(ReportWindow))
		}
	default:
		r.State = StatePending
		if !now.Before(r.EndedAt.Add(ExpireAfter)) {
			r.State = StateExpired
			r.FinalAt = r.EndedAt.Add(ExpireAfter)
		}
	}
}

func (r *Report) finish(outcome, by string, at time.Time) {
	r.State = StateFinal
	r.Outcome = outcome
	r.FinalBy = by
	r.FinalAt = at
}

// ModResolve: a mod settles a disputed session: pick ClaimA = use A's claim, ClaimB = use B's claim, or "void".
func (r *Report) ModResolve(pick, modID string, now time.Time) bool {
	if r.State != StateDisputed {
		return false
	}
	switch pick {
	case ClaimA, ClaimB:
		claim := r.ClaimA
		if pick == ClaimB {
			claim = r.ClaimB
		}
		if claim == ClaimNone {
			return false
		}
		r.finish(claim, "mod:"+modID, now)
	case StateVoid:
		r.State = StateVoid
		r.VoidedBy = modID
		r.FinalAt = now
	default:
		return false
	}
	return true
}

// Void: a mod voids a final match within VoidWindow of it becoming final (also a disputed or open one).
func (r *Report) Void(modID string, now time.Time) bool {
	switch r.State {
	case StateFinal:
		if now.Sub(r.FinalAt) > VoidWindow {
			return false
		}
	case StatePending, StateWaiting, StateDisputed:
	default:
		return false
	}
	r.State = StateVoid
	r.VoidedBy = modID
	r.FinalAt = now
	return true
}

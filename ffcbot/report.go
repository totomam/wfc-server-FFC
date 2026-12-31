package main

import (
	"strings"
	"time"
)

// Session report state machine (owner decisions 2026-12-06/07). Pure: no I/O; store.go persists, render.go renders.
//
// Batch 198: normally the game server's score makes the match final by itself (serverfinal.go) and a player who doesn't agree
// with it contests it (contest.go). The answers below are only asked for when the server can't tell the score.
//
// One report covers a whole session (everything two friends played between connecting and leaving, see score.go).
//   - Each of the two players may submit a score (my wins / their wins / draws) or press Didn't finish. That is the
//     player's CLAIM, stored in the A/B frame (score.go). A player may change it until the session is final.
//   - Both answered and the claims are identical -> final with that claim as the outcome.
//   - Both answered and they differ (different scores, or a score against Didn't finish): NOT disputed at once
//     (batch 16, owner). A claim given while the opponent's different claim was already on record counts as
//     CONFIRMED (the player saw the other score: it is on the post, on the "Agree" button and in the private
//     reply), so the second answer of a mismatch is confirmed and the first is not. The session is disputed
//     (a mod picks "use A's score" / "use B's score" / void in #mod-queue) when
//       - both claims are confirmed (the first player answered again, still differently), or
//       - a player presses "Send to mods" (Escalate), or
//       - the one-sided window ends with the claims still different.
//     Until then either player can change their answer (an equal answer makes it final at once).
//   - One answered and the other said nothing for ReportWindow (24 h) after the first answer -> the answer counts.
//     Batch 16: ReportWindowLong (48 h) when the other player wasn't a member of the main server at the first answer
//     (LongWindow): only the main server's post pinged then. Batch 21: everyone is pinged in their home server, so
//     LongWindow is no longer set; sessions recorded with it keep 48 h (Answer keeps the stored window).
//   - Nobody answered within the report window (Window: 24 h, or 48 h with LongWindow) of the session's end ->
//     expired, nothing counts (batch 20, owner: "Change to nobody reports in 24 hours instead of 7 days"; was 7
//     days). For an unreported session LongWindow is set when it is recorded, if either player isn't in the main
//     server; the first answer then sets it for the silent player as before. A session with an answer never expires:
//     the one-sided rule decides it.
//   - A final session can be voided by a mod within VoidWindow (7 days) of becoming final.
//   - Sessions shorter than MinSessionS are stored as skipped and never posted.
//   - The time rules are applied BEFORE an answer is recorded (2026-12-09 bug fix): an answer that arrives after the
//     24 h window of a one-sided report (or after the expiry), before the minute tick ran or while the bot was
//     down, is refused and the rule that already applied wins.
//   - Modded ROM (both consoles reported every battle, match_results "confirmed"): the bot finalizes the session with
//     that score itself (FinalBy "modded"); either player can contest it for AutoDisputeWindow (24 h).
//   - Reminders (the post is edited; the one-sided one also pings the silent player once, find60.go): RemindBeforeWindow (6 h) before a one-sided report counts, and
//     RemindBeforeWindow before an unreported session expires (batch 20: was after 3 days). A dispute still open after DisputeReminderAfter (48 h) is
//     reminded once in the mod queues the dispute went to (batch 21: the players' home servers).

const (
	ReportWindow       = 24 * time.Hour
	ReportWindowLong   = 48 * time.Hour // batch 16 (legacy since batch 21): only for sessions recorded with long_window
	VoidWindow         = 7 * 24 * time.Hour
	MinSessionS        = 120 // shorter sessions are skipped (no post): a 30 s connect-and-drop is not a battle
	AutoDisputeWindow  = 24 * time.Hour
	RemindBeforeWindow = 6 * time.Hour
	// RetryPostsFor: how long a session whose post failed is retried (batch 20: the longest window; an older one
	// has expired unless someone answered, which needs the post).
	RetryPostsFor        = ReportWindowLong
	DisputeReminderAfter = 48 * time.Hour

	FinalByModded = "modded" // the modded ROM's confirmed per-battle reports decided the score
	FinalByAgreed = "agreed" // batch 198: both players agreed on a contest (contest.go)
)

// Reminder kinds (Match.Reminder).
const (
	ReminderNone   = ""
	ReminderWindow = "window" // a one-sided report counts in RemindBeforeWindow
	ReminderStale  = "stale"  // nobody reported; the session expires in RemindBeforeWindow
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
	StateExpired  = "expired"  // nobody answered within the report window (ExpiresAt)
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
	FinalBy   string // "players", "timeout", "mod:<discord id>", FinalByModded, FinalByServer, FinalByAgreed
	VoidedBy  string
	CreatedAt time.Time
	// DisputedAt: when the answers first disagreed (or a modded result was disputed); DisputedBy: the player who
	// disputed a modded result ("" for a normal dispute).
	DisputedAt time.Time
	DisputedBy string
	// ConfirmA/ConfirmB (batch 16): that player's current claim was given while the other's different claim was
	// on record (or they pressed Send to mods). Both confirmed and different = disputed.
	ConfirmA, ConfirmB bool
	// LongWindow (batch 16): the one-sided window is ReportWindowLong, set at the first answer (the bot checks the
	// silent player's main-server membership then). Batch 21: no longer set; honoured for sessions that have it.
	LongWindow bool
	// Batch 198 (contest.go): the player who contests the result, what they say instead (a score claim, or ClaimDNF = it
	// doesn't count), when, and how it went (Contest*; "" = never contested).
	ContestBy, ContestClaim string
	ContestAt               time.Time
	ContestState            string
	ContestBacks            string // who took a contest back, one side (a | b) each time
}

// Window: how long after the first answer the one-sided rule (or the mismatch dispute) applies.
func (r *Report) Window() time.Duration {
	if r.LongWindow {
		return ReportWindowLong
	}
	return ReportWindow
}

// ExpiresAt: when an unreported session expires (batch 20: the report window after its end).
func (r *Report) ExpiresAt() time.Time { return r.EndedAt.Add(r.Window()) }

// Mismatch: both players answered and the answers differ (waiting for a fix, a confirm or the window).
func (r *Report) Mismatch() bool {
	return r.ClaimA != ClaimNone && r.ClaimB != ClaimNone && r.ClaimA != r.ClaimB
}

// Open: still accepting player answers.
func (r *Report) Open() bool {
	return r.State == StatePending || r.State == StateWaiting
}

// Answer records player side's claim at now and re-evaluates. The time rules are applied first, so an answer after
// the 24 h window of a one-sided report or after the expiry is refused (the state already changed). ok=false when the
// match no longer takes answers.
func (r *Report) Answer(side, claim string, now time.Time) bool {
	return r.AnswerWith(side, claim, now, r.LongWindow)
}

// AnswerWith is Answer; the first answer sets LongWindow to long (batch 16; batch 21: the bot calls Answer, which
// keeps the stored window). The
// expiry is checked first with the window the session had until then (batch 20), so an answer in time is never
// refused because the first answer shortens the window.
func (r *Report) AnswerWith(side, claim string, now time.Time, long bool) bool {
	if (side != ClaimA && side != ClaimB) || claim == ClaimNone {
		return false
	}
	r.evaluate(now)
	if !r.Open() {
		return false
	}
	if r.FirstAt.IsZero() {
		r.LongWindow = long
	}
	if side == ClaimA {
		r.ClaimA = claim
		r.ConfirmA = r.ClaimB != ClaimNone && r.ClaimB != claim
	} else {
		r.ClaimB = claim
		r.ConfirmB = r.ClaimA != ClaimNone && r.ClaimA != claim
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
		switch {
		case a == b:
			r.finish(a, "players", now)
		case r.ConfirmA && r.ConfirmB:
			r.dispute(now)
		case !now.Before(r.FirstAt.Add(r.Window())):
			r.dispute(r.FirstAt.Add(r.Window())) // the window ended with the answers still different
		default:
			r.State = StateWaiting
		}
	case a != ClaimNone || b != ClaimNone:
		r.State = StateWaiting
		if !now.Before(r.FirstAt.Add(r.Window())) {
			claim := a
			if claim == ClaimNone {
				claim = b
			}
			r.finish(claim, "timeout", r.FirstAt.Add(r.Window()))
		}
	default:
		r.State = StatePending
		if !now.Before(r.ExpiresAt()) {
			r.State = StateExpired
			r.FinalAt = r.ExpiresAt()
		}
	}
}

func (r *Report) dispute(at time.Time) {
	r.State = StateDisputed
	if r.DisputedAt.IsZero() {
		r.DisputedAt = at
	}
}

// Escalate: player side presses "Send to mods" on a mismatch: their claim counts as confirmed and the session goes
// to the mods now. ok=false when there is no open mismatch (agreed meanwhile, already decided, window over).
func (r *Report) Escalate(side string, now time.Time) bool {
	r.evaluate(now)
	if !r.Open() || !r.Mismatch() || (side != ClaimA && side != ClaimB) {
		return false
	}
	if side == ClaimA {
		r.ConfirmA = true
	} else {
		r.ConfirmB = true
	}
	r.dispute(now)
	return true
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
	r.closeContest()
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
	r.closeContest()
	return true
}

// AutoFinal: the modded ROM's confirmed reports give the session's score; final at now (FinalBy "modded") unless a
// player already answered. ok=false when the report isn't untouched and open.
func (r *Report) AutoFinal(claim string, now time.Time) bool {
	if !r.Open() || r.ClaimA != ClaimNone || r.ClaimB != ClaimNone {
		return false
	}
	if _, ok := ParseClaim(claim); !ok {
		return false
	}
	r.finish(claim, FinalByModded, now)
	return true
}

// ServerFinal (batch 177, serverfinal.go): what the game server saw becomes final: a score, or ClaimDNF when no battle was
// played. The time rules come first. Batch 198: whatever the players answered, also when their answers went to the mods.
func (r *Report) ServerFinal(claim string, now time.Time) bool {
	r.evaluate(now)
	if _, ok := ParseClaim(claim); !ok && claim != ClaimDNF || !r.Open() && (r.State != StateDisputed || r.DisputedBy != "") {
		return false
	}
	r.finish(claim, FinalByServer, now)
	r.DisputedAt = time.Time{}
	return true
}

// Result (batch 198): the result of the match that counts now; ok=false = none yet. It is a score claim, or ClaimDNF when the
// match doesn't count. A contested result counts until the contest is decided.
func (m *Match) Result() (claim string, ok bool) {
	switch {
	case m.Report.State == StateFinal:
		return m.Report.Outcome, true
	case m.Report.Contested():
		return m.Report.ClaimA, true
	}
	return "", false
}

// Contested (batch 177): a contest is with the mods. Until they decide the result still counts, with the score in ClaimA
// (ContestToMods).
func (r *Report) Contested() bool { return r.State == StateDisputed && r.DisputedBy != "" }

// CanDisputeAuto: a result that finished by itself (the modded ROM's or the game server's score) is young enough to be contested at now.
func (r *Report) CanDisputeAuto(now time.Time) bool {
	return r.State == StateFinal && (r.FinalBy == FinalByModded || r.FinalBy == FinalByServer) && now.Before(r.FinalAt.Add(AutoDisputeWindow))
}

// ReminderDue: the reminder this report should show at now (ReminderWindow, ReminderStale or none).
func (r *Report) ReminderDue(now time.Time) string {
	switch r.State {
	case StateWaiting:
		if !now.Before(r.FirstAt.Add(r.Window() - RemindBeforeWindow)) {
			return ReminderWindow
		}
	case StatePending:
		if !now.Before(r.ExpiresAt().Add(-RemindBeforeWindow)) {
			return ReminderStale
		}
	}
	return ReminderNone
}

// DisputeReminderDue: a dispute still open DisputeReminderAfter after it started.
func (r *Report) DisputeReminderDue(now time.Time) bool {
	return r.State == StateDisputed && !r.DisputedAt.IsZero() && !now.Before(r.DisputedAt.Add(DisputeReminderAfter))
}

// ClosedText: why a match takes no answers any more.
func ClosedText(r Report) string {
	switch r.State {
	case StateDisputed:
		return "The mods have this match now. You'll see their decision on the post."
	case StateExpired:
		return "This match was dropped: nobody answered in time. A mod can still set the score, up to 7 days later: ask one."
	case StateVoid:
		return "A mod cancelled this match."
	case StateFinal:
		if strings.HasPrefix(r.FinalBy, "mod:") {
			return "A mod already decided this match."
		}
		if (r.FinalBy == FinalByServer || r.FinalBy == FinalByModded) && r.contestLeft() {
			return "This match already has its result. Is it wrong? Select **" + contestLabel + "** on its post, or ask a mod."
		}
	}
	return "This match is already final. Is the score wrong? Ask a mod."
}

// SetScore: a mod sets the session's score (a correction of a final result, or settling an open/disputed one).
// claim is a score claim or ClaimDNF. Batch 51 (bot audit M6): an expired session only within VoidWindow (7 days,
// like a void) of its expiry; an older one would be rated "now" and rewrite months of later ratings.
func (r *Report) SetScore(claim, modID string, now time.Time) bool {
	if claim != ClaimDNF {
		if _, ok := ParseClaim(claim); !ok {
			return false
		}
	}
	switch r.State {
	case StatePending, StateWaiting, StateDisputed, StateFinal:
	case StateExpired:
		at := r.FinalAt
		if at.IsZero() {
			at = r.ExpiresAt()
		}
		if now.Sub(at) > VoidWindow {
			return false
		}
	default:
		return false
	}
	at := now
	if r.State == StateFinal && !r.FinalAt.IsZero() {
		at = r.FinalAt // batch 162: a correction does not make an old match new (weekly highlights, the 7 days to cancel it)
	}
	r.finish(claim, "mod:"+modID, at)
	r.closeContest()
	return true
}

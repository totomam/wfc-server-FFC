package database

import (
	"context"
	"errors"
	"time"

	"wwfc/common"

	"github.com/jackc/pgx/v4"
)

// Mod review of ambiguous self-service restores (batch 12, audit item A). When more than one fresh profile matches the
// name a player typed, SelfServiceRestore can't pick one - and before this, that was a dead end: the attempt was a
// plain rejection, the player retried (16 such rejections came from 4 players), and the only way out was an admin
// noticing the rows and running the admin restore_fc by hand. Now the attempt is kept as a pending review instead:
//
//   - one 'pending_review' row per candidate (as the rejected rows before it), all sharing review_ref = the lowest row
//     id, which is the R-code the player gets (api/ffc_restore_fc.go, same needs_admin answer as before - see there
//     for why the player-facing answer must not change). The candidate profile IDs stay server-side.
//   - a retry with the same name and the same friend code (digits compared, so "1234-5678-9012" and
//     "123456789012" are the same) joins the open review: same R-code, no new rows - only a candidate that has
//     appeared since is added to it.
//   - a mod resolves it with ResolveRestoreReview (picks the candidate; the very same checks as a self-service
//     restore, applyRestore, run inside the transaction, so a pick can't do anything a self-service restore of
//     that one profile couldn't) or DismissRestoreReview. ListRestoreReviews is the queue.
//
// The friend code must pass its checksum for at least one candidate's game first: a typo is the player's to fix
// (check_code, like a single candidate), not a mod's. And there are at most maxOpenReviewsPerName open reviews per
// name, so someone submitting many valid-looking friend codes under one name can't flood the queue; beyond that the
// attempt is recorded the old way (rejected rows, reason ambiguous_review_limit) and still answers needs_admin.
//
// No 24-hour window at resolve time: the review was filed inside it, and mods may take longer. The rules that matter
// are re-checked at resolve time instead: the candidate still exists on the same console, has no match_results, and
// neither it nor its console has been restored since.

const maxOpenReviewsPerName = 3

const (
	// Digits only on both sides: the stored friend_code is exactly what was typed (see the column comment).
	queryFindOpenReview = `SELECT review_ref, new_profile_id FROM ffc_restore_requests
WHERE status = 'pending_review' AND ingame_name = $1 AND regexp_replace(friend_code, '[^0-9]', '', 'g') = $2
ORDER BY review_ref, id`

	queryCountOpenReviewsForName = `SELECT count(DISTINCT review_ref) FROM ffc_restore_requests
WHERE status = 'pending_review' AND ingame_name = $1`

	queryInsertReviewRow = `INSERT INTO ffc_restore_requests (old_profile_id, new_profile_id, new_user_id, status, reason, ip, ingame_name, friend_code, review_ref)
VALUES (0, $1, $2, 'pending_review', 'ambiguous_profile', $3, $4, $5, $6) RETURNING id`

	querySetReviewRef = `UPDATE ffc_restore_requests SET review_ref = $1 WHERE id = $1`

	queryLockReview = `SELECT id, new_profile_id, new_user_id, status, friend_code FROM ffc_restore_requests
WHERE review_ref = $1 ORDER BY id FOR UPDATE`

	queryLockReviewCandidate = `SELECT profile_id, user_id, gsbrcd, created_at FROM users WHERE profile_id = $1 AND user_id = $2 FOR UPDATE`

	queryProfileHasPlayed = `SELECT EXISTS(SELECT 1 FROM match_results WHERE pid_a = $1 OR pid_b = $1)`

	queryReviewChosen = `UPDATE ffc_restore_requests SET status = 'success', reason = '', old_profile_id = $2, reviewed_at = CURRENT_TIMESTAMP
WHERE id = $1`

	queryCloseReview = `UPDATE ffc_restore_requests SET status = 'review_closed', reason = $2, reviewed_at = CURRENT_TIMESTAMP
WHERE review_ref = $1 AND status = 'pending_review'`

	queryReviewExists = `SELECT EXISTS(SELECT 1 FROM ffc_restore_requests WHERE review_ref = $1)`

	// The candidate's profile creation time helps a mod match "when did you first connect here?"; NULL = there is no
	// profile at that ID on that console any more (restored elsewhere, or deleted).
	//
	// Batch 13 (the bot's /restore-reviews): also what else helps a mod tell the candidates apart, all keyed by the
	// throwaway profile id and never an IP: its current in-game name (NULL with the profile gone), the first and last
	// server day it has playtime on (ffc_playtime_daily, so only while the ffcplay tracker runs; NULL = none recorded),
	// whether it has match_results (a candidate that has can't be picked: ResolveRestoreReview refuses it as
	// candidate_has_played) and how many connected battle sessions ffc_battles holds for it.
	queryListRestoreReviews = `SELECT r.review_ref, r.id, r.new_profile_id, r.ingame_name, r.friend_code, r.created_at, u.created_at,
	u.last_ingamesn,
	(SELECT min(p.day) FROM ffc_playtime_daily p WHERE p.profile_id = r.new_profile_id),
	(SELECT max(p.day) FROM ffc_playtime_daily p WHERE p.profile_id = r.new_profile_id),
	EXISTS(SELECT 1 FROM match_results m WHERE m.pid_a = r.new_profile_id OR m.pid_b = r.new_profile_id),
	(SELECT count(*) FROM ffc_battles b WHERE b.connected AND (b.host_pid = r.new_profile_id OR b.guest_pid = r.new_profile_id))
FROM ffc_restore_requests r LEFT JOIN users u ON u.profile_id = r.new_profile_id AND u.user_id = r.new_user_id
WHERE r.status = 'pending_review' AND r.review_ref IN (
	SELECT review_ref FROM ffc_restore_requests WHERE status = 'pending_review' GROUP BY review_ref ORDER BY review_ref DESC LIMIT $1)
ORDER BY r.review_ref DESC, r.id`

	// The review's 'success' row (ResolveRestoreReview's chosen row; at most one per review, kept - marked undone -
	// after an undo); the review's existence is checked separately so "never resolved" and "no such review" differ.
	queryReviewSuccessRow = `SELECT id FROM ffc_restore_requests WHERE review_ref = $1 AND status = 'success' ORDER BY id DESC LIMIT 1`
)

var (
	ErrRestoreReviewNotFound     = errors.New("restore review not found")
	ErrRestoreReviewClosed       = errors.New("restore review is no longer pending")
	ErrRestoreReviewNotCandidate = errors.New("profile is not a candidate of this restore review")
	ErrRestoreReviewNotResolved  = errors.New("restore review was not resolved with a restore")
)

// friendCodeDigits keeps only the digits of a typed friend code (the same normalisation as queryFindOpenReview).
func friendCodeDigits(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b = append(b, s[i])
		}
	}
	return string(b)
}

// recordAmbiguous handles SelfServiceRestore's "more than one candidate" case (see the file comment) and commits tx.
// candidates are still locked by the caller's SELECT ... FOR UPDATE, so two identical attempts at once queue up there
// and the second one finds the review the first one opened.
func (c *Connection) recordAmbiguous(ctx context.Context, tx pgx.Tx, candidates []User, name, friendCode, ip string) (SelfServiceRestoreResult, error) {
	storedName, storedFC := truncateStoredText(name), truncateStoredText(friendCode)

	// rows writes one row per candidate the pre-review way (rejected, old_profile_id 0) and commits.
	rows := func(reason string) (SelfServiceRestoreResult, error) {
		var firstID int64
		for _, cand := range candidates {
			var id int64
			if err := tx.QueryRow(ctx, queryInsertRestoreRequest, 0, cand.ProfileId, cand.UserId, "rejected", reason, ip,
				storedName, storedFC).Scan(&id); err != nil {
				return SelfServiceRestoreResult{}, err
			}
			if firstID == 0 || id < firstID {
				firstID = id
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		return SelfServiceRestoreResult{Reason: reason, RequestID: firstID, Candidates: len(candidates)}, nil
	}

	validForOne := false
	for _, cand := range candidates {
		if len(cand.GsbrCode) >= 4 {
			if _, ok := common.FriendCodePID(friendCode, cand.GsbrCode[:4]); ok {
				validForOne = true
				break
			}
		}
	}
	if !validForOne {
		return rows("invalid_friend_code")
	}

	// An open review for the same name and friend code: join it.
	var ref int64
	inReview := map[uint32]bool{}
	existing, err := tx.Query(ctx, queryFindOpenReview, storedName, friendCodeDigits(storedFC))
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	for existing.Next() {
		var r, pid int64
		if err := existing.Scan(&r, &pid); err != nil {
			existing.Close()
			return SelfServiceRestoreResult{}, err
		}
		if ref == 0 {
			ref = r
		}
		if r == ref {
			inReview[uint32(pid)] = true
		}
	}
	existing.Close()
	if err := existing.Err(); err != nil {
		return SelfServiceRestoreResult{}, err
	}

	newReview := ref == 0
	if newReview {
		var open int
		if err := tx.QueryRow(ctx, queryCountOpenReviewsForName, storedName).Scan(&open); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		if open >= maxOpenReviewsPerName {
			return rows("ambiguous_review_limit")
		}
	}

	for _, cand := range candidates {
		if inReview[cand.ProfileId] {
			continue
		}
		var id int64
		if err := tx.QueryRow(ctx, queryInsertReviewRow, cand.ProfileId, cand.UserId, ip, storedName, storedFC, ref).Scan(&id); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		if ref == 0 {
			// The first row of a new review: its own id is the review's ref (and the player's R-code).
			ref = id
			if _, err := tx.Exec(ctx, querySetReviewRef, ref); err != nil {
				return SelfServiceRestoreResult{}, err
			}
		}
		inReview[cand.ProfileId] = true
	}
	if err := tx.Commit(ctx); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	return SelfServiceRestoreResult{Reason: "ambiguous_profile", RequestID: ref, Candidates: len(inReview), PendingReview: true, NewReview: newReview}, nil
}

// ResolveRestoreReview restores the review's friend code onto throwawayPID, one of its candidates, as picked by a mod.
// Routine refusals come back as a Reason (nothing written, the review stays pending so the mod can pick another or
// dismiss it): candidate_gone, candidate_has_played, candidate_already_restored, and every applyRestore reason.
// On success the chosen row becomes the review's 'success' row (RequestID is its id: the one UndoRestore takes) and
// every other candidate row is closed as review_not_chosen.
func (c *Connection) ResolveRestoreReview(ref int64, throwawayPID uint32) (SelfServiceRestoreResult, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed

	// Request rows first, then the users row: the same lock order as UndoRestore.
	rows, err := tx.Query(ctx, queryLockReview, ref)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	var (
		found, pending bool
		chosenID       int64
		chosenUserID   uint64
		friendCode     string
	)
	for rows.Next() {
		var id, pid, uid int64
		var status, fc string
		if err := rows.Scan(&id, &pid, &uid, &status, &fc); err != nil {
			rows.Close()
			return SelfServiceRestoreResult{}, err
		}
		found = true
		if status != "pending_review" {
			continue
		}
		pending = true
		if uint32(pid) == throwawayPID {
			chosenID, chosenUserID, friendCode = id, uint64(uid), fc
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	switch {
	case !found:
		return SelfServiceRestoreResult{}, ErrRestoreReviewNotFound
	case !pending:
		return SelfServiceRestoreResult{}, ErrRestoreReviewClosed
	case chosenID == 0:
		return SelfServiceRestoreResult{}, ErrRestoreReviewNotCandidate
	}

	refuse := func(reason string) (SelfServiceRestoreResult, error) {
		return SelfServiceRestoreResult{NewProfileID: throwawayPID, Reason: reason, RequestID: ref}, nil
	}

	var cand User
	if err := tx.QueryRow(ctx, queryLockReviewCandidate, throwawayPID, chosenUserID).Scan(&cand.ProfileId, &cand.UserId, &cand.GsbrCode, &cand.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse("candidate_gone")
		}
		return SelfServiceRestoreResult{}, err
	}
	var played, alreadyRestored bool
	if err := tx.QueryRow(ctx, queryProfileHasPlayed, throwawayPID).Scan(&played); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if played {
		return refuse("candidate_has_played")
	}
	if err := tx.QueryRow(ctx, queryAlreadyRestored, throwawayPID, cand.UserId).Scan(&alreadyRestored); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if alreadyRestored {
		return refuse("candidate_already_restored")
	}

	pid, reason, err := applyRestore(ctx, tx, cand, friendCode)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if reason != "" {
		return refuse(reason) // incl. restore_conflict: tx is aborted, the deferred Rollback undoes everything
	}

	if _, err := tx.Exec(ctx, queryReviewChosen, chosenID, pid); err != nil {
		if isUniqueViolation(err) {
			return refuse(reasonRestoreConflict)
		}
		return SelfServiceRestoreResult{}, err
	}
	if _, err := tx.Exec(ctx, queryCloseReview, ref, "review_not_chosen"); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	return SelfServiceRestoreResult{Success: true, OldProfileID: pid, NewProfileID: throwawayPID, GsbrCode: cand.GsbrCode, RequestID: chosenID}, nil
}

// DismissRestoreReview closes a pending review without restoring anything (reason review_dismissed); it returns how
// many candidate rows it closed.
func (c *Connection) DismissRestoreReview(ref int64) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, queryCloseReview, ref, "review_dismissed")
	if err != nil {
		return 0, err
	}
	if n := tag.RowsAffected(); n > 0 {
		return n, nil
	}
	var exists bool
	if err := c.pool.QueryRow(ctx, queryReviewExists, ref).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrRestoreReviewNotFound
	}
	return 0, ErrRestoreReviewClosed
}

// RestoreReview is one pending review: what the player typed and the candidate profiles (server-side only - the
// player only ever sees the R-code).
type RestoreReview struct {
	Ref        int64
	InGameName string
	FriendCode string
	CreatedAt  time.Time
	Candidates []RestoreReviewCandidate
}

type RestoreReviewCandidate struct {
	RequestID          int64
	ThrowawayProfileID uint32
	ProfileCreatedAt   *time.Time // nil: no profile at that ID on that console any more
	// Batch 13 (see queryListRestoreReviews): never an IP.
	InGameName     *string    // the profile's current in-game name; nil with the profile gone
	FirstSeenDay   *time.Time // first / last server day with recorded playtime (ffc_playtime_daily); nil = none
	LastSeenDay    *time.Time
	HasPlayed      bool  // has match_results: ResolveRestoreReview would refuse it (candidate_has_played)
	BattleSessions int64 // connected battle sessions in ffc_battles
}

// ListRestoreReviews returns up to limit pending reviews, newest first.
func (c *Connection) ListRestoreReviews(limit int) ([]RestoreReview, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, queryListRestoreReviews, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RestoreReview
	for rows.Next() {
		var ref, id, pid int64
		var name, fc string
		var createdAt time.Time
		var profileCreatedAt *time.Time
		var c RestoreReviewCandidate
		if err := rows.Scan(&ref, &id, &pid, &name, &fc, &createdAt, &profileCreatedAt,
			&c.InGameName, &c.FirstSeenDay, &c.LastSeenDay, &c.HasPlayed, &c.BattleSessions); err != nil {
			return nil, err
		}
		c.RequestID, c.ThrowawayProfileID, c.ProfileCreatedAt = id, uint32(pid), profileCreatedAt
		if len(out) == 0 || out[len(out)-1].Ref != ref {
			out = append(out, RestoreReview{Ref: ref, InGameName: name, FriendCode: fc, CreatedAt: createdAt})
		}
		r := &out[len(out)-1]
		r.Candidates = append(r.Candidates, c)
	}
	return out, rows.Err()
}

// ReviewRestoreRequestID (batch 13) returns the id of the 'success' row a resolved review left: the row UndoRestore
// takes, so the bot can undo a review's restore by its R-code with exactly the admin undo (and no other restore).
// ErrRestoreReviewNotFound: no such review; ErrRestoreReviewNotResolved: it is still pending or was dismissed.
func (c *Connection) ReviewRestoreRequestID(ref int64) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var id int64
	err := c.pool.QueryRow(ctx, queryReviewSuccessRow, ref).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	var exists bool
	if err := c.pool.QueryRow(ctx, queryReviewExists, ref).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrRestoreReviewNotFound
	}
	return 0, ErrRestoreReviewNotResolved
}

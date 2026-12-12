package database

import (
	"context"
	"errors"
	"time"

	"wwfc/common"

	"github.com/jackc/pgconn"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v4"
)

// FFC self-service friend-code restore (audit 2026-11-30, public follow-up to the admin-only
// /api/ffc/admin/restore_fc in restore_fc.go via api/ffc_restore_fc.go). A failed first login on a save that was
// online on another server makes this server create a fresh throwaway profile for it (database/login.go); the
// player can self-service-restore their old friend code back onto that throwaway profile without an admin, as
// long as it's clearly the right one: freshly made, unused, and named what they say it's named.
//
// Every attempt - successful, rejected against a single candidate, or ambiguous against more than one - that got
// far enough to identify at least one candidate profile is recorded here (only a flat "no profile matches at
// all" has nothing to key a row on): it enforces "one restore per profile" (a second attempt against an
// already-restored profile is rejected, not quietly re-applied - backed by a partial unique index, not just an
// application-level check) and gives an admin something to look at and undo (optionally with force, see
// UndoRestore) if a restore turns out to be wrong, or to investigate by hand if an ambiguous name collision kept
// blocking a legitimate player (second independent review).
//
// SelfServiceRestore (audit follow-up) does the whole thing - finding the candidate, the one-restore check, the
// friend-code checksum, the reserved-range/in-use checks, the profile_id update and the request-row insert - in
// one transaction with the candidate row locked (SELECT ... FOR UPDATE) from the moment it's found. Earlier code
// split this into several separate, non-atomic calls, which left a window for two concurrent requests to both
// pass the "no match_results yet" / "not already restored" checks against the same profile before either had
// written anything back.

const ffcRestoreRequestsTable = `
CREATE TABLE IF NOT EXISTS public.ffc_restore_requests (
	id bigserial PRIMARY KEY,
	old_profile_id bigint NOT NULL,
	new_profile_id bigint NOT NULL,
	status character varying NOT NULL,
	reason character varying NOT NULL DEFAULT '',
	ip character varying NOT NULL DEFAULT '',
	created_at timestamp without time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
	undone boolean NOT NULL DEFAULT false,
	undone_at timestamp without time zone
);
CREATE INDEX IF NOT EXISTS ffc_restore_requests_new_pid_idx ON public.ffc_restore_requests (new_profile_id);
-- Enforced at the database level, not just by the HasSuccessfulRestore check in the same transaction: a profile
-- can have at most one successful, not-undone restore on record.
CREATE UNIQUE INDEX IF NOT EXISTS ffc_restore_requests_success_idx ON public.ffc_restore_requests (new_profile_id)
	WHERE status = 'success' AND NOT undone;
-- One restore per console (NAS user_id), not just per profile: the same console can have several throwaway
-- profiles (one per failed-login save), and without this it could restore every one of them.
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS new_user_id bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX IF NOT EXISTS ffc_restore_requests_user_success_idx ON public.ffc_restore_requests (new_user_id)
	WHERE status = 'success' AND NOT undone;
-- Second review of 88fdb96: so the admin list (api/ffc_restore_fc.go) can show who an attempt was actually for,
-- without a live join against users - which, after a successful restore, no longer has a row at new_profile_id
-- to join against at all, and after an undo is back there, but may have moved again since. Recorded once, at
-- request time: ingame_name is the name the attempt searched for; friend_code is exactly what was submitted
-- (not a recomputed canonical one), so an admin can see what a rejected attempt actually tried, valid or not.
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS ingame_name character varying NOT NULL DEFAULT '';
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS friend_code character varying NOT NULL DEFAULT '';
-- Second independent review, forced-undo follow-up: true when this row's undo (see UndoRestore) was forced past
-- the ErrRestoreHasActivity refusal. A forced undo deliberately leaves the match/sake rows it found attached to
-- old_profile_id rather than moving them anywhere - profileHasOtherTableData will keep finding them, which (a)
-- permanently blocks any future self-service restore targeting old_profile_id (SelfServiceRestore's own
-- "friend_code_has_leftover_data" rejection, S1) and (b) means that friend code can only be reassigned again by
-- an admin going through the unchecked admin path (ffcRestoreUpdatePID/UpdateProfileID), never self-service.
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS forced boolean NOT NULL DEFAULT false;
-- Batch 12 (audit item A): an ambiguous attempt is kept for mod review (status 'pending_review', one row per
-- candidate, all sharing review_ref = the lowest row id = the player's R-code) instead of being a dead end. A mod
-- picks the candidate (ResolveRestoreReview: that row becomes the 'success' row, the others 'review_closed') or
-- dismisses it (all 'review_closed'); reviewed_at is when. Rows from before this have review_ref 0.
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS review_ref bigint NOT NULL DEFAULT 0;
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS reviewed_at timestamp without time zone;
CREATE INDEX IF NOT EXISTS ffc_restore_requests_review_idx ON public.ffc_restore_requests (review_ref)
	WHERE status = 'pending_review';`

const (
	// FOR UPDATE: the candidate row (if exactly one matches) is locked from this point until the transaction
	// commits or rolls back, so a second concurrent attempt against the same profile blocks here rather than
	// reading a still-"restorable" snapshot of it. The match_results and already-restored checks are therefore
	// always checked fresh, inside the lock - there's no earlier, unlocked read of either to go stale.
	//
	// The already-restored exclusion is keyed by old_profile_id, not new_profile_id: a successful restore changes
	// this very row's own profile_id to the decoded old ID, so a second query (concurrent, or simply later) for
	// the same name would otherwise still find this row - now a real, already-restored profile, not a throwaway -
	// under its new identity, with nothing keyed by that new identity to exclude it. old_profile_id is what a
	// restore recorded as this row's profile_id becomes, so it's the key that survives the rename.
	//
	// The per-console exclusion is separate: the same console (NAS user_id) can have several throwaway profiles
	// (one per failed login), each a candidate in its own right, so this excludes by user_id directly rather than
	// relying on the per-profile exclusion above to ever apply to a different profile of the same console.
	queryFindAndLockRestorableProfile = `SELECT profile_id, user_id, gsbrcd, created_at FROM users
WHERE last_ingamesn = $1 AND created_at >= $2
AND NOT EXISTS (SELECT 1 FROM match_results WHERE pid_a = users.profile_id OR pid_b = users.profile_id)
AND NOT EXISTS (SELECT 1 FROM ffc_restore_requests WHERE old_profile_id = users.profile_id AND status = 'success' AND NOT undone)
AND NOT EXISTS (SELECT 1 FROM ffc_restore_requests WHERE new_user_id = users.user_id AND status = 'success' AND NOT undone)
ORDER BY profile_id FOR UPDATE`

	queryAlreadyRestored = `SELECT EXISTS(SELECT 1 FROM ffc_restore_requests WHERE status = 'success' AND NOT undone
AND (old_profile_id = $1 OR new_user_id = $2))`

	queryInsertRestoreRequest = `INSERT INTO ffc_restore_requests (old_profile_id, new_profile_id, new_user_id, status, reason, ip, ingame_name, friend_code)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`

	// UpdateUserProfileID (database/user.go) is keyed by (user_id, gsbrcd) only - fine for the admin restore path,
	// where the caller already fetched a specific row by profile_id first, but not safe here: a console can have
	// several throwaway profiles sharing one (user_id, gsbrcd) (R4's per-console cap exists because of exactly
	// this), and an UPDATE with no profile_id in its WHERE would match every one of them, assigning the same new
	// profile_id to each - which Postgres itself refuses as a uniqueness violation within that single statement,
	// rather than quietly renaming the wrong row. Found while adding the 23505 handling below: without this, an
	// UPDATE affecting more than one row surfaces as a unique violation at the UPDATE itself, not at the request
	// row insert, for a console with more than one throwaway profile - a case this feature is specifically
	// expected to handle. Pinning to the exact locked row's own profile_id removes the ambiguity entirely.
	queryUpdateRestoredProfileID = `UPDATE users SET profile_id = $3 WHERE user_id = $1 AND gsbrcd = $2 AND profile_id = $4`

	// Second review of 88fdb96: a profile can be deleted from users (ClearProfile) while leaving orphan rows
	// behind in tables that aren't foreign-keyed to it - match stats, leaderboard names, player links, Team
	// Plaza/SAKE records and ratings, gamestats, Mario Kart Wii SAKE. ProfileExists alone (users only) would let
	// a restore target land on such a leftover ID and inherit a dead profile's old data. Checked both before a
	// restore (SelfServiceRestore) and, since S1 guarantees zero rows here at restore time, as the "has this ID
	// been used since" signal undoing one needs (UndoRestore) - no per-table timestamp comparison needed, mere
	// existence is enough once that guarantee holds.
	queryProfileHasOtherTableData = `SELECT
	EXISTS(SELECT 1 FROM match_results WHERE pid_a = $1 OR pid_b = $1) OR
	EXISTS(SELECT 1 FROM ffc_lb_names WHERE profile_id = $1) OR
	EXISTS(SELECT 1 FROM ffc_player_links WHERE alias_pid = $1 OR canonical_pid = $1) OR
	EXISTS(SELECT 1 FROM sake_records WHERE owner_id = $1) OR
	EXISTS(SELECT 1 FROM sake_ratings WHERE rater_profile_id = $1) OR
	EXISTS(SELECT 1 FROM gamestats_public_data WHERE profile_id = $1) OR
	EXISTS(SELECT 1 FROM mario_kart_wii_sake WHERE pid = $1) OR
	EXISTS(SELECT 1 FROM ffc_discord_links WHERE profile_id = $1) OR
	EXISTS(SELECT 1 FROM ffc_battles WHERE host_pid = $1 OR guest_pid = $1) OR
	EXISTS(SELECT 1 FROM ffc_playtime_daily WHERE profile_id = $1)`

	// A Discord link (ffc_play.go) follows its profile through a restore and an undo, in the same transaction.
	// Moving FROM $2 TO $1; the target never has a link of its own (queryProfileHasOtherTableData above).
	// Batch 14: the "verified owner" mark doesn't move with it (the proof was for the profile it came from).
	queryMoveDiscordLink = `UPDATE ffc_discord_links SET profile_id = $1, verified_at = NULL WHERE profile_id = $2`
)

// txQuerier is satisfied by both pgx.Tx and *pgxpool.Pool, so profileHasOtherTableData can run either inside an
// existing transaction (SelfServiceRestore, UndoRestore) or standalone.
type txQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func profileHasOtherTableData(ctx context.Context, q txQuerier, pid uint32) (bool, error) {
	var has bool
	err := q.QueryRow(ctx, queryProfileHasOtherTableData, pid).Scan(&has)
	return has, err
}

var (
	ErrNoRestorableProfile        = errors.New("no profile matches that name within the last 24 hours")
	ErrAmbiguousRestorableProfile = errors.New("more than one profile matches that name within the last 24 hours")
	ErrAlreadyRestored            = errors.New("this profile already had a friend code restored")
	ErrInvalidFriendCode          = errors.New("friend code checksum did not match")
	ErrRestoreRequestNotFound     = errors.New("restore request not found")
	ErrRestoreAlreadyUndone       = errors.New("restore request was already undone")
	// ErrRestoreHasActivity: second review of 88fdb96. S1 (profileHasOtherTableData) already guarantees these
	// tables have zero rows for a profile at the moment its restore commits, so any row found later under the
	// restored ID can only have been created since - a match played, a SAKE record, etc. - under the player's
	// now-restored real identity. Moving that profile back to its throwaway ID would orphan that activity (or
	// hand it to whoever ends up with the throwaway ID next), so UndoRestore refuses rather than doing it anyway.
	ErrRestoreHasActivity = errors.New("activity exists under the restored profile since the restore")
)

// RestoreRequest is one row of ffc_restore_requests.
type RestoreRequest struct {
	ID           int64
	OldProfileID uint32
	NewProfileID uint32
	Status       string
	Reason       string
	CreatedAt    time.Time
	Undone       bool
	InGameName   string
	FriendCode   string
	Forced       bool
	ReviewRef    int64 // batch 12: the mod review this row belongs to (its R-code), 0 = none
}

// SelfServiceRestoreResult is the outcome of one SelfServiceRestore call. Success is false for every routine
// rejection (no/ambiguous candidate, already restored, bad or reserved/in-use friend code) - those are expected
// outcomes, not Go errors. Reason is a stable, caller-defined-vocabulary string meant for the server-side request
// log, never for the player (api/ffc_restore_fc.go returns one generic error to the client either way).
//
// RequestID is the ffc_restore_requests row written for this attempt (0 when none was: "no_matching_profile"
// writes nothing, see the package comment). For ambiguous_profile, which writes one row per candidate, it is the
// lowest of those ids. The API shows it to the player as a reference code (R-<id>) on the rejections that need
// an admin, so the admin can find the row - and its reason - in the admin list without asking the player more.
//
// PendingReview (batch 12, audit item A): the ambiguous attempt was kept as a pending mod review (restore_reviews.go)
// and RequestID is that review's ref - the same ref for every retry with the same name and friend code.
// NewReview is false when the attempt joined a review that was already open.
type SelfServiceRestoreResult struct {
	Success       bool
	OldProfileID  uint32
	NewProfileID  uint32
	GsbrCode      string
	Reason        string
	RequestID     int64
	Candidates    int // ambiguous_profile: how many fresh profiles matched the name (stats; no names)
	PendingReview bool
	NewReview     bool
}

func (c *Connection) CreateRestoreRequestsTable() error {
	ctx, cancel := c.migrateCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, ffcRestoreRequestsTable)
	return err
}

// storedTextMaxLen caps the ingame_name/friend_code text stored in an ambiguous_profile audit row (second
// independent review, cap-stored-text follow-up): an attacker who can't produce a valid friend code still
// reaches that insert for every same-named candidate just by submitting the request, so this bounds how much
// text each row can hold rather than how many rows there can be.
const storedTextMaxLen = 64

// truncateStoredText cuts s to at most storedTextMaxLen runes, never splitting a multi-byte rune.
func truncateStoredText(s string) string {
	r := []rune(s)
	if len(r) <= storedTextMaxLen {
		return s
	}
	return string(r[:storedTextMaxLen])
}

// SelfServiceRestore performs one self-service restore attempt atomically: see the package comment above.
// friendCode is checked against the candidate profile's own game code, exactly like the admin path
// (ffcRestoreUpdatePID / UpdateProfileID) - this just does it inside the same transaction as everything else.
func (c *Connection) SelfServiceRestore(name string, since time.Time, friendCode string, ip string) (SelfServiceRestoreResult, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed; the error path already returns its own err

	rows, err := tx.Query(ctx, queryFindAndLockRestorableProfile, name, since)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	var candidates []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ProfileId, &u.UserId, &u.GsbrCode, &u.CreatedAt); err != nil {
			rows.Close()
			return SelfServiceRestoreResult{}, err
		}
		candidates = append(candidates, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SelfServiceRestoreResult{}, err
	}

	if len(candidates) == 0 {
		return SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
	}
	if len(candidates) > 1 {
		// Second independent review: a second profile created under the same in-game name within the window is a
		// cheap way to force every genuine restore attempt for that name into this same branch, so it is recorded
		// distinctly rather than just vanishing: one row per candidate, all still locked from the SELECT above.
		// old_profile_id is 0 (as every other row before a single candidate is picked) since there isn't one target
		// yet; new_profile_id is each candidate in turn. Batch 12 (audit item A): those rows are now a pending mod
		// review rather than a plain rejection - see recordAmbiguous.
		return c.recordAmbiguous(ctx, tx, candidates, name, friendCode, ip)
	}

	candidate := candidates[0]
	newPID := candidate.ProfileId

	// A concurrent attempt that blocked on the row lock above got the row back from Postgres' READ COMMITTED
	// recheck, which re-tests the locked row's new version but evaluates the NOT EXISTS sub-selects with the
	// statement's OLD snapshot - so a row a concurrent winner has just restored can come back as a "candidate"
	// under its restored id. This statement takes a fresh snapshot (the winner has committed by the time the lock
	// was granted) and turns that case into the same answer as arriving a moment later: no_matching_profile.
	var alreadyRestored bool
	if err := tx.QueryRow(ctx, queryAlreadyRestored, newPID, candidate.UserId).Scan(&alreadyRestored); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if alreadyRestored {
		return SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
	}

	// reject records a rejection (now that a candidate profile is identified, there's something to key the audit
	// row on) and commits - nothing else was written, but committing releases the row lock promptly rather than
	// holding it until the deferred Rollback runs.
	reject := func(reason string) (SelfServiceRestoreResult, error) {
		var id int64
		if err := tx.QueryRow(ctx, queryInsertRestoreRequest, 0, newPID, candidate.UserId, "rejected", reason, ip, name, friendCode).Scan(&id); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		return SelfServiceRestoreResult{NewProfileID: newPID, GsbrCode: candidate.GsbrCode, Reason: reason, RequestID: id}, nil
	}

	pid, reason, err := applyRestore(ctx, tx, candidate, friendCode)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if reason == reasonRestoreConflict {
		return c.rejectRestoreConflict(tx, newPID, candidate, ip, name, friendCode)
	}
	if reason != "" {
		return reject(reason)
	}

	if _, err := tx.Exec(ctx, queryInsertRestoreRequest, pid, newPID, candidate.UserId, "success", "", ip, name, friendCode); err != nil {
		if isUniqueViolation(err) {
			return c.rejectRestoreConflict(tx, newPID, candidate, ip, name, friendCode)
		}
		return SelfServiceRestoreResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return SelfServiceRestoreResult{}, err
	}

	return SelfServiceRestoreResult{Success: true, OldProfileID: pid, NewProfileID: newPID, GsbrCode: candidate.GsbrCode}, nil
}

// reasonRestoreConflict: applyRestore hit a unique violation on the profile UPDATE, which leaves tx aborted.
const reasonRestoreConflict = "restore_conflict"

// applyRestore runs the per-candidate checks (friend-code checksum, reserved range, in use, leftover data) and, if
// they all pass, moves candidate (a users row the caller has locked) to the friend code's profile ID and its Discord
// link with it, inside tx. Shared by SelfServiceRestore (one candidate) and ResolveRestoreReview (the candidate a
// mod picked), so both paths apply exactly the same rules. A non-empty reason is a routine rejection: nothing was
// written, and tx is still usable - except reasonRestoreConflict, after which tx is aborted.
//
// A profile that already had a successful restore never reaches here at all - both callers exclude it by
// old_profile_id first (the candidate query, or queryAlreadyRestored), which is this row's own profile_id once that
// restore happened. See queryFindAndLockRestorableProfile for why new_profile_id can't be used for that exclusion.
func applyRestore(ctx context.Context, tx pgx.Tx, candidate User, friendCode string) (pid uint32, reason string, err error) {
	if len(candidate.GsbrCode) < 4 {
		return 0, "invalid_profile", nil
	}

	pid, ok := common.FriendCodePID(friendCode, candidate.GsbrCode[:4])
	if !ok {
		return 0, "invalid_friend_code", nil
	}
	if IsReservedProfileID(pid) {
		return pid, "friend_code_in_reserved_range", nil
	}

	var inUse bool
	if err := tx.QueryRow(ctx, queryProfileExists, pid).Scan(&inUse); err != nil {
		return pid, "", err
	}
	if inUse {
		return pid, "friend_code_in_use", nil
	}

	if hasOrphanData, err := profileHasOtherTableData(ctx, tx, pid); err != nil {
		return pid, "", err
	} else if hasOrphanData {
		return pid, "friend_code_has_leftover_data", nil
	}

	if _, err := tx.Exec(ctx, queryUpdateRestoredProfileID, candidate.UserId, candidate.GsbrCode, pid, candidate.ProfileId); err != nil {
		if isUniqueViolation(err) {
			return pid, reasonRestoreConflict, nil
		}
		return pid, "", err
	}
	if _, err := tx.Exec(ctx, queryMoveDiscordLink, pid, candidate.ProfileId); err != nil {
		return pid, "", err
	}
	return pid, "", nil
}

// isUniqueViolation reports whether err is a Postgres unique-key violation (SQLSTATE 23505) - a race that
// slipped past FOR UPDATE and the earlier checks, e.g. two throwaway profiles of the same console restored
// concurrently: each locks a different users row, so neither blocks the other, and both can pass the
// per-console "not already restored" check in the candidate query before either has committed.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgerrcode.UniqueViolation
}

// rejectRestoreConflict handles a unique violation surfacing from the profile UPDATE or the final request-row
// INSERT. The statement that hit it leaves tx aborted (any further statement on it would just fail with "current
// transaction is aborted"), so the rejection is recorded as its own statement on a fresh connection from the
// pool, after explicitly rolling tx back - not as another statement on the now-dead transaction.
func (c *Connection) rejectRestoreConflict(tx pgx.Tx, newPID uint32, candidate User, ip, name, friendCode string) (SelfServiceRestoreResult, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	_ = tx.Rollback(ctx)
	const reason = reasonRestoreConflict
	var id int64
	if err := c.pool.QueryRow(ctx, queryInsertRestoreRequest, 0, newPID, candidate.UserId, "rejected", reason, ip, name, friendCode).Scan(&id); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	return SelfServiceRestoreResult{NewProfileID: newPID, GsbrCode: candidate.GsbrCode, Reason: reason, RequestID: id}, nil
}

const (
	queryLockRestoreRequest = `SELECT old_profile_id, new_profile_id, status, undone FROM ffc_restore_requests WHERE id = $1 FOR UPDATE`

	// No reserved-range check here, unlike UpdateUserProfileID's normal caller (UpdateProfileID): moving a profile
	// back to new_profile_id, which is always in this server's own reserved auto-assigned range, is exactly what
	// an undo is for. UpdateProfileID would refuse that unconditionally, which is why the previous version of
	// this function - which called it - could never actually undo anything.
	queryLockUserByProfileID = `SELECT user_id, gsbrcd FROM users WHERE profile_id = $1 FOR UPDATE`

	// forced is recorded here too (second independent review), not just passed in by the caller, so the admin
	// list reflects exactly what happened to each row even if nobody remembers which undo calls used force.
	queryMarkRestoreUndone = `UPDATE ffc_restore_requests SET undone = true, undone_at = CURRENT_TIMESTAMP, forced = $2 WHERE id = $1 AND NOT undone`

	queryListRestoreRequests = `SELECT id, old_profile_id, new_profile_id, status, reason, created_at, undone, ingame_name, friend_code, forced, review_ref
FROM ffc_restore_requests ORDER BY id DESC LIMIT $1`
)

// UndoRestore reverses a successful restore: the profile currently at old_profile_id (where SelfServiceRestore
// left it) moves back to new_profile_id - its original, server-assigned throwaway ID - and the request is marked
// undone. All in one transaction, with both the request row and the profile row locked, so a concurrent undo (or
// another restore racing against this one) can't interleave with it.
//
// force (second independent review): bypasses the ErrRestoreHasActivity refusal below - the admin has seen that
// error, decided to move the profile back anyway, and is accepting that the match/sake rows it found stay
// attached to old_profile_id's new owner (whoever ends up with that ID next) rather than following the player
// back to new_profile_id. It overrides nothing else here: a not-found, already-undone, or in-use target ID still
// refuses the undo regardless of force.
func (c *Connection) UndoRestore(id int64, force bool) (oldPID, newPID uint32, err error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var status string
	var oldPIDi, newPIDi int64
	var undone bool
	if err = tx.QueryRow(ctx, queryLockRestoreRequest, id).Scan(&oldPIDi, &newPIDi, &status, &undone); err != nil {
		return 0, 0, ErrRestoreRequestNotFound
	}
	oldPID, newPID = uint32(oldPIDi), uint32(newPIDi)

	if status != "success" {
		return oldPID, newPID, errors.New("restore request was not a success")
	}
	if undone {
		return oldPID, newPID, ErrRestoreAlreadyUndone
	}

	if !force {
		if hasActivity, err := profileHasOtherTableData(ctx, tx, oldPID); err != nil {
			return oldPID, newPID, err
		} else if hasActivity {
			return oldPID, newPID, ErrRestoreHasActivity
		}
	}

	var userID uint64
	var gsbrcd string
	if err = tx.QueryRow(ctx, queryLockUserByProfileID, oldPID).Scan(&userID, &gsbrcd); err != nil {
		return oldPID, newPID, errors.New("the restored profile no longer exists")
	}

	var inUse bool
	if err = tx.QueryRow(ctx, queryProfileExists, newPID).Scan(&inUse); err != nil {
		return oldPID, newPID, err
	}
	if inUse {
		return oldPID, newPID, ErrProfileIDInUse
	}

	if _, err = tx.Exec(ctx, queryUpdateRestoredProfileID, userID, gsbrcd, newPID, oldPID); err != nil {
		if isUniqueViolation(err) {
			return oldPID, newPID, ErrProfileIDInUse
		}
		return oldPID, newPID, err
	}
	if _, err = tx.Exec(ctx, queryMoveDiscordLink, newPID, oldPID); err != nil {
		return oldPID, newPID, err
	}

	tag, err := tx.Exec(ctx, queryMarkRestoreUndone, id, force)
	if err != nil {
		return oldPID, newPID, err
	}
	if tag.RowsAffected() == 0 {
		return oldPID, newPID, ErrRestoreAlreadyUndone
	}

	return oldPID, newPID, tx.Commit(ctx)
}

// ListRestoreRequests returns the most recent restore requests, newest first (api/ffc_restore_fc.go's admin list
// endpoint). No IP is included - see the "don't log player IPs" note on the table itself.
func (c *Connection) ListRestoreRequests(limit int) ([]RestoreRequest, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, queryListRestoreRequests, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RestoreRequest
	for rows.Next() {
		var req RestoreRequest
		if err := rows.Scan(&req.ID, &req.OldProfileID, &req.NewProfileID, &req.Status, &req.Reason, &req.CreatedAt, &req.Undone, &req.InGameName, &req.FriendCode, &req.Forced, &req.ReviewRef); err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	return out, rows.Err()
}

// Code audit of release 2dcfbc3, tier 3 item 8: "I can't tell why a restore was rejected" - the reason was
// already in ffc_restore_requests, but only as individual rows; this gives the operator a count per reason
// directly, without paging through the raw admin list by hand.
const queryCountRestoreRejectionReasons = `SELECT reason, count(*) FROM ffc_restore_requests WHERE status = 'rejected' AND created_at >= $1 GROUP BY reason ORDER BY count(*) DESC`

// CountRestoreRejectionReasons returns how many rejected restore requests there have been, per reason, since
// since (api/ffc_restore_fc.go's admin stats endpoint).
func (c *Connection) CountRestoreRejectionReasons(since time.Time) (map[string]int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, queryCountRestoreRejectionReasons, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]int64{}
	for rows.Next() {
		var reason string
		var count int64
		if err := rows.Scan(&reason, &count); err != nil {
			return nil, err
		}
		out[reason] = count
	}
	return out, rows.Err()
}

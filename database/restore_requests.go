package database

import (
	"context"
	"errors"
	"strconv"
	"time"

	"wwfc/common"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
-- The console (NAS user_id) the attempt's profile belongs to. Until batch 24 this also carried a unique index
-- "one successful restore per console"; see new_gsbrcd below for what replaced it.
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS new_user_id bigint NOT NULL DEFAULT 0;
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
	WHERE status = 'pending_review';
-- Batch 24 (owner: one restore per SAVE, not per console): a save is (user_id, gsbrcd), so the row now records the
-- save's gsbrcd too. One console can hold several saves (for example two old saves on one melonDS, each with its own
-- old friend code), and the per-console rule refused the second one for good. Rows from before this get the
-- gsbrcd of the users row they name, on the same console: the throwaway profile (new_profile_id) for rejected,
-- pending and undone rows, the restored profile (old_profile_id) for a success that still stands. A row neither
-- finds keeps '' and counts as "that save" only while the restored profile still has the same gsbrcd (see
-- queryFindAndLockRestorableProfile). Both UPDATEs touch only '' rows, so re-running this is a no-op.
ALTER TABLE public.ffc_restore_requests ADD COLUMN IF NOT EXISTS new_gsbrcd character varying NOT NULL DEFAULT '';
UPDATE public.ffc_restore_requests r SET new_gsbrcd = u.gsbrcd FROM public.users u
	WHERE r.new_gsbrcd = '' AND r.new_user_id <> 0 AND u.profile_id = r.new_profile_id AND u.user_id = r.new_user_id;
UPDATE public.ffc_restore_requests r SET new_gsbrcd = u.gsbrcd FROM public.users u
	WHERE r.new_gsbrcd = '' AND r.new_user_id <> 0 AND r.status = 'success' AND NOT r.undone AND r.old_profile_id <> 0
	AND u.profile_id = r.old_profile_id AND u.user_id = r.new_user_id;
DROP INDEX IF EXISTS public.ffc_restore_requests_user_success_idx;
CREATE UNIQUE INDEX IF NOT EXISTS ffc_restore_requests_save_success_idx ON public.ffc_restore_requests (new_user_id, new_gsbrcd)
	WHERE status = 'success' AND NOT undone AND new_gsbrcd <> '';
-- The per-console speed limit (queryCountDeviceRestores) reads a console's recent successes.
CREATE INDEX IF NOT EXISTS ffc_restore_requests_user_created_idx ON public.ffc_restore_requests (new_user_id, created_at)
	WHERE status = 'success';`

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
	// Batch 24 (owner: one restore per SAVE, not per console): a row whose save - (user_id, gsbrcd) - already has a
	// successful, not-undone restore is no longer left out here; it comes back with restored = true, so the caller
	// can tell "this save was already restored" (already_restored_save) from "nothing matches" (no_matching_profile)
	// and never picks it. restored also covers the old_profile_id case above (a restored row is that save's own row).
	// Another save on the same console is a candidate in its own right; the per-console limit is a speed limit now
	// (SelfServiceRestore), not an exclusion. A row recorded before new_gsbrcd existed and not backfilled ('') is
	// "that save" only while the profile it restored still has this gsbrcd on this console.
	//
	// Batch 112: $1 = the stored names that the typed one stands for (restoreNames in restore_names.go), $3 = the game
	// codes the friend code fits (NULL = any).
	queryFindAndLockRestorableProfile = `SELECT profile_id, user_id, gsbrcd, created_at,
	EXISTS (SELECT 1 FROM ffc_restore_requests r WHERE r.status = 'success' AND NOT r.undone AND (
		r.old_profile_id = users.profile_id
		OR (r.new_user_id = users.user_id AND (r.new_gsbrcd = users.gsbrcd OR (r.new_gsbrcd = '' AND EXISTS (
			SELECT 1 FROM users u WHERE u.profile_id = r.old_profile_id AND u.user_id = r.new_user_id AND u.gsbrcd = users.gsbrcd))))))
FROM users
WHERE last_ingamesn = ANY($1) AND created_at >= $2 AND ($3::text[] IS NULL OR left(gsbrcd, 4) = ANY($3))
AND NOT EXISTS (SELECT 1 FROM match_results WHERE pid_a = users.profile_id OR pid_b = users.profile_id)
ORDER BY profile_id FOR UPDATE OF users`

	// The same "already restored" test for one row ($1 profile_id, $2 user_id, $3 gsbrcd), in a fresh snapshot.
	queryAlreadyRestored = `SELECT EXISTS(SELECT 1 FROM ffc_restore_requests r WHERE r.status = 'success' AND NOT r.undone AND (
	r.old_profile_id = $1
	OR (r.new_user_id = $2 AND (r.new_gsbrcd = $3 OR (r.new_gsbrcd = '' AND EXISTS (
		SELECT 1 FROM users u WHERE u.profile_id = r.old_profile_id AND u.user_id = r.new_user_id AND u.gsbrcd = $3))))))`

	queryInsertRestoreRequest = `INSERT INTO ffc_restore_requests (old_profile_id, new_profile_id, new_user_id, status, reason, ip, ingame_name, friend_code, new_gsbrcd)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`

	// Batch 24: the per-console speed limit. Self-service successes only (review_ref 0: a mod's pick is not counted),
	// undone ones included (the restore did happen), by when they were made. $2 = the window in seconds.
	queryCountDeviceRestores = `SELECT count(*) FROM ffc_restore_requests
WHERE new_user_id = $1 AND status = 'success' AND review_ref = 0 AND created_at >= LOCALTIMESTAMP - make_interval(secs => $2)`

	// Serialises one console's self-service restores between the count above and the success row, so two saves of
	// one console restored at once can't both slip under the limit. Transaction-scoped: released at commit/rollback.
	queryLockDevice = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`

	// UpdateUserProfileID (database/user.go) is keyed by (user_id, gsbrcd) only - fine for the admin restore path,
	// where the caller already fetched a specific row by profile_id first, but not safe here: a console can have
	// several throwaway profiles sharing one (user_id, gsbrcd) (on a database where UNIQUE (user_id, gsbrcd) could
	// not be added, see schema.go), and an UPDATE with no profile_id in its WHERE would match every one of them,
	// assigning the same new profile_id to each - which Postgres itself refuses as a uniqueness violation within that single statement,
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
	queryProfileHasOtherTableData = queryRestoredProfileUsed + ` OR
	EXISTS(SELECT 1 FROM sake_records WHERE owner_id = $1) OR
	EXISTS(SELECT 1 FROM sake_ratings WHERE rater_profile_id = $1) OR
	EXISTS(SELECT 1 FROM ffc_lb_names WHERE profile_id = $1) OR
	EXISTS(SELECT 1 FROM ffc_playtime_daily WHERE profile_id = $1)`

	// What an undo refuses for (without force): rows that stay with the id, and a Discord link: the player uses the
	// restored profile as their own by then. The leaderboard name, the playtime and (batch 145) the Team Plaza team and ratings
	// follow the profile both ways (moveProfileRows), and may be from before the restore.
	queryRestoredProfileUsed = `SELECT
	EXISTS(SELECT 1 FROM match_results WHERE pid_a = $1 OR pid_b = $1) OR
	EXISTS(SELECT 1 FROM ffc_player_links WHERE alias_pid = $1 OR canonical_pid = $1) OR
	EXISTS(SELECT 1 FROM gamestats_public_data WHERE profile_id = $1) OR
	EXISTS(SELECT 1 FROM mario_kart_wii_sake WHERE pid = $1) OR
	EXISTS(SELECT 1 FROM ffc_discord_links WHERE profile_id = $1) OR
	EXISTS(SELECT 1 FROM ffc_battles WHERE host_pid = $1 OR guest_pid = $1)`

	// A Discord link (ffc_play.go) follows its profile through a restore and an undo, in the same transaction.
	// Moving FROM $2 TO $1; the target never has a link of its own (queryProfileHasOtherTableData above).
	queryMoveDiscordLink = `UPDATE ffc_discord_links SET profile_id = $1 WHERE profile_id = $2`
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
// PendingReview (batch 12, audit item A): the ambiguous attempt (batch 24: or a valid one over the per-console speed
// limit, Reason device_limit) was kept as a pending mod review (restore_reviews.go) and RequestID is that review's
// ref - the same ref for every retry with the same name and friend code.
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
	// NoCandidateOnline (batch 37): an ambiguous attempt in which none of the candidates had a live GPCM session. The
	// page then tells the player to go online with the new save and submit again (ProfileOnline).
	NoCandidateOnline bool
}

// ProfileOnline (batch 37) reports whether a profile has a live GPCM session right now; the api package sets it to
// gpcm.IsLoggedIn at start (the database package can't import gpcm). nil = nobody is online.
var ProfileOnline func(pid uint32) bool

// onlineCandidates: the candidates with a live GPCM session (only one save per console can be online).
func onlineCandidates(candidates []User) []User {
	online := ProfileOnline
	if online == nil {
		return nil
	}
	var out []User
	for _, u := range candidates {
		if online(u.ProfileId) {
			out = append(out, u)
		}
	}
	return out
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

// Batch 24 (owner): the per-console speed limit. A console (NAS user_id) may complete at most Limit
// self-service restores in any rolling Window; a further valid attempt is not refused but kept as a pending
// mod review (restore_reviews.go), exactly like an ambiguous one. config.xml <selfRestoreDeviceLimit> and
// <selfRestoreDeviceDays>; absent or 0 or less = these defaults. The admin restore_fc and a mod's review pick are not
// limited (and a mod's pick is not counted).
const (
	DefaultRestoreDeviceLimit  = common.DefaultSelfRestoreDeviceLimit
	DefaultRestoreDeviceWindow = common.DefaultSelfRestoreDeviceDays * 24 * time.Hour
)

// RestoreDeviceLimit is a Connection's per-console speed limit (zero fields = the defaults above).
type RestoreDeviceLimit struct {
	Limit  int
	Window time.Duration
}

func (l RestoreDeviceLimit) withDefaults() RestoreDeviceLimit {
	if l.Limit <= 0 {
		l.Limit = DefaultRestoreDeviceLimit
	}
	if l.Window <= 0 {
		l.Window = DefaultRestoreDeviceWindow
	}
	return l
}

// restoreDeviceLimitFromConfig reads <selfRestoreDeviceLimit> and <selfRestoreDeviceDays> (nil or <= 0 = default).
func restoreDeviceLimitFromConfig(config common.Config) RestoreDeviceLimit {
	var l RestoreDeviceLimit
	if config.SelfRestoreDeviceLimit != nil {
		l.Limit = *config.SelfRestoreDeviceLimit
	}
	if config.SelfRestoreDeviceDays != nil && *config.SelfRestoreDeviceDays > 0 {
		l.Window = time.Duration(*config.SelfRestoreDeviceDays) * 24 * time.Hour
	}
	return l.withDefaults()
}

// Internal reasons added in batch 24 (SelfServiceRestoreResult.Reason).
const (
	// ReasonAlreadyRestoredSave: the only fresh profile(s) under the name are saves that already had a successful,
	// not-undone restore. Rejected with a request row (the player's R-code); api answers category
	// already_restored_save.
	ReasonAlreadyRestoredSave = "already_restored_save"
	// ReasonDeviceLimit: a valid attempt over the per-console speed limit, kept as a pending mod review.
	ReasonDeviceLimit = "device_limit"
	// ReasonRecentlyActive (batch 37, red team "restore squatting"): the friend code's own profile was active on this
	// server within RecentlyActiveWindow, so whoever knows the code could be claiming someone else's: a mod reviews.
	ReasonRecentlyActive = "old_profile_recently_active"
	// ReasonAlreadyPlaying (batch 96): the fresh profile has already searched, battled or played online, so its save
	// works with the id it has; the name alone does not show whose request this is: a mod reviews.
	ReasonAlreadyPlaying = "profile_already_playing"
	// ReasonOtherNetwork (batch 169): the page was opened from another network than the console's.
	ReasonOtherNetwork = "other_network"
)

// SelfServiceRestore performs one self-service restore attempt atomically: see the package comment above.
// friendCode is checked against the candidate profile's own game code, exactly like the admin path
// (ffcRestoreUpdatePID / UpdateProfileID) - this just does it inside the same transaction as everything else.
func (c *Connection) SelfServiceRestore(name string, since time.Time, friendCode string, ip string) (SelfServiceRestoreResult, error) {
	name, friendCode = truncateStoredText(name), truncateStoredText(friendCode) // both are stored as typed
	ctx, cancel := c.callCtx()
	defer cancel()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed; the error path already returns its own err

	names, games, err := restoreNames(ctx, tx, name, friendCode, since)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	rows, err := tx.Query(ctx, queryFindAndLockRestorableProfile, names, since, games)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	var candidates, restored []User
	for rows.Next() {
		var u User
		var alreadyRestored bool
		if err := rows.Scan(&u.ProfileId, &u.UserId, &u.GsbrCode, &u.CreatedAt, &alreadyRestored); err != nil {
			rows.Close()
			return SelfServiceRestoreResult{}, err
		}
		if alreadyRestored {
			restored = append(restored, u)
		} else {
			candidates = append(candidates, u)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SelfServiceRestoreResult{}, err
	}

	// alreadyRestoredSave records the batch 24 answer for a save that already has its old friend code. Only ever
	// for a fresh profile that matched the typed name (never for an arbitrary friend code), keyed on that profile
	// (as it is now: the restored id), with the player's R-code.
	alreadyRestoredSave := func(u User) (SelfServiceRestoreResult, error) {
		var id int64
		if err := tx.QueryRow(ctx, queryInsertRestoreRequest, 0, u.ProfileId, u.UserId, "rejected", ReasonAlreadyRestoredSave, ip,
			truncateStoredText(name), truncateStoredText(friendCode), u.GsbrCode).Scan(&id); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		return SelfServiceRestoreResult{NewProfileID: u.ProfileId, GsbrCode: u.GsbrCode, Reason: ReasonAlreadyRestoredSave, RequestID: id}, nil
	}

	if len(candidates) == 0 {
		if len(restored) > 0 {
			return alreadyRestoredSave(restored[0])
		}
		return SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
	}
	// Batch 37 (C2b, owner): several fresh profiles under the name (a player retrying with a new save each time), but
	// exactly one of them is logged in to GPCM right now: that is the save the player is using (one save per console
	// can be online), so it becomes the only candidate. It is already locked (the SELECT above) and goes through
	// exactly the single-candidate path below: the fresh-snapshot already-restored check, checkRestore, the
	// recently-active review, the per-console limit. None or several online: the review, as before.
	noneOnline := false
	if len(candidates) > 1 {
		online := onlineCandidates(candidates)
		if len(online) == 1 {
			candidates = online
		} else {
			noneOnline = len(online) == 0
		}
	}
	if len(candidates) > 1 {
		// Second independent review: a second profile created under the same in-game name within the window is a
		// cheap way to force every genuine restore attempt for that name into this same branch, so it is recorded
		// distinctly rather than just vanishing: one row per candidate, all still locked from the SELECT above.
		// old_profile_id is 0 (as every other row before a single candidate is picked) since there isn't one target
		// yet; new_profile_id is each candidate in turn. Batch 12 (audit item A): those rows are now a pending mod
		// review rather than a plain rejection - see recordReview.
		res, err := c.recordReview(ctx, tx, candidates, name, friendCode, ip, "ambiguous_profile", "ambiguous_review_limit")
		res.NoCandidateOnline = noneOnline
		return res, err
	}

	candidate := candidates[0]
	newPID := candidate.ProfileId

	// A concurrent attempt that blocked on the row lock above got the row back from Postgres' READ COMMITTED
	// recheck, which re-tests the locked row's new version but evaluates the sub-selects with the statement's OLD
	// snapshot - so a row a concurrent winner has just restored can come back as a not-yet-restored candidate
	// under its restored id. This statement takes a fresh snapshot (the winner has committed by the time the lock
	// was granted) and turns that case into the same answer as arriving a moment later: already_restored_save.
	var alreadyRestored bool
	if err := tx.QueryRow(ctx, queryAlreadyRestored, newPID, candidate.UserId, candidate.GsbrCode).Scan(&alreadyRestored); err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if alreadyRestored {
		return alreadyRestoredSave(candidate)
	}

	// reject records a rejection (now that a candidate profile is identified, there's something to key the audit
	// row on) and commits - nothing else was written, but committing releases the row lock promptly rather than
	// holding it until the deferred Rollback runs.
	reject := func(reason string) (SelfServiceRestoreResult, error) {
		var id int64
		if err := tx.QueryRow(ctx, queryInsertRestoreRequest, 0, newPID, candidate.UserId, "rejected", reason, ip, name, friendCode, candidate.GsbrCode).Scan(&id); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return SelfServiceRestoreResult{}, err
		}
		return SelfServiceRestoreResult{NewProfileID: newPID, GsbrCode: candidate.GsbrCode, Reason: reason, RequestID: id}, nil
	}

	pid, reason, err := checkRestore(ctx, tx, candidate, friendCode)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if reason != "" {
		return reject(reason)
	}

	// Batch 24: the per-console speed limit, checked only now that the attempt is otherwise valid (a typo or an
	// in-use code still gets its own answer). Over it, the attempt becomes a pending mod review of this one
	// candidate - the batch 12 flow: same name + friend code = same R-code on a retry, a mod resolves it.
	// Batch 37: the old profile was in use here recently (someone else's code?): a mod reviews it (same flow).
	if active, err := oldProfileRecentlyActive(ctx, tx, pid, candidate.UserId); err != nil {
		return SelfServiceRestoreResult{}, err
	} else if active {
		return c.recordReview(ctx, tx, candidates, name, friendCode, ip, ReasonRecentlyActive, "recently_active_review_limit")
	}

	// Batch 96: match_results, the older test for this, is not written by stock games.
	if playing, err := playedOnline(ctx, tx, newPID); err != nil {
		return SelfServiceRestoreResult{}, err
	} else if playing {
		return c.recordReview(ctx, tx, candidates, name, friendCode, ip, ReasonAlreadyPlaying, "already_playing_review_limit")
	}

	// Batch 169: the page has to be opened from the network the console logged in from; from another one a mod looks at it.
	if other, err := otherNetwork(ctx, tx, newPID, ip); err != nil {
		return SelfServiceRestoreResult{}, err
	} else if other {
		return c.recordReview(ctx, tx, candidates, name, friendCode, ip, ReasonOtherNetwork, "other_network_review_limit")
	}

	over, err := c.deviceOverLimit(ctx, tx, candidate.UserId)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if over {
		return c.recordReview(ctx, tx, candidates, name, friendCode, ip, ReasonDeviceLimit, "device_limit_review_limit")
	}

	reason, err = moveRestoredProfile(ctx, tx, candidate, pid)
	if err != nil {
		return SelfServiceRestoreResult{}, err
	}
	if reason == reasonRestoreConflict {
		return c.rejectRestoreConflict(tx, newPID, candidate, ip, name, friendCode)
	}

	if _, err := tx.Exec(ctx, queryInsertRestoreRequest, pid, newPID, candidate.UserId, "success", "", ip, name, friendCode, candidate.GsbrCode); err != nil {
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

// otherNetwork: ip is not in the network (IPv4 /24, IPv6 /64) of the profile's last login. false when either is unknown.
func otherNetwork(ctx context.Context, tx pgx.Tx, pid uint32, ip string) (bool, error) {
	var last string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(last_ip_address, '') FROM users WHERE profile_id = $1`, int64(pid)).Scan(&last); err != nil {
		return false, err
	}
	return last != "" && ip != "" && !common.SameNetwork(last, ip), nil
}

// deviceOverLimit takes the console's advisory lock (held to the end of tx) and reports whether it already has
// its limit of self-service restores inside the window.
func (c *Connection) deviceOverLimit(ctx context.Context, tx pgx.Tx, userID uint64) (bool, error) {
	l := c.restoreLimit.withDefaults()
	if _, err := tx.Exec(ctx, queryLockDevice, "ffc_restore_device:"+strconv.FormatUint(userID, 10)); err != nil {
		return false, err
	}
	var n int
	if err := tx.QueryRow(ctx, queryCountDeviceRestores, int64(userID), l.Window.Seconds()).Scan(&n); err != nil {
		return false, err
	}
	return n >= l.Limit, nil
}

// reasonRestoreConflict: applyRestore hit a unique violation on the profile UPDATE, which leaves tx aborted.
const reasonRestoreConflict = "restore_conflict"

// applyRestore runs the per-candidate checks (checkRestore) and, if they all pass, moves the profile
// (moveRestoredProfile), inside tx. Shared by SelfServiceRestore (one candidate; it runs the two halves itself, with
// the per-console speed limit in between) and ResolveRestoreReview (the candidate a mod picked), so both paths apply
// exactly the same rules. A non-empty reason is a routine rejection: nothing was written, and tx is still usable -
// except reasonRestoreConflict, after which tx is aborted.
//
// A profile that already had a successful restore never reaches here at all - both callers exclude it first (the
// candidate query's restored flag, or queryAlreadyRestored), by its save and by old_profile_id, which is this row's
// own profile_id once that restore happened. See queryFindAndLockRestorableProfile for why new_profile_id can't be
// used for that exclusion.
func applyRestore(ctx context.Context, tx pgx.Tx, candidate User, friendCode string) (pid uint32, reason string, err error) {
	pid, reason, err = checkRestore(ctx, tx, candidate, friendCode)
	if err != nil || reason != "" {
		return pid, reason, err
	}
	reason, err = moveRestoredProfile(ctx, tx, candidate, pid)
	return pid, reason, err
}

// checkRestore: the friend-code checksum, reserved range, in use and leftover-data checks. Writes nothing.
func checkRestore(ctx context.Context, tx pgx.Tx, candidate User, friendCode string) (pid uint32, reason string, err error) {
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
	return pid, "", nil
}

// moveRestoredProfile moves candidate (a users row the caller has locked) to pid and its Discord link with it.
// reasonRestoreConflict = a unique violation on the UPDATE (tx is aborted).
func moveRestoredProfile(ctx context.Context, tx pgx.Tx, candidate User, pid uint32) (reason string, err error) {
	if _, err := tx.Exec(ctx, queryUpdateRestoredProfileID, candidate.UserId, candidate.GsbrCode, pid, candidate.ProfileId); err != nil {
		if isUniqueViolation(err) {
			return reasonRestoreConflict, nil
		}
		return "", err
	}
	return "", moveProfileRows(ctx, tx, candidate.ProfileId, pid)
}

// moveProfileRows takes a profile's Discord link, playtime, leaderboard name, searches, network history and Team Plaza team
// along to its new id. A row the new id already has stays, and so does the old one next to it. Battles keep the id they were played
// with: their relay records are named after it.
func moveProfileRows(ctx context.Context, tx pgx.Tx, from, to uint32) error {
	for _, q := range []string{
		queryMoveDiscordLink,
		`UPDATE ffc_playtime_daily o SET profile_id = $1 WHERE profile_id = $2 AND NOT EXISTS
			(SELECT 1 FROM ffc_playtime_daily n WHERE n.profile_id = $1 AND n.day = o.day)`,
		`UPDATE ffc_lb_names SET profile_id = $1 WHERE profile_id = $2 AND NOT EXISTS
			(SELECT 1 FROM ffc_lb_names n WHERE n.profile_id = $1)`,
		`UPDATE ffc_net_history o SET profile_id = $1 WHERE profile_id = $2 AND NOT EXISTS
			(SELECT 1 FROM ffc_net_history n WHERE n.profile_id = $1 AND n.net = o.net)`,
		`UPDATE ffc_searches SET profile_id = $1 WHERE profile_id = $2`,
		`UPDATE ffc_searches SET opponent_pid = $1 WHERE opponent_pid = $2`,
		// Batch 145: the Team Plaza team and the ratings given. A team the new id has already stays the only one.
		`UPDATE sake_records o SET owner_id = $1::bigint WHERE owner_id = $2::bigint AND NOT EXISTS
			(SELECT 1 FROM sake_records n WHERE n.owner_id = $1::bigint AND n.game_id = o.game_id AND n.table_id = o.table_id)`,
		`UPDATE sake_ratings o SET rater_profile_id = $1::bigint WHERE rater_profile_id = $2::bigint AND NOT EXISTS
			(SELECT 1 FROM sake_ratings n WHERE n.rater_profile_id = $1::bigint AND n.game_id = o.game_id AND n.table_id = o.table_id AND n.record_id = o.record_id)`,
	} {
		if _, err := tx.Exec(ctx, q, int64(to), int64(from)); err != nil {
			return err
		}
	}
	return nil
}

// isUniqueViolation reports whether err is a Postgres unique-key violation (SQLSTATE 23505) - a race that
// slipped past FOR UPDATE and the earlier checks, e.g. two saves on different consoles restoring the same old
// friend code at once: each locks a different users row, so neither blocks the other, and both can pass the
// "not in use" check before either has committed.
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
	if err := c.pool.QueryRow(ctx, queryInsertRestoreRequest, 0, newPID, candidate.UserId, "rejected", reason, ip, name, friendCode, candidate.GsbrCode).Scan(&id); err != nil {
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
		var hasActivity bool
		if err := tx.QueryRow(ctx, queryRestoredProfileUsed, oldPID).Scan(&hasActivity); err != nil {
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
	if err = moveProfileRows(ctx, tx, oldPID, newPID); err != nil {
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

// RecentlyActiveWindow: how far back oldProfileRecentlyActive looks (batch 37).
const RecentlyActiveWindow = 30 * 24 * time.Hour

// Signs that profile $1 was active on this server in the last $2 seconds (LOCALTIMESTAMP, like the columns' defaults):
//   - a GP login or logout as that profile (events logged_in / logged_out): it was a real profile here and has since
//     been moved away (a restore that was undone, an admin move);
//   - a login from ANOTHER console whose save asked for that id (ffc_profile_id_mismatch, requested_profile_id): its
//     owner is trying to come back; the candidate's own console ($3) asking for it is the normal error-60000 case;
//   - a restore of that id to another console (ffc_restore_requests.old_profile_id) since then, undone or not
//     (the same console restoring it again after an undo is its own case).
//
// The leftover-data check (checkRestore) already refuses an id with any stats, battle, playtime or Plaza rows.
const queryOldProfileRecentlyActive = `SELECT
	EXISTS(SELECT 1 FROM events WHERE event_time > LOCALTIMESTAMP - make_interval(secs => $2) AND (
		(event_type IN ('logged_in', 'logged_out') AND event_data->>'profile_id' = $1::bigint::text) OR
		(event_type = 'ffc_profile_id_mismatch' AND event_data->>'requested_profile_id' = $1::bigint::text
			AND COALESCE(event_data->>'user_id', '') <> $3::bigint::text))) OR
	EXISTS(SELECT 1 FROM ffc_restore_requests WHERE old_profile_id = $1 AND new_user_id <> $3
		AND created_at > LOCALTIMESTAMP - make_interval(secs => $2))`

const queryPlayedOnline = `SELECT
	EXISTS(SELECT 1 FROM ffc_searches WHERE profile_id = $1) OR
	EXISTS(SELECT 1 FROM ffc_battles WHERE host_pid = $1 OR guest_pid = $1) OR
	EXISTS(SELECT 1 FROM ffc_playtime_daily WHERE profile_id = $1 AND active_s > 0)`

// playedOnline reports whether pid has searched, battled or played online here (batch 96). A save that needs a
// restore is refused by its own game right after login, so it never has: 0 of the first 20 restores.
func playedOnline(ctx context.Context, tx pgx.Tx, pid uint32) (bool, error) {
	var played bool
	err := tx.QueryRow(ctx, queryPlayedOnline, int64(pid)).Scan(&played)
	return played, err
}

// oldProfileRecentlyActive reports whether the friend code's profile pid was active within RecentlyActiveWindow
// (queryOldProfileRecentlyActive); userID is the console asking for the restore.
func oldProfileRecentlyActive(ctx context.Context, tx pgx.Tx, pid uint32, userID uint64) (bool, error) {
	var active bool
	err := tx.QueryRow(ctx, queryOldProfileRecentlyActive, int64(pid), RecentlyActiveWindow.Seconds(), int64(userID)).Scan(&active)
	return active, err
}

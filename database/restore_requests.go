package database

import (
	"errors"
	"time"
)

// FFC self-service friend-code restore (audit 2026-11-30, public follow-up to the admin-only
// /api/ffc/admin/restore_fc in restore_fc.go via api/ffc_restore_fc.go). A failed first login on a save that was
// online on another server makes this server create a fresh throwaway profile for it (database/login.go); the
// player can self-service-restore their old friend code back onto that throwaway profile without an admin, as
// long as it's clearly the right one: freshly made, unused, and named what they say it's named.
//
// Every attempt - successful or rejected - is recorded here: it enforces "one restore per profile" (a second
// attempt against an already-restored profile is rejected, not quietly re-applied) and gives an admin something
// to look at and undo if a restore turns out to be wrong.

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
CREATE INDEX IF NOT EXISTS ffc_restore_requests_new_pid_idx ON public.ffc_restore_requests (new_profile_id);`

const (
	queryFindRestorableProfile = `SELECT profile_id, gsbrcd, created_at FROM users
WHERE last_ingamesn = $1 AND created_at >= $2
AND NOT EXISTS (SELECT 1 FROM match_results WHERE pid_a = users.profile_id OR pid_b = users.profile_id)
ORDER BY profile_id`

	queryHasSuccessfulRestore = `SELECT EXISTS(SELECT 1 FROM ffc_restore_requests WHERE new_profile_id = $1 AND status = 'success' AND NOT undone)`

	queryInsertRestoreRequest = `INSERT INTO ffc_restore_requests (old_profile_id, new_profile_id, status, reason, ip)
VALUES ($1, $2, $3, $4, $5) RETURNING id`

	queryGetRestoreRequest = `SELECT old_profile_id, new_profile_id, status, reason, ip, created_at, undone
FROM ffc_restore_requests WHERE id = $1`

	queryMarkRestoreUndone = `UPDATE ffc_restore_requests SET undone = true, undone_at = CURRENT_TIMESTAMP WHERE id = $1 AND NOT undone`
)

var (
	ErrNoRestorableProfile        = errors.New("no profile matches that name within the last 24 hours")
	ErrAmbiguousRestorableProfile = errors.New("more than one profile matches that name within the last 24 hours")
	ErrAlreadyRestored            = errors.New("this profile already had a friend code restored")
	ErrRestoreRequestNotFound     = errors.New("restore request not found")
	ErrRestoreAlreadyUndone       = errors.New("restore request was already undone")
)

// RestoreRequest is one row of ffc_restore_requests.
type RestoreRequest struct {
	ID           int64
	OldProfileID uint32
	NewProfileID uint32
	Status       string
	Reason       string
	IP           string
	CreatedAt    time.Time
	Undone       bool
}

func (c *Connection) CreateRestoreRequestsTable() error {
	_, err := c.pool.Exec(c.ctx, ffcRestoreRequestsTable)
	return err
}

// FindRestorableProfile looks for the one profile created at or after since whose last_ingamesn matches name and
// that has no match_results rows yet. Returns ErrNoRestorableProfile or ErrAmbiguousRestorableProfile rather than
// guessing when zero or more than one profile matches.
func (c *Connection) FindRestorableProfile(name string, since time.Time) (User, error) {
	rows, err := c.pool.Query(c.ctx, queryFindRestorableProfile, name, since)
	if err != nil {
		return User{}, err
	}
	defer rows.Close()

	var candidates []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ProfileId, &u.GsbrCode, &u.CreatedAt); err != nil {
			return User{}, err
		}
		u.LastInGameSn = name
		candidates = append(candidates, u)
	}
	if err := rows.Err(); err != nil {
		return User{}, err
	}

	switch len(candidates) {
	case 0:
		return User{}, ErrNoRestorableProfile
	case 1:
		return candidates[0], nil
	default:
		return User{}, ErrAmbiguousRestorableProfile
	}
}

// HasSuccessfulRestore reports whether newProfileID already has a successful, not-undone restore on record.
func (c *Connection) HasSuccessfulRestore(newProfileID uint32) (bool, error) {
	var exists bool
	err := c.pool.QueryRow(c.ctx, queryHasSuccessfulRestore, newProfileID).Scan(&exists)
	return exists, err
}

// RecordRestoreAttempt logs one self-service restore attempt, successful or rejected. oldProfileID is 0 when the
// attempt never got far enough to decode one (e.g. no matching profile was found at all).
func (c *Connection) RecordRestoreAttempt(oldProfileID, newProfileID uint32, status, reason, ip string) (int64, error) {
	var id int64
	err := c.pool.QueryRow(c.ctx, queryInsertRestoreRequest, oldProfileID, newProfileID, status, reason, ip).Scan(&id)
	return id, err
}

// UndoRestore reverses a successful restore: the profile currently at the request's old_profile_id moves back to
// new_profile_id (UpdateProfileID's own checks refuse it if something else has taken that ID since), and the
// request is marked undone. Returns the two profile IDs involved.
func (c *Connection) UndoRestore(id int64) (oldPID, newPID uint32, err error) {
	var req RestoreRequest
	var oldPIDi, newPIDi int64
	row := c.pool.QueryRow(c.ctx, queryGetRestoreRequest, id)
	if err = row.Scan(&oldPIDi, &newPIDi, &req.Status, &req.Reason, &req.IP, &req.CreatedAt, &req.Undone); err != nil {
		return 0, 0, ErrRestoreRequestNotFound
	}
	oldPID, newPID = uint32(oldPIDi), uint32(newPIDi)

	if req.Status != "success" {
		return oldPID, newPID, errors.New("restore request was not a success")
	}
	if req.Undone {
		return oldPID, newPID, ErrRestoreAlreadyUndone
	}

	user, ok := c.GetProfile(oldPID)
	if !ok {
		return oldPID, newPID, errors.New("the restored profile no longer exists")
	}

	if err = c.UpdateProfileID(&user, newPID); err != nil {
		return oldPID, newPID, err
	}

	tag, err := c.pool.Exec(c.ctx, queryMarkRestoreUndone, id)
	if err != nil {
		return oldPID, newPID, err
	}
	if tag.RowsAffected() == 0 {
		return oldPID, newPID, ErrRestoreAlreadyUndone
	}

	return oldPID, newPID, nil
}

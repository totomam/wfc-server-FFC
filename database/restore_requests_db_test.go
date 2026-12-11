package database

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres check of the atomic self-service restore (audit follow-up to f43b8b4): two concurrent attempts
// against the very same candidate profile must not both succeed. Skipped unless FFC_TEST_PG=1; local db
// wwfc/CHANGEME@127.0.0.1.
func TestSelfServiceRestoreConcurrentPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRestoreRequestsTable(); err != nil {
		t.Fatal(err)
	}

	const newPID = 900000401
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1 OR old_profile_id = $2`, newPID, 123456789) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id IN ($1, $2)`, newPID, 123456789)                                    //nolint:errcheck
	}
	clean()
	defer clean()

	since := time.Now().Add(-time.Hour)
	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, 'VDEE', '', '', '', 'Nate', now())`,
		newPID, 7700401); err != nil {
		t.Fatal(err)
	}

	friendCode := common.CalcFriendCodeString(123456789, "VDEE")

	results := make([]SelfServiceRestoreResult, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = db.SelfServiceRestore("Nate", since, friendCode, "203.0.113.9")
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("attempt %d errored: %v", i, err)
		}
	}

	successes, rejections := 0, 0
	for _, r := range results {
		if r.Success {
			successes++
			if r.OldProfileID != 123456789 || r.NewProfileID != newPID {
				t.Fatalf("unexpected success result: %+v", r)
			}
		} else if r.Reason == "no_matching_profile" {
			// The loser blocks on the row lock until the winner commits, then re-reads the row under its new
			// (now real, already-restored) identity: old_profile_id excludes it, so there's no candidate left.
			rejections++
		} else {
			t.Fatalf("unexpected rejection reason: %+v", r)
		}
	}
	if successes != 1 || rejections != 1 {
		t.Fatalf("expected exactly one success and one no_matching_profile rejection, got %d successes, %d rejections (%+v)",
			successes, rejections, results)
	}

	var finalPID uint32
	if err := db.pool.QueryRow(db.ctx, `SELECT profile_id FROM users WHERE user_id = $1`, uint64(7700401)).Scan(&finalPID); err != nil {
		t.Fatal(err)
	}
	if finalPID != 123456789 {
		t.Fatalf("expected the profile to end up at 123456789, got %d", finalPID)
	}
}

// Basic (sequential) coverage of SelfServiceRestore's rejection paths against a real Postgres.
func TestSelfServiceRestorePostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRestoreRequestsTable(); err != nil {
		t.Fatal(err)
	}

	const (
		pidNoMatch      = 900000411
		pidPlayed       = 900000412
		pidAmbig1       = 900000413
		pidAmbig2       = 900000414
		pidReserved     = 900000415
		pidInUse        = 900000416
		pidInUseTarget  = 900000417 // the profile already sitting on the ID pidInUse's friend code decodes to
		pidTarget       = 900000418
		targetOldPID    = 123459999 // what pidTarget's friend code decodes to
		pidOrphan       = 900000420
		orphanTargetPID = 123459888 // deleted from users, but still has a leftover match_results row
		pidAmbigLong1   = 900000430
		pidAmbigLong2   = 900000431
		pidBadCode      = 900000432
	)
	ids := []uint32{pidNoMatch, pidPlayed, pidAmbig1, pidAmbig2, pidReserved, pidInUse, pidInUseTarget, pidTarget, targetOldPID, pidOrphan, orphanTargetPID, pidAmbigLong1, pidAmbigLong2, pidBadCode}
	clean := func() {
		for _, id := range ids {
			db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1 OR old_profile_id = $1`, id) //nolint:errcheck
		}
		db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 OR pid_b = $1`, pidPlayed)       //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 OR pid_b = $1`, orphanTargetPID) //nolint:errcheck
		for _, id := range ids {
			db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1`, id) //nolint:errcheck
		}
	}
	clean()
	defer clean()

	since := time.Now().Add(-time.Hour)
	insertUser := func(pid uint32, userID uint64, name string) {
		if _, err := db.pool.Exec(db.ctx,
			`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, 'VDEE', '', '', '', $3, now())`,
			pid, userID, name); err != nil {
			t.Fatal(err)
		}
	}

	// No profile at all named this.
	if r, err := db.SelfServiceRestore("NoOne", since, common.CalcFriendCodeString(1, "VDEE"), ""); err != nil || r.Reason != "no_matching_profile" || r.RequestID != 0 {
		t.Fatalf("no match (and no request row, so no RequestID): %+v %v", r, err)
	}

	// requestReason checks that RequestID names the very row written for this attempt (the player's R-<n>).
	requestReason := func(r SelfServiceRestoreResult, want string) {
		t.Helper()
		if r.RequestID <= 0 {
			t.Fatalf("%s: expected a RequestID, got %+v", want, r)
		}
		var reason string
		if err := db.pool.QueryRow(db.ctx, `SELECT reason FROM ffc_restore_requests WHERE id = $1`, r.RequestID).Scan(&reason); err != nil || reason != want {
			t.Fatalf("%s: row %d has reason %q (%v)", want, r.RequestID, reason, err)
		}
	}

	// Right name, friend code whose checksum is wrong: invalid_friend_code, with its row's id.
	insertUser(pidBadCode, 7700432, "BadCode")
	if r, err := db.SelfServiceRestore("BadCode", since, "0000-0000-0001", ""); err != nil || r.Reason != "invalid_friend_code" {
		t.Fatalf("bad code: %+v %v", r, err)
	} else {
		requestReason(r, "invalid_friend_code")
	}

	// A profile exists but already has a match_results row: not restorable.
	insertUser(pidPlayed, 7700412, "Played")
	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO match_results (pid_a, pid_b, team_a, team_b) VALUES ($1, $2, '{}', '{}')`, pidPlayed, 999); err != nil {
		t.Fatal(err)
	}
	if r, err := db.SelfServiceRestore("Played", since, common.CalcFriendCodeString(1, "VDEE"), ""); err != nil || r.Reason != "no_matching_profile" {
		t.Fatalf("played: %+v %v", r, err)
	}

	// Two profiles share the same name: ambiguous. Second independent review: visible to the operator distinctly,
	// one row per candidate. Batch 12 (audit item A): those rows are a pending mod review now, not rejections
	// (restore_reviews_db_test.go covers the review itself).
	ambigFC := common.CalcFriendCodeString(1, "VDEE")
	insertUser(pidAmbig1, 7700413, "Ambig")
	insertUser(pidAmbig2, 7700414, "Ambig")
	ambigResult, err := db.SelfServiceRestore("Ambig", since, ambigFC, "203.0.113.12")
	if err != nil || ambigResult.Reason != "ambiguous_profile" || !ambigResult.PendingReview || !ambigResult.NewReview || ambigResult.Candidates != 2 {
		t.Fatalf("ambiguous: %+v %v", ambigResult, err)
	}
	// One row per candidate; the RequestID shown to the player is the lowest of them.
	var minAmbigID int64
	if err := db.pool.QueryRow(db.ctx, `SELECT min(id) FROM ffc_restore_requests WHERE new_profile_id IN ($1, $2)`,
		pidAmbig1, pidAmbig2).Scan(&minAmbigID); err != nil {
		t.Fatal(err)
	}
	if ambigResult.RequestID == 0 || ambigResult.RequestID != minAmbigID {
		t.Fatalf("ambiguous: expected RequestID = lowest row id %d, got %d", minAmbigID, ambigResult.RequestID)
	}
	rows, err := db.pool.Query(db.ctx,
		`SELECT new_profile_id, status, reason, ingame_name, friend_code, review_ref FROM ffc_restore_requests WHERE new_profile_id IN ($1, $2)`,
		pidAmbig1, pidAmbig2)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint32]bool{}
	for rows.Next() {
		var newPID uint32
		var status, reason, ingameName, friendCode string
		var reviewRef int64
		if err := rows.Scan(&newPID, &status, &reason, &ingameName, &friendCode, &reviewRef); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if status != "pending_review" || reason != "ambiguous_profile" || ingameName != "Ambig" || friendCode != ambigFC || reviewRef != minAmbigID {
			rows.Close()
			t.Fatalf("ambiguous audit row for %d: status=%q reason=%q ingame_name=%q friend_code=%q review_ref=%d", newPID, status, reason, ingameName, friendCode, reviewRef)
		}
		seen[newPID] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !seen[pidAmbig1] || !seen[pidAmbig2] {
		t.Fatalf("expected a pending ambiguous_profile row for both candidates, got %v", seen)
	}

	// Second independent review, cap-stored-text follow-up: the ambiguous branch never validates the submitted
	// friend code before storing it (there's no single candidate to check it against), so without a cap a
	// spammer could store an arbitrarily large string there just by being the second same-named profile. The
	// name a reached-ambiguous attempt stores is bounded by real matching against users.last_ingamesn, so this
	// specifically exercises the one field that genuinely has no other length limit: friend_code. (Batch 12: such a
	// code fails the checksum for every candidate, so it is rejected as invalid_friend_code - still one capped row
	// per candidate.)
	insertUser(pidAmbigLong1, 7700430, "AmbigLong")
	insertUser(pidAmbigLong2, 7700431, "AmbigLong")
	longFC := strings.Repeat("9", storedTextMaxLen+500)
	if r, err := db.SelfServiceRestore("AmbigLong", since, longFC, "203.0.113.13"); err != nil || r.Reason != "invalid_friend_code" || r.PendingReview {
		t.Fatalf("ambiguous (long friend code): %+v %v", r, err)
	}
	var storedFC string
	if err := db.pool.QueryRow(db.ctx,
		`SELECT friend_code FROM ffc_restore_requests WHERE new_profile_id = $1`, pidAmbigLong1).Scan(&storedFC); err != nil {
		t.Fatal(err)
	}
	if len([]rune(storedFC)) != storedTextMaxLen {
		t.Fatalf("expected the stored friend_code capped at %d runes, got %d (%q)", storedTextMaxLen, len([]rune(storedFC)), storedFC)
	}

	// Friend code decodes to a reserved-range ID (this server's own auto-assigned range).
	insertUser(pidReserved, 7700415, "Reserved")
	if r, err := db.SelfServiceRestore("Reserved", since, common.CalcFriendCodeString(1500000001, "VDEE"), ""); err != nil || r.Reason != "friend_code_in_reserved_range" {
		t.Fatalf("reserved range: %+v %v", r, err)
	} else {
		requestReason(r, "friend_code_in_reserved_range")
	}

	// Friend code decodes to an ID some other profile already has.
	insertUser(pidInUse, 7700416, "InUse")
	insertUser(pidInUseTarget, 123456780, "Other") // already sitting on the ID the friend code below decodes to
	if r, err := db.SelfServiceRestore("InUse", since, common.CalcFriendCodeString(pidInUseTarget, "VDEE"), ""); err != nil || r.Reason != "friend_code_in_use" {
		t.Fatalf("in use: %+v %v", r, err)
	}

	// Friend code decodes to an ID with no users row (so ProfileExists says it's free) but leftover data in
	// another table - e.g. a deleted profile's old match_results row (S1, second review of 88fdb96).
	insertUser(pidOrphan, 7700419, "Orphan")
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO match_results (pid_a, pid_b, team_a, team_b) VALUES ($1, $2, '{}', '{}')`,
		orphanTargetPID, 999); err != nil {
		t.Fatal(err)
	}
	if r, err := db.SelfServiceRestore("Orphan", since, common.CalcFriendCodeString(orphanTargetPID, "VDEE"), ""); err != nil || r.Reason != "friend_code_has_leftover_data" {
		t.Fatalf("leftover data: %+v %v", r, err)
	}

	// The real success path.
	insertUser(pidTarget, 7700417, "Target")
	fc := common.CalcFriendCodeString(targetOldPID, "VDEE")
	r, err := db.SelfServiceRestore("Target", since, fc, "203.0.113.1")
	if err != nil || !r.Success || r.OldProfileID != targetOldPID || r.NewProfileID != pidTarget {
		t.Fatalf("success: %+v %v", r, err)
	}

	// A second throwaway profile on the very same console (user_id 7700417): one restore per console, not just
	// per profile, so this is rejected even though it's a different profile with a different name. A different
	// gsbrcd ('VDEP', not insertUser's 'VDEE') - not because the restriction being tested cares which game, but
	// because the new UNIQUE(user_id, gsbrcd) constraint (code audit of release 2dcfbc3, tier 2 item 7) now
	// rules out two rows sharing both; the per-console cap this exercises is about one console exploiting
	// several different games' throwaway profiles, each with its own gsbrcd, not two rows for the very same one
	// (which login.go's own exists-check already prevented duplicating - the race that could defeat it is
	// exactly what that same audit item closes).
	const pidSameConsole = 900000419
	ids = append(ids, pidSameConsole)
	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, 'VDEP', '', '', '', $3, now())`,
		pidSameConsole, 7700417, "TargetAgain"); err != nil {
		t.Fatal(err)
	}
	if r, err := db.SelfServiceRestore("TargetAgain", since, common.CalcFriendCodeString(1, "VDEE"), ""); err != nil || r.Reason != "no_matching_profile" {
		t.Fatalf("same console, second profile: %+v %v", r, err)
	}
}

// Live Postgres check of UndoRestore against a real successful restore (f43b8b4's UndoRestore called
// UpdateProfileID(user, newPID) where newPID is always >= 1000000000 - this server's own reserved auto-assign
// range - which UpdateProfileID always refuses, so undo could never actually work). Drives the real
// SelfServiceRestore to create a genuine restore first, then undoes it and checks the profile actually moves back.
func TestUndoRestorePostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRestoreRequestsTable(); err != nil {
		t.Fatal(err)
	}

	const newPID, oldPID = 900000421, 123459998
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1 OR old_profile_id = $2`, newPID, oldPID) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id IN ($1, $2)`, newPID, oldPID)                                    //nolint:errcheck
	}
	clean()
	defer clean()

	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, 'VDEE', '', '', '', 'Undo', now())`,
		newPID, 7700421); err != nil {
		t.Fatal(err)
	}

	since := time.Now().Add(-time.Hour)
	fc := common.CalcFriendCodeString(oldPID, "VDEE")
	result, err := db.SelfServiceRestore("Undo", since, fc, "203.0.113.9")
	if err != nil || !result.Success {
		t.Fatalf("setup restore failed: %+v %v", result, err)
	}

	var id int64
	if err := db.pool.QueryRow(db.ctx, `SELECT id FROM ffc_restore_requests WHERE new_profile_id = $1 AND status = 'success'`, newPID).Scan(&id); err != nil {
		t.Fatal(err)
	}

	// Second review of 88fdb96: the in-game name and submitted friend code recorded at request time, so the
	// admin list can show who an attempt was actually for without a live join against users.
	requests, err := db.ListRestoreRequests(200)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, req := range requests {
		if req.ID == id {
			found = true
			if req.InGameName != "Undo" || req.FriendCode != fc {
				t.Fatalf("expected ingame_name=%q friend_code=%q, got %q %q", "Undo", fc, req.InGameName, req.FriendCode)
			}
		}
	}
	if !found {
		t.Fatalf("request row %d not found in ListRestoreRequests", id)
	}

	// This is the exact call that was broken: it must now actually move the profile back.
	undoOldPID, undoNewPID, err := db.UndoRestore(id, false)
	if err != nil {
		t.Fatalf("UndoRestore failed: %v", err)
	}
	if undoOldPID != oldPID || undoNewPID != newPID {
		t.Fatalf("UndoRestore returned (%d, %d), want (%d, %d)", undoOldPID, undoNewPID, oldPID, newPID)
	}

	var finalPID uint32
	if err := db.pool.QueryRow(db.ctx, `SELECT profile_id FROM users WHERE user_id = $1`, uint64(7700421)).Scan(&finalPID); err != nil {
		t.Fatal(err)
	}
	if finalPID != newPID {
		t.Fatalf("expected the profile back at %d after undo, got %d", newPID, finalPID)
	}

	var undone, forced bool
	if err := db.pool.QueryRow(db.ctx, `SELECT undone, forced FROM ffc_restore_requests WHERE id = $1`, id).Scan(&undone, &forced); err != nil {
		t.Fatal(err)
	}
	if !undone {
		t.Fatal("expected the request row to be marked undone")
	}
	if forced {
		t.Fatal("expected a non-forced undo to leave forced false")
	}

	// A second undo of the same row is refused, not silently re-applied.
	if _, _, err := db.UndoRestore(id, false); !errors.Is(err, ErrRestoreAlreadyUndone) {
		t.Fatalf("expected ErrRestoreAlreadyUndone on a second undo, got %v", err)
	}
}

// Second review of 88fdb96: a match played (or SAKE record created, etc.) under the restored ID after the
// restore must refuse the undo outright, not move the profile back and orphan/misattribute that activity. S1
// guarantees these tables are empty for a profile at the moment its own restore commits, so this reuses the
// exact same profileHasOtherTableData check UndoRestore now runs - any row found is necessarily post-restore.
func TestUndoRestoreRefusesWithActivityPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRestoreRequestsTable(); err != nil {
		t.Fatal(err)
	}

	const newPID, oldPID = 900000422, 123459997
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 OR pid_b = $1`, oldPID)                                  //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1 OR old_profile_id = $2`, newPID, oldPID) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id IN ($1, $2)`, newPID, oldPID)                                    //nolint:errcheck
	}
	clean()
	defer clean()

	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, 'VDEE', '', '', '', 'UndoAct', now())`,
		newPID, 7700422); err != nil {
		t.Fatal(err)
	}

	since := time.Now().Add(-time.Hour)
	fc := common.CalcFriendCodeString(oldPID, "VDEE")
	result, err := db.SelfServiceRestore("UndoAct", since, fc, "203.0.113.10")
	if err != nil || !result.Success {
		t.Fatalf("setup restore failed: %+v %v", result, err)
	}

	var id int64
	if err := db.pool.QueryRow(db.ctx, `SELECT id FROM ffc_restore_requests WHERE new_profile_id = $1 AND status = 'success'`, newPID).Scan(&id); err != nil {
		t.Fatal(err)
	}

	// A match played under the now-restored real profile ID, after the restore.
	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO match_results (pid_a, pid_b, team_a, team_b) VALUES ($1, $2, '{}', '{}')`, oldPID, 999); err != nil {
		t.Fatal(err)
	}

	if _, _, err := db.UndoRestore(id, false); !errors.Is(err, ErrRestoreHasActivity) {
		t.Fatalf("expected ErrRestoreHasActivity, got %v", err)
	}

	// Refused, not partially applied: the profile must still be at oldPID and the request still not undone.
	var currentPID uint32
	if err := db.pool.QueryRow(db.ctx, `SELECT profile_id FROM users WHERE user_id = $1`, uint64(7700422)).Scan(&currentPID); err != nil {
		t.Fatal(err)
	}
	if currentPID != oldPID {
		t.Fatalf("expected the profile to remain at %d after a refused undo, got %d", oldPID, currentPID)
	}
	var undone bool
	if err := db.pool.QueryRow(db.ctx, `SELECT undone FROM ffc_restore_requests WHERE id = $1`, id).Scan(&undone); err != nil {
		t.Fatal(err)
	}
	if undone {
		t.Fatal("expected the request row to remain not-undone after a refused undo")
	}
}

// Second independent review: force bypasses the ErrRestoreHasActivity refusal, for an admin who has already
// seen that error and decided to move the profile back anyway. Everything else UndoRestore checks must still
// apply - this only proves the activity check itself is the thing force skips, not a general bypass.
func TestUndoRestoreForcePostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRestoreRequestsTable(); err != nil {
		t.Fatal(err)
	}

	const newPID, oldPID = 900000423, 123459996
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 OR pid_b = $1`, oldPID)                                  //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1 OR old_profile_id = $2`, newPID, oldPID) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id IN ($1, $2)`, newPID, oldPID)                                    //nolint:errcheck
	}
	clean()
	defer clean()

	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, 'VDEE', '', '', '', 'UndoForce', now())`,
		newPID, 7700423); err != nil {
		t.Fatal(err)
	}

	since := time.Now().Add(-time.Hour)
	fc := common.CalcFriendCodeString(oldPID, "VDEE")
	result, err := db.SelfServiceRestore("UndoForce", since, fc, "203.0.113.11")
	if err != nil || !result.Success {
		t.Fatalf("setup restore failed: %+v %v", result, err)
	}

	var id int64
	if err := db.pool.QueryRow(db.ctx, `SELECT id FROM ffc_restore_requests WHERE new_profile_id = $1 AND status = 'success'`, newPID).Scan(&id); err != nil {
		t.Fatal(err)
	}

	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO match_results (pid_a, pid_b, team_a, team_b) VALUES ($1, $2, '{}', '{}')`, oldPID, 999); err != nil {
		t.Fatal(err)
	}

	// Without force, still refused - same as TestUndoRestoreRefusesWithActivityPostgres, confirming the activity
	// is still there before force is tried.
	if _, _, err := db.UndoRestore(id, false); !errors.Is(err, ErrRestoreHasActivity) {
		t.Fatalf("expected ErrRestoreHasActivity without force, got %v", err)
	}

	undoOldPID, undoNewPID, err := db.UndoRestore(id, true)
	if err != nil {
		t.Fatalf("UndoRestore with force failed: %v", err)
	}
	if undoOldPID != oldPID || undoNewPID != newPID {
		t.Fatalf("UndoRestore returned (%d, %d), want (%d, %d)", undoOldPID, undoNewPID, oldPID, newPID)
	}

	var currentPID uint32
	if err := db.pool.QueryRow(db.ctx, `SELECT profile_id FROM users WHERE user_id = $1`, uint64(7700423)).Scan(&currentPID); err != nil {
		t.Fatal(err)
	}
	if currentPID != newPID {
		t.Fatalf("expected the profile back at %d after a forced undo, got %d", newPID, currentPID)
	}
	var undone bool
	if err := db.pool.QueryRow(db.ctx, `SELECT undone FROM ffc_restore_requests WHERE id = $1`, id).Scan(&undone); err != nil {
		t.Fatal(err)
	}
	if !undone {
		t.Fatal("expected the request row to be marked undone after a forced undo")
	}

	// Second independent review, forced-undo follow-up: the row itself must say it was forced, independent of
	// whoever called UndoRestore remembering to pass that along anywhere else.
	var forced bool
	if err := db.pool.QueryRow(db.ctx, `SELECT forced FROM ffc_restore_requests WHERE id = $1`, id).Scan(&forced); err != nil {
		t.Fatal(err)
	}
	if !forced {
		t.Fatal("expected the request row to be marked forced after a forced undo")
	}

	// force never bypasses the other checks - a second undo of the same (now-undone) row is still refused.
	if _, _, err := db.UndoRestore(id, true); !errors.Is(err, ErrRestoreAlreadyUndone) {
		t.Fatalf("expected ErrRestoreAlreadyUndone even with force, got %v", err)
	}
}

// Live Postgres check of the SQLSTATE 23505 -> generic-rejection mapping (second review of 88fdb96): two
// different throwaway profiles under the *same console* (user_id), restored concurrently, lock different users
// rows so FOR UPDATE doesn't serialize them - both can pass the per-console "no success yet" check in the
// candidate query before either commits. The second one to reach the request-row INSERT must get a routine
// "restore_conflict" rejection, not a raw Postgres error bubbling up as a 500.
func TestSelfServiceRestoreUniqueViolationPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRestoreRequestsTable(); err != nil {
		t.Fatal(err)
	}

	since := time.Now().Add(-time.Hour)

	// Unlike the same-profile race (TestSelfServiceRestoreConcurrentPostgres), two different profiles aren't
	// serialized against each other by FOR UPDATE - exactly what makes this race possible in the first place
	// (the whole point of the fix) - but also means exact interleaving at the INSERT step can't be forced
	// deterministically from the outside. Retry with a fresh pair of IDs each time until the race is observed at
	// least once; every single iteration must still see no raw errors and never two successes, regardless of
	// whether that particular iteration happened to race.
	const maxAttempts = 40
	sawConflict := false
	for attempt := 0; attempt < maxAttempts && !sawConflict; attempt++ {
		userID := uint64(7700600 + attempt)
		newPID1 := uint32(900000600 + attempt*4)
		newPID2 := newPID1 + 1
		oldTarget1 := uint32(123461000 + attempt*4)
		oldTarget2 := oldTarget1 + 1

		ids := []uint32{newPID1, newPID2, oldTarget1, oldTarget2}
		clean := func() {
			for _, id := range ids {
				db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1 OR old_profile_id = $1`, id) //nolint:errcheck
			}
			for _, id := range ids {
				db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1`, id) //nolint:errcheck
			}
		}
		clean()
		defer clean()

		// Second row uses a different gsbrcd ('VDEP', not 'VDEE') - not because this race cares which game, but
		// because the new UNIQUE(user_id, gsbrcd) constraint (code audit of release 2dcfbc3, tier 2 item 7) now
		// rules out two rows sharing both. Two throwaway profiles on one console, each for a different game, is
		// the real scenario this exercises; two rows for the very same (user_id, gsbrcd) is exactly what that
		// same audit item's ON CONFLICT fix in login.go now prevents a login from ever creating again.
		for pid, row := range map[uint32]struct{ name, gsbrcd string }{
			newPID1: {"ConsoleA1", "VDEE"},
			newPID2: {"ConsoleA2", "VDEP"},
		} {
			if _, err := db.pool.Exec(db.ctx,
				`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, $3, '', '', '', $4, now())`,
				pid, userID, row.gsbrcd, row.name); err != nil {
				t.Fatal(err)
			}
		}

		results := make([]SelfServiceRestoreResult, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		run := func(i int, name string, target uint32, gsbrcd string) {
			defer wg.Done()
			results[i], errs[i] = db.SelfServiceRestore(name, since, common.CalcFriendCodeString(target, gsbrcd), "203.0.113.9")
		}
		wg.Add(2)
		go run(0, "ConsoleA1", oldTarget1, "VDEE")
		go run(1, "ConsoleA2", oldTarget2, "VDEP")
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("attempt %d, call %d errored (should have been a routine rejection): %v", attempt, i, err)
			}
		}

		successes, conflicts := 0, 0
		for _, r := range results {
			switch {
			case r.Success:
				successes++
			case r.Reason == "restore_conflict" || r.Reason == "no_matching_profile":
				// restore_conflict: this iteration raced, and it was handled gracefully - the property under
				// test. no_matching_profile: the per-console check in the candidate query itself already caught
				// it (one call fully committed before the other's candidate query even ran) - not a failure of
				// anything, just this iteration's timing not producing the race; try again.
				if r.Reason == "restore_conflict" && r.RequestID <= 0 {
					t.Fatalf("restore_conflict without the id of its request row: %+v", r)
				}
				conflicts++
			default:
				t.Fatalf("attempt %d: unexpected result: %+v", attempt, r)
			}
		}
		if successes != 1 {
			t.Fatalf("attempt %d: expected exactly one success, got %d (%+v)", attempt, successes, results)
		}
		for _, r := range results {
			if !r.Success && r.Reason == "restore_conflict" {
				sawConflict = true
			}
		}
	}
	if !sawConflict {
		t.Fatalf("the restore_conflict path was never observed in %d attempts - timing didn't cooperate; rerun or raise maxAttempts", maxAttempts)
	}
}

// The partial unique index itself refuses a second successful row for the same profile, independent of the
// application-level HasSuccessfulRestore check in SelfServiceRestore.
func TestRestoreRequestsSuccessIndexPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateRestoreRequestsTable(); err != nil {
		t.Fatal(err)
	}

	const newPID, newPID2, userID = 900000402, 900000403, 7700402
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id IN ($1, $2)`, newPID, newPID2) //nolint:errcheck
	}
	clean()
	defer clean()

	insert := func(oldPID, newPID uint32, userID uint64, status, reason string) error {
		var id int64
		return db.pool.QueryRow(db.ctx, queryInsertRestoreRequest, oldPID, newPID, userID, status, reason, "", "Nate", "2243-3829-9392").Scan(&id)
	}

	if err := insert(123456789, newPID, userID, "success", ""); err != nil {
		t.Fatal(err)
	}
	if err := insert(987654321, newPID, userID, "success", ""); err == nil {
		t.Fatal("expected the second successful row for the same profile to be refused by the unique index")
	}
	// A rejected row for the same profile is unaffected - only "success" rows are constrained.
	if err := insert(0, newPID, userID, "rejected", "already_restored"); err != nil {
		t.Fatalf("a rejected row should still be allowed: %v", err)
	}
	// Same console (user_id), a different profile: refused by the per-console unique index even though
	// new_profile_id differs.
	if err := insert(555555555, newPID2, userID, "success", ""); err == nil {
		t.Fatal("expected a second successful row for the same console (user_id) to be refused")
	}
}

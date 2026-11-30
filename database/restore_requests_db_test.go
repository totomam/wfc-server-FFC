package database

import (
	"os"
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
		pidNoMatch     = 900000411
		pidPlayed      = 900000412
		pidAmbig1      = 900000413
		pidAmbig2      = 900000414
		pidReserved    = 900000415
		pidInUse       = 900000416
		pidInUseTarget = 900000417 // the profile already sitting on the ID pidInUse's friend code decodes to
		pidTarget      = 900000418
		targetOldPID   = 123459999 // what pidTarget's friend code decodes to
	)
	ids := []uint32{pidNoMatch, pidPlayed, pidAmbig1, pidAmbig2, pidReserved, pidInUse, pidInUseTarget, pidTarget, targetOldPID}
	clean := func() {
		for _, id := range ids {
			db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1 OR old_profile_id = $1`, id) //nolint:errcheck
		}
		db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 OR pid_b = $1`, pidPlayed) //nolint:errcheck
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
	if r, err := db.SelfServiceRestore("NoOne", since, common.CalcFriendCodeString(1, "VDEE"), ""); err != nil || r.Reason != "no_matching_profile" {
		t.Fatalf("no match: %+v %v", r, err)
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

	// Two profiles share the same name: ambiguous.
	insertUser(pidAmbig1, 7700413, "Ambig")
	insertUser(pidAmbig2, 7700414, "Ambig")
	if r, err := db.SelfServiceRestore("Ambig", since, common.CalcFriendCodeString(1, "VDEE"), ""); err != nil || r.Reason != "ambiguous_profile" {
		t.Fatalf("ambiguous: %+v %v", r, err)
	}

	// Friend code decodes to a reserved-range ID (this server's own auto-assigned range).
	insertUser(pidReserved, 7700415, "Reserved")
	if r, err := db.SelfServiceRestore("Reserved", since, common.CalcFriendCodeString(1500000001, "VDEE"), ""); err != nil || r.Reason != "friend_code_in_reserved_range" {
		t.Fatalf("reserved range: %+v %v", r, err)
	}

	// Friend code decodes to an ID some other profile already has.
	insertUser(pidInUse, 7700416, "InUse")
	insertUser(pidInUseTarget, 123456780, "Other") // already sitting on the ID the friend code below decodes to
	if r, err := db.SelfServiceRestore("InUse", since, common.CalcFriendCodeString(pidInUseTarget, "VDEE"), ""); err != nil || r.Reason != "friend_code_in_use" {
		t.Fatalf("in use: %+v %v", r, err)
	}

	// The real success path.
	insertUser(pidTarget, 7700417, "Target")
	fc := common.CalcFriendCodeString(targetOldPID, "VDEE")
	r, err := db.SelfServiceRestore("Target", since, fc, "203.0.113.1")
	if err != nil || !r.Success || r.OldProfileID != targetOldPID || r.NewProfileID != pidTarget {
		t.Fatalf("success: %+v %v", r, err)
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

	const newPID = 900000402
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1`, newPID) //nolint:errcheck
	}
	clean()
	defer clean()

	insert := func(oldPID, newPID uint32, status, reason string) error {
		var id int64
		return db.pool.QueryRow(db.ctx, queryInsertRestoreRequest, oldPID, newPID, status, reason, "").Scan(&id)
	}

	if err := insert(123456789, newPID, "success", ""); err != nil {
		t.Fatal(err)
	}
	if err := insert(987654321, newPID, "success", ""); err == nil {
		t.Fatal("expected the second successful row for the same profile to be refused by the unique index")
	}
	// A rejected row for the same profile is unaffected - only "success" rows are constrained.
	if err := insert(0, newPID, "rejected", "already_restored"); err != nil {
		t.Fatalf("a rejected row should still be allowed: %v", err)
	}
}

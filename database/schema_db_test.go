package database

import (
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres check that UpdateTables backfills users.created_at to a clearly past date for rows that predate
// the column, never to "now" - a DEFAULT CURRENT_TIMESTAMP applied directly to the ADD COLUMN would stamp every
// pre-existing profile with the migration's own run time, making all of them look newly created (and therefore
// restorable, restore_requests.go) for the next 24 hours. Skipped unless FFC_TEST_PG=1; local db wwfc/CHANGEME@127.0.0.1.
func TestCreatedAtBackfillPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()

	const oldPID, newPID = 900000301, 900000302
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id BETWEEN 900000301 AND 900000309`) //nolint:errcheck
	}
	clean()
	defer clean()

	// A profile that already exists when the migration (re-)runs, simulated the same way a real pre-existing row
	// would look: created_at is NULL because the column didn't exist for it yet.
	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick) VALUES ($1, $2, 'VDEEJ', '', '', '')`,
		oldPID, 7700301); err != nil {
		t.Fatal(err)
	}
	db.UpdateTables() // make sure the column/default already exist, then force this row back to the "predates it" state
	if _, err := db.pool.Exec(db.ctx, `UPDATE users SET created_at = NULL WHERE profile_id = $1`, oldPID); err != nil {
		t.Fatal(err)
	}

	db.UpdateTables() // the migration under test: must backfill the NULL row, not leave or set it to "now"

	var oldCreatedAt time.Time
	if err := db.pool.QueryRow(db.ctx, `SELECT created_at FROM users WHERE profile_id = $1`, oldPID).Scan(&oldCreatedAt); err != nil {
		t.Fatal(err)
	}
	if time.Since(oldCreatedAt) < 24*time.Hour {
		t.Fatalf("pre-existing row backfilled to a recent time, want a clearly past date: %v", oldCreatedAt)
	}

	// Idempotency: running the migration again must not disturb the already-backfilled value.
	db.UpdateTables()
	var again time.Time
	if err := db.pool.QueryRow(db.ctx, `SELECT created_at FROM users WHERE profile_id = $1`, oldPID).Scan(&again); err != nil {
		t.Fatal(err)
	}
	if !again.Equal(oldCreatedAt) {
		t.Fatalf("re-running the migration changed an already-backfilled created_at: %v -> %v", oldCreatedAt, again)
	}

	// A profile created after the column/default exist gets a real, recent creation time.
	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick) VALUES ($1, $2, 'VDEEJ', '', '', '')`,
		newPID, 7700302); err != nil {
		t.Fatal(err)
	}
	var newCreatedAt time.Time
	if err := db.pool.QueryRow(db.ctx, `SELECT created_at FROM users WHERE profile_id = $1`, newPID).Scan(&newCreatedAt); err != nil {
		t.Fatal(err)
	}
	if time.Since(newCreatedAt) > time.Minute {
		t.Fatalf("newly inserted row did not get a recent created_at: %v", newCreatedAt)
	}
}

// TestUpdateUsersUserIDGsbrcdConstraintAddedWhenClean (code audit of release 2dcfbc3, tier 2 item 7): with no
// duplicate (user_id, gsbrcd) rows present, updateUsersUserIDGsbrcdConstraint adds the UNIQUE constraint (or
// confirms it's already there, idempotently) and sets usersUserIDGsbrcdUnique accordingly. Also checks the
// other indexes requested in the same audit item actually got created.
func TestUpdateUsersUserIDGsbrcdConstraintAddedWhenClean(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()

	old := usersUserIDGsbrcdUnique.Load()
	defer usersUserIDGsbrcdUnique.Store(old)

	usersUserIDGsbrcdUnique.Store(false)
	db.updateUsersUserIDGsbrcdConstraint()

	if !usersUserIDGsbrcdUnique.Load() {
		t.Fatal("expected the flag to be true when there are no duplicate (user_id, gsbrcd) rows")
	}

	var constraintExists bool
	if err := db.pool.QueryRow(db.ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = $1)`,
		usersUserIDGsbrcdConstraint).Scan(&constraintExists); err != nil {
		t.Fatal(err)
	}
	if !constraintExists {
		t.Fatal("expected the UNIQUE (user_id, gsbrcd) constraint to be present")
	}

	// The plain (user_id, gsbrcd) index duplicates the constraint's own index: dropped once the constraint exists.
	var plain bool
	if err := db.pool.QueryRow(db.ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_indexes WHERE schemaname = 'public' AND tablename = 'users' AND indexname = $1)`,
		usersUserIDGsbrcdPlainIndex).Scan(&plain); err != nil {
		t.Fatal(err)
	}
	if plain {
		t.Errorf("duplicate index %s still present next to the UNIQUE constraint", usersUserIDGsbrcdPlainIndex)
	}

	for _, indexName := range []string{
		"users_ng_device_id_gin_idx",
		"users_last_ip_address_idx",
		"users_has_ban_profile_id_idx",
		"users_last_ingamesn_idx",
	} {
		var exists bool
		if err := db.pool.QueryRow(db.ctx,
			`SELECT EXISTS(SELECT 1 FROM pg_indexes WHERE schemaname = 'public' AND tablename = 'users' AND indexname = $1)`,
			indexName).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Errorf("expected index %s to exist", indexName)
		}
	}

	// Idempotency: running it again must not error or change the outcome.
	db.updateUsersUserIDGsbrcdConstraint()
	if !usersUserIDGsbrcdUnique.Load() {
		t.Fatal("expected the flag to remain true after re-running the migration")
	}
}

// TestUpdateUsersUserIDGsbrcdConstraintSkippedOnDuplicates (code audit of release 2dcfbc3, tier 2 item 7): the
// migration must never fail outright on live data - if duplicate (user_id, gsbrcd) rows already exist, it must
// skip adding the constraint (logging why) rather than erroring, and usersUserIDGsbrcdUnique must reflect that
// so login.go's tryCreateGPCMUser falls back to its pre-fix behaviour instead of using ON CONFLICT (user_id,
// gsbrcd), which Postgres would otherwise reject outright for want of a matching constraint.
func TestUpdateUsersUserIDGsbrcdConstraintSkippedOnDuplicates(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	// db.Close() must run after the cleanup below (which still needs db.pool) - deferred first, so it's the
	// last of this function's defers to actually run (LIFO), same convention every other *_db_test.go in this
	// package uses for its own clean()/defer clean() pair.
	defer db.Close()

	// Drop the constraint if present (an earlier test, or an earlier run against this same database, may have
	// already added it) - this test needs to exercise the "duplicates exist" path regardless.
	if _, err := db.pool.Exec(db.ctx, `ALTER TABLE public.users DROP CONSTRAINT IF EXISTS `+usersUserIDGsbrcdConstraint); err != nil {
		t.Fatal(err)
	}

	const userID, gsbrcd = 88812340001, "VDEJ"
	var pid1, pid2 int64
	if err := db.pool.QueryRow(db.ctx,
		`INSERT INTO users (user_id, gsbrcd, password, email, unique_nick) VALUES ($1, $2, '', '', '') RETURNING profile_id`,
		userID, gsbrcd).Scan(&pid1); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(db.ctx,
		`INSERT INTO users (user_id, gsbrcd, password, email, unique_nick) VALUES ($1, $2, '', '', '') RETURNING profile_id`,
		userID, gsbrcd).Scan(&pid2); err != nil {
		t.Fatal(err)
	}
	defer func() {
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id IN ($1, $2)`, pid1, pid2) //nolint:errcheck
		// Now that the duplicate is gone, re-run the real migration so both the constraint and the flag end up
		// reflecting reality again for any other test that depends on them, rather than restoring whatever
		// (possibly stale) value the flag happened to hold before this test ran.
		db.updateUsersUserIDGsbrcdConstraint()
	}()

	usersUserIDGsbrcdUnique.Store(true) // start from true, so the test can tell the function actually set it false
	db.updateUsersUserIDGsbrcdConstraint()

	if usersUserIDGsbrcdUnique.Load() {
		t.Fatal("expected the flag to be false while duplicate (user_id, gsbrcd) rows exist")
	}

	var constraintExists bool
	if err := db.pool.QueryRow(db.ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = $1)`,
		usersUserIDGsbrcdConstraint).Scan(&constraintExists); err != nil {
		t.Fatal(err)
	}
	if constraintExists {
		t.Fatal("expected the UNIQUE (user_id, gsbrcd) constraint to not be added while duplicates exist")
	}
}

package database

import (
	"os"
	"sync"
	"testing"

	"wwfc/common"
)

// TestTryCreateGPCMUserFallback (code audit of release 2dcfbc3, tier 2 item 7): with usersUserIDGsbrcdUnique
// false (the constraint isn't present on this database - e.g. live duplicates haven't been cleaned up yet),
// tryCreateGPCMUser must behave exactly like the original check-then-insert code it replaces: create on first
// call, report "already exists" (created=false, no error) on a second call for the same (user_id, gsbrcd).
func TestTryCreateGPCMUserFallback(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()

	oldFlag := usersUserIDGsbrcdUnique.Load()
	defer usersUserIDGsbrcdUnique.Store(oldFlag)
	usersUserIDGsbrcdUnique.Store(false)

	const userID, gsbrcd = 88812350001, "VDEK"
	clean := func() { db.pool.Exec(db.ctx, `DELETE FROM users WHERE user_id = $1`, userID) } //nolint:errcheck
	clean()
	defer clean()

	user := User{UserId: userID, GsbrCode: gsbrcd}
	created, err := db.tryCreateGPCMUser(&user, 0, 0x12345678)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if !created {
		t.Fatal("expected the first call to create the row")
	}
	firstPID := user.ProfileId
	if firstPID == 0 {
		t.Fatal("expected a non-zero profile ID to be assigned")
	}

	user2 := User{UserId: userID, GsbrCode: gsbrcd}
	created2, err := db.tryCreateGPCMUser(&user2, 0, 0x12345678)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if created2 {
		t.Fatal("expected the second call to report the row already exists, not create another one")
	}

	var count int
	if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM users WHERE user_id = $1 AND gsbrcd = $2`, userID, gsbrcd).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected exactly one row for (%d, %s), got %d", userID, gsbrcd, count)
	}
}

// TestTryCreateGPCMUserOnConflict (code audit of release 2dcfbc3, tier 2 item 7): with usersUserIDGsbrcdUnique
// true, tryCreateGPCMUser uses INSERT ... ON CONFLICT (user_id, gsbrcd) - same observable behaviour as the
// fallback above (create once, "already exists" after), but through the atomic path.
func TestTryCreateGPCMUserOnConflict(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()

	oldFlag := usersUserIDGsbrcdUnique.Load()
	defer usersUserIDGsbrcdUnique.Store(oldFlag)
	// This path requires the real UNIQUE (user_id, gsbrcd) constraint to exist - ON CONFLICT (user_id, gsbrcd)
	// is rejected outright by Postgres otherwise. Make sure it's actually there rather than just setting the
	// flag true and hoping.
	db.updateUsersUserIDGsbrcdConstraint()
	if !usersUserIDGsbrcdUnique.Load() {
		t.Skip("the UNIQUE (user_id, gsbrcd) constraint isn't present on this database (see the skipped-on-duplicates test) - the ON CONFLICT path can't be exercised")
	}

	const userID, gsbrcd = 88812350002, "VDEK"
	clean := func() { db.pool.Exec(db.ctx, `DELETE FROM users WHERE user_id = $1`, userID) } //nolint:errcheck
	clean()
	defer clean()

	user := User{UserId: userID, GsbrCode: gsbrcd}
	created, err := db.tryCreateGPCMUser(&user, 0, 0x12345678)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if !created {
		t.Fatal("expected the first call to create the row")
	}
	if user.ProfileId == 0 {
		t.Fatal("expected a non-zero profile ID to be assigned")
	}

	user2 := User{UserId: userID, GsbrCode: gsbrcd}
	created2, err := db.tryCreateGPCMUser(&user2, 0, 0x12345678)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if created2 {
		t.Fatal("expected the second call to report the row already exists (ON CONFLICT DO NOTHING, zero rows), not create another one")
	}

	var count int
	if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM users WHERE user_id = $1 AND gsbrcd = $2`, userID, gsbrcd).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected exactly one row for (%d, %s), got %d", userID, gsbrcd, count)
	}
}

// TestTryCreateGPCMUserConcurrentRace (code audit of release 2dcfbc3, tier 2 item 7): the actual bug being
// fixed. Two concurrent first-time logins for the same (user_id, gsbrcd) must never both create a row - with
// the UNIQUE constraint and ON CONFLICT handling in place, exactly one must report created=true, the other
// created=false with no error, and the database must end up with exactly one row.
func TestTryCreateGPCMUserConcurrentRace(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()

	oldFlag := usersUserIDGsbrcdUnique.Load()
	defer usersUserIDGsbrcdUnique.Store(oldFlag)
	db.updateUsersUserIDGsbrcdConstraint()
	if !usersUserIDGsbrcdUnique.Load() {
		t.Skip("the UNIQUE (user_id, gsbrcd) constraint isn't present on this database (see the skipped-on-duplicates test) - the race this test guards against can't be exercised")
	}

	const maxAttempts = 20
	for attempt := 0; attempt < maxAttempts; attempt++ {
		userID := uint64(88812360000 + attempt)
		const gsbrcd = "VDEK"

		clean := func() { db.pool.Exec(db.ctx, `DELETE FROM users WHERE user_id = $1`, userID) } //nolint:errcheck
		clean()

		var wg sync.WaitGroup
		created := make([]bool, 2)
		errs := make([]error, 2)
		run := func(i int) {
			defer wg.Done()
			user := User{UserId: userID, GsbrCode: gsbrcd}
			created[i], errs[i] = db.tryCreateGPCMUser(&user, 0, 0x12345678)
		}
		wg.Add(2)
		go run(0)
		go run(1)
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("attempt %d, call %d: unexpected error: %v", attempt, i, err)
			}
		}

		createdCount := 0
		for _, c := range created {
			if c {
				createdCount++
			}
		}
		if createdCount != 1 {
			t.Fatalf("attempt %d: expected exactly one of the two concurrent calls to create the row, got %d (created=%v, errs=%v)", attempt, createdCount, created, errs)
		}

		var count int
		if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM users WHERE user_id = $1 AND gsbrcd = $2`, userID, gsbrcd).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("attempt %d: expected exactly one row in the database, got %d", attempt, count)
		}

		clean()
	}
}

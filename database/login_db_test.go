package database

import (
	"os"
	"sync"
	"testing"
	"time"

	"wwfc/common"
	"wwfc/logging"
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

// TestLoginUserToGPCMNameCollisionEvent (code audit of release 2dcfbc3, tier 3 item 8): a brand new throwaway
// profile sharing its in-game name with an existing, different profile must log an ffc_new_profile_name_collision
// event naming both profiles - previously this case was invisible, just another "Created new GPCM user" line.
func TestLoginUserToGPCMNameCollisionEvent(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()

	const existingPID, existingUserID = 900000550, 7700550
	const newUserID = 88812370001
	const gsbrcd, name = "VDEK", "SameNameAsBefore"

	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1 OR user_id = $2`, existingPID, newUserID) //nolint:errcheck
	}
	clean()
	defer clean()

	if _, err := db.pool.Exec(db.ctx,
		`INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at) VALUES ($1, $2, $3, '', '', '', $4, now())`,
		existingPID, existingUserID, gsbrcd, name); err != nil {
		t.Fatal(err)
	}

	// logging.Event dispatches callbacks via "go callback.Function(...)" (logging/event.go), so the callback
	// must hand its result back over a channel rather than a plain variable read right after the call.
	ch := make(chan map[string]any, 1)
	logging.RegisterEventCallback([]string{"ffc_new_profile_name_collision"}, func(eventType string, eventData map[string]any) {
		select {
		case ch <- eventData:
		default:
		}
	})

	user, err := db.LoginUserToGPCM(newUserID, gsbrcd, 0, false, 0x12345678, "203.0.113.1", name, false)
	if err != nil {
		t.Fatalf("LoginUserToGPCM: %v", err)
	}
	if !user.Created {
		t.Fatal("expected a brand new throwaway profile to be created")
	}

	var ev map[string]any
	select {
	case ev = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("expected an ffc_new_profile_name_collision event")
	}
	if ev["new_profile_id"] != user.ProfileId {
		t.Fatalf("expected new_profile_id=%d, got %v", user.ProfileId, ev["new_profile_id"])
	}
	if ev["existing_profile_id"] != uint32(existingPID) {
		t.Fatalf("expected existing_profile_id=%d, got %v", existingPID, ev["existing_profile_id"])
	}
	if ev["ingamesn"] != name {
		t.Fatalf("expected ingamesn=%q, got %v", name, ev["ingamesn"])
	}
}

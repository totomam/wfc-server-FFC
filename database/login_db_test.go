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
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer db.Close()

	oldFlag := usersUserIDGsbrcdUnique.Load()
	defer usersUserIDGsbrcdUnique.Store(oldFlag)
	usersUserIDGsbrcdUnique.Store(false)

	const userID, gsbrcd = 88812350001, "VDEK"
	clean := func() { db.pool.Exec(db.ctx, `DELETE FROM users WHERE user_id = $1`, userID) } //nolint:errcheck
	clean()
	defer clean()

	user := User{UserId: userID, GsbrCode: gsbrcd}
	created, err := db.tryCreateGPCMUser(&user, 0, 0x12345678, "")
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
	created2, err := db.tryCreateGPCMUser(&user2, 0, 0x12345678, "")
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
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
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
	created, err := db.tryCreateGPCMUser(&user, 0, 0x12345678, "")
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
	created2, err := db.tryCreateGPCMUser(&user2, 0, 0x12345678, "")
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
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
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
			created[i], errs[i] = db.tryCreateGPCMUser(&user, 0, 0x12345678, "")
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
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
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

// TestLoginUserToGPCMExistingPlayerSendsProfileID (review of 975a919, critical): an EXISTING player whose client
// sends a non-zero \profileid\ must log in exactly as before the ON CONFLICT change - the creation-only checks
// (reserved range, profile ID in use) never apply to an existing row - and an existing login must not consume a
// value from users_profile_id_seq. Run with the UNIQUE (user_id, gsbrcd) constraint present and absent.
//
//	(a) own profile ID >= 1e9            -> logs in with it, unchanged
//	(b) a different ID held by someone else -> logs in with its own ID (mismatch is only a warning)
//	(c) a lower, free ID                 -> logs in; as before, UpdateProfileID moves the row to that ID
func TestLoginUserToGPCMExistingPlayerSendsProfileID(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer db.Close()

	oldFlag := usersUserIDGsbrcdUnique.Load()
	defer usersUserIDGsbrcdUnique.Store(oldFlag)
	db.updateUsersUserIDGsbrcdConstraint()
	if !usersUserIDGsbrcdUnique.Load() {
		t.Fatal("the UNIQUE (user_id, gsbrcd) constraint must be present on the scratch database for this test")
	}

	const userID, gsbrcd, dev = 88812380001, "VDEK", 0x12345678
	const otherPID, otherUserID = 900000661, 7700661
	const lowerPID = 900000662

	seq := func() int64 {
		var v int64
		if err := db.pool.QueryRow(db.ctx, `SELECT last_value FROM users_profile_id_seq`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	for _, unique := range []bool{true, false} {
		usersUserIDGsbrcdUnique.Store(unique)
		clean := func() {
			db.pool.Exec(db.ctx, `DELETE FROM users WHERE user_id = $1 OR profile_id = ANY($2)`, userID, []uint32{otherPID, lowerPID}) //nolint:errcheck
		}
		clean()

		// Another player already holds otherPID.
		if _, err := db.pool.Exec(db.ctx, `INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick) VALUES ($1, $2, $3, '', '', '')`,
			otherPID, otherUserID, gsbrcd); err != nil {
			t.Fatal(err)
		}

		// First login creates the player with a sequence-assigned ID (>= 1e9 on the production sequence).
		first, err := db.LoginUserToGPCM(userID, gsbrcd, 0, false, dev, "203.0.113.2", "Player", false)
		if err != nil || !first.Created {
			t.Fatalf("unique=%v first login: created=%v err=%v", unique, first.Created, err)
		}
		ownPID := first.ProfileId
		if ownPID < 1900000000 {
			// Force the (a) case regardless of where this scratch sequence starts.
			ownPID = 1900000000 + uint32(userID%1000000)
			if _, err := db.pool.Exec(db.ctx, `UPDATE users SET profile_id = $1 WHERE user_id = $2 AND gsbrcd = $3`, ownPID, userID, gsbrcd); err != nil {
				t.Fatal(err)
			}
		}

		before := seq()
		cases := []struct {
			name    string
			sent    uint32
			wantPID uint32
		}{
			{"(a) own ID >= 1e9", ownPID, ownPID},
			{"(b) different ID in use", otherPID, ownPID},
			{"(c) lower free ID", lowerPID, lowerPID},
		}
		for _, c := range cases {
			u, err := db.LoginUserToGPCM(userID, gsbrcd, c.sent, false, dev, "203.0.113.2", "Player", false)
			if err != nil {
				t.Fatalf("unique=%v %s: existing player rejected: %v", unique, c.name, err)
			}
			if u.Created {
				t.Fatalf("unique=%v %s: an existing player must not get a new profile", unique, c.name)
			}
			if u.ProfileId != c.wantPID {
				t.Fatalf("unique=%v %s: profile %d, want %d", unique, c.name, u.ProfileId, c.wantPID)
			}
		}
		// Plain re-login (profileid 0) as well.
		if u, err := db.LoginUserToGPCM(userID, gsbrcd, 0, false, dev, "203.0.113.2", "Player", false); err != nil || u.Created {
			t.Fatalf("unique=%v re-login: created=%v err=%v", unique, u.Created, err)
		}
		if after := seq(); after != before {
			t.Fatalf("unique=%v: existing logins consumed profile IDs from the sequence (%d -> %d)", unique, before, after)
		}

		var count int
		if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM users WHERE user_id = $1 AND gsbrcd = $2`, userID, gsbrcd).Scan(&count); err != nil || count != 1 {
			t.Fatalf("unique=%v: expected one row, got %d (%v)", unique, count, err)
		}
		clean()
	}
}

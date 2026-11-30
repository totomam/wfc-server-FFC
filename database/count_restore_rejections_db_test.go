package database

import (
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// TestCountRestoreRejectionReasons (code audit of release 2dcfbc3, tier 3 item 8): "I can't tell why a restore
// was rejected" - this is the query behind the new admin endpoint that answers "how many of each reason". Each
// rejected row (status='rejected') must be counted under its own reason, success rows must not be counted at
// all, and a row older than "since" must not be counted.
func TestCountRestoreRejectionReasons(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()

	const newPID1, newPID2, newPID3, oldSuccessPID, tooOldPID = 900000600, 900000601, 900000602, 900000603, 900000604

	clean := func() {
		for _, pid := range []uint32{newPID1, newPID2, newPID3, oldSuccessPID, tooOldPID} {
			db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = $1`, pid) //nolint:errcheck
		}
	}
	clean()
	defer clean()

	insert := func(newPID uint32, status, reason string, createdAt time.Time) {
		if _, err := db.pool.Exec(db.ctx,
			`INSERT INTO ffc_restore_requests (old_profile_id, new_profile_id, new_user_id, status, reason, ip, ingame_name, friend_code, created_at)
VALUES (0, $1, $1, $2, $3, '', 'Nate', '0000-0000-0001', $4)`,
			newPID, status, reason, createdAt); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()
	since := now.Add(-24 * time.Hour)

	// This server's real ffc_restore_requests table can hold other rows (from other tests run in this same
	// window, or genuine production rows), so the assertions below are deltas against a baseline taken before
	// this test's own rows go in, not raw totals.
	before, err := db.CountRestoreRejectionReasons(since)
	if err != nil {
		t.Fatalf("CountRestoreRejectionReasons (baseline): %v", err)
	}

	insert(newPID1, "rejected", "invalid_friend_code", now.Add(-time.Hour))
	insert(newPID2, "rejected", "invalid_friend_code", now.Add(-2*time.Hour))
	insert(newPID3, "rejected", "ambiguous_profile", now.Add(-time.Hour))
	insert(oldSuccessPID, "success", "", now.Add(-time.Hour)) // must not be counted at all
	insert(tooOldPID, "rejected", "invalid_friend_code", now.Add(-48*time.Hour))

	after, err := db.CountRestoreRejectionReasons(since)
	if err != nil {
		t.Fatalf("CountRestoreRejectionReasons: %v", err)
	}

	if got := after["invalid_friend_code"] - before["invalid_friend_code"]; got != 2 {
		t.Fatalf("expected +2 invalid_friend_code (the 48h-old row must be excluded), got +%d (before=%d after=%d)", got, before["invalid_friend_code"], after["invalid_friend_code"])
	}
	if got := after["ambiguous_profile"] - before["ambiguous_profile"]; got != 1 {
		t.Fatalf("expected +1 ambiguous_profile, got +%d", got)
	}
	if _, ok := after["success"]; ok {
		t.Fatalf("a success row must never be counted as a rejection reason: %v", after)
	}
}

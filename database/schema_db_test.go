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

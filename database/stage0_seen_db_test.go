package database

import (
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres (FFC_TEST_PG=1; address from FFC_TEST_PG_ADDR (host:port, required)): ffc_stage0_seen keeps the first
// sighting, moves last_seen_at at most once an hour, keeps one row per console and game, and joins to profiles.
func TestStage0SeenPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	addr := testPGAddr(t)
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: addr, DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateStage0SeenTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateStage0SeenTable(); err != nil { // idempotent
		t.Fatal(err)
	}

	const uid, pid = 7700901, 900000901
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_stage0_seen WHERE user_id = $1`, uid) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE user_id = $1`, uid)           //nolint:errcheck
	}
	clean()
	defer clean()

	// A console without a profile here leaves nothing.
	if err := db.NoteStage0Seen(uid, "VDEE"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM ffc_stage0_seen WHERE user_id = $1`, uid).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d rows for an unknown console, %v", n, err)
	}
	const early = pid + 1 // a second save of the same console, only for this part
	if err := db.CreateUser(&User{ProfileId: early, UserId: uid, GsbrCode: "VDEEst0a", Email: "st0@nds", UniqueNick: "st0"}); err != nil {
		t.Fatal(err)
	}
	if err := db.NoteStage0Seen(uid, "VDEE"); err != nil {
		t.Fatal(err)
	}
	// Pretend the first sighting was two hours ago.
	if _, err := db.pool.Exec(db.ctx, `UPDATE ffc_stage0_seen SET first_seen_at = now() - interval '2 hours',
		last_seen_at = now() - interval '2 hours' WHERE user_id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	read := func() (first, last time.Time) {
		t.Helper()
		if err := db.pool.QueryRow(db.ctx, `SELECT first_seen_at, last_seen_at FROM ffc_stage0_seen WHERE user_id = $1 AND gamecd = 'VDEE'`,
			uid).Scan(&first, &last); err != nil {
			t.Fatal(err)
		}
		return
	}
	first0, last0 := read()

	if err := db.NoteStage0Seen(uid, "VDEE"); err != nil {
		t.Fatal(err)
	}
	first1, last1 := read()
	if !first1.Equal(first0) || !last1.After(last0) {
		t.Fatalf("after an old sighting: first %v -> %v, last %v -> %v", first0, first1, last0, last1)
	}
	if err := db.NoteStage0Seen(uid, "VDEE"); err != nil {
		t.Fatal(err)
	}
	if _, last2 := read(); !last2.Equal(last1) {
		t.Fatalf("last_seen_at moved within the hour: %v -> %v", last1, last2)
	}

	if err := db.NoteStage0Seen(uid, "VDEJ"); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM ffc_stage0_seen WHERE user_id = $1`, uid).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("rows per console: %d %v, want 2 (one per game)", rows, err)
	}

	db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1`, early) //nolint:errcheck
	// The per-profile query documented in stage0_seen.go.
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick)
		VALUES ($1, $2, 'VDEEabcd', '', '', '')`, pid, uid); err != nil {
		t.Fatal(err)
	}
	var got uint32
	if err := db.pool.QueryRow(db.ctx, `SELECT u.profile_id FROM users u
		JOIN ffc_stage0_seen s ON s.user_id = u.user_id AND u.gsbrcd LIKE s.gamecd || '%' WHERE u.user_id = $1`, uid).Scan(&got); err != nil || got != pid {
		t.Fatalf("per-profile join: %d %v", got, err)
	}
}

package database

import (
	"errors"
	"os"
	"strconv"
	"testing"

	"wwfc/common"

	"github.com/jackc/pgx/v5"
)

// A profile keeps at most 64 GameStats records.
func TestB167GameStatsRows(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	const pid, uid = 900000911, 7700911
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM gamestats_public_data WHERE profile_id = $1`, pid) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1`, pid)                 //nolint:errcheck
	}
	clean()
	defer clean()
	if err := db.CreateUser(&User{ProfileId: pid, UserId: uid, GsbrCode: "VDEEgs0a", Email: "gs0@nds", UniqueNick: "gs0"}); err != nil {
		t.Fatal(err)
	}
	for i := range 70 {
		_, err := db.CreateGameStatsPublicData(pid, strconv.Itoa(i), "3", "x")
		if i < 64 && err != nil || i >= 64 && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("row %d: %v", i, err)
		}
	}
	var n int
	if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM pg_indexes WHERE indexname = 'events_event_time_idx'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("index on events: %d, %v", n, err)
	}
}

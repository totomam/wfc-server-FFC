package database

import (
	"context"
	"os"
	"testing"

	"wwfc/common"
)

// A restored profile takes its Team Plaza team and the ratings it gave along; what the new id already has stays.
func TestRestoreMovesPlazaPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	ctx := context.Background()
	const from, to, other = 900000451, 900000452, 900000453
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	clean := func() {
		run(`DELETE FROM sake_records WHERE owner_id BETWEEN 900000451 AND 900000453`)
	}
	clean()
	defer clean()
	record := func(table string, id, owner int) {
		run(`INSERT INTO sake_records (game_id, table_id, record_id, owner_id, fields) VALUES (3026, $1, $2, $3, '{}')`, table, id, owner)
	}
	rate := func(id, rater int) {
		run(`INSERT INTO sake_ratings (game_id, table_id, record_id, rater_profile_id, rating) VALUES (3026, 'tbl_main_na', $1, $2, 100)`, id, rater)
	}
	record("tbl_main_na", 900451, from)
	record("tbl_main", 900452, from)
	record("tbl_main", 900453, to) // the new id has one there
	record("tbl_main_na", 900454, other)
	record("tbl_main_na", 900455, other)
	rate(900454, from)
	rate(900455, from)
	rate(900455, to) // rated by both
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := moveProfileRows(ctx, tx, from, to); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]int{900451: to, 900452: from, 900453: to, 900454: other} {
		var owner int
		if err := db.pool.QueryRow(ctx, `SELECT owner_id FROM sake_records WHERE record_id = $1 AND game_id = 3026`, id).Scan(&owner); err != nil || owner != want {
			t.Errorf("record %d belongs to %d, want %d (%v)", id, owner, want, err)
		}
	}
	for id, want := range map[int]int{900454: 1, 900455: 1} {
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM sake_ratings WHERE record_id = $1 AND rater_profile_id = $2`, id, to).Scan(&n); err != nil || n != want {
			t.Errorf("record %d: %d ratings of the new id (%v)", id, n, err)
		}
	}
}

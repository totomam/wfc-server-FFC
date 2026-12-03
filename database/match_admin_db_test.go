package database

import (
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// s138-online (live Postgres, FFC_TEST_PG=1): an abandon row past the timeout reads as forfeit with source abandon;
// void drops it from LoadMatches' counted statuses and closes pair_open; unvoid restores it.
func TestAdminVoidMatch(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	const a, b = 930000011, 930000012
	clean := func() {
		if _, err := db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 AND pid_b = $2`, a, b); err != nil {
			t.Fatal(err)
		}
	}
	clean()
	defer clean()
	defer seedReporter(t, &db, b)()
	id, err := db.StoreAbandon(b, a, time.Now().Add(-time.Minute))
	if err != nil || id == 0 {
		t.Fatal("abandon", id, err)
	}
	if _, err := db.pool.Exec(db.ctx, `UPDATE match_results SET created_at = created_at - interval '16 minutes', pair_open = true WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	get := func() AdminMatch {
		rows, err := db.LoadAdminMatches(a, 10)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		return rows[0]
	}
	m := get()
	if m.ID != id || m.Source != "abandon" || m.Stored != "single" || m.Status != "forfeit" || m.WinnerPid != a {
		t.Fatalf("%+v", m)
	}
	if prev, err := db.VoidMatch(id, "test void"); err != nil || prev != "single" {
		t.Fatal(prev, err)
	}
	if _, err := db.VoidMatch(id, ""); err != ErrMatchState {
		t.Fatal("void twice", err)
	}
	if _, err := db.VoidMatch(1<<40, ""); err != ErrNoMatch {
		t.Fatal("no row", err)
	}
	m = get()
	if m.Status != "void" || m.Stored != "void" || m.VoidPrev != "single" || m.VoidNote != "test void" {
		t.Fatalf("%+v", m)
	}
	var open bool
	db.pool.QueryRow(db.ctx, `SELECT pair_open FROM match_results WHERE id = $1`, id).Scan(&open)
	if open {
		t.Fatal("pair_open kept")
	}
	ms, err := db.LoadMatches(time.Time{}, time.Time{}, 100000)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ms {
		if x.ID == id && x.Status != "void" {
			t.Fatal("void row read as", x.Status)
		}
	}
	if st, err := db.UnvoidMatch(id); err != nil || st != "single" {
		t.Fatal(st, err)
	}
	if m = get(); m.Status != "forfeit" || m.VoidPrev != "" {
		t.Fatalf("%+v", m)
	}
}

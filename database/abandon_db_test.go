package database

import (
	"os"
	"testing"
	"time"

	"wwfc/common"
	"wwfc/ffcstats"
)

// s137 NET-35 follow-up (live Postgres, FFC_TEST_PG=1): an abandon row is stored only when the pair has no row since
// the group formed; it is a lone "single" row for the stayer that becomes a loss for the leaver after the timeout.
func TestStoreAbandon(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	const a, b = 930000001, 930000002
	clean := func() {
		if _, err := db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 AND pid_b = $2`, a, b); err != nil {
			t.Fatal(err)
		}
	}
	clean()
	defer clean()
	since := time.Now().Add(-5 * time.Minute)
	// Ops 2026-12-02: two stock consoles (neither ever reported) -> no abandon row.
	if id, err := db.StoreAbandon(b, a, since); err != nil || id != 0 {
		t.Fatal("abandon between two non-reporting clients", id, err)
	}
	defer seedReporter(t, &db, b)() // b is a reporting (modded) client from here on
	// A normally ended battle: a report exists since the group formed -> no abandon row.
	team := []byte(`[{"slot":0,"creature":102,"rank_index":2}]`)
	if _, err := db.StoreMatchReportDetail(MatchReport{PidA: a, PidB: b, WinnerPid: a, NameA: "A", NameB: "B", TeamA: team, TeamB: team,
		ReporterIsA: true, Raw: []byte{1}, PairSeen: true}); err != nil {
		t.Fatal(err)
	}
	if id, err := db.StoreAbandon(b, a, since); err != nil || id != 0 {
		t.Fatal("abandon after a report", id, err)
	}
	clean()
	// b dropped mid-battle, nobody reported -> one lone row: winner a, reporter a.
	id, err := db.StoreAbandon(b, a, since)
	if err != nil || id == 0 {
		t.Fatal("abandon", id, err)
	}
	if id2, err := db.StoreAbandon(b, a, since); err != nil || id2 != 0 {
		t.Fatal("second abandon of the same group", id2, err)
	}
	var winner, reporter int64
	var status, source string
	var seen bool
	if err := db.pool.QueryRow(db.ctx, `SELECT winner_pid, reporter_pid, status, source, pair_seen FROM match_results WHERE id = $1`, id).
		Scan(&winner, &reporter, &status, &source, &seen); err != nil {
		t.Fatal(err)
	}
	if winner != a || reporter != a || status != "single" || source != "abandon" || !seen {
		t.Fatal("row", winner, reporter, status, source, seen)
	}
	if _, err := db.pool.Exec(db.ctx, `UPDATE match_results SET created_at = created_at - interval '16 minutes' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	ms, err := db.LoadMatches(time.Time{}, time.Time{}, 100000)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.ID == id && (m.Status != ffcstats.StatusForfeit || m.WinnerPid != a) {
			t.Fatalf("after timeout: %+v", m)
		}
	}
}

// seedReporter: pid has sent one report before (a lone single row vs a third profile), so it counts as a reporting
// client (reportingPidSQL). Removed at the end of the test.
func seedReporter(t *testing.T, db *Connection, pid uint32) (undo func()) {
	t.Helper()
	const other = 930009999
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO match_results (pid_a, pid_b, winner_pid, team_a, team_b, status, reporter_pid)
VALUES ($1, $2, $1, '[]'::jsonb, '[]'::jsonb, 'single', $1)`, int64(pid), int64(other)); err != nil {
		t.Fatal(err)
	}
	return func() {
		db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 AND pid_b = $2`, int64(pid), int64(other))
	}
}

// Ops 2026-12-02: abandon rows already stored between two non-reporting clients stay in the table (admin list) but
// leave the leaderboard / h2h source (LoadMatches); one with a reporting side stays in.
func TestLoadMatchesSkipsStockAbandon(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	const a, b, c = 930000021, 930000022, 930000023
	ins := func(x, y uint32) int64 {
		var id int64
		if err := db.pool.QueryRow(db.ctx, `INSERT INTO match_results (pid_a, pid_b, winner_pid, team_a, team_b, status,
reporter_pid, pair_seen, source) VALUES ($1, $2, $2, '[]'::jsonb, '[]'::jsonb, 'single', $2, true, 'abandon') RETURNING id`,
			int64(x), int64(y)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	defer db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 AND pid_b IN ($2, $3)`, int64(a), int64(b), int64(c))
	stock := ins(a, b)
	defer seedReporter(t, &db, c)() // c had reported before its abandon row below
	if _, err := db.pool.Exec(db.ctx, `UPDATE match_results SET created_at = created_at - interval '1 hour' WHERE pid_a = $1 AND pid_b = 930009999`, int64(c)); err != nil {
		t.Fatal(err)
	}
	modded := ins(a, c)
	defer seedReporter(t, &db, b)() // b reports only AFTER the stock-era row: that row stays hidden
	ms, err := db.LoadMatches(time.Time{}, time.Time{}, 100000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, m := range ms {
		seen[m.ID] = true
	}
	if seen[stock] || !seen[modded] {
		t.Fatalf("stock abandon row listed %v, reporting-side abandon row listed %v", seen[stock], seen[modded])
	}
	rows, err := db.LoadAdminMatches(a, 10)
	if err != nil || len(rows) != 2 {
		t.Fatal("admin list keeps both rows", len(rows), err)
	}
}

// Ops review 2026-12-03: with the start-up migration not marked done, the first call reads the catalog (no lock) and,
// the columns being there, marks it done without any DDL.
func TestEnsureMatchColsCatalog(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	matchColsReady.Store(false)
	matchColsTried.Store(0)
	if err := db.ensureMatchCols(db.ctx); err != nil {
		t.Fatal(err)
	}
	if !matchColsReady.Load() || matchColsTried.Load() != 0 {
		t.Fatal("catalog check should mark the migration done without running it", matchColsReady.Load(), matchColsTried.Load())
	}
}

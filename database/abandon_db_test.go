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

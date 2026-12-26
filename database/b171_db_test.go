package database

import (
	"os"
	"testing"

	"wwfc/common"
)

// Login events go after two years; everything else stays.
func TestPurgeLoginHistoryPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	clean := func() { db.pool.Exec(db.ctx, `DELETE FROM events WHERE event_data ? 'b171'`) } //nolint:errcheck
	clean()
	defer clean()
	for _, e := range []string{"logged_in", "logged_out", "received_login_info", "ffc_self_restore", "group_joined"} {
		for _, days := range []int{LoginHistoryDays - 1, LoginHistoryDays + 1} {
			if _, err := db.pool.Exec(db.ctx, `INSERT INTO events (event_type, event_data, event_time) VALUES ($1, '{"b171":1}', now() - make_interval(days => $2))`, e, days); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, err := db.PurgeLoginHistory(); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	var left, logins int
	if err := db.pool.QueryRow(db.ctx, `SELECT count(*), count(*) FILTER (WHERE event_type IN ('logged_in', 'logged_out', 'received_login_info')) FROM events WHERE event_data ? 'b171'`).Scan(&left, &logins); err != nil || left != 7 || logins != 3 {
		t.Fatal(left, logins, err)
	}
	if n, err := db.PurgeLoginHistory(); err != nil || n != 0 {
		t.Fatal("again", n, err)
	}
}

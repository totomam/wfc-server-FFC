package database

import (
	"os"
	"testing"

	"wwfc/common"
)

// Batch 47 (live Postgres, FFC_TEST_PG=1): RecordNetwork stores, refreshes and expires a profile's network hashes.
func TestNetHistoryPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	addr := os.Getenv("FFC_TEST_PG_ADDR")
	if addr == "" {
		addr = "127.0.0.1"
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: addr, DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	const pid = 900000471
	clean := func() { db.pool.Exec(db.ctx, `DELETE FROM ffc_net_history WHERE profile_id = 900000471`) } //nolint:errcheck
	clean()
	defer clean()
	h1, h2 := []byte("0123456789abcdef"), []byte("fedcba9876543210")
	// The result is the history before this login (gpcm adds the login's own hash).
	set, err := db.RecordNetwork(pid, h1)
	if err != nil || len(set) != 0 {
		t.Fatalf("first: %v %d", err, len(set))
	}
	if set, err = db.RecordNetwork(pid, h1); err != nil || len(set) != 1 {
		t.Fatalf("same network again: %v %d", err, len(set))
	}
	if set, err = db.RecordNetwork(pid, h2); err != nil || len(set) != 1 {
		t.Fatalf("second network: %v %d", err, len(set))
	}
	if set, err = db.RecordNetwork(pid, nil); err != nil || len(set) != 2 {
		t.Fatalf("read only: %v %d", err, len(set))
	}
	// h1 last seen 31 days ago: gone at the next login.
	if _, err := db.pool.Exec(db.ctx, `UPDATE ffc_net_history SET last_seen = now() - interval '31 days' WHERE profile_id = $1 AND net = $2`, pid, h1); err != nil {
		t.Fatal(err)
	}
	if set, err = db.RecordNetwork(pid, nil); err != nil || len(set) != 1 || string(set[0]) != string(h2) {
		t.Fatalf("expired: %v %q", err, set)
	}
	var n int
	db.pool.QueryRow(db.ctx, `SELECT count(*) FROM ffc_net_history WHERE profile_id = $1`, pid).Scan(&n) //nolint:errcheck
	if n != 1 {
		t.Fatalf("expired row deleted: %d rows", n)
	}
	// Batch 48: a network seen for NetCrowded profiles is left out of the history (a shared carrier / Wi-Fi block).
	crowd := []byte("crowdcrowdcrowd!")
	db.pool.Exec(db.ctx, `DELETE FROM ffc_net_history WHERE net = $1`, crowd)       //nolint:errcheck
	defer db.pool.Exec(db.ctx, `DELETE FROM ffc_net_history WHERE net = $1`, crowd) //nolint:errcheck
	for k := int64(1); k < NetCrowded; k++ {
		if _, err := db.RecordNetwork(uint32(900000480+k), crowd); err != nil {
			t.Fatal(err)
		}
	}
	db.RecordNetwork(pid, crowd) //nolint:errcheck
	if set, err = db.RecordNetwork(pid, nil); err != nil || len(set) != 1 || string(set[0]) != string(h2) {
		t.Fatalf("crowded network not left out: %v %q", err, set)
	}
	db.pool.Exec(db.ctx, `DELETE FROM ffc_net_history WHERE net = $1 AND profile_id <> $2`, crowd, pid) //nolint:errcheck
	if set, err = db.RecordNetwork(pid, nil); err != nil || len(set) != 2 {
		t.Fatalf("no longer crowded: %v %d", err, len(set))
	}
	// Purge deletes old rows of every profile.
	if _, err := db.pool.Exec(db.ctx, `UPDATE ffc_net_history SET last_seen = now() - interval '40 days' WHERE profile_id = $1`, pid); err != nil {
		t.Fatal(err)
	}
	if got, err := db.PurgeNetHistory(); err != nil || got < 1 {
		t.Fatalf("purge: %v %d", err, got)
	}
}

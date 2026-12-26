package database

import (
	"os"
	"testing"

	"wwfc/common"
)

// A restore asked for from another network than the console's goes to the mods.
func TestB169OtherNetwork(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	const pid, uid = 900000921, 7700921
	clean := func() { db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1`, pid) } //nolint:errcheck
	clean()
	defer clean()
	if err := db.CreateUser(&User{ProfileId: pid, UserId: uid, GsbrCode: "VDEEon0a", Email: "on0@nds", UniqueNick: "on0"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		last, ip string
		other    bool
	}{{"192.0.2.7", "192.0.2.200", false}, {"192.0.2.7", "198.51.100.7", true}, {"", "198.51.100.7", false}, {"192.0.2.7", "", false}, {"192.0.2.7", "2001:db8::1", true}} {
		if _, err := db.pool.Exec(db.ctx, `UPDATE users SET last_ip_address = $2 WHERE profile_id = $1`, pid, c.last); err != nil {
			t.Fatal(err)
		}
		tx, err := db.pool.Begin(db.ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, err := otherNetwork(db.ctx, tx, pid, c.ip)
		_ = tx.Rollback(db.ctx)
		if err != nil || got != c.other {
			t.Errorf("%+v: %v %v", c, got, err)
		}
	}
}

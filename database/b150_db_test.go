package database

import (
	"testing"
	"time"
)

// Batch 150: a record that comes after the row corrects who left; without a vanished console, or with stats off, it stays.
func TestVanishedAfterRowPostgres(t *testing.T) {
	db := startRestoreTestDB(t)
	defer db.Close()
	const host, guest = 699150001, 699150002
	clean := func() { _, _ = db.pool.Exec(db.ctx, `DELETE FROM ffc_battles WHERE host_pid = $1`, host) }
	clean()
	defer clean()
	now, res := time.Now().UTC().Truncate(time.Second), 1
	for i, c := range []struct {
		was      string
		vanished uint32
		want     string
	}{{"host", guest, "guest"}, {"both", host, "host"}, {"host", 0, "host"}, {"", guest, ""}, {"guest", 42, "guest"}} {
		cookie := uint32(0x15000 + i)
		id, err := db.InsertBattle(Battle{HostPID: host, GuestPID: guest, MType: 3, ReservedAt: now, NatnegResult: &res, Connected: true, EndedAt: &now,
			WhoLeft: c.was, RelayState: RelayStateRelayed, NatnegCookie: cookie})
		if err != nil {
			t.Fatal(err)
		}
		if n, err := db.SetBattleRecordFile(cookie, guest, host, "r.jsonl.gz", c.vanished); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		var got string
		if err := db.pool.QueryRow(db.ctx, `SELECT who_left FROM ffc_battles WHERE id = $1`, id).Scan(&got); err != nil || got != c.want {
			t.Errorf("%q with %d: %q, want %q (%v)", c.was, c.vanished, got, c.want, err)
		}
	}
}

package database

import (
	"os"
	"strconv"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres check of the ops-batch read helpers. Skipped unless FFC_TEST_PG=1; local db wwfc/CHANGEME@127.0.0.1.
func TestFFCAdminViewsPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(2 * time.Second); err != nil {
		t.Fatal("ping:", err)
	}
	pids := []int64{900000501, 900000502, 900000503, 900000504}
	clean := func() {
		for _, p := range pids {
			db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1`, p) //nolint:errcheck
		}
	}
	clean()
	defer clean()
	ins := func(pid, uid int64, ip, name string) {
		if _, err := db.pool.Exec(db.ctx, `INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, last_ip_address, created_at)
			VALUES ($1, $2, $5, '', '', '', $3, $4, now())`, pid, uid, name, ip, "VDEE"+strconv.FormatInt(pid, 10)); err != nil {
			t.Fatal(err)
		}
	}
	ins(900000501, 7700501, "198.51.100.77", "Ann")
	ins(900000502, 7700501, "198.51.100.77", "Ann2")
	ins(900000503, 7700503, "198.51.100.77", "Bo")
	ins(900000504, 7700504, "", "Cy")

	if ok, err := db.ConsoleHasProfile(7700501); err != nil || !ok {
		t.Fatal("known console:", ok, err)
	}
	if ok, err := db.ConsoleHasProfile(7799999); err != nil || ok {
		t.Fatal("unknown console:", ok, err)
	}

	if !db.BanUser(900000503, true, time.Hour, "spam", "hidden", "test") {
		t.Fatal("ban")
	}
	if !db.BanUser(900000504, false, time.Hour, "old", "", "test") {
		t.Fatal("ban2")
	}
	if _, err := db.pool.Exec(db.ctx, `UPDATE users SET ban_expires = now() - interval '1 minute' WHERE profile_id = 900000504`); err != nil {
		t.Fatal(err)
	}
	bans, err := db.ListActiveBans(500)
	if err != nil {
		t.Fatal(err)
	}
	found := map[uint32]bool{}
	for _, b := range bans {
		found[b.ProfileID] = true
	}
	if !found[900000503] || found[900000504] {
		t.Fatalf("active bans: %+v", bans)
	}

	groups, err := db.ListAltGroups()
	if err != nil {
		t.Fatal(err)
	}
	var console, ip bool
	for _, g := range groups {
		has := map[uint32]bool{}
		for _, p := range g.Profiles {
			has[p.ProfileID] = true
		}
		if g.Basis == "console" && g.Key == "7700501" && has[900000501] && has[900000502] {
			console = true
		}
		if g.Basis == "ip" && has[900000501] && has[900000502] && has[900000503] {
			ip = true
			if g.Key == "198.51.100.77" {
				t.Fatal("IP leaked")
			}
		}
	}
	if !console || !ip {
		t.Fatalf("groups: console=%v ip=%v %+v", console, ip, groups)
	}
}

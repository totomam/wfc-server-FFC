package database

import (
	"testing"
	"time"
	"wwfc/common"
)

// Batch 104: playtime, leaderboard name, searches and network history follow a restored profile and its undo.
func TestHistoryFollowsRestorePostgres(t *testing.T) {
	db := startRestoreTestDB(t)
	defer db.Close()
	f := &restoreTestFixture{t: t, db: &db}
	const console, save, fresh, old = 4400001104001, "VDEE1041", 900001041, 123461041
	f.users = append(f.users, console)
	f.clean()
	defer f.clean()
	tables := []string{"ffc_playtime_daily WHERE profile_id", "ffc_lb_names WHERE profile_id", "ffc_net_history WHERE profile_id",
		"ffc_searches WHERE profile_id", "ffc_searches WHERE opponent_pid", "sake_ratings WHERE rater_profile_id", "sake_records WHERE owner_id"}
	wipe := func() {
		for _, q := range tables {
			if _, err := db.pool.Exec(db.ctx, "DELETE FROM "+q+" = ANY($1)", []int64{fresh, old}); err != nil {
				t.Fatal(err)
			}
		}
	}
	wipe()
	defer wipe()
	defer func() {
		_, _ = db.pool.Exec(db.ctx, "DELETE FROM sake_records WHERE record_id = 9001042 AND game_id = 3026")
	}()
	f.user(fresh, console, save, "Mover")
	for _, q := range []string{
		`INSERT INTO ffc_playtime_daily (profile_id, day, active_s) VALUES ($1, CURRENT_DATE, 0)`,
		`INSERT INTO ffc_lb_names (profile_id, name, updated_at) VALUES ($1, 'Mover', now())`,
		`INSERT INTO ffc_net_history (profile_id, net) VALUES ($1, 'testnet104')`,
		// Batch 145: a team, and a rating given to somebody else's.
		`INSERT INTO sake_records (game_id, table_id, record_id, owner_id, fields) VALUES (3026, 'tbl_main_na', 9001041, $1::bigint, '{}')`,
		`WITH other AS (INSERT INTO sake_records (game_id, table_id, record_id, owner_id, fields) VALUES (3026, 'tbl_main_na', 9001042, 900001042, '{}')
			ON CONFLICT DO NOTHING) SELECT $1::bigint`,
		`INSERT INTO sake_ratings (game_id, table_id, record_id, rater_profile_id, rating) VALUES (3026, 'tbl_main_na', 9001042, $1::bigint, 100)`,
	} {
		if _, err := db.pool.Exec(db.ctx, q, int64(fresh)); err != nil {
			t.Fatal(err)
		}
	}
	at := func(pid int64) (n int) {
		for _, q := range tables {
			var c int
			if err := db.pool.QueryRow(db.ctx, "SELECT count(*) FROM "+q+" = $1", pid).Scan(&c); err != nil {
				t.Fatal(err)
			}
			n += c
		}
		return
	}
	r, err := db.SelfServiceRestore("Mover", time.Now().Add(-time.Hour), common.CalcFriendCodeString(old, "VDEE"), "")
	if err != nil || !r.Success {
		t.Fatalf("%+v %v", r, err)
	}
	if at(old) != 5 || at(fresh) != 0 {
		t.Fatalf("after the restore: %d rows moved, %d left", at(old), at(fresh))
	}
	var id int64
	if err := db.pool.QueryRow(db.ctx, `SELECT id FROM ffc_restore_requests WHERE new_profile_id = $1 AND status = 'success'`, int64(fresh)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UndoRestore(id, false); err != nil { // what moved along doesn't block a mod's undo
		t.Fatal(err)
	}
	if at(old) != 0 || at(fresh) != 5 {
		t.Fatalf("after the undo: %d left, %d back", at(old), at(fresh))
	}
	// A restore target with a team or a rating of its own is still refused.
	for q, args := range map[string][]any{
		`UPDATE sake_records SET owner_id = $1::bigint WHERE owner_id = $2::bigint`:                 {int64(old), int64(fresh)},
		`UPDATE sake_ratings SET rater_profile_id = $1::bigint WHERE rater_profile_id = $2::bigint`: {int64(old), int64(fresh)},
	} {
		if _, err := db.pool.Exec(db.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
		if has, err := profileHasOtherTableData(db.ctx, db.pool, old); err != nil || !has {
			t.Errorf("%s: the target counts as free (%v)", q, err)
		}
		if _, err := db.pool.Exec(db.ctx, q, args[1], args[0]); err != nil {
			t.Fatal(err)
		}
	}
}

// Batch 104: a late failure changes only a fresh row without a result.
func TestLateNatnegFailurePostgres(t *testing.T) {
	db := startRestoreTestDB(t)
	defer db.Close()
	const a, b, cookie = 900001042, 900001043, 0xfedcba98
	wipe := func() { db.pool.Exec(db.ctx, `DELETE FROM ffc_battles WHERE host_pid = $1`, int64(a)) } //nolint:errcheck
	wipe()
	defer wipe()
	now := time.Now().UTC()
	add := func(ended time.Time, connected bool) int64 {
		var id int64
		if err := db.pool.QueryRow(db.ctx, `INSERT INTO ffc_battles (host_pid, guest_pid, mtype, reserved_at, connected, ended_at, end_reason, natneg_cookie)
			VALUES ($1, $2, 0, $3, $4, $5, 'disconnect', $6) RETURNING id`, int64(a), int64(b), ended.Add(-20*time.Second), connected, ended, int64(cookie)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	reason := func(id int64) (s string) {
		if err := db.pool.QueryRow(db.ctx, `SELECT end_reason FROM ffc_battles WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return
	}
	stale := add(now.Add(-time.Hour), false)
	if n, err := db.SetBattleNatnegFailed(cookie, a, b, 2, now); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	played, fresh := add(now.Add(-2*time.Second), true), add(now.Add(-time.Second), false)
	if n, err := db.SetBattleNatnegFailed(cookie, b, a, 2, now); err != nil || n != 1 { // either order
		t.Fatal(n, err)
	}
	if n, err := db.SetBattleNatnegFailed(cookie, a, b, 2, now); err != nil || n != 0 {
		t.Fatal("changed twice", n, err)
	}
	if reason(fresh) != "natneg_failed" || reason(played) != "disconnect" || reason(stale) != "disconnect" {
		t.Fatal(reason(fresh), reason(played), reason(stale))
	}
}

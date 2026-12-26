package database

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"wwfc/common"
)

// Batch 123 (pgx v5): the queries no other test runs. pgx v5 is stricter about types, and only a running query shows it.
func TestRemainingQueriesPostgres(t *testing.T) {
	db := startRestoreTestDB(t)
	defer db.Close()
	ok := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	const uid, pid = uint64(7712301), uint32(771230101)
	clean := func() {
		for _, q := range []string{`DELETE FROM users WHERE user_id IN (7712301, 7712302)`, `DELETE FROM events WHERE event_type = 'b123_test'`,
			`DELETE FROM gamestats_public_data WHERE profile_id = 771230101`, `DELETE FROM mario_kart_wii_sake WHERE pid IN (771230101, 771230102)`,
			`DELETE FROM sake_ratings WHERE rater_profile_id = 771230101`, `DELETE FROM sake_records WHERE game_id = 3026 AND table_id = 'b123'`} {
			_, err := db.pool.Exec(db.ctx, q)
			ok(q, err)
		}
	}
	clean()
	defer clean()

	// Events: every kind of value the callers put in.
	id, err := db.InsertEvent("b123_test", map[string]any{"profile_id": pid, "user_id": uid, "name": "ＡｂＣ \"x\"", "ok": true, "none": nil,
		"f": 1.5, "n": -3, "list": []uint32{1, 2}, "at": time.Now(), "m": map[string]any{"a": 1}, "e": []string{}})
	ok("event", err)
	var raw []byte
	var name string
	var back map[string]any
	ok("event back", db.pool.QueryRow(db.ctx, `SELECT event_data, event_data->>'name' FROM events WHERE id = $1`, id).Scan(&raw, &name))
	ok("event json", json.Unmarshal(raw, &back))
	if name != "ＡｂＣ \"x\"" || back["profile_id"] != float64(pid) || back["ok"] != true || back["none"] != nil || back["n"] != float64(-3) {
		t.Fatalf("event: %s", raw)
	}

	// A profile with a fixed id, and a login with device ids: an unknown id is added, a 0 is replaced.
	user := User{ProfileId: pid, UserId: uid, GsbrCode: "VDEEb123", Email: "b123@nds", UniqueNick: "b123"}
	ok("create", db.CreateUser(&user))
	if err := db.CreateUser(&user); err != ErrProfileIDInUse {
		t.Fatalf("create again: %v", err)
	}
	_, err = db.pool.Exec(db.ctx, `UPDATE users SET firstname = '', lastname = '', ng_device_id = '{0}', last_ip_address = '203.0.113.7' WHERE profile_id = $1`, int64(pid))
	ok("device 0", err)
	u, err := db.LoginUserToGPCM(uid, "VDEEb123", 0, false, 0x87654321, "203.0.113.7", "Toto", true)
	ok("login", err)
	if u.ProfileId != pid || len(u.NgDeviceId) != 1 || u.NgDeviceId[0] != 0x87654321 {
		t.Fatalf("login: %+v", u)
	}
	_, err = db.pool.Exec(db.ctx, `UPDATE users SET ng_device_id = '{}' WHERE profile_id = $1`, int64(pid))
	ok("no device", err)
	if u, err = db.LoginUserToGPCM(uid, "VDEEb123", 0, false, 0xfffffff1, "203.0.113.8", "ＡｂＣ", true); err != nil || len(u.NgDeviceId) != 1 {
		t.Fatalf("login with a new device: %+v %v", u, err)
	}
	p, found := db.GetProfile(pid)
	if !found || p.UserId != uid || p.LastIPAddress != "203.0.113.8" || p.LastInGameSn != "ＡｂＣ" {
		t.Fatalf("profile: %v %+v", found, p)
	}
	g, err := db.LoginUserToGameStats(uid, "VDEEb123")
	if err != nil || g.ProfileId != pid || len(g.NgDeviceId) != 1 || g.NgDeviceId[0] != 0xfffffff1 {
		t.Fatalf("gamestats login: %+v %v", g, err)
	}

	// Ban lookup, by profile and by address.
	if banned, err := db.BanUser(pid, true, time.Hour, "test", "hidden", "ops"); !banned || err != nil {
		t.Fatalf("ban: %v %v", banned, err)
	}
	tos, issued, expires, reason, bp, code, _, err := db.SearchUserBan(pid, 0xfffffff1, "203.0.113.8", "")
	if err != nil || !tos || reason != "test" || bp != pid || code != "VDEE" || expires.Sub(issued).Round(time.Minute) != time.Hour || time.Since(issued) > time.Minute {
		t.Fatalf("ban lookup: %v %v %v %q %d %q %v", tos, issued, expires, reason, bp, code, err)
	}
	if _, _, _, _, _, _, _, err = db.SearchUserBan(1, 0, "", ""); err == nil {
		t.Fatal("a ban for nobody")
	}

	// GameStats public data.
	at, err := db.CreateGameStatsPublicData(pid, "0", "3", `\a\1\b\é`)
	ok("gamestats insert", err)
	if time.Since(at) > time.Minute {
		t.Fatalf("gamestats time %v", at)
	}
	_, err = db.UpdateGameStatsPublicData(pid, "0", "3", "new")
	ok("gamestats update", err)
	if _, data, err := db.GetGameStatsPublicData(pid, "0", "3"); err != nil || data != "new" {
		t.Fatalf("gamestats: %q %v", data, err)
	}

	// Mario Kart Wii ghosts (upstream code, not used by FFC).
	ghost := append([]byte("RKGD"), bytes.Repeat([]byte{0, 0xff, 0x5c, 0x27}, 100)...)
	ok("ghost", db.InsertMarioKartWiiGhostFile(1, 2, 1000, int(pid), strings.Repeat("A", 108), ghost))
	ok("ghost again", db.InsertMarioKartWiiGhostFile(1, 2, 900, int(pid), strings.Repeat("A", 108), ghost))
	top, err := db.GetMarioKartWiiTopTenRankings(1, 2)
	if err != nil || len(top) == 0 {
		t.Fatalf("top ten: %v %v", top, err)
	}
	_, err = db.GetMarioKartWiiGhostData(2, 5000)
	ok("ghost data", err)
	_, file, err := db.GetMarioKartWiiStoredGhostData(1, 2)
	ok("stored ghost", err)
	if b, err := db.GetMarioKartWiiFile(file); err != nil || !bytes.Equal(b, ghost) {
		t.Fatalf("file: %x %v", b, err)
	}
	if b, err := db.GetMarioKartWiiGhostFile(2, 5000, int(pid)+1); err != nil || !bytes.Equal(b, ghost) {
		t.Fatalf("ghost file: %x %v", b, err)
	}

	// SAKE.
	_, err = db.pool.Exec(db.ctx, `INSERT INTO sake_records (game_id, table_id, record_id, owner_id, fields) VALUES (3026, 'b123', 5, 771230101, '{}')`)
	ok("record", err)
	if n, err := db.CountSakeRecordsOwned(3026, "b123", int32(pid)); err != nil || n != 1 {
		t.Fatalf("records owned: %d %v", n, err)
	}
	_, err = db.pool.Exec(db.ctx, `INSERT INTO sake_ratings (game_id, table_id, record_id, rater_profile_id, rating) VALUES (3026, 'b123', 5, 771230101, 4)`)
	ok("rating", err)
	if r, err := db.GetSakeMyRatings(3026, "b123", int32(pid), []int32{4, 5}); err != nil || len(r) != 1 || r[5] != 4 {
		t.Fatalf("ratings: %v %v", r, err)
	}
	if r, err := db.GetSakeMyRatings(3026, "b123", int32(pid), nil); err != nil || len(r) != 0 {
		t.Fatalf("ratings of nothing: %v %v", r, err)
	}
}

// Start stops the program when the database refuses it, as before (pgx v5 alone would connect at the first query).
func TestStartNeedsTheDatabase(t *testing.T) {
	db := startRestoreTestDB(t)
	db.Close()
	defer func() {
		if recover() == nil {
			t.Error("started with a wrong database")
		}
	}()
	x := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "no_such_database"})
	x.Close()
}

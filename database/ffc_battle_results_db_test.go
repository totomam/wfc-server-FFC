package database

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres (FFC_TEST_PG=1, see ffc_play_db_test.go). Batch 89: the new ffc_battles columns (NULL when unknown),
// the late record-file update by cookie, the Anyone rows kept out of the bot's battle feed, and ffc_battle_results:
// upsert idempotent on (record_file, idx), a changed row gets a new seq, paging by seq with the cap.
func TestBattleResultsPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	addr := testPGAddr(t)
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: addr, DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()

	const host, guest = 900000891, 900000892
	const file = "20261220-040123_900000891_900000892.jsonl.gz"
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_battles WHERE host_pid BETWEEN 900000891 AND 900000899`)                 //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_battle_results WHERE record_file LIKE '%_900000891_900000892.jsonl.gz'`) //nolint:errcheck
	}
	clean()
	defer clean()
	now := time.Now().UTC().Truncate(time.Second)
	res := 1

	// Unknown relay data stays NULL.
	plain, err := db.InsertBattle(Battle{HostPID: host + 2, GuestPID: guest, MType: 3, ReservedAt: now, NatnegResult: &res, Connected: true, EndedAt: &now, RelayState: "bogus"})
	if err != nil {
		t.Fatal(err)
	}
	var nulls bool
	if err := db.pool.QueryRow(db.ctx, `SELECT relay_state IS NULL AND fallback_why IS NULL AND natneg_cookie IS NULL AND record_file IS NULL FROM ffc_battles WHERE id = $1`,
		plain).Scan(&nulls); err != nil || !nulls {
		t.Fatal("unknown relay data not NULL", err)
	}
	// Known: written; the record file arrives later by cookie (either profile order).
	id, err := db.InsertBattle(Battle{HostPID: host, GuestPID: guest, MType: 3, ReservedAt: now, NatnegResult: &res, Connected: true, EndedAt: &now,
		RelayState: RelayStateFallback, FallbackWhy: "relay connection not up in time", NatnegCookie: 0xfedcba98})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := db.SetBattleRecordFile(0xfedcba98, guest, host, file, 0); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, _ := db.SetBattleRecordFile(0xfedcba98, guest, host, "again.jsonl.gz", 0); n != 0 {
		t.Fatal("a second file overwrote the first")
	}
	var state, why, rf string
	var cookie int64
	if err := db.pool.QueryRow(db.ctx, `SELECT relay_state, fallback_why, natneg_cookie, record_file FROM ffc_battles WHERE id = $1`, id).Scan(&state, &why, &cookie, &rf); err != nil ||
		state != RelayStateFallback || why == "" || cookie != 0xfedcba98 || rf != file {
		t.Fatal(state, why, cookie, rf, err)
	}
	link, ok, err := db.BattleForRecordFile(file)
	if err != nil || !ok || link.ID != id || link.HostPID != host || link.NatnegCookie == nil || *link.NatnegCookie != 0xfedcba98 {
		t.Fatal(link, ok, err)
	}
	if _, ok, _ := db.BattleForRecordFile("none.jsonl.gz"); ok {
		t.Fatal("found a missing file")
	}

	// Anyone sessions are recorded but not served in the bot's battle feed.
	anyone, err := db.InsertBattle(Battle{HostPID: host + 1, GuestPID: guest, MType: MTypeAnyone, ReservedAt: now, NatnegResult: &res, Connected: true, EndedAt: &now})
	if err != nil {
		t.Fatal(err)
	}
	bs, err := db.BattlesSince(plain-1, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if b.ID == anyone {
			t.Fatal("Anyone row in the bot feed")
		}
	}

	// Results.
	w := uint32(host)
	turns := 10
	r := BattleResult{SessionID: &id, Idx: 1, RecordFile: file, HostPID: host, HostRegion: "US", GuestPID: guest, GuestRegion: "JP", StartedAt: &now,
		TeamHost: json.RawMessage(`{"rows":[1,2,3]}`), WinnerPID: &w, EndType: EndKO, Turns: &turns, KOs: []int32{3, 1}, Dmg: []int32{900, 400},
		Flags: []string{"winner_guess"}, SimVersion: "ffc-replay 1.0", SimOK: true, ComputedAt: now}
	if ch, err := db.UpsertBattleResult(r); err != nil || !ch {
		t.Fatal(ch, err)
	}
	r2 := r
	r2.Idx, r2.EndType, r2.WinnerPID, r2.TeamHost, r2.Flags = 2, EndIncomplete, nil, nil, nil
	if ch, err := db.UpsertBattleResult(r2); err != nil || !ch {
		t.Fatal(ch, err)
	}
	r.ComputedAt = now.Add(time.Hour) // re-import, same content
	if ch, err := db.UpsertBattleResult(r); err != nil || ch {
		t.Fatal("unchanged re-import wrote", ch, err)
	}
	if _, err := db.UpsertBattleResult(BattleResult{RecordFile: file, Idx: 3, HostPID: host, GuestPID: guest, EndType: "won"}); err != ErrBadBattleResult {
		t.Fatal(err)
	}
	var before int64
	_ = db.pool.QueryRow(db.ctx, `SELECT COALESCE(min(seq), 0) - 1 FROM ffc_battle_results WHERE record_file = $1`, file).Scan(&before)
	rows, err := db.BattleResultsSince(before, 1)
	if err != nil || len(rows) != 1 || rows[0].Idx != 1 || rows[0].WinnerPID == nil || *rows[0].WinnerPID != host || string(rows[0].TeamHost) != `{"rows": [1, 2, 3]}` ||
		len(rows[0].KOs) != 2 || rows[0].Flags[0] != "winner_guess" || *rows[0].Turns != 10 || *rows[0].SessionID != id {
		t.Fatalf("%+v %v", rows, err)
	}
	first := rows[0].Seq
	r.EndType, r.WinnerPID = EndGiveUp, &w // a changed re-import: new seq
	if ch, err := db.UpsertBattleResult(r); err != nil || !ch {
		t.Fatal(ch, err)
	}
	rows, _ = db.BattleResultsSince(before, 500)
	if len(rows) != 2 || rows[0].Idx != 2 || rows[1].Idx != 1 || rows[1].Seq <= first || rows[1].EndType != EndGiveUp || rows[0].TeamHost != nil || len(rows[0].Flags) != 0 {
		t.Fatalf("%+v", rows)
	}
}

// Batch 198: results stored before their session get it when the session is stored (with the file, or when the file comes later);
// then they have a new seq and computed_at. The battle feed says which sessions have no recording. record_battles is kept.
func TestB198LateSessionPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	const host, guest = 900000895, 900000896
	files := []string{"20261230-040123_900000895_900000896.jsonl.gz", "20261230-050123_900000895_900000896.jsonl.gz"}
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_battles WHERE host_pid = 900000895`)                                     //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_battle_results WHERE record_file LIKE '%_900000895_900000896.jsonl.gz'`) //nolint:errcheck
	}
	clean()
	defer clean()
	now, one := time.Now().UTC().Truncate(time.Second), 1
	for _, f := range files {
		if _, err := db.UpsertBattleResult(BattleResult{Idx: 1, RecordFile: f, HostPID: host, GuestPID: guest, EndType: EndQuit, SimOK: true,
			RecordBattles: &one, ComputedAt: now.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(state, file string, cookie uint32) int64 {
		id, err := db.InsertBattle(Battle{HostPID: host, GuestPID: guest, MType: 3, ReservedAt: now, NatnegResult: &one, Connected: true, EndedAt: &now,
			RelayState: state, NatnegCookie: cookie, RecordFile: file})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	before, _ := db.BattleResultsSince(0, MaxBattleResultsPage)
	last := before[len(before)-1].Seq
	first := insert(RelayStateRelayed, files[0], 0x1981)
	second := insert(RelayStateRelayed, "", 0x1982)
	direct := insert(RelayStateNotSelected, "", 0x1983)
	if n, err := db.SetBattleRecordFile(0x1982, guest, host, files[1], 0); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	rs, err := db.BattleResultsSince(last, 10)
	if err != nil || len(rs) != 2 || rs[0].SessionID == nil || *rs[0].SessionID != first || rs[1].SessionID == nil || *rs[1].SessionID != second ||
		!rs[0].ComputedAt.After(now.Add(-time.Minute)) || rs[0].RecordBattles == nil || *rs[0].RecordBattles != 1 {
		t.Fatalf("%+v %v", rs, err)
	}
	bs, err := db.BattlesSince(first-1, 10)
	if err != nil || len(bs) != 3 || bs[0].NoRecord || bs[1].NoRecord || !bs[2].NoRecord || bs[2].ID != direct {
		t.Fatalf("%+v %v", bs, err)
	}
}

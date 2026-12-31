package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Older matches of two linked players come into their lists as casual ones, once, without a post; not the short, the banned,
// the ones on one account, the ones the poll hasn't reached, or the ones without a result.
func TestPastBattlesPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	serve := func(rs ...string) {
		fs.answers["/api/ffc/bot/battle_results"] = answer(200, `{"results":[`+strings.Join(rs, ",")+`]}`)
	}
	ctx := context.Background()
	fd.take()
	if _, err := s.pool.Exec(ctx, `DELETE FROM server_games; DELETE FROM matches`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(ctx, "battle_cursor", "7010"); err != nil {
		t.Fatal(err)
	}
	battle := func(id int64, host, guest string, secs int, banned bool) string {
		return fmt.Sprintf(`{"id":%d,"host_pid":5,"guest_pid":6,"host_discord":%q,"guest_discord":%q,"mtype":3,"started_at":"2026-12-20T01:00:00Z",
			"ended_at":"2026-12-20T01:30:00Z","duration_s":%d,"host_banned":%v}`, id, host, guest, secs, banned)
	}
	fs.answers["/api/ffc/bot/battles"] = answer(200, `{"battles":[`+strings.Join([]string{battle(7001, "111", "222", 900, false), battle(7002, "111", "", 900, false),
		battle(7003, "111", "111", 900, false), battle(7004, "111", "222", 60, false), battle(7005, "111", "222", 900, true),
		battle(7006, "222", "111", 900, false), battle(7011, "111", "222", 900, false)}, ",")+`]}`)
	var rs []string
	for k, id := range []int64{7001, 7002, 7003, 7004, 7005, 7011} {
		rs = append(rs, result(int64(k+1), id, 1, 5, 6, 5, "ko", "02:15"))
	}
	serve(append(rs, result(9, 7001, 2, 5, 6, 0, "incomplete", "02:15"))...)
	for run := range 2 {
		b.pastDue.Store(true)
		b.pastTick()
		if b.pastDue.Load() {
			t.Fatal("still due")
		}
		ms, err := s.AllMatches(ctx)
		if err != nil || len(ms) != 1 || ms[0].ID != 7001 || ms[0].Report.State != StateSkipped || ms[0].SkipReason != SkipCasual || ms[0].ServerSaw != "1-0-0-1-0-0" {
			t.Fatal(run, len(ms), err)
		}
	}
	if out := sent17(fd.take()); out != "" {
		t.Error("something was posted:", out)
	}
	if r, err := s.CasualRecord(ctx, "111"); err != nil || r != (Score{A: 1}) {
		t.Error(r, err)
	}
	ms, n, err := s.HistoryPage(ctx, "222", 0, 5)
	if err != nil || n != 1 || !strings.Contains(HistoryLine(ms[0], "222", ""), "casual · battles 0–1 · 1 without a sure winner") {
		t.Error(n, err)
	}
	if rt, err := s.Ratings(ctx); err != nil || len(rt) != 0 {
		t.Error("rated:", rt, err)
	}
	// The server's result comes later: added then.
	serve(result(1, 7006, 1, 6, 5, 6, "ko", "02:15"))
	b.pastDue.Store(true)
	b.pastTick()
	if m, err := s.Match(ctx, 7006); err != nil || m.ServerSaw != "0-1-0-0-0-0" {
		t.Error(m, err)
	}
	// A failure: due again, nothing half done.
	fs.answers["/api/ffc/bot/battles"] = answer(500, ``)
	b.pastDue.Store(true)
	b.pastTick()
	if !b.pastDue.Load() {
		t.Error("a failed run isn't tried again")
	}
}

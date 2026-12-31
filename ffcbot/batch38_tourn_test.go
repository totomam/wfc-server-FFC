package main

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Batch 38 (owner-approved, 2026-12-15). Database tests (…Postgres) need FFCBOT_TEST_PG.

func TestBatch38TournamentEventsPostgres(t *testing.T) {
	b, rd, fs, s := b17cBot(t)
	b38Clean(t, s)
	ctx := context.Background()
	omod := member("9", testModRole)
	b.onInteraction(b.s, tCreate(b, testOff, omod, tConf("Winter Cup", FormatDoubleElim, 3)))
	tr, err := s.ActiveTournament(ctx, testOff)
	if err != nil || tr == nil {
		t.Fatal(err)
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1001","name":"A","friend_code":"123456789012"}]}`)
	b.onInteraction(b.s, slash(testOff, member("1001"), "tournament", subOpt("join")))
	b.onInteraction(b.s, slash(testOff, member("1001"), "tournament", subOpt("join"))) // already in: not counted
	for k, id := range []string{"1002", "1003", "1004"} {
		_, _ = s.AddPlayer(ctx, tr.ID, id, 1099-float64(k))
	}
	// Check-in: two presses, one event.
	tr, _ = s.Tournament(ctx, tr.ID)
	tr.State = TStateCheckIn
	_ = s.SaveTournament(ctx, tr)
	for k := 0; k < 2; k++ {
		b.onInteraction(b.s, button(testOff, member("1002"), fmt.Sprintf("tci:%d", tr.ID)))
	}
	tr.State = TStateSignup
	_ = s.SaveTournament(ctx, tr)
	rd.take()
	b55Do(t, b, rd.take, tPress(b, testOff, omod, "st")) // batch 55: Yes on the prompt
	tr, _ = s.Tournament(ctx, tr.ID)
	if tr.State != TStateRunning {
		t.Fatal(tr.State, sent17(rd.take()))
	}
	ms, _ := s.TMatches(ctx, tr.ID)
	set := ms[0]
	// Set 1 (best of 3: first to 2 wins) is decided by two final sessions: 1-0 with a draw, then 1-0 (3 games).
	for k, x := range []struct {
		id  int64
		out string
		dur int
	}{{8001, sc(1, 0, 1), 600}, {8002, sc(1, 0, 0), 300}} {
		m := &Match{ID: x.id, A: set.A, B: set.B, APID: 5, BPID: 6, StartedAt: time.Now().Add(-time.Hour + time.Duration(k)*time.Minute),
			EndedAt: time.Now().Add(-30 * time.Minute), DurationS: x.dur}
		m.Report = Report{EndedAt: m.EndedAt, State: StateFinal, Outcome: x.out}
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMatchTournament(ctx, x.id, tr.ID, set.Key, false); err != nil {
			t.Fatal(err)
		}
		m.TID, m.TKey = tr.ID, set.Key
		b.mu.Lock()
		b.onTournamentSession(ctx, m, false)
		b.mu.Unlock()
	}
	if ms, _ := s.TMatches(ctx, tr.ID); ms[0].State != TMDone || ms[0].DecidedBy != "play" {
		t.Fatalf("%+v", ms[0])
	}
	// No-shows (the tick's decision function, called directly).
	ms, _ = s.TMatches(ctx, tr.ID)
	tr.NoShowMinutes = 15
	open := ms[1]
	open.ReadyA, open.PlayableAt = true, time.Now().Add(-time.Hour)
	b.noShow(ctx, tr, open, time.Now(), false)
	dbl := &TMatch{Key: 5, A: "x", B: "y", State: TMPlayable, PlayableAt: time.Now().Add(-time.Hour)}
	b.noShow(ctx, tr, dbl, time.Now(), false)
	rd.take()

	get := func(kind string) []map[string]any {
		d, err := s.EventData(ctx, kind, time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	tid := float64(tr.ID)
	if d := get(EventTSignup); len(d) != 1 || d[0]["tournament"] != tid {
		t.Fatal(d)
	}
	if d := get(EventTCheckIn); len(d) != 1 || d[0]["tournament"] != tid {
		t.Fatal(d)
	}
	started := get(EventTSetStarted)
	if len(started) < 2 || started[0]["tournament"] != tid || started[0]["round"] != float64(1) || started[0]["bracket"] != "W" {
		t.Fatal(started)
	}
	done := get(EventTSetDone)
	if len(done) != 1 || done[0]["games"] != float64(3) || done[0]["sessions"] != float64(2) || done[0]["play_s"] != float64(900) ||
		done[0]["set"] != float64(set.Key) || done[0]["open_min"] == nil {
		t.Fatal(done)
	}
	ns := get(EventTNoShow)
	if len(ns) != 2 || ns[0]["double"] != false || ns[1]["double"] != true {
		t.Fatal(ns)
	}
	var guilds int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM bot_events WHERE kind LIKE 't\_%' AND guild_id = $1`, testOff).Scan(&guilds)
	if guilds != len(started)+5 {
		t.Fatal("guild ids", guilds)
	}
	noIDs(t, s, "1001", "1002", "1003", "1004")
}

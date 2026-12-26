package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Batch 42 against the throwaway Postgres (FFCBOT_TEST_PG): a same console / same network session posts with the
// note and the same pings, goes final unrated; /mod rating allow-pair (any mod, mod log) makes the pair's next
// session rated; the established count, the scaled-change columns and the allow-list are stored; a transfer moves
// the allow-list.
func TestBatch42SameOriginPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DELETE FROM rating_allowed_pairs`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), `DELETE FROM rating_allowed_pairs`) })
	record := func(id int64, sameNet bool) {
		t.Helper()
		now := time.Now()
		if err := b.recordBattle(ctx, ServerBattle{ID: id, HostDiscord: "111", GuestDiscord: "222", HostPID: 5, GuestPID: 6,
			StartedAt: now.Add(-15 * time.Minute), EndedAt: now.Add(-time.Minute), DurationS: 840, SameNetwork: sameNet}); err != nil {
			t.Fatal(err)
		}
	}
	final := func(id int64) *Match {
		t.Helper()
		m, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		m.Report.State, m.Report.Outcome, m.Report.FinalAt = StateFinal, sc(2, 1, 0), time.Now()
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
		b.replay(ctx)
		m, _ = s.Match(ctx, id)
		return m
	}

	g.take()
	record(4200, false)
	plain := g.calls21()
	record(4201, true)
	flagged := g.calls21()
	if p1, p2 := battlePings(t, plain, "battles", "offb"), battlePings(t, flagged, "battles", "offb"); !reflect.DeepEqual(p1, p2) {
		t.Fatalf("pings changed: %v vs %v", p1, p2)
	}
	out := sentText(flagged)
	if !strings.Contains(out, SameOriginNote()) || strings.Contains(sentText(plain), "Won't be rated") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 4201); !m.SameOrigin {
		t.Fatal("same_origin not stored")
	}
	if m := final(4201); m.Rated || !m.Capped || m.CapKind != CapOrigin {
		t.Fatalf("%+v", m)
	}
	if m := final(4200); !m.Rated {
		t.Fatalf("plain session: %+v", m)
	}

	// Not a mod: refused. A mod: allowed, mod log.
	allow := groupOpt("rating", subOpt("allow-pair", userOpt("a", "222"), userOpt("b", "111")))
	b.onInteraction(b.s, slash(testMain, member("111"), "mod", allow))
	if strings.Contains(sentText(g.calls21()), "can now play rated") {
		t.Fatal("non-mod allowed a pair")
	}
	if ap, _ := s.AllowedPairs(ctx); len(ap) != 0 {
		t.Fatal(ap)
	}
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "mod", allow))
	calls := g.calls21()
	if out := sentText(calls); !strings.Contains(out, "can now play rated from one console or home Wi-Fi") ||
		len(callsTo(calls, "POST", "/channels/"+testModLog+"/messages")) != 1 {
		t.Fatal(out)
	}
	if ap, _ := s.AllowedPairs(ctx); !ap[pairKey("111", "222")] {
		t.Fatal(ap)
	}
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "mod", allow))
	if out := sentText(g.calls21()); !strings.Contains(out, "were already allowed") {
		t.Fatal(out)
	}
	record(4202, true)
	if out := sentText(g.calls21()); strings.Contains(out, "same console") {
		t.Fatal("allowed pair still gets the note:", out)
	}
	if m := final(4202); !m.Rated || m.Capped {
		t.Fatalf("allowed pair: %+v", m)
	}
	if m, _ := s.Match(ctx, 4201); m.Rated { // frozen: an allow doesn't flip a result players saw
		t.Fatalf("4201 flipped: %+v", m)
	}

	// The established count is stored with the rating; the board leaves both players out (1 opponent each).
	rs, err := s.Ratings(ctx)
	if err != nil || rs["111"].Opponents != 1 || rs["222"].Opponents != 1 {
		t.Fatalf("%+v %v", rs["111"], err)
	}
	if board, _ := b.visibleBoard(ctx, testMain, false); len(board) != 0 {
		t.Fatal(board)
	}

	// Remove: back to unrated for the next one.
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "mod", groupOpt("rating", subOpt("remove-pair", userOpt("a", "111"), userOpt("b", "222")))))
	if out := sentText(g.calls21()); !strings.Contains(out, "Removed") {
		t.Fatal(out)
	}
	if ap, _ := s.AllowedPairs(ctx); len(ap) != 0 {
		t.Fatal(ap)
	}

	// The allow-list follows a transfer and is dropped by /forget-me.
	if _, err := s.AllowPair(ctx, "111", "333", testMod, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.RewriteMember(ctx, "333", "444", false); err != nil {
		t.Fatal(err)
	}
	if ap, _ := s.AllowedPairs(ctx); !ap[pairKey("111", "444")] || ap[pairKey("111", "333")] {
		t.Fatal(ap)
	}
	if err := s.RewriteMember(ctx, "444", "forgotten-1", true); err != nil {
		t.Fatal(err)
	}
	if ap, _ := s.AllowedPairs(ctx); len(ap) != 0 {
		t.Fatal(ap)
	}
}

// Batch 42: the scaled-change columns and the deploy time (rules42_scale_from) are stored; a replay keeps history.
func TestBatch42ScaledColumnsPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	b.noPace = true
	base := time.Now().Add(-48 * time.Hour)
	id := int64(4300)
	ins := func(a, bb string, at time.Time) int64 {
		t.Helper()
		id++
		m := &Match{ID: id, A: a, B: bb, APID: 1, BPID: 2, StartedAt: at, EndedAt: at.Add(14 * time.Minute), DurationS: 840}
		m.Report = Report{State: StatePending, EndedAt: m.EndedAt}
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
		m.Report.State, m.Report.Outcome, m.Report.FinalAt = StateFinal, sc(1, 0, 0), at.Add(15*time.Minute)
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for k := 0; k < 5; k++ {
		ins("111", "o"+string(rune('a'+k)), base.Add(time.Duration(k)*time.Hour))
	}
	old := ins("111", "222", base.Add(10*time.Hour)) // before the deploy: never scaled
	b.replay(ctx)
	from, _ := s.Meta(ctx, rules42ScaleFromKey)
	if from == "" {
		t.Fatal("scale-from not set")
	}
	if m, _ := s.Match(ctx, old); m.NewSide != "" || !m.Rated {
		t.Fatalf("history rewritten: %+v", m)
	}
	newer := ins("111", "333", time.Now().Add(time.Minute)) // after the deploy
	b.replay(ctx)
	m, _ := s.Match(ctx, newer)
	if m.NewSide != "b" || m.NewOpps != 0 || m.NewNeed != 5 || !m.Rated {
		t.Fatalf("%+v", m)
	}
	if e := ResultCard(m, "Nate", "Tyra"); !strings.Contains(e.Description, "Smaller change: Tyra is new (0 of 5 different opponents played)") {
		t.Fatal(e.Description)
	}
	rs, _ := s.Ratings(ctx)
	if rs["111"].Opponents != 7 {
		t.Fatal(rs["111"])
	}
	if board, _ := b.visibleBoard(ctx, testMain, false); len(board) != 1 || board[0].DiscordID != "111" {
		t.Fatal(board)
	}
}

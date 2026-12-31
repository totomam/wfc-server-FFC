package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// "I won" with a clear server score of the same winner is that score: when it is said, when the results come later, and in a
// match both have finished with it. Not with another winner, or in a set.
func TestFitExact(t *testing.T) {
	for _, c := range []struct {
		saw, said, want string
		tid             int64
	}{
		{"3-2-0-0-0-0", "s1-0-0", "s3-2-0", 0},
		{"3-2-0-0-0-0", "s1-0-0/A", "s3-2-0/A", 0},
		{"2-2-1-0-0-0", "s0-0-1", "s2-2-1", 0},
		{"3-2-0-0-0-0", "s0-1-0", "s0-1-0", 0},
		{"3-2-0-0-0-0", "s2-1-0", "s2-1-0", 0},
		{"3-2-0-0-1-0", "s1-0-0", "s4-2-0", 0}, // a give-up, from before batch 198
		{"3-2-0-1-0-0", "s1-0-0", "s1-0-0", 0},
		{"3-2-0-0-0-0", ClaimDNF, ClaimDNF, 0},
		{"3-2-0-0-0-0", "", "", 0},
		{"3-2-0-0-0-0", "s1-0-0", "s1-0-0", 5},
	} {
		m := saw172(c.saw)
		m.TID = c.tid
		if got := m.fitClaim(c.said); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestExactScorePostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	m, err := s.Match(ctx, 9002) // both said "I won" / "They won" before the results came
	if err != nil {
		t.Fatal(err)
	}
	m.Report.ClaimA, m.Report.ClaimB, m.Report.Outcome, m.Report.FinalBy = "s1-0-0", "s1-0-0", "s1-0-0", "players"
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	serve(result(1, 9002, 1, 5, 6, 5, "ko", "02:15"), result(2, 9002, 2, 5, 6, 5, "ko", "02:15"), result(3, 9002, 3, 5, 6, 6, "ko", "02:15"),
		result(4, 9003, 1, 5, 6, 5, "ko", "02:15"), result(5, 9003, 2, 5, 6, 5, "ko", "02:15"))
	*now = time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	b.pollBattles()
	b.pollServerResults()
	b.checkServerResults()
	if m, _ = s.Match(ctx, 9002); m.Report.Outcome != "s2-1-0" || m.Report.FinalBy != "players" || !m.Rated {
		t.Errorf("final before: %+v rated %v", m.Report, m.Rated)
	}
	if agree, differ, err := s.ServerProof(ctx); err != nil || agree != 1 || differ != 0 {
		t.Error(agree, differ, err)
	}
	fd.take()
	b.onInteraction(b.s, button(testMain, member("222"), "ux:q:9003:lost:none"))
	if out := sent17(fd.take()); !strings.Contains(out, "Saved: you 0, them 2 (the exact score, from the game server).") {
		t.Error(out)
	}
	if m, _ = s.Match(ctx, 9003); m.Report.ClaimB != "s2-0-0" || m.Report.State != StateWaiting {
		t.Errorf("%+v", m.Report)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "ux:q:9003:won:none"))
	if m, _ = s.Match(ctx, 9003); m.Report.State != StateFinal || m.Report.Outcome != "s2-0-0" {
		t.Errorf("%+v", m.Report)
	}
}

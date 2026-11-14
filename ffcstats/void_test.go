package ffcstats

import (
	"testing"
	"time"
)

// s138-online: a voided row never counts (no status list selects it, "all" included) and never becomes a forfeit.
func TestVoidNeverCounts(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	old := now.Add(-time.Hour)
	ms := []Match{
		{ID: 1, PidA: 1, PidB: 2, WinnerPid: 1, Status: "confirmed", CreatedAt: old},
		{ID: 2, PidA: 1, PidB: 2, WinnerPid: 2, Status: StatusVoid, Reporter: 2, PairSeen: true, CreatedAt: old},
		{ID: 3, PidA: 1, PidB: 2, WinnerPid: 2, Status: "single", Reporter: 2, PairSeen: true, CreatedAt: old},
	}
	got := ApplyForfeits(ms, 15*time.Minute, now)
	if got[1].Status != StatusVoid || got[2].Status != StatusForfeit {
		t.Fatal(got[1].Status, got[2].Status)
	}
	for _, st := range [][]string{nil, {"confirmed"}, {"confirmed", "single", "mismatch"}, {StatusVoid}} {
		for _, m := range Filter(got, nil, time.Time{}, time.Time{}, st) {
			if m.Status == StatusVoid {
				t.Fatal("void counted with", st)
			}
		}
	}
	lb := Leaderboard(Filter(got, nil, time.Time{}, time.Time{}, nil), 0)
	wins := map[uint32]int{}
	for _, p := range lb {
		wins[p.Pid] = p.Wins
	}
	if wins[1] != 1 || wins[2] != 1 {
		t.Fatal(lb)
	}
}

package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// Batch 14 on a THROWAWAY Postgres (FFCBOT_TEST_PG; wiped): MatchesStartedSince for the integrity summary, the
// status embed's meta keys, and the season view from stored final sessions (no schema change).
func TestBatch14Postgres(t *testing.T) {
	url := os.Getenv("FFCBOT_TEST_PG")
	if url == "" {
		t.Skip("FFCBOT_TEST_PG not set")
	}
	ctx := context.Background()
	s, err := OpenStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tb := range []string{"posts", "matches", "ratings", "meta"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(id int64, a, b string, at time.Time, state string) *Match {
		m := &Match{ID: id, A: a, B: b, APID: 1, BPID: 2, MType: 3, StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
		m.Report.State = state
		return m
	}
	for _, m := range []*Match{mk(1, "x", "y", t0.Add(-10*24*time.Hour), StatePending), mk(2, "x", "y", t0.Add(-time.Hour), StatePending),
		mk(3, "x", "z", t0, StateSkipped)} {
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := s.MatchesStartedSince(ctx, t0.Add(-7*24*time.Hour))
	if err != nil || len(ms) != 2 || ms[0].ID != 2 || ms[1].ID != 3 {
		t.Fatal(err, ms)
	}
	if r := Integrity(ms, IntegritySummary{}.Thresholds()); r.Sessions != 1 {
		t.Fatal("skipped session counted", r)
	}
	// Status embed ids live in meta: the Store is the status kv.
	var store kv = s
	if err := store.SetMeta(ctx, "status_channel:g", "c1"); err != nil {
		t.Fatal(err)
	}
	if v, err := store.Meta(ctx, "status_channel:g"); err != nil || v != "c1" {
		t.Fatal(v, err)
	}
	// Season view from the stored finals: final both sessions, replay, then the in-memory views.
	for _, id := range []int64{1, 2} {
		m, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		m.Report.Answer(ClaimA, sc(2, 0, 0), m.EndedAt.Add(time.Hour))
		m.Report.Answer(ClaimB, sc(2, 0, 0), m.EndedAt.Add(time.Hour))
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	finals, err := s.FinalMatches(ctx)
	if err != nil || len(finals) != 2 {
		t.Fatal(err, finals)
	}
	players, deltas := ReplayWith(ratedInputs(finals), defaultServerDay)
	if _, err := s.SaveReplay(ctx, players, deltas, finals); err != nil {
		t.Fatal(err)
	}
	season := SeasonRatings(ratedInputs(finals), deltas, Season{N: 9, Start: t0.Add(-2 * time.Hour), End: t0.Add(time.Hour)}, defaultServerDay)
	if season["x"] == nil || season["x"].Rated != 1 || players["x"].Rated != 2 || season["x"].Peak <= 1000 {
		t.Fatalf("%+v %+v", season["x"], players["x"])
	}
}

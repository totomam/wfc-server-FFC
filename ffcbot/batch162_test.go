package main

import (
	"context"
	"testing"
	"time"
)

// A correction of a final match keeps the day it became final; settling an open one is final now.
func TestB162CorrectionKeepsFinalAt(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -20)
	r := Report{EndedAt: old, State: StateFinal, Outcome: "s1-0-0", FinalAt: old, FinalBy: "players"}
	if !r.SetScore("s0-1-0", "9", now) || r.Outcome != "s0-1-0" || !r.FinalAt.Equal(old) || r.FinalBy != "mod:9" {
		t.Errorf("corrected: %+v", r)
	}
	r = Report{EndedAt: now.Add(-time.Hour), State: StateDisputed}
	if !r.SetScore("s0-1-0", "9", now) || !r.FinalAt.Equal(now) {
		t.Errorf("settled: %+v", r)
	}
}

// Deleting a mod's data also takes their id out of the tournament results they decided.
func TestB162ForgetModDecidedBy(t *testing.T) {
	ctx := context.Background()
	s, err := OpenStore(ctx, testPGURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var id int64
	if err := s.pool.QueryRow(ctx, `INSERT INTO tournaments (guild_id, name, format, best_of, rated, created_by)
		VALUES ('1','b162','single',1,false,'900000000000000009') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	defer s.pool.Exec(ctx, `DELETE FROM tournaments WHERE id = $1`, id) //nolint:errcheck
	if _, err := s.pool.Exec(ctx, `INSERT INTO tournament_matches (tournament_id, key, bracket, round, state, decided_by)
		VALUES ($1, 1, 'W', 1, 'done', 'mod:900000000000000009')`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.RewriteMember(ctx, "900000000000000009", "forgotten-abc", true); err != nil {
		t.Fatal(err)
	}
	var by string
	if err := s.pool.QueryRow(ctx, `SELECT decided_by FROM tournament_matches WHERE tournament_id = $1`, id).Scan(&by); err != nil || by != "mod:forgotten-abc" {
		t.Fatalf("%q %v", by, err)
	}
}

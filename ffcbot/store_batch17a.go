package main

import (
	"context"
	"time"
)

// Batch 17a queries. No schema change: they read the existing matches and member_ranks tables.

// ShortMatchesSince: player id's sessions since `since` that were too short to post (skipped, skip_reason "short";
// rows from before skip_reason existed have ”). The bot only stores sessions between two linked players, so
// these are the short ones against linked players.
func (s *Store) ShortMatchesSince(ctx context.Context, id string, since time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM matches WHERE state = 'skipped' AND skip_reason IN ('', 'short')
		AND (a_discord = $1 OR b_discord = $1) AND started_at >= $2`, id, since).Scan(&n)
	return n, err
}

// LevelsNow: every member's level in season (from the last level sync, member_ranks; the highest over servers).
func (s *Store) LevelsNow(ctx context.Context, season int) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, max(rank) FROM member_ranks WHERE season = $1 GROUP BY discord_id`, season)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var r int
		if err := rows.Scan(&id, &r); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// FinalCountsSince: per player, the final matches (any result, but not those taken out) started since `since`.
func (s *Store) FinalCountsSince(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `WITH f AS (SELECT a_discord, b_discord FROM matches WHERE state = 'final' AND started_at >= $1
		AND NOT (outcome = 'dnf' AND (contest_state <> '' OR final_by LIKE 'mod:%')))
		SELECT id, count(*) FROM (SELECT a_discord AS id FROM f UNION ALL SELECT b_discord FROM f) x GROUP BY id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

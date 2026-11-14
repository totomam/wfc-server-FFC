package database

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v4"
)

// Abandoned matches (ffc-decomp s137-online, NET-35 follow-up; qr2/leave.go, nas/dls_abandon.go). When one console
// leaves a 2-player FFC match group first and no report of that pair arrived since the group formed, the server
// stores a lone "single" row for the player who stayed (reporter = stayer, winner = stayer, pair_seen = true,
// source = "abandon", no raw report, empty teams). After the forfeit timeout ffcstats.ApplyForfeits counts it as a
// loss for the leaver (human decision 2026-11-10: a quit counts as a loss), exactly as a lone report would.

const (
	queryAddSource = `ALTER TABLE public.match_results ADD COLUMN IF NOT EXISTS source character varying NOT NULL DEFAULT ''`
	// One statement: no row of the pair since the group formed (any status, either reporter) -> insert, else nothing.
	queryInsertAbandon = `INSERT INTO match_results (pid_a, pid_b, winner_pid, team_a, team_b, status, pair_open, reporter_pid,
pair_seen, source)
SELECT $1, $2, $3, '[]'::jsonb, '[]'::jsonb, 'single', false, $3, true, 'abandon'
WHERE NOT EXISTS (SELECT 1 FROM match_results WHERE pid_a = $1 AND pid_b = $2
AND created_at >= CURRENT_TIMESTAMP - make_interval(secs => $4))
RETURNING id`
)

// StoreAbandon stores the lone row for stayer when leaver left the match group first (since = group creation time).
// Returns the new row id, or 0 when the pair already has a row since the group formed (a normal battle end: both
// consoles reported before leaving) or a leaver/stayer is 0.
func (c *Connection) StoreAbandon(leaver, stayer uint32, since time.Time) (int64, error) {
	if leaver == 0 || stayer == 0 || leaver == stayer {
		return 0, nil
	}
	if _, err := c.pool.Exec(c.ctx, queryAddSource); err != nil {
		return 0, err
	}
	a, b := leaver, stayer
	if a > b {
		a, b = b, a
	}
	secs := time.Since(since).Seconds() + 1
	var id int64
	err := c.pool.QueryRow(c.ctx, queryInsertAbandon, int64(a), int64(b), int64(stayer), secs).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

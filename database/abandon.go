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
//
// Ops audit 2026-12-02: stock games send no report, so between two stock consoles every match became an abandon row
// (58 of 59 rows) and the player who left the group first got a loss: noise, and gameable by lingering. An abandon
// row is now stored only when at least one side is a reporting client (reportingPidSQL), and LoadMatches leaves out
// older abandon rows where neither side is (they stay in the table for the admin list).

// reportingPidSQL: profile pid (a SQL expression) had sent at least one PvP report by time at (a SQL expression):
// it is the reporter of a non-abandon row, or a side of a row both consoles reported (confirmed / mismatch, also when
// voided later), created no later than at. Only the modded client reports, so this tells a reporting client from a
// stock game. The time bound keeps a later report from turning older stock-era abandon rows back on (ops review
// 2026-12-03).
func reportingPidSQL(pid, at string) string {
	return `EXISTS (SELECT 1 FROM match_results rp WHERE rp.source <> 'abandon' AND rp.created_at <= ` + at +
		` AND (rp.reporter_pid = ` + pid + ` OR ((rp.status IN ('confirmed', 'mismatch') OR rp.void_prev IN ('confirmed', 'mismatch'))
		AND (rp.pid_a = ` + pid + ` OR rp.pid_b = ` + pid + `))))`
}

var (
	// One statement: no row of the pair since the group formed (any status, either reporter) -> insert, else nothing.
	queryInsertAbandon = `INSERT INTO match_results (pid_a, pid_b, winner_pid, team_a, team_b, status, pair_open, reporter_pid,
pair_seen, source)
SELECT $1, $2, $3, '[]'::jsonb, '[]'::jsonb, 'single', false, $3, true, 'abandon'
WHERE NOT EXISTS (SELECT 1 FROM match_results WHERE pid_a = $1 AND pid_b = $2
AND created_at >= CURRENT_TIMESTAMP - make_interval(secs => $4))
AND (` + reportingPidSQL("$1", "CURRENT_TIMESTAMP") + ` OR ` + reportingPidSQL("$2", "CURRENT_TIMESTAMP") + `)
RETURNING id`
)

// StoreAbandon stores the lone row for stayer when leaver left the match group first (since = group creation time).
// Returns the new row id, or 0 when the pair already has a row since the group formed (a normal battle end: both
// consoles reported before leaving), neither side is a reporting client, or a leaver/stayer is 0.
func (c *Connection) StoreAbandon(leaver, stayer uint32, since time.Time) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	if leaver == 0 || stayer == 0 || leaver == stayer {
		return 0, nil
	}
	if err := c.ensureMatchCols(ctx); err != nil {
		return 0, err
	}
	a, b := leaver, stayer
	if a > b {
		a, b = b, a
	}
	secs := time.Since(since).Seconds() + 1
	var id int64
	err := c.pool.QueryRow(ctx, queryInsertAbandon, int64(a), int64(b), int64(stayer), secs).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

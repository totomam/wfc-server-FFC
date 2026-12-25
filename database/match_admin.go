package database

import (
	"errors"
	"time"

	"wwfc/ffcstats"

	"github.com/jackc/pgx/v5"
)

// Admin view + void of match_results rows (ffc-decomp s138-online; tools/online/online_admin.py "Matches" tab).
// A voided row keeps its data but gets status "void" (ffcstats.StatusVoid): ffcstats.Filter never selects it (no
// status list names it) and ApplyForfeits only acts on "single", so it drops out of the leaderboard, stats and
// forfeits at once. pair_open is cleared, so a late second report never completes (and un-voids) it. void_prev keeps
// the stored status for "unvoid"; void_note is the admin's reason.

const (
	queryAddVoidCols = `ALTER TABLE public.match_results ADD COLUMN IF NOT EXISTS source character varying NOT NULL DEFAULT '';
ALTER TABLE public.match_results ADD COLUMN IF NOT EXISTS void_prev character varying NOT NULL DEFAULT '';
ALTER TABLE public.match_results ADD COLUMN IF NOT EXISTS void_note character varying NOT NULL DEFAULT ''`
	queryAdminMatches = `SELECT id, pid_a, pid_b, COALESCE(winner_pid, 0), draw, time_up, modded, match_ver, name_a, name_b,
status, queue, created_at, reporter_pid, pair_seen, source, mismatch, void_prev, void_note FROM match_results
WHERE ($1 = 0 OR pid_a = $1 OR pid_b = $1) ORDER BY created_at DESC, id DESC LIMIT $2`
	queryVoidMatch = `UPDATE match_results SET void_prev = status, status = 'void', void_note = $2, pair_open = false,
updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status <> 'void' RETURNING void_prev`
	queryUnvoidMatch = `UPDATE match_results SET status = void_prev, void_prev = '', void_note = '', updated_at = CURRENT_TIMESTAMP
WHERE id = $1 AND status = 'void' AND void_prev <> '' RETURNING status`
)

// AdminMatch is one row as the admin panel shows it: Stored = the status in the table, Status = the read-time status
// (forfeit for a single row past the timeout, as the leaderboard counts it), WinnerPid likewise after the forfeit.
type AdminMatch struct {
	ffcstats.Match
	Stored   string `json:"stored_status"`
	Reporter uint32 `json:"reporter_pid"`
	PairSeen bool   `json:"pair_seen"`
	Source   string `json:"source"` // "" = a console's report, "abandon" = the server (qr2 first leaver, s137)
	Mismatch string `json:"mismatch"`
	VoidPrev string `json:"void_prev"`
	VoidNote string `json:"void_note"`
}

var (
	ErrNoMatch    = errors.New("no such match row")
	ErrMatchState = errors.New("row already in that state")
)

// LoadAdminMatches: the newest limit rows (of pid, 0 = all), every status, with the read-time forfeit status.
func (c *Connection) LoadAdminMatches(pid uint32, limit int) ([]AdminMatch, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	if err := c.ensureMatchCols(ctx); err != nil {
		return nil, err
	}
	rows, err := c.pool.Query(ctx, queryAdminMatches, int64(pid), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminMatch{}
	for rows.Next() {
		var (
			m             AdminMatch
			a, b, w, v, r int64
		)
		if err := rows.Scan(&m.ID, &a, &b, &w, &m.Draw, &m.TimeUp, &m.Modded, &v, &m.NameA, &m.NameB, &m.Status, &m.Queue,
			&m.CreatedAt, &r, &m.PairSeen, &m.Source, &m.Mismatch, &m.VoidPrev, &m.VoidNote); err != nil {
			return nil, err
		}
		m.PidA, m.PidB, m.WinnerPid, m.MatchVer, m.Reporter = uint32(a), uint32(b), uint32(w), uint32(v), uint32(r)
		m.Stored = m.Status
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ApplyAdminForfeits(out, time.Duration(forfeitAfter.Load()), time.Now().UTC()), nil
}

// ApplyAdminForfeits sets the read-time Status / WinnerPid / Draw of each row exactly as ffcstats.ApplyForfeits does
// for the leaderboard (same rows in, same order).
func ApplyAdminForfeits(ms []AdminMatch, after time.Duration, now time.Time) []AdminMatch {
	in := make([]ffcstats.Match, len(ms))
	for i, m := range ms {
		in[i] = m.Match
		in[i].Reporter, in[i].PairSeen = m.Reporter, m.PairSeen
	}
	res := ffcstats.ApplyForfeits(in, after, now)
	for i := range ms {
		ms[i].Status, ms[i].WinnerPid, ms[i].Draw = res[i].Status, res[i].WinnerPid, res[i].Draw
	}
	return ms
}

// VoidMatch marks row id void (note = reason); returns the status it had. UnvoidMatch restores it.
func (c *Connection) VoidMatch(id int64, note string) (string, error) {
	return c.voidOp(queryVoidMatch, id, note)
}

func (c *Connection) UnvoidMatch(id int64) (string, error) {
	return c.voidOp(queryUnvoidMatch, id)
}

func (c *Connection) voidOp(q string, id int64, args ...any) (string, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	if err := c.ensureMatchCols(ctx); err != nil {
		return "", err
	}
	var s string
	err := c.pool.QueryRow(ctx, q, append([]any{id}, args...)...).Scan(&s)
	if errors.Is(err, pgx.ErrNoRows) {
		var n int
		if err := c.pool.QueryRow(ctx, `SELECT count(*) FROM match_results WHERE id = $1`, id).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return "", ErrNoMatch
		}
		return "", ErrMatchState
	}
	return s, err
}

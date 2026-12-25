package database

import "time"

// Batch 118: how steady a console's login form is. One row per console (NAS user id): a keyed check value of the form's
// fixed part, when it was first and last seen, and how many logins had the same or another value. The rows are internal: they go into no export, page or bot reply.
const ffcConsoleChecksTable = `CREATE TABLE IF NOT EXISTS public.ffc_console_checks (
	user_id bigint PRIMARY KEY,
	check_value bytea NOT NULL,
	kind character varying NOT NULL DEFAULT '',
	first_seen timestamp without time zone NOT NULL,
	last_seen timestamp without time zone NOT NULL,
	same_logins integer NOT NULL DEFAULT 1,
	other_logins integer NOT NULL DEFAULT 0,
	last_other timestamp without time zone
);`

func (c *Connection) CreateConsoleChecksTable() error {
	ctx, cancel := c.migrateCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, ffcConsoleChecksTable)
	return err
}

// NoteConsoleLogin counts one completed login; same is false when the console's first value was another one (it stays).
func (c *Connection) NoteConsoleLogin(userID uint64, check []byte, kind string, at time.Time) (same bool, err error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	err = c.pool.QueryRow(ctx, `INSERT INTO ffc_console_checks AS t (user_id, check_value, kind, first_seen, last_seen)
VALUES ($1, $2, $3, $4, $4)
ON CONFLICT (user_id) DO UPDATE SET kind = EXCLUDED.kind, last_seen = EXCLUDED.last_seen,
	same_logins = t.same_logins + (t.check_value = EXCLUDED.check_value)::int,
	other_logins = t.other_logins + (t.check_value <> EXCLUDED.check_value)::int,
	last_other = CASE WHEN t.check_value <> EXCLUDED.check_value THEN EXCLUDED.last_seen ELSE t.last_other END
RETURNING check_value = $2`, int64(userID), check, truncate(kind, 16), at.UTC()).Scan(&same)
	return same, err
}

// PurgeConsoleChecks deletes the rows of consoles that have not logged in for days.
func (c *Connection) PurgeConsoleChecks(days int) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `DELETE FROM ffc_console_checks WHERE last_seen < (now() AT TIME ZONE 'UTC') - make_interval(days => $1)`, days)
	return tag.RowsAffected(), err
}

// DeleteConsoleCheck deletes the row of the console that profile pid belongs to (a player's deletion request).
func (c *Connection) DeleteConsoleCheck(pid uint32) (int64, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `DELETE FROM ffc_console_checks WHERE user_id IN (SELECT user_id FROM users WHERE profile_id = $1)`, int64(pid))
	return tag.RowsAffected(), err
}

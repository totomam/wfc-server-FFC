package database

import (
	"context"
	"sync/atomic"
	"time"
	"wwfc/logging"

	"github.com/jackc/pgx/v5/pgconn"
)

// usersUserIDGsbrcdUnique (code audit of release 2dcfbc3, tier 2 item 7): whether the UNIQUE (user_id, gsbrcd)
// constraint on users actually exists on this database. Set once, in updateUsersUserIDGsbrcdConstraint below,
// by whichever of this process's StartServer calls runs UpdateTables first. login.go's tryCreateGPCMUser reads
// it to decide whether INSERT ... ON CONFLICT (user_id, gsbrcd) is safe to use (it requires a matching unique
// constraint or index to exist, or Postgres rejects the statement outright) - false means this database still
// has pre-existing duplicate (user_id, gsbrcd) rows from before this constraint existed, so it falls back to
// the original check-then-insert behaviour instead.
var usersUserIDGsbrcdUnique atomic.Bool

// usersUserIDGsbrcdConstraint names the constraint explicitly, rather than relying on Postgres's own generated
// name, so updateUsersUserIDGsbrcdConstraint can look it up by name on every restart instead of re-deriving it.
const usersUserIDGsbrcdConstraint = "users_user_id_gsbrcd_key"

// updateUsersUserIDGsbrcdConstraint adds UNIQUE (user_id, gsbrcd) on users, unless this database already has
// duplicate (user_id, gsbrcd) rows - adding a unique constraint over existing duplicates fails outright, and
// this must never fail the whole migration (or the backend) over it. Also adds a few other indexes requested
// in the same audit item: the plain (non-unique) version of the same two columns, so logins still benefit from
// an index on this live data even while duplicates remain unresolved; a GIN index on ng_device_id (SearchUserBan
// and SearchUserBanInfo both use the && array-overlap operator on it); a plain index on last_ip_address (used
// by the same two queries, and by the self-service restore's "same profile" checks); a partial index on
// profile_id for has_ban = true rows only (has_ban is false for the overwhelming majority of profiles, and
// every ban lookup already filters on it first); and a plain index on last_ingamesn (the self-service restore
// lookup in restore_requests.go filters on exactly this column).
func (c *Connection) updateUsersUserIDGsbrcdConstraint() {
	ctx, cancel := c.migrateCtx()
	defer cancel()
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS users_ng_device_id_gin_idx ON public.users USING GIN (ng_device_id);`,
		`CREATE INDEX IF NOT EXISTS users_last_ip_address_idx ON public.users (last_ip_address);`,
		`CREATE INDEX IF NOT EXISTS users_has_ban_profile_id_idx ON public.users (profile_id) WHERE has_ban = true;`,
		`CREATE INDEX IF NOT EXISTS users_last_ingamesn_idx ON public.users (last_ingamesn);`,
	} {
		if _, err := c.pool.Exec(ctx, stmt); err != nil {
			migrationsFailed.Add(1)
			logging.Error("DATABASE", "Failed to run migration:", stmt, "error:", err)
		}
	}

	var alreadyExists bool
	if err := c.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = $1)`,
		usersUserIDGsbrcdConstraint).Scan(&alreadyExists); err != nil {
		migrationsFailed.Add(1)
		logging.Error("DATABASE", "Failed to check for the users (user_id, gsbrcd) unique constraint:", err)
		// Found while testing this migration: every path below must explicitly set usersUserIDGsbrcdUnique to
		// match what's actually true, never just leave it holding a stale value from an earlier call in this
		// same process (e.g. a config reload) - a bare `return` here previously left it at whatever it already
		// was, which could wrongly stay true if the constraint had existed before and something (an error here,
		// or new duplicates) now makes that no longer certain. Fail safe: unknown state means false, so
		// login.go's tryCreateGPCMUser falls back to its slower-but-always-correct check-then-insert behaviour.
		usersUserIDGsbrcdUnique.Store(false)
		return
	}
	if alreadyExists {
		usersUserIDGsbrcdUnique.Store(true)
		c.dropPlainUserIDGsbrcdIndex(ctx)
		return
	}

	var duplicateGroups int
	if err := c.pool.QueryRow(ctx,
		`SELECT count(*) FROM (SELECT 1 FROM public.users GROUP BY user_id, gsbrcd HAVING count(*) > 1) d`,
	).Scan(&duplicateGroups); err != nil {
		migrationsFailed.Add(1)
		logging.Error("DATABASE", "Failed to check for duplicate (user_id, gsbrcd) rows in users:", err)
		usersUserIDGsbrcdUnique.Store(false)
		return
	}
	if duplicateGroups > 0 {
		logging.Error("DATABASE", "Found", duplicateGroups, "duplicate (user_id, gsbrcd) group(s) in users - "+
			"skipping the UNIQUE constraint until these are deduplicated (login.go falls back to its old "+
			"check-then-insert behaviour meanwhile). To find them: SELECT user_id, gsbrcd, array_agg(profile_id) "+
			"FROM users GROUP BY user_id, gsbrcd HAVING count(*) > 1;")
		usersUserIDGsbrcdUnique.Store(false)
		// Logins still need an index on these columns until the duplicates are resolved.
		if _, err := c.pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS `+usersUserIDGsbrcdPlainIndex+` ON public.users (user_id, gsbrcd)`); err != nil {
			migrationsFailed.Add(1)
			logging.Error("DATABASE", "Failed to create the plain (user_id, gsbrcd) index:", err)
		}
		return
	}

	if _, err := c.pool.Exec(ctx,
		`ALTER TABLE public.users ADD CONSTRAINT `+usersUserIDGsbrcdConstraint+` UNIQUE (user_id, gsbrcd)`,
	); err != nil {
		migrationsFailed.Add(1)
		logging.Error("DATABASE", "Failed to add the users (user_id, gsbrcd) unique constraint:", err)
		usersUserIDGsbrcdUnique.Store(false)
		return
	}
	usersUserIDGsbrcdUnique.Store(true)
	c.dropPlainUserIDGsbrcdIndex(ctx)
}

// usersUserIDGsbrcdPlainIndex duplicates the index behind the UNIQUE (user_id, gsbrcd) constraint (ops audit
// 2026-12-02): it exists only while duplicate rows block the constraint, and is dropped once the constraint is there.
const usersUserIDGsbrcdPlainIndex = "users_user_id_gsbrcd_idx"

func (c *Connection) dropPlainUserIDGsbrcdIndex(ctx context.Context) {
	if _, err := c.pool.Exec(ctx, `DROP INDEX IF EXISTS public.`+usersUserIDGsbrcdPlainIndex); err != nil {
		logging.Error("DATABASE", "Failed to drop the duplicate", usersUserIDGsbrcdPlainIndex, "index:", err)
	}
}

// updateTries, updatePause: a step that failed at the start (a lock held too long) is tried again; every step can run again.
var (
	updateTries      = 4
	updatePause      = 5 * time.Second
	migrationsFailed atomic.Int32
)

// UpdateTables brings the tables up to date.
func (c *Connection) UpdateTables() {
	for try := 1; ; try++ {
		migrationsFailed.Store(0)
		c.updateTables()
		if migrationsFailed.Load() == 0 {
			return
		}
		if try >= updateTries {
			logging.Error("DATABASE", "Schema update: still failing after", try, "tries; logins may not work")
			return
		}
		logging.Warn("DATABASE", "Schema update: trying again in", updatePause.String())
		time.Sleep(updatePause)
	}
}

func (c *Connection) updateTables() {
	ctx, cancel := c.migrateCtx()
	defer cancel()
	logMigration("users columns", execErr(c.pool.Exec(ctx, `

	ALTER TABLE ONLY public.users
		ADD IF NOT EXISTS last_ip_address character varying DEFAULT ''::character varying,
		ADD IF NOT EXISTS last_ingamesn character varying DEFAULT ''::character varying,
		ADD IF NOT EXISTS has_ban boolean DEFAULT false,
		ADD IF NOT EXISTS ban_issued timestamp without time zone,
		ADD IF NOT EXISTS ban_expires timestamp without time zone,
		ADD IF NOT EXISTS ban_reason character varying,
		ADD IF NOT EXISTS ban_reason_hidden character varying,
		ADD IF NOT EXISTS ban_moderator character varying,
		ADD IF NOT EXISTS ban_tos boolean,
		ADD IF NOT EXISTS open_host boolean DEFAULT false,
		ADD IF NOT EXISTS allow_default_keys boolean DEFAULT false,
		ADD IF NOT EXISTS last_ip_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP;
	`)))

	// created_at (self-service restore, restore_requests.go: a profile is only "new" if it is recent). Added
	// without a default first and backfilled to a clearly-past date, not "now" - a DEFAULT CURRENT_TIMESTAMP added
	// directly onto an ADD COLUMN would stamp every pre-existing profile with the migration's own run time, making
	// all of them look brand new (and therefore restorable) for the next 24 hours. Idempotent: on a later run the
	// column already exists, the UPDATE only touches rows still NULL (none, after the first run), and the DEFAULT
	// is simply set again.
	logMigration("users.created_at", execErr(c.pool.Exec(ctx, `

	ALTER TABLE ONLY public.users ADD COLUMN IF NOT EXISTS created_at timestamp without time zone;
	UPDATE public.users SET created_at = '1970-01-01 00:00:00' WHERE created_at IS NULL;
	ALTER TABLE ONLY public.users ALTER COLUMN created_at SET DEFAULT CURRENT_TIMESTAMP;

	`)))

	logMigration("users.ng_device_id", execErr(c.pool.Exec(ctx, `

	DO $$
	BEGIN
    	IF (SELECT data_type FROM information_schema.columns WHERE table_name='users' AND column_name='ng_device_id') != 'ARRAY' THEN
        	ALTER TABLE public.users
            	ALTER COLUMN ng_device_id TYPE bigint[] using array[ng_device_id];
    	END IF;
	END $$;

	`)))

	logMigration("mario_kart_wii_sake", execErr(c.pool.Exec(ctx, `

	ALTER TABLE ONLY public.mario_kart_wii_sake
        ADD IF NOT EXISTS id serial PRIMARY KEY,
		ADD IF NOT EXISTS upload_time timestamp without time zone;
	
	`)))

	// Sake records may hold up to 128 fields (Fossil Fighters: Champions Team Plaza stores ~85)
	_, err := c.pool.Exec(ctx, `
	DO $$
	DECLARE r record;
	BEGIN
		-- Only runs once: when the 128-field constraint is not there yet, replace the old (64-field) one
		IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.sake_records'::regclass AND conname = 'sake_records_fields_check') THEN
			FOR r IN SELECT conname FROM pg_constraint WHERE conrelid = 'public.sake_records'::regclass AND contype = 'c'
				AND pg_get_constraintdef(oid) LIKE '%jsonb_array_length%' LOOP
				EXECUTE 'ALTER TABLE public.sake_records DROP CONSTRAINT ' || quote_ident(r.conname);
			END LOOP;
			ALTER TABLE public.sake_records ADD CONSTRAINT sake_records_fields_check
				CHECK (jsonb_typeof(fields) = 'object' AND jsonb_array_length(jsonb_path_query_array(fields, '$.keyvalue().key')) <= 128);
		END IF;
	END $$;
	`)
	if err != nil {
		logging.Error("DATABASE", "Failed to update the sake_records field limit constraint:", err)
	}

	// Ratings live in their own table so clients can never read or forge them through record fields.
	_, err = c.pool.Exec(ctx, `
	CREATE TABLE IF NOT EXISTS public.sake_ratings (
		game_id integer NOT NULL,
		table_id character varying NOT NULL,
		record_id integer NOT NULL,
		rater_profile_id integer NOT NULL,
		rating smallint NOT NULL,

		PRIMARY KEY (game_id, table_id, record_id, rater_profile_id),
		FOREIGN KEY (game_id, table_id, record_id) REFERENCES public.sake_records (game_id, table_id, record_id) ON DELETE CASCADE
	);
	`)
	if err != nil {
		logging.Error("DATABASE", "Failed to create the sake_ratings table:", err)
	}

	// FFC event / boss Plaza team windows (plaza_events.go); must exist before GetSakeRecords runs.
	if _, err = c.pool.Exec(ctx, ffcPlazaEventsTable); err != nil {
		logging.Error("DATABASE", "Failed to create the ffc_plaza_events table:", err)
	}

	// FFC player identity links (player_links.go, ROADMAP #53).
	if err = c.CreatePlayerLinksTable(); err != nil {
		logging.Error("DATABASE", "Failed to create the ffc_player_links table:", err)
	}

	// FFC leaderboard names (lb_names.go, ROADMAP #52).
	if err = c.CreateLbNamesTable(); err != nil {
		logging.Error("DATABASE", "Failed to create the ffc_lb_names table:", err)
	}

	// FFC self-service friend-code restore attempts (restore_requests.go).
	if err = c.CreateRestoreRequestsTable(); err != nil {
		logging.Error("DATABASE", "Failed to create the ffc_restore_requests table:", err)
	}

	// FFC battles, playtime and Discord links (ffc_play.go; recorded only with <discordBot><enabled>).
	if err = c.CreateFFCPlayTables(); err != nil {
		logging.Error("DATABASE", "Failed to create the FFC battle/playtime/Discord tables:", err)
	}

	// FFC 30-day network history for the same-network anti-alt rule (ffc_net_history.go, batch 47).
	if err = c.CreateNetHistoryTable(); err != nil {
		logging.Error("DATABASE", "Failed to create the ffc_net_history table:", err)
	}

	// FFC stage-0 patch status per console (stage0_seen.go; the NAS also creates it at its own start).
	if err = c.CreateStage0SeenTable(); err != nil {
		logging.Error("DATABASE", "Failed to create the ffc_stage0_seen table:", err)
	}

	// FFC ops dashboard stats (ffc_stats.go; recorded only with <ffcStats><enabled>).
	if err = c.CreateFFCStatsTables(); err != nil {
		logging.Error("DATABASE", "Failed to create the FFC stats tables:", err)
	}
	if err = c.CreateConsoleChecksTable(); err != nil {
		logging.Error("DATABASE", "Failed to create the console checks table:", err)
	}

	// Code audit of release 2dcfbc3, tier 2 item 7. Last: every column it references (last_ip_address,
	// last_ingamesn, has_ban, ng_device_id) is only guaranteed to exist once the migrations above it have run.
	c.updateUsersUserIDGsbrcdConstraint()
}

// execErr is the error of an Exec.
func execErr(_ pgconn.CommandTag, err error) error { return err }

// logMigration reports a startup migration step that failed (UpdateTables tries again).
func logMigration(step string, err error) {
	if err != nil {
		migrationsFailed.Add(1)
		logging.Error("DATABASE", "Schema update failed:", step+":", err)
	}
}

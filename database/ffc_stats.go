package database

import (
	"time"
)

// FFC aggregate statistics for the ops dashboard (packages ffccollect and ffcplay record them; GET
// /api/ffc/admin/stats_daily serves them). Nothing here is written unless config.xml <ffcStats><enabled> is true.
// No table holds an IP address; download uniqueness is counted in memory with a per-day salted hash and only the
// count is stored.
//
//   ffc_searches         one row per Battle with Anyone search (GPCM status 3 until a match, the menu, a
//                        disconnect or a timeout): profile, start, end, outcome, wait, match type, opponent.
//   ffc_downloads        per server day, kind (bonus, news, mail, boot, package) and item: requests and players.
//   ffc_restore_funnel   per server day: restore page views, submits and outcomes by category.
//   ffc_daily_snapshot   per server day: distinct players, peak online, battle sessions, logins, disk use and
//                        the newest backup's age. Updated through the day, final after the day's reset.
//   ffc_country_daily    per server day and country: logins (only with <countryDB>).
//   ffc_online_samples   every 15 minutes (batch 37): players online, in matchmaking and in a battle, and the
//                        modded/vanilla split, the same counters as GET /api/ffc/online. Counts only.
//   ffc_battles.who_left which side ended the battle (host, guest, both, unknown); the column is added with the
//                        ffc_play.go tables, ffcplay fills it only with stats on.

const ffcStatsTables = `
CREATE TABLE IF NOT EXISTS public.ffc_searches (
	id bigserial PRIMARY KEY,
	profile_id bigint NOT NULL,
	started_at timestamp without time zone NOT NULL,
	ended_at timestamp without time zone NOT NULL,
	outcome character varying NOT NULL CHECK (LENGTH(outcome) <= 16),
	wait_ms integer NOT NULL DEFAULT 0,
	mtype smallint,
	opponent_pid bigint
);
CREATE INDEX IF NOT EXISTS ffc_searches_started_idx ON public.ffc_searches (started_at);

CREATE TABLE IF NOT EXISTS public.ffc_downloads (
	day date NOT NULL,
	kind character varying NOT NULL CHECK (LENGTH(kind) <= 16),
	item character varying NOT NULL CHECK (LENGTH(item) <= 64),
	count integer NOT NULL DEFAULT 0,
	unique_players integer NOT NULL DEFAULT 0,
	PRIMARY KEY (day, kind, item)
);

CREATE TABLE IF NOT EXISTS public.ffc_restore_funnel (
	day date PRIMARY KEY,
	page_views integer NOT NULL DEFAULT 0,
	submits integer NOT NULL DEFAULT 0,
	success integer NOT NULL DEFAULT 0,
	rejected_not_found integer NOT NULL DEFAULT 0,
	rejected_check_code integer NOT NULL DEFAULT 0,
	rejected_needs_admin integer NOT NULL DEFAULT 0,
	rate_limited integer NOT NULL DEFAULT 0,
	ambiguous integer NOT NULL DEFAULT 0,
	ambiguous_candidates integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS public.ffc_daily_snapshot (
	day date PRIMARY KEY,
	distinct_players integer NOT NULL DEFAULT 0,
	peak_online integer NOT NULL DEFAULT 0,
	sessions integer NOT NULL DEFAULT 0,
	logins integer NOT NULL DEFAULT 0,
	disk_pct real,
	newest_backup_age_h real,
	created_at timestamp without time zone NOT NULL DEFAULT (now() AT TIME ZONE 'UTC'),
	updated_at timestamp without time zone NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')
);

CREATE TABLE IF NOT EXISTS public.ffc_online_samples (
	sampled_at timestamp without time zone PRIMARY KEY,
	online integer NOT NULL DEFAULT 0,
	matchmaking integer NOT NULL DEFAULT 0,
	in_battle integer NOT NULL DEFAULT 0,
	modded integer NOT NULL DEFAULT 0,
	vanilla integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS public.ffc_country_daily (
	day date NOT NULL,
	country_code character varying NOT NULL CHECK (country_code ~ '^[A-Z]{2}$|^ZZ$'),
	logins integer NOT NULL DEFAULT 0,
	PRIMARY KEY (day, country_code)
);`

func (c *Connection) CreateFFCStatsTables() error {
	ctx, cancel := c.migrateCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, ffcStatsTables)
	return err
}

// Search outcomes.
const (
	SearchMatched    = "matched"
	SearchCancelled  = "cancelled"
	SearchTimeout    = "timeout"
	SearchDisconnect = "disconnect"
)

type Search struct {
	ProfileID   uint32    `json:"profile_id"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at"`
	Outcome     string    `json:"outcome"`
	WaitMS      int       `json:"wait_ms"`
	MType       *int      `json:"mtype"`
	OpponentPID *uint32   `json:"opponent_pid"`
}

func (c *Connection) InsertSearch(s Search) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	var opp *int64
	if s.OpponentPID != nil {
		v := int64(*s.OpponentPID)
		opp = &v
	}
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_searches (profile_id, started_at, ended_at, outcome, wait_ms, mtype, opponent_pid)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		int64(s.ProfileID), s.StartedAt.UTC(), s.EndedAt.UTC(), truncate(s.Outcome, 16), s.WaitMS, s.MType, opp)
	return err
}

// AddDownloads adds count requests to (day, kind, item) and raises unique_players to at least unique (the
// collector's in-memory distinct count for the day; it restarts at 0 after a server restart, so the stored value
// never goes down).
func (c *Connection) AddDownloads(day time.Time, kind, item string, count, unique int) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_downloads (day, kind, item, count, unique_players) VALUES ($1::date, $2, $3, $4, $5)
		ON CONFLICT (day, kind, item) DO UPDATE SET count = ffc_downloads.count + EXCLUDED.count,
			unique_players = GREATEST(ffc_downloads.unique_players, EXCLUDED.unique_players)`,
		dayText(day), truncate(kind, 16), truncate(item, 64), count, unique)
	return err
}

// RestoreFunnel is a set of counter deltas for one server day.
type RestoreFunnel struct {
	PageViews           int `json:"page_views"`
	Submits             int `json:"submits"`
	Success             int `json:"success"`
	RejectedNotFound    int `json:"rejected_not_found"`
	RejectedCheckCode   int `json:"rejected_check_code"`
	RejectedNeedsAdmin  int `json:"rejected_needs_admin"`
	RateLimited         int `json:"rate_limited"`
	Ambiguous           int `json:"ambiguous"`
	AmbiguousCandidates int `json:"ambiguous_candidates"`
}

// Zero: nothing to write.
func (f RestoreFunnel) Zero() bool { return f == RestoreFunnel{} }

func (c *Connection) AddRestoreFunnel(day time.Time, f RestoreFunnel) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_restore_funnel (day, page_views, submits, success, rejected_not_found, rejected_check_code,
			rejected_needs_admin, rate_limited, ambiguous, ambiguous_candidates) VALUES ($1::date, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (day) DO UPDATE SET page_views = ffc_restore_funnel.page_views + EXCLUDED.page_views,
			submits = ffc_restore_funnel.submits + EXCLUDED.submits, success = ffc_restore_funnel.success + EXCLUDED.success,
			rejected_not_found = ffc_restore_funnel.rejected_not_found + EXCLUDED.rejected_not_found,
			rejected_check_code = ffc_restore_funnel.rejected_check_code + EXCLUDED.rejected_check_code,
			rejected_needs_admin = ffc_restore_funnel.rejected_needs_admin + EXCLUDED.rejected_needs_admin,
			rate_limited = ffc_restore_funnel.rate_limited + EXCLUDED.rate_limited,
			ambiguous = ffc_restore_funnel.ambiguous + EXCLUDED.ambiguous,
			ambiguous_candidates = ffc_restore_funnel.ambiguous_candidates + EXCLUDED.ambiguous_candidates`,
		dayText(day), f.PageViews, f.Submits, f.Success, f.RejectedNotFound, f.RejectedCheckCode, f.RejectedNeedsAdmin, f.RateLimited,
		f.Ambiguous, f.AmbiguousCandidates)
	return err
}

func (c *Connection) AddCountryLogins(day time.Time, cc string, n int) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_country_daily (day, country_code, logins) VALUES ($1::date, $2, $3)
		ON CONFLICT (day, country_code) DO UPDATE SET logins = ffc_country_daily.logins + EXCLUDED.logins`,
		dayText(day), cc, n)
	return err
}

// AddSnapshotCounters adds logins and raises peak_online for day (creating the row).
func (c *Connection) AddSnapshotCounters(day time.Time, logins, peak int) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_daily_snapshot (day, logins, peak_online) VALUES ($1::date, $2, $3)
		ON CONFLICT (day) DO UPDATE SET logins = ffc_daily_snapshot.logins + EXCLUDED.logins,
			peak_online = GREATEST(ffc_daily_snapshot.peak_online, EXCLUDED.peak_online), updated_at = now() AT TIME ZONE 'UTC'`,
		dayText(day), logins, peak)
	return err
}

// SnapshotDerived are the snapshot fields read from other tables and the host: distinct players (profiles with a
// playtime row that day), battle sessions (connected ffc_battles reserved within [from, to)), disk use and the
// newest backup's age (nil = unknown).
type SnapshotDerived struct {
	Players, Sessions int
	DiskPct           *float64
	BackupAgeH        *float64
}

// SnapshotCounts reads distinct players and connected battle sessions of the server day day = [from, to).
func (c *Connection) SnapshotCounts(day, from, to time.Time) (players, sessions int, err error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	err = c.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM ffc_playtime_daily WHERE day = $1::date),
		(SELECT count(*) FROM ffc_battles WHERE connected AND reserved_at >= $2 AND reserved_at < $3)`,
		dayText(day), from.UTC(), to.UTC()).Scan(&players, &sessions)
	return
}

func (c *Connection) SetSnapshotDerived(day time.Time, d SnapshotDerived) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_daily_snapshot (day, distinct_players, sessions, disk_pct, newest_backup_age_h) VALUES ($1::date, $2, $3, $4, $5)
		ON CONFLICT (day) DO UPDATE SET distinct_players = EXCLUDED.distinct_players, sessions = EXCLUDED.sessions,
			disk_pct = COALESCE(EXCLUDED.disk_pct, ffc_daily_snapshot.disk_pct),
			newest_backup_age_h = COALESCE(EXCLUDED.newest_backup_age_h, ffc_daily_snapshot.newest_backup_age_h),
			updated_at = now() AT TIME ZONE 'UTC'`,
		dayText(day), d.Players, d.Sessions, d.DiskPct, d.BackupAgeH)
	return err
}

// Stats views for GET /api/ffc/admin/stats_daily.
type SnapshotRow struct {
	Day             string   `json:"day"`
	DistinctPlayers int      `json:"distinct_players"`
	PeakOnline      int      `json:"peak_online"`
	Sessions        int      `json:"sessions"`
	Logins          int      `json:"logins"`
	DiskPct         *float64 `json:"disk_pct"`
	NewestBackupAge *float64 `json:"newest_backup_age_h"`
	UpdatedAt       string   `json:"updated_at"`
}

type DownloadRow struct {
	Day    string `json:"day"`
	Kind   string `json:"kind"`
	Item   string `json:"item"`
	Count  int    `json:"count"`
	Unique int    `json:"unique_players"`
}

type FunnelRow struct {
	Day string `json:"day"`
	RestoreFunnel
}

type CountryRow struct {
	Day     string `json:"day"`
	Country string `json:"country"`
	Logins  int    `json:"logins"`
}

type StatsDaily struct {
	Snapshots []SnapshotRow `json:"snapshots"`
	Downloads []DownloadRow `json:"downloads"`
	Funnel    []FunnelRow   `json:"restore_funnel"`
	Countries []CountryRow  `json:"countries"`
	Searches  []Search      `json:"-"` // aggregated by the API handler
}

// StatsSince reads every stats row of the server days >= fromDay, and the searches started at or after fromTime.
func (c *Connection) StatsSince(fromDay, fromTime time.Time) (StatsDaily, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var out StatsDaily
	d := dayText(fromDay)
	rows, err := c.pool.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), distinct_players, peak_online, sessions, logins, disk_pct::float8,
		newest_backup_age_h::float8, to_char(updated_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"') FROM ffc_daily_snapshot WHERE day >= $1::date ORDER BY day`, d)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r SnapshotRow
		if err := rows.Scan(&r.Day, &r.DistinctPlayers, &r.PeakOnline, &r.Sessions, &r.Logins, &r.DiskPct, &r.NewestBackupAge, &r.UpdatedAt); err != nil {
			rows.Close()
			return out, err
		}
		out.Snapshots = append(out.Snapshots, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil { // batch 145: a read that broke off is an error
		return out, err
	}
	rows, err = c.pool.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), kind, item, count, unique_players FROM ffc_downloads
		WHERE day >= $1::date ORDER BY day, kind, item`, d)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r DownloadRow
		if err := rows.Scan(&r.Day, &r.Kind, &r.Item, &r.Count, &r.Unique); err != nil {
			rows.Close()
			return out, err
		}
		out.Downloads = append(out.Downloads, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil { // batch 145: a read that broke off is an error
		return out, err
	}
	rows, err = c.pool.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), page_views, submits, success, rejected_not_found, rejected_check_code,
		rejected_needs_admin, rate_limited, ambiguous, ambiguous_candidates FROM ffc_restore_funnel WHERE day >= $1::date ORDER BY day`, d)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r FunnelRow
		f := &r.RestoreFunnel
		if err := rows.Scan(&r.Day, &f.PageViews, &f.Submits, &f.Success, &f.RejectedNotFound, &f.RejectedCheckCode, &f.RejectedNeedsAdmin,
			&f.RateLimited, &f.Ambiguous, &f.AmbiguousCandidates); err != nil {
			rows.Close()
			return out, err
		}
		out.Funnel = append(out.Funnel, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil { // batch 145: a read that broke off is an error
		return out, err
	}
	rows, err = c.pool.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), country_code, logins FROM ffc_country_daily WHERE day >= $1::date ORDER BY day, logins DESC`, d)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r CountryRow
		if err := rows.Scan(&r.Day, &r.Country, &r.Logins); err != nil {
			rows.Close()
			return out, err
		}
		out.Countries = append(out.Countries, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil { // batch 145: a read that broke off is an error
		return out, err
	}
	rows, err = c.pool.Query(ctx, `SELECT profile_id, started_at, ended_at, outcome, wait_ms, mtype, opponent_pid FROM ffc_searches
		WHERE started_at >= $1 ORDER BY started_at`, fromTime.UTC())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Search
		var pid int64
		var mt *int16
		var opp *int64
		if err := rows.Scan(&pid, &s.StartedAt, &s.EndedAt, &s.Outcome, &s.WaitMS, &mt, &opp); err != nil {
			return out, err
		}
		s.ProfileID = uint32(pid)
		if mt != nil {
			v := int(*mt)
			s.MType = &v
		}
		if opp != nil {
			v := uint32(*opp)
			s.OpponentPID = &v
		}
		out.Searches = append(out.Searches, s)
	}
	return out, rows.Err()
}

func dayText(day time.Time) string { return day.UTC().Format("2006-01-02") }

// OnlineSample is one 15-minute sample of the /api/ffc/online counters (batch 37).
type OnlineSample struct {
	At          time.Time `json:"at"`
	Online      int       `json:"online"`
	Matchmaking int       `json:"matchmaking"`
	InBattle    int       `json:"in_battle"`
	Modded      int       `json:"modded"`
	Vanilla     int       `json:"vanilla"`
}

// InsertOnlineSample stores one sample; a second sample for the same time (a restart inside the quarter hour) is
// ignored. The primary key (sampled_at) is the index time-range reads use.
func (c *Connection) InsertOnlineSample(s OnlineSample) error {
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `INSERT INTO ffc_online_samples (sampled_at, online, matchmaking, in_battle, modded, vanilla)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (sampled_at) DO NOTHING`,
		s.At.UTC(), s.Online, s.Matchmaking, s.InBattle, s.Modded, s.Vanilla)
	return err
}

// OnlineSamples: the samples in [from, to), oldest first (at most limit).
func (c *Connection) OnlineSamples(from, to time.Time, limit int) ([]OnlineSample, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT sampled_at, online, matchmaking, in_battle, modded, vanilla FROM ffc_online_samples
		WHERE sampled_at >= $1 AND sampled_at < $2 ORDER BY sampled_at LIMIT $3`, from.UTC(), to.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OnlineSample{}
	for rows.Next() {
		var s OnlineSample
		if err := rows.Scan(&s.At, &s.Online, &s.Matchmaking, &s.InBattle, &s.Modded, &s.Vanilla); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

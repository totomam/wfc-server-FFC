package database

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Batch 89 (bot overhaul phase 1, shadow data): per-battle results the replay job worked out from a relay record (the
// simulator replays the recorded commands; ffcresults imports its summaries, `wwfc import-battle-results`). One row per
// battle of a relayed session, keyed by the relay record file and the battle's index in it; session_id is the
// ffc_battles row whose record_file matches (NULL when none does). seq orders rows for the bot API's paging and is
// renewed when a re-import changes a row. Profile ids and vivosaur rows only, no names. Batch 198: the Discord bot decides
// Ranked matches with it. record_battles = how many battles the record has (NULL = not known), so a reader knows when it has
// all of them; 0 comes with one row, idx 0 and flag no_battle, for a session in which no battle started.
const ffcBattleResultTables = `
CREATE TABLE IF NOT EXISTS public.ffc_battle_results (
	seq bigserial PRIMARY KEY,
	session_id bigint,
	idx smallint NOT NULL,
	natneg_cookie bigint,
	record_file character varying NOT NULL CHECK (LENGTH(record_file) BETWEEN 1 AND 128),
	host_pid bigint NOT NULL,
	host_region character varying NOT NULL DEFAULT '' CHECK (LENGTH(host_region) <= 4),
	guest_pid bigint NOT NULL,
	guest_region character varying NOT NULL DEFAULT '' CHECK (LENGTH(guest_region) <= 4),
	started_at timestamp without time zone,
	t_start_ms bigint,
	t_end_ms bigint,
	team_host jsonb,
	team_guest jsonb,
	winner_pid bigint,
	end_type character varying NOT NULL CHECK (end_type IN ('ko', 'giveup', 'quit', 'timeout', 'desync', 'incomplete')),
	quit_pid bigint,
	turns integer,
	kos integer[],
	dmg integer[],
	flags text[] NOT NULL DEFAULT '{}',
	sim_version character varying NOT NULL DEFAULT '' CHECK (LENGTH(sim_version) <= 64),
	sim_ok boolean NOT NULL DEFAULT false,
	computed_at timestamp without time zone NOT NULL,
	UNIQUE (record_file, idx)
);
ALTER TABLE public.ffc_battle_results ADD COLUMN IF NOT EXISTS record_battles smallint;
CREATE INDEX IF NOT EXISTS ffc_battle_results_session_idx ON public.ffc_battle_results (session_id);`

// End types of a battle result (ffc_battle_results.end_type).
const (
	EndKO         = "ko"
	EndGiveUp     = "giveup"
	EndQuit       = "quit"
	EndTimeout    = "timeout"
	EndDesync     = "desync"
	EndIncomplete = "incomplete"
)

// BattleResult is one row of ffc_battle_results. Kos and Dmg are [host, guest]: the enemy vivosaurs each side knocked
// out and the damage its attacks dealt. Teams are small JSON objects (vivosaur rows, formation, rank), never names.
type BattleResult struct {
	Seq          int64           `json:"seq"`
	SessionID    *int64          `json:"session_id"`
	Idx          int             `json:"idx"`
	NatnegCookie *int64          `json:"natneg_cookie"`
	RecordFile   string          `json:"record_file"`
	HostPID      uint32          `json:"host_pid"`
	HostRegion   string          `json:"host_region"`
	GuestPID     uint32          `json:"guest_pid"`
	GuestRegion  string          `json:"guest_region"`
	StartedAt    *time.Time      `json:"started_at"`
	TStartMS     *int64          `json:"t_start_ms"`
	TEndMS       *int64          `json:"t_end_ms"`
	TeamHost     json.RawMessage `json:"team_host"`
	TeamGuest    json.RawMessage `json:"team_guest"`
	WinnerPID    *uint32         `json:"winner_pid"`
	EndType      string          `json:"end_type"`
	QuitPID      *uint32         `json:"quit_pid"`
	Turns        *int            `json:"turns"`
	KOs          []int32         `json:"kos"`
	Dmg          []int32         `json:"dmg"`
	Flags        []string        `json:"flags"`
	SimVersion   string          `json:"sim_version"`
	SimOK        bool            `json:"sim_ok"`
	ComputedAt   time.Time       `json:"computed_at"`
	// RecordBattles (batch 198): how many battles the record has, nil = not known (an older summary).
	RecordBattles *int `json:"record_battles,omitempty"`
}

// BattleLink is the ffc_battles row a relay record belongs to.
type BattleLink struct {
	ID           int64
	HostPID      uint32
	GuestPID     uint32
	NatnegCookie *int64
}

var ErrBadBattleResult = errors.New("bad_battle_result")

// BattleForRecordFile: the newest ffc_battles row whose record_file is file (ok=false when none).
func (c *Connection) BattleForRecordFile(file string) (BattleLink, bool, error) {
	ctx, cancel := c.callCtx()
	defer cancel()
	var l BattleLink
	var h, g int64
	err := c.pool.QueryRow(ctx, `SELECT id, host_pid, guest_pid, natneg_cookie FROM ffc_battles WHERE record_file = $1 ORDER BY id DESC LIMIT 1`,
		file).Scan(&l.ID, &h, &g, &l.NatnegCookie)
	if errors.Is(err, pgx.ErrNoRows) {
		return BattleLink{}, false, nil
	}
	if err != nil {
		return BattleLink{}, false, err
	}
	l.HostPID, l.GuestPID = uint32(h), uint32(g)
	return l, true, nil
}

func validEndType(s string) bool {
	switch s {
	case EndKO, EndGiveUp, EndQuit, EndTimeout, EndDesync, EndIncomplete:
		return true
	}
	return false
}

func jsonOrNil(b json.RawMessage) *string {
	if len(b) == 0 {
		return nil
	}
	s := string(b)
	return &s
}

func pidOrNil(p *uint32) *int64 {
	if p == nil {
		return nil
	}
	v := int64(*p)
	return &v
}

// UpsertBattleResult inserts r, or updates the row of the same (record_file, idx). changed = a row was written: new,
// or different from the stored one (it then gets a new seq, so a reader paging by seq sees it again). Importing the same
// summary twice changes nothing.
func (c *Connection) UpsertBattleResult(r BattleResult) (changed bool, err error) {
	if r.RecordFile == "" || len(r.RecordFile) > 128 || !validEndType(r.EndType) || r.HostPID == 0 || r.GuestPID == 0 {
		return false, ErrBadBattleResult
	}
	flags := r.Flags
	if flags == nil {
		flags = []string{}
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	tag, err := c.pool.Exec(ctx, `INSERT INTO ffc_battle_results AS t (session_id, idx, natneg_cookie, record_file, host_pid, host_region, guest_pid, guest_region,
		started_at, t_start_ms, t_end_ms, team_host, team_guest, winner_pid, end_type, quit_pid, turns, kos, dmg, flags, sim_version, sim_ok, computed_at,
		record_battles)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13::jsonb, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24)
		ON CONFLICT (record_file, idx) DO UPDATE SET seq = nextval(pg_get_serial_sequence('public.ffc_battle_results', 'seq')),
			session_id = EXCLUDED.session_id, natneg_cookie = EXCLUDED.natneg_cookie, host_pid = EXCLUDED.host_pid, host_region = EXCLUDED.host_region,
			guest_pid = EXCLUDED.guest_pid, guest_region = EXCLUDED.guest_region, started_at = EXCLUDED.started_at, t_start_ms = EXCLUDED.t_start_ms,
			t_end_ms = EXCLUDED.t_end_ms, team_host = EXCLUDED.team_host, team_guest = EXCLUDED.team_guest, winner_pid = EXCLUDED.winner_pid,
			end_type = EXCLUDED.end_type, quit_pid = EXCLUDED.quit_pid, turns = EXCLUDED.turns, kos = EXCLUDED.kos, dmg = EXCLUDED.dmg,
			flags = EXCLUDED.flags, sim_version = EXCLUDED.sim_version, sim_ok = EXCLUDED.sim_ok, computed_at = EXCLUDED.computed_at,
			record_battles = EXCLUDED.record_battles
		WHERE (t.session_id, t.natneg_cookie, t.host_pid, t.host_region, t.guest_pid, t.guest_region, t.started_at, t.t_start_ms, t.t_end_ms,
			t.team_host, t.team_guest, t.winner_pid, t.end_type, t.quit_pid, t.turns, t.kos, t.dmg, t.flags, t.sim_version, t.sim_ok, t.record_battles)
			IS DISTINCT FROM (EXCLUDED.session_id, EXCLUDED.natneg_cookie, EXCLUDED.host_pid, EXCLUDED.host_region, EXCLUDED.guest_pid,
			EXCLUDED.guest_region, EXCLUDED.started_at, EXCLUDED.t_start_ms, EXCLUDED.t_end_ms, EXCLUDED.team_host, EXCLUDED.team_guest,
			EXCLUDED.winner_pid, EXCLUDED.end_type, EXCLUDED.quit_pid, EXCLUDED.turns, EXCLUDED.kos, EXCLUDED.dmg, EXCLUDED.flags,
			EXCLUDED.sim_version, EXCLUDED.sim_ok, EXCLUDED.record_battles)`,
		r.SessionID, r.Idx, r.NatnegCookie, r.RecordFile, int64(r.HostPID), truncate(r.HostRegion, 4), int64(r.GuestPID), truncate(r.GuestRegion, 4),
		utcPtr(r.StartedAt), r.TStartMS, r.TEndMS, jsonOrNil(r.TeamHost), jsonOrNil(r.TeamGuest), pidOrNil(r.WinnerPID), r.EndType, pidOrNil(r.QuitPID),
		r.Turns, r.KOs, r.Dmg, flags, truncate(r.SimVersion, 64), r.SimOK, r.ComputedAt.UTC(), r.RecordBattles)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// linkBattleResults (batch 198): results stored before their battle session was: a record's result is ready seconds after the
// players left, and the session can end a little later. They get the session, a new seq and a new computed_at, so the bot reads
// them after the session. Does nothing for a session whose results aren't there yet: the import links those itself.
func (c *Connection) linkBattleResults(sessionID int64, file string) error {
	if file == "" {
		return nil
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	_, err := c.pool.Exec(ctx, `UPDATE ffc_battle_results SET session_id = $1, computed_at = now() AT TIME ZONE 'UTC',
		seq = nextval(pg_get_serial_sequence('public.ffc_battle_results', 'seq')) WHERE record_file = $2 AND session_id IS NULL`, sessionID, file)
	return err
}

// MaxBattleResultsPage caps one BattleResultsSince page.
const MaxBattleResultsPage = 500

// BattleResultsSince: rows with seq > after, oldest seq first; limit <= 0 = 100, capped at MaxBattleResultsPage.
func (c *Connection) BattleResultsSince(after int64, limit int) ([]BattleResult, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > MaxBattleResultsPage {
		limit = MaxBattleResultsPage
	}
	ctx, cancel := c.callCtx()
	defer cancel()
	rows, err := c.pool.Query(ctx, `SELECT seq, session_id, idx, natneg_cookie, record_file, host_pid, host_region, guest_pid, guest_region,
		started_at, t_start_ms, t_end_ms, team_host::text, team_guest::text, winner_pid, end_type, quit_pid, turns, kos, dmg, flags,
		sim_version, sim_ok, computed_at, record_battles
		FROM ffc_battle_results WHERE seq > $1 ORDER BY seq LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BattleResult{}
	for rows.Next() {
		var r BattleResult
		var h, g int64
		var w, q *int64
		var th, tg *string
		var turns, total *int32
		if err := rows.Scan(&r.Seq, &r.SessionID, &r.Idx, &r.NatnegCookie, &r.RecordFile, &h, &r.HostRegion, &g, &r.GuestRegion,
			&r.StartedAt, &r.TStartMS, &r.TEndMS, &th, &tg, &w, &r.EndType, &q, &turns, &r.KOs, &r.Dmg, &r.Flags,
			&r.SimVersion, &r.SimOK, &r.ComputedAt, &total); err != nil {
			return nil, err
		}
		r.HostPID, r.GuestPID = uint32(h), uint32(g)
		if w != nil {
			v := uint32(*w)
			r.WinnerPID = &v
		}
		if q != nil {
			v := uint32(*q)
			r.QuitPID = &v
		}
		if th != nil {
			r.TeamHost = json.RawMessage(*th)
		}
		if tg != nil {
			r.TeamGuest = json.RawMessage(*tg)
		}
		if turns != nil {
			v := int(*turns)
			r.Turns = &v
		}
		if total != nil {
			v := int(*total)
			r.RecordBattles = &v
		}
		if r.Flags == nil {
			r.Flags = []string{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

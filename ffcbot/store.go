package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the bot's own database (ffcbot, own role). The game server's database is never touched.
type Store struct {
	pool *pgxpool.Pool
}

const schema = `
CREATE TABLE IF NOT EXISTS meta (key text PRIMARY KEY, value text NOT NULL);
CREATE TABLE IF NOT EXISTS matches (
	id bigint PRIMARY KEY,               -- the server's ffc_battles id
	a_discord text NOT NULL, b_discord text NOT NULL,
	a_pid bigint NOT NULL, b_pid bigint NOT NULL,
	mtype int NOT NULL,
	started_at timestamptz NOT NULL, ended_at timestamptz NOT NULL, duration_s int NOT NULL,
	claim_a text NOT NULL DEFAULT '', claim_b text NOT NULL DEFAULT '',
	first_at timestamptz,
	state text NOT NULL DEFAULT 'pending',
	outcome text NOT NULL DEFAULT '',
	final_at timestamptz, final_by text NOT NULL DEFAULT '', voided_by text NOT NULL DEFAULT '',
	rated boolean NOT NULL DEFAULT false,
	delta_a int NOT NULL DEFAULT 0, delta_b int NOT NULL DEFAULT 0,
	after_a double precision NOT NULL DEFAULT 0, after_b double precision NOT NULL DEFAULT 0,
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS matches_a_idx ON matches (a_discord);
CREATE INDEX IF NOT EXISTS matches_b_idx ON matches (b_discord);
CREATE INDEX IF NOT EXISTS matches_open_idx ON matches (state) WHERE state IN ('pending', 'waiting', 'disputed');
CREATE TABLE IF NOT EXISTS posts (
	match_id bigint NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
	guild_id text NOT NULL, kind text NOT NULL,     -- battle | modq
	channel_id text NOT NULL, message_id text NOT NULL,
	PRIMARY KEY (match_id, guild_id, kind)
);
CREATE TABLE IF NOT EXISTS ratings (
	discord_id text PRIMARY KEY, rating double precision NOT NULL, rated int NOT NULL, wins int NOT NULL, losses int NOT NULL,
	last_rated_at timestamptz
);
CREATE TABLE IF NOT EXISTS link_requests (
	request_id bigint PRIMARY KEY, discord_id text NOT NULL, guild_id text NOT NULL, profile_id bigint NOT NULL,
	created_at timestamptz NOT NULL, state text NOT NULL DEFAULT 'pending'
);
CREATE TABLE IF NOT EXISTS level_roles (guild_id text NOT NULL, step int NOT NULL, role_id text NOT NULL, PRIMARY KEY (guild_id, step));
CREATE TABLE IF NOT EXISTS member_levels (guild_id text NOT NULL, discord_id text NOT NULL, step int NOT NULL, PRIMARY KEY (guild_id, discord_id));
-- 2026-12-07 ranks + seasons (ranks.go); level_roles/member_levels are only read once, to delete the old roles.
CREATE TABLE IF NOT EXISTS rank_roles (guild_id text NOT NULL, rank int NOT NULL, role_id text NOT NULL, PRIMARY KEY (guild_id, rank));
CREATE TABLE IF NOT EXISTS member_ranks (guild_id text NOT NULL, discord_id text NOT NULL, rank int NOT NULL, season int NOT NULL,
	PRIMARY KEY (guild_id, discord_id));
CREATE TABLE IF NOT EXISTS season_results (season int NOT NULL, discord_id text NOT NULL, xp int NOT NULL, rank int NOT NULL,
	PRIMARY KEY (season, discord_id));

-- 2026-12-07 session scores (score.go). Idempotent: safe on every start.
ALTER TABLE matches ADD COLUMN IF NOT EXISTS capped boolean NOT NULL DEFAULT false;
ALTER TABLE ratings ADD COLUMN IF NOT EXISTS draws int NOT NULL DEFAULT 0;
ALTER TABLE ratings ADD COLUMN IF NOT EXISTS battle_wins int NOT NULL DEFAULT 0;
ALTER TABLE ratings ADD COLUMN IF NOT EXISTS battle_losses int NOT NULL DEFAULT 0;
ALTER TABLE ratings ADD COLUMN IF NOT EXISTS battle_draws int NOT NULL DEFAULT 0;
-- Old single-battle answers ('a' = A won, 'b' = B won) become one-battle session scores.
UPDATE matches SET claim_a = CASE claim_a WHEN 'a' THEN 's1-0-0' WHEN 'b' THEN 's0-1-0' ELSE claim_a END,
	claim_b = CASE claim_b WHEN 'a' THEN 's1-0-0' WHEN 'b' THEN 's0-1-0' ELSE claim_b END,
	outcome = CASE outcome WHEN 'a' THEN 's1-0-0' WHEN 'b' THEN 's0-1-0' ELSE outcome END
	WHERE claim_a IN ('a', 'b') OR claim_b IN ('a', 'b') OR outcome IN ('a', 'b');

-- 2026-12-07 bot events for the ops dashboard and /stats: what happened, never message content.
CREATE TABLE IF NOT EXISTS bot_events (
	id bigserial PRIMARY KEY,
	at timestamptz NOT NULL DEFAULT now(),
	kind text NOT NULL,
	match_id bigint,
	guild_id text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS bot_events_at_idx ON bot_events (at);

-- 2026-12-09 v2 (audit fixes + features). Idempotent.
-- posted: the battle post was made (retried each tick until it is; rows from before this column were posted).
ALTER TABLE matches ADD COLUMN IF NOT EXISTS posted boolean NOT NULL DEFAULT true;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS skip_reason text NOT NULL DEFAULT '';
-- frozen: the rated/capped status was fixed when the session was posted as final (elo.go).
ALTER TABLE matches ADD COLUMN IF NOT EXISTS frozen boolean NOT NULL DEFAULT false;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS reminder text NOT NULL DEFAULT '';
ALTER TABLE matches ADD COLUMN IF NOT EXISTS reminder_named boolean NOT NULL DEFAULT true;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS disputed_at timestamptz;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS disputed_by text NOT NULL DEFAULT '';
ALTER TABLE matches ADD COLUMN IF NOT EXISTS modq_reminded boolean NOT NULL DEFAULT false;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS auto_window_done boolean NOT NULL DEFAULT false;
-- Disputes from before disputed_at existed count from when they were made.
UPDATE matches SET disputed_at = COALESCE(first_at, created_at) WHERE state = 'disputed' AND disputed_at IS NULL;
-- 2026-12-12 batch 16: a claim given while the other's different claim was on record is confirmed (report.go).
ALTER TABLE matches ADD COLUMN IF NOT EXISTS confirm_a boolean NOT NULL DEFAULT false;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS confirm_b boolean NOT NULL DEFAULT false;
-- long_window: the one-sided window is 48 h (the silent player wasn't in the main server at the first answer); batch
-- 20: also set when the session is recorded if either player isn't in the main server (the unreported expiry). Batch
-- 21: no longer set for new sessions (everyone is pinged in their home server: 24 h); rows that have it keep 48 h.
ALTER TABLE matches ADD COLUMN IF NOT EXISTS long_window boolean NOT NULL DEFAULT false;
-- cap_kind: which daily cap kept a final session unrated ('pair' / 'player'; set by the replay, shown on the post).
ALTER TABLE matches ADD COLUMN IF NOT EXISTS cap_kind text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS member_settings (
	discord_id text PRIMARY KEY,
	hide_board boolean NOT NULL DEFAULT false,  -- hidden from leaderboards (rating kept)
	reminders boolean NOT NULL DEFAULT true,    -- reminder lines name this player
	updated_at timestamptz NOT NULL DEFAULT now()
);
`

func OpenStore(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := pool.Exec(ctx, schema+tournamentSchema+schema17b+batch17cSchema+schema21+schema22+schema23+schema38+schema42+schema44+schema48+schema57+schema58+schema59+schema60+schema124+schema125+schema172+schemaTeamTier+schema198+schemaLinkPost+schema199+schema202); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.pool.QueryRow(ctx, `SELECT value FROM meta WHERE key = $1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) DeleteMeta(ctx context.Context, key string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM meta WHERE key = $1`, key)
	return err
}

func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO meta (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, value)
	return err
}

// Match is a matches row.
type Match struct {
	ID                 int64
	A, B               string
	APID, BPID         uint32
	MType              int
	StartedAt, EndedAt time.Time
	DurationS          int
	Report             Report
	Rated              bool
	Capped             bool   // final, not rated: a daily cap was reached
	CapKind            string // which cap (elo.go CapPair / CapPlayer; batch 16)
	DeltaA, DeltaB     int
	AfterA, AfterB     float64
	TID                int64  // tournament this session decides a set of (0 = none)
	TKey               int    // that set's key
	TRated             bool   // the tournament's rated setting (true for ordinary sessions)
	Posted             bool   // the battle post was made (pollBattles retries until it is)
	SkipReason         string // why a skipped session isn't posted: "short" (default), "banned" or "casual" (modes.go)
	Frozen             bool   // rated/capped status fixed (elo.go)
	Reminder           string // reminder shown on the post (report.go Reminder*)
	ReminderNamed      bool   // the reminder line names the silent player (their /settings)
	ModqReminded       bool   // the 48 h dispute reminder was posted
	AutoWindowDone     bool   // the 24 h dispute window of a modded result is over (button removed)
	DecidedIn          string // batch 21: the server whose mod settled, voided or corrected it ("" = none)
	SameOrigin         bool   // batch 42: same console or same home connection (the game server's flags; rules42.go)
	NewSide            string // batch 42: the side whose newness scaled the other's change ("a" / "b"; "" = none)
	NewOpps, NewNeed   int    // batch 42: that player's qualifying opponents before the session, of how many needed
	BoardTier          string // batch 44: both were on the looking-for-battle board for this tier (the report card's start)
	TierDeltaA         int    // batch 44: a rated match with a tier: the change in that tier's rating
	TierDeltaB         int
	TierAfterA         float64 // batch 44: the tier ratings after it
	TierAfterB         float64
	ServerSaw          string // batch 124: what the game server saw (serverresults.go), "" = nothing
	ServerShown        string // batch 172: the ServerSaw the players are shown (serverclaim.go)
	ServerTier         string // batch 177: the tier of the teams the game server saw ("" = not known, tierNone = no format tier; teamtier.go)
	ServerQuit         string // batch 198: the player (ClaimA / ClaimB) whose console vanished in the last battle, which the other one won
	NoRecord           bool   // batch 198: the server has no recording: no result comes
}

// Tier: the tier of the match's final outcome ("" = none; batch 44, tiers44.go).
func (m *Match) Tier() string { return ClaimTier(m.Report.Outcome) }

const matchCols = `id, a_discord, b_discord, a_pid, b_pid, mtype, started_at, ended_at, duration_s, claim_a, claim_b, first_at, state,
	outcome, final_at, final_by, voided_by, rated, delta_a, delta_b, after_a, after_b, created_at, capped, t_id, t_key, t_rated,
	posted, skip_reason, frozen, reminder, reminder_named, disputed_at, disputed_by, modq_reminded, auto_window_done, confirm_a, confirm_b, long_window, cap_kind, decided_in,
	same_origin, new_side, new_opps, new_need, board_tier, tier_delta_a, tier_delta_b, tier_after_a, tier_after_b, server_saw, server_shown, server_tier,
	server_quit, no_record, contest_by, contest_claim, contest_at, contest_state, contest_backs`

func scanMatch(row pgx.Row) (*Match, error) {
	var m Match
	var apid, bpid int64
	var first, final, disputed, contest *time.Time
	err := row.Scan(&m.ID, &m.A, &m.B, &apid, &bpid, &m.MType, &m.StartedAt, &m.EndedAt, &m.DurationS, &m.Report.ClaimA, &m.Report.ClaimB,
		&first, &m.Report.State, &m.Report.Outcome, &final, &m.Report.FinalBy, &m.Report.VoidedBy, &m.Rated, &m.DeltaA, &m.DeltaB,
		&m.AfterA, &m.AfterB, &m.Report.CreatedAt, &m.Capped, &m.TID, &m.TKey, &m.TRated,
		&m.Posted, &m.SkipReason, &m.Frozen, &m.Reminder, &m.ReminderNamed, &disputed, &m.Report.DisputedBy, &m.ModqReminded, &m.AutoWindowDone,
		&m.Report.ConfirmA, &m.Report.ConfirmB, &m.Report.LongWindow, &m.CapKind, &m.DecidedIn,
		&m.SameOrigin, &m.NewSide, &m.NewOpps, &m.NewNeed, &m.BoardTier, &m.TierDeltaA, &m.TierDeltaB, &m.TierAfterA, &m.TierAfterB, &m.ServerSaw, &m.ServerShown, &m.ServerTier,
		&m.ServerQuit, &m.NoRecord, &m.Report.ContestBy, &m.Report.ContestClaim, &contest, &m.Report.ContestState, &m.Report.ContestBacks)
	if err != nil {
		return nil, err
	}
	m.APID, m.BPID = uint32(apid), uint32(bpid)
	m.Report.EndedAt = m.EndedAt
	if first != nil {
		m.Report.FirstAt = *first
	}
	if final != nil {
		m.Report.FinalAt = *final
	}
	if disputed != nil {
		m.Report.DisputedAt = *disputed
	}
	if contest != nil {
		m.Report.ContestAt = *contest
	}
	return &m, nil
}

// InsertMatch stores a session in m.Report.State (pending, or skipped for a short one; empty = pending).
// ok=false when the session was already recorded.
func (s *Store) InsertMatch(ctx context.Context, m *Match) (bool, error) {
	state := m.Report.State
	if state == "" {
		state = StatePending
	}
	tag, err := s.pool.Exec(ctx, `INSERT INTO matches (id, a_discord, b_discord, a_pid, b_pid, mtype, started_at, ended_at, duration_s, state,
		posted, skip_reason, long_window, same_origin, board_tier, no_record) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		ON CONFLICT (id) DO NOTHING`,
		m.ID, m.A, m.B, int64(m.APID), int64(m.BPID), m.MType, m.StartedAt, m.EndedAt, m.DurationS, state, state == StateSkipped, m.SkipReason,
		m.Report.LongWindow, m.SameOrigin, m.BoardTier, m.NoRecord)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) Match(ctx context.Context, id int64) (*Match, error) {
	return scanMatch(s.pool.QueryRow(ctx, `SELECT `+matchCols+` FROM matches WHERE id = $1`, id))
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// SaveReport writes the report columns.
func (s *Store) SaveReport(ctx context.Context, m *Match) error {
	r := m.Report
	_, err := s.pool.Exec(ctx, `UPDATE matches SET claim_a = $2, claim_b = $3, first_at = $4, state = $5, outcome = $6, final_at = $7,
		final_by = $8, voided_by = $9, disputed_at = $10, disputed_by = $11, confirm_a = $12, confirm_b = $13, long_window = $14,
		tier = $15, contest_by = $16, contest_claim = $17, contest_at = $18, contest_state = $19, contest_backs = $20 WHERE id = $1`,
		m.ID, r.ClaimA, r.ClaimB, nullTime(r.FirstAt), r.State, r.Outcome, nullTime(r.FinalAt), r.FinalBy, r.VoidedBy, nullTime(r.DisputedAt),
		r.DisputedBy, r.ConfirmA, r.ConfirmB, r.LongWindow, ClaimTier(r.Outcome), r.ContestBy, r.ContestClaim, nullTime(r.ContestAt), r.ContestState,
		r.ContestBacks)
	return err
}

// SetMatchFlags writes the bookkeeping columns (posted, reminders, auto window).
func (s *Store) SetMatchFlags(ctx context.Context, m *Match) error {
	_, err := s.pool.Exec(ctx, `UPDATE matches SET posted = $2, reminder = $3, reminder_named = $4, modq_reminded = $5, auto_window_done = $6
		WHERE id = $1`, m.ID, m.Posted, m.Reminder, m.ReminderNamed, m.ModqReminded, m.AutoWindowDone)
	return err
}

// UnpostedMatches: sessions whose battle post still has to be made (not skipped), newest RetryPostsFor only.
func (s *Store) UnpostedMatches(ctx context.Context, since time.Time) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE NOT posted AND state <> 'skipped' AND ended_at >= $1 ORDER BY id`, since)
}

// DisputedMatches: every open dispute.
func (s *Store) DisputedMatches(ctx context.Context) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'disputed' ORDER BY id`)
}

// AutoWindowOpen: results that finished by themselves whose dispute window hasn't been closed yet.
func (s *Store) AutoWindowOpen(ctx context.Context) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' AND final_by IN ($1, $2) AND NOT auto_window_done ORDER BY id`, FinalByModded, FinalByServer)
}

// NeedsReplay: a final session whose rated status isn't frozen yet (a replay failed or hasn't run).
func (s *Store) NeedsReplay(ctx context.Context) (bool, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM matches WHERE state = 'final' AND NOT frozen AND outcome <> $1`, ClaimDNF).Scan(&n)
	return n > 0, err
}

// DeleteManualMatch removes a mod-entered match (negative id) that never got its score (batch 52, bot audit UX-13).
func (s *Store) DeleteManualMatch(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM matches WHERE id = $1 AND id < 0 AND state = 'pending'`, id)
	return err
}

// NextManualID: an id for a session a mod enters by hand (/match create): negative, so it can never collide with the
// game server's battle ids.
func (s *Store) NextManualID(ctx context.Context) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT LEAST(COALESCE(MIN(id), 0), 0) - 1 FROM matches`).Scan(&id)
	return id, err
}

// SetSessions: every session attached to tournament set (tid, key), in session order.
func (s *Store) SetSessions(ctx context.Context, tid int64, key int) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE t_id = $1 AND t_key = $2 ORDER BY started_at, id`, tid, key)
}

// Between: final sessions between two Discord accounts (either side), oldest first.
func (s *Store) Between(ctx context.Context, a, b string) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' AND ((a_discord = $1 AND b_discord = $2) OR (a_discord = $2 AND b_discord = $1))
		ORDER BY started_at, id`, a, b)
}

// FinalOf: a player's final sessions, oldest first.
func (s *Store) FinalOf(ctx context.Context, id string) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' AND (a_discord = $1 OR b_discord = $1) ORDER BY started_at, id`, id)
}

// AllMatches: every session (for /export), oldest first.
func (s *Store) AllMatches(ctx context.Context) ([]*Match, error) {
	return s.queryMatches(ctx, `ORDER BY started_at, id`)
}

// MemberSettings is a member_settings row (defaults when absent).
type MemberSettings struct {
	HideBoard bool
	Reminders bool
}

func (s *Store) Settings(ctx context.Context, id string) (MemberSettings, error) {
	ms := MemberSettings{Reminders: true}
	err := s.pool.QueryRow(ctx, `SELECT hide_board, reminders FROM member_settings WHERE discord_id = $1`, id).Scan(&ms.HideBoard, &ms.Reminders)
	if errors.Is(err, pgx.ErrNoRows) {
		return MemberSettings{Reminders: true}, nil
	}
	return ms, err
}

func (s *Store) SetSettings(ctx context.Context, id string, ms MemberSettings) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO member_settings (discord_id, hide_board, reminders, updated_at) VALUES ($1, $2, $3, now())
		ON CONFLICT (discord_id) DO UPDATE SET hide_board = EXCLUDED.hide_board, reminders = EXCLUDED.reminders, updated_at = now()`,
		id, ms.HideBoard, ms.Reminders)
	return err
}

// HiddenFromBoard: every member who chose to be hidden from leaderboards.
func (s *Store) HiddenFromBoard(ctx context.Context) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id FROM member_settings WHERE hide_board`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SeasonResultsOf: a player's final levels of every ended season, oldest first.
func (s *Store) SeasonResultsOf(ctx context.Context, id string) ([]struct{ Season, XP, Rank int }, error) {
	rows, err := s.pool.Query(ctx, `SELECT season, xp, rank FROM season_results WHERE discord_id = $1 ORDER BY season`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []struct{ Season, XP, Rank int }
	for rows.Next() {
		var r struct{ Season, XP, Rank int }
		if err := rows.Scan(&r.Season, &r.XP, &r.Rank); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// discordIDColumns: every bot table column that holds a member's Discord id (rewritten by RewriteMember).
var discordIDColumns = [][2]string{
	{"matches", "a_discord"}, {"matches", "b_discord"}, {"matches", "voided_by"}, {"matches", "disputed_by"}, {"matches", "contest_by"},
	{"tournament_players", "discord_id"}, {"tournament_matches", "a"}, {"tournament_matches", "b"},
	{"tournament_matches", "winner"}, {"tournament_matches", "loser"}, {"tournaments", "champion"},
	{"tournaments", "created_by"}, {"guild_settings", "champion_holder"}, {"link_requests", "discord_id"},
}

// RewriteMember replaces Discord id from by to everywhere in the bot's tables, in one transaction, and moves or
// drops the per-member rows: forget=true (to is a tombstone) deletes settings, levels and season results; otherwise
// (a transfer) they move to to (to's own rows win on a clash). Ratings are rebuilt by the next replay.
func (s *Store) RewriteMember(ctx context.Context, from, to string, forget bool) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Both accounts in the same tournament: keep to's row (else the key would clash).
	if _, err := tx.Exec(ctx, `DELETE FROM tournament_players p WHERE discord_id = $1 AND EXISTS
		(SELECT 1 FROM tournament_players q WHERE q.tournament_id = p.tournament_id AND q.discord_id = $2)`, from, to); err != nil {
		return err
	}
	for _, tc := range discordIDColumns {
		if _, err := tx.Exec(ctx, `UPDATE `+tc[0]+` SET `+tc[1]+` = $2 WHERE `+tc[1]+` = $1`, from, to); err != nil {
			return err
		}
	}
	// matches.final_by "mod:<id>" mentions a mod, not a player: left as is.
	if forget {
		for _, q := range []string{`DELETE FROM member_settings WHERE discord_id = $1`, `DELETE FROM member_ranks WHERE discord_id = $1`,
			`DELETE FROM season_results WHERE discord_id = $1`, `DELETE FROM ratings WHERE discord_id = $1`,
			`DELETE FROM member_levels WHERE discord_id = $1`} {
			if _, err := tx.Exec(ctx, q, from); err != nil {
				return err
			}
		}
	} else {
		if _, err := tx.Exec(ctx, `INSERT INTO member_settings (discord_id, hide_board, reminders) SELECT $2, hide_board, reminders
			FROM member_settings WHERE discord_id = $1 ON CONFLICT (discord_id) DO NOTHING`, from, to); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO season_results (season, discord_id, xp, rank) SELECT season, $2, xp, rank
			FROM season_results WHERE discord_id = $1 ON CONFLICT (season, discord_id) DO NOTHING`, from, to); err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM member_settings WHERE discord_id = $1`, `DELETE FROM season_results WHERE discord_id = $1`,
			`DELETE FROM member_ranks WHERE discord_id = $1`, `DELETE FROM ratings WHERE discord_id = $1`,
			`DELETE FROM member_levels WHERE discord_id = $1`} {
			if _, err := tx.Exec(ctx, q, from); err != nil {
				return err
			}
		}
	}
	for _, f := range memberRewriteHooks { // batch 17b tables (store_batch17b.go)
		if err := f(ctx, tx, from, to, forget); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) queryMatches(ctx context.Context, where string, args ...any) ([]*Match, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+matchCols+` FROM matches `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Match
	for rows.Next() {
		m, err := scanMatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) OpenMatches(ctx context.Context) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state IN ('pending', 'waiting') ORDER BY id`)
}

// Batch 177: with the contested ones (Report.Contested), whose score still counts.
func (s *Store) FinalMatches(ctx context.Context) ([]*Match, error) {
	ms, err := s.queryMatches(ctx, `WHERE `+countsSQL+` ORDER BY id`)
	for _, m := range ms {
		m.Report.Outcome, _ = m.Result()
	}
	return ms, err
}

// countsSQL: a matches row whose score counts: final, or contested.
const countsSQL = `(state = 'final' OR state = 'disputed' AND disputed_by <> '')`

// MatchesOf: every session of a player (any state), oldest first.
func (s *Store) MatchesOf(ctx context.Context, id string) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE a_discord = $1 OR b_discord = $1 ORDER BY id`, id)
}

// HistoryPage: a player's matches newest first (by start; skipped ones left out), limit from offset, and how many
// there are in all (/profile's match list, batch 16).
func (s *Store) HistoryPage(ctx context.Context, discordID string, offset, limit int) ([]*Match, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM matches WHERE (a_discord = $1 OR b_discord = $1) AND (state <> 'skipped' OR skip_reason = 'casual')`,
		discordID).Scan(&total); err != nil {
		return nil, 0, err
	}
	ms, err := s.queryMatches(ctx, `WHERE (a_discord = $1 OR b_discord = $1) AND (state <> 'skipped' OR skip_reason = 'casual') ORDER BY started_at DESC, id DESC
		OFFSET $2 LIMIT $3`, discordID, offset, limit)
	return ms, total, err
}

// SaveReplay stores ratings and per-match deltas; returns the ids whose shown numbers changed.
func (s *Store) SaveReplay(ctx context.Context, players map[string]*PlayerRating, deltas map[int64]MatchDelta, finals []*Match) ([]int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `DELETE FROM ratings`); err != nil {
		return nil, err
	}
	for _, p := range players {
		if _, err := tx.Exec(ctx, `INSERT INTO ratings (discord_id, rating, rated, wins, losses, draws, battle_wins, battle_losses,
			battle_draws, last_rated_at, opponents) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, p.DiscordID, p.Rating, p.Rated,
			p.Wins, p.Losses, p.Draws, p.BattleWins, p.BattleLosses, p.BattleDraws, nullTime(p.LastRatedAt), p.Opponents); err != nil {
			return nil, err
		}
	}
	if err := saveTierRatings(ctx, tx, players); err != nil { // batch 44
		return nil, err
	}
	var changed []int64
	for _, m := range finals {
		d := deltas[m.ID]
		shownSame := d.Rated == m.Rated && d.Capped == m.Capped && d.DeltaA == m.DeltaA && d.DeltaB == m.DeltaB &&
			Shown(d.AfterA) == Shown(m.AfterA) && Shown(d.AfterB) == Shown(m.AfterB) && d.CapKind == m.CapKind &&
			d.NewSide == m.NewSide && d.NewOpps == m.NewOpps && d.NewNeed == m.NewNeed &&
			d.TierDeltaA == m.TierDeltaA && d.TierDeltaB == m.TierDeltaB && Shown(d.TierAfterA) == Shown(m.TierAfterA) &&
			Shown(d.TierAfterB) == Shown(m.TierAfterB)
		// A match that didn't finish is not frozen: a mod may still correct it to a score, which then counts (batch 168).
		freeze := m.Report.Outcome != ClaimDNF
		if m.Frozen == freeze && shownSame {
			continue
		}
		// Every other final session's rated status is frozen from its first replay on (elo.go).
		if _, err := tx.Exec(ctx, `UPDATE matches SET rated = $2, delta_a = $3, delta_b = $4, after_a = $5, after_b = $6, capped = $7,
			frozen = $16, cap_kind = $8, new_side = $9, new_opps = $10, new_need = $11, tier_delta_a = $12, tier_delta_b = $13,
			tier_after_a = $14, tier_after_b = $15 WHERE id = $1`, m.ID, d.Rated, d.DeltaA, d.DeltaB,
			d.AfterA, d.AfterB, d.Capped, d.CapKind, d.NewSide, d.NewOpps, d.NewNeed, d.TierDeltaA, d.TierDeltaB, d.TierAfterA,
			d.TierAfterB, freeze); err != nil {
			return nil, err
		}
		if !shownSame {
			changed = append(changed, m.ID)
		}
	}
	// Sessions no longer final (voided, disputed) lose their numbers, and are rated anew if they become final again.
	if _, err := tx.Exec(ctx, `UPDATE matches SET rated = false, frozen = false, delta_a = 0, delta_b = 0, capped = false, cap_kind = '', new_side = '',
		new_opps = 0, new_need = 0, tier_delta_a = 0, tier_delta_b = 0, tier_after_a = 0, tier_after_b = 0
		WHERE NOT `+countsSQL+` AND (rated OR capped OR frozen)`); err != nil {
		return nil, err
	}
	return changed, tx.Commit(ctx)
}

func (s *Store) Ratings(ctx context.Context) (map[string]*PlayerRating, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, rating, rated, wins, losses, draws, battle_wins, battle_losses, battle_draws,
		last_rated_at, opponents FROM ratings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*PlayerRating{}
	for rows.Next() {
		var p PlayerRating
		var last *time.Time
		if err := rows.Scan(&p.DiscordID, &p.Rating, &p.Rated, &p.Wins, &p.Losses, &p.Draws, &p.BattleWins, &p.BattleLosses,
			&p.BattleDraws, &last, &p.Opponents); err != nil {
			return nil, err
		}
		if last != nil {
			p.LastRatedAt = *last
		}
		out[p.DiscordID] = &p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := s.loadTierRatings(ctx, out); err != nil { // batch 44
		return nil, err
	}
	return out, nil
}

type Post struct {
	MatchID              int64
	GuildID, Kind        string
	ChannelID, MessageID string
}

func (s *Store) AddPost(ctx context.Context, p Post) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO posts (match_id, guild_id, kind, channel_id, message_id) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (match_id, guild_id, kind) DO UPDATE SET channel_id = EXCLUDED.channel_id, message_id = EXCLUDED.message_id`,
		p.MatchID, p.GuildID, p.Kind, p.ChannelID, p.MessageID)
	return err
}

func (s *Store) Posts(ctx context.Context, matchID int64) ([]Post, error) {
	rows, err := s.pool.Query(ctx, `SELECT match_id, guild_id, kind, channel_id, message_id FROM posts WHERE match_id = $1`, matchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Post
	for rows.Next() {
		var p Post
		if err := rows.Scan(&p.MatchID, &p.GuildID, &p.Kind, &p.ChannelID, &p.MessageID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type LinkRequest struct {
	RequestID int64
	DiscordID string
	GuildID   string
	ProfileID uint32
	CreatedAt time.Time
}

func (s *Store) AddLinkRequest(ctx context.Context, r LinkRequest) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO link_requests (request_id, discord_id, guild_id, profile_id, created_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (request_id) DO NOTHING`, r.RequestID, r.DiscordID, r.GuildID, int64(r.ProfileID), r.CreatedAt)
	return err
}

func (s *Store) PendingLinkRequests(ctx context.Context) ([]LinkRequest, error) {
	rows, err := s.pool.Query(ctx, `SELECT request_id, discord_id, guild_id, profile_id, created_at FROM link_requests WHERE state = 'pending'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LinkRequest
	for rows.Next() {
		var r LinkRequest
		var pid int64
		if err := rows.Scan(&r.RequestID, &r.DiscordID, &r.GuildID, &pid, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.ProfileID = uint32(pid)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Bot event kinds (bot_events; /stats and the ops dashboard).
const (
	EventLinkStarted    = "link_started"
	EventLinkDone       = "link_done"
	EventLinkExpired    = "link_expired"
	EventReportPosted   = "report_posted"
	EventReportAnswered = "report_answered"
	EventDisputed       = "disputed"
	EventExpired        = "expired"
	EventVoided         = "voided"
	EventFinal          = "final"
	EventAutoFinal      = "auto_final"  // settled by the modded ROM's reports
	EventModCreated     = "mod_created" // /match create
	EventModScore       = "mod_score"   // /match set-score
)

// EventKinds in display order.
var EventKinds = []string{EventLinkStarted, EventLinkDone, EventLinkExpired, EventReportPosted, EventReportAnswered, EventFinal,
	EventAutoFinal, EventServerFinal, EventContest, EventContestAgreed, EventDisputed, EventExpired, EventVoided, EventModCreated, EventModScore, EventServerAgree, EventServerDiffer}

// AddEvent records one event (matchID 0 = none).
func (s *Store) AddEvent(ctx context.Context, kind string, matchID int64, guildID string) error {
	var mid *int64
	if matchID != 0 {
		mid = &matchID
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO bot_events (at, kind, match_id, guild_id) VALUES ($1, $2, $3, $4)`, time.Now().UTC(), kind, mid, guildID)
	return err
}

// EventCounts: events per kind since since.
func (s *Store) EventCounts(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT kind, count(*) FROM bot_events WHERE at >= $1 GROUP BY kind`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

func (s *Store) SetLinkRequestState(ctx context.Context, id int64, state string) error {
	_, err := s.pool.Exec(ctx, `UPDATE link_requests SET state = $2 WHERE request_id = $1`, id, state)
	return err
}

func (s *Store) LevelRoles(ctx context.Context, guildID string) (map[int]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT step, role_id FROM level_roles WHERE guild_id = $1`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var step int
		var id string
		if err := rows.Scan(&step, &id); err != nil {
			return nil, err
		}
		out[step] = id
	}
	return out, rows.Err()
}

// ClearLevelRoles forgets the old level roles of a guild (after they were deleted from it).
func (s *Store) ClearLevelRoles(ctx context.Context, guildID string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM level_roles WHERE guild_id = $1`, guildID); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM member_levels WHERE guild_id = $1`, guildID)
	return err
}

func (s *Store) RankRoles(ctx context.Context, guildID string) (map[int]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT rank, role_id FROM rank_roles WHERE guild_id = $1`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var rank int
		var id string
		if err := rows.Scan(&rank, &id); err != nil {
			return nil, err
		}
		out[rank] = id
	}
	return out, rows.Err()
}

func (s *Store) SetRankRole(ctx context.Context, guildID string, rank int, roleID string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO rank_roles (guild_id, rank, role_id) VALUES ($1, $2, $3)
		ON CONFLICT (guild_id, rank) DO UPDATE SET role_id = EXCLUDED.role_id`, guildID, rank, roleID)
	return err
}

// DropRankRole forgets the role of a level that no longer exists (batch 195).
func (s *Store) DropRankRole(ctx context.Context, guildID string, rank int) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM rank_roles WHERE guild_id = $1 AND rank = $2`, guildID, rank)
	return err
}

// MemberRank: the rank (and season) last given to a member; known=false when never.
func (s *Store) MemberRank(ctx context.Context, guildID, discordID string) (rank, season int, known bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT rank, season FROM member_ranks WHERE guild_id = $1 AND discord_id = $2`, guildID, discordID).Scan(&rank, &season)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, false, nil
	}
	return rank, season, err == nil, err
}

func (s *Store) SetMemberRank(ctx context.Context, guildID, discordID string, rank, season int) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO member_ranks (guild_id, discord_id, rank, season) VALUES ($1, $2, $3, $4)
		ON CONFLICT (guild_id, discord_id) DO UPDATE SET rank = EXCLUDED.rank, season = EXCLUDED.season`, guildID, discordID, rank, season)
	return err
}

// PairDailyDrawXP: how many drawn matches of a pair give XP per server day (batch 168; their rating is unchanged).
const PairDailyDrawXP = 3

// RatedSessionXP: match XP (win/draw/loss) per player from rated sessions that started in [from, to) (zero from = no lower bound).
func (s *Store) RatedSessionXP(ctx context.Context, from, to time.Time) (map[string]int, error) {
	// outcome is "s<A battle wins>-<B battle wins>-<draws>" from A's side (score.go); per side: more wins = XPWin,
	// fewer = XPLoss, equal = XPDraw.
	rows, err := s.pool.Query(ctx, `WITH c AS (
		SELECT a_discord, b_discord, started_at, id, rated, CASE WHEN state = 'final' THEN outcome ELSE claim_a END AS outcome
		FROM matches WHERE `+countsSQL+`), r AS (
		SELECT a_discord, b_discord, split_part(substr(outcome, 2), '-', 1)::int AS aw, split_part(substr(outcome, 2), '-', 2)::int AS bw,
			started_at, id
		FROM c WHERE rated AND outcome LIKE 's%' AND ($1::timestamptz IS NULL OR started_at >= $1) AND started_at < $2), n AS (
		SELECT *, row_number() OVER (PARTITION BY least(a_discord, b_discord), greatest(a_discord, b_discord), aw = bw,
			((started_at AT TIME ZONE 'America/New_York') - interval '6 hours')::date ORDER BY started_at, id) AS nth FROM r),
	k AS (SELECT * FROM n WHERE aw <> bw OR nth <= $6)
	SELECT d, sum(xp)::int FROM (
		SELECT a_discord AS d, CASE WHEN aw > bw THEN $3::int WHEN aw < bw THEN $5::int ELSE $4::int END AS xp FROM k
		UNION ALL
		SELECT b_discord, CASE WHEN bw > aw THEN $3::int WHEN bw < aw THEN $5::int ELSE $4::int END FROM k
	) x GROUP BY d`, nullTime(from), to, XPWin, XPDraw, XPLoss, PairDailyDrawXP)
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

// SeasonResult is a player's final XP and rank in an ended season.
type SeasonResult struct {
	DiscordID string
	XP, Rank  int
}

// SaveSeasonResults stores an ended season's final XP and ranks (idempotent).
func (s *Store) SaveSeasonResults(ctx context.Context, season int, rs []SeasonResult) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, r := range rs {
		if _, err := tx.Exec(ctx, `INSERT INTO season_results (season, discord_id, xp, rank) VALUES ($1, $2, $3, $4)
			ON CONFLICT (season, discord_id) DO UPDATE SET xp = EXCLUDED.xp, rank = EXCLUDED.rank`, season, r.DiscordID, r.XP, r.Rank); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// SeasonResults: every player's final result of season (any order).
func (s *Store) SeasonResults(ctx context.Context, season int) ([]SeasonResult, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, xp, rank FROM season_results WHERE season = $1`, season)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeasonResult
	for rows.Next() {
		var r SeasonResult
		if err := rows.Scan(&r.DiscordID, &r.XP, &r.Rank); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SeasonResultOf: a player's result in season; ok=false when none.
func (s *Store) SeasonResultOf(ctx context.Context, season int, discordID string) (SeasonResult, bool, error) {
	r := SeasonResult{DiscordID: discordID}
	err := s.pool.QueryRow(ctx, `SELECT xp, rank FROM season_results WHERE season = $1 AND discord_id = $2`, season, discordID).Scan(&r.XP, &r.Rank)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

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
	if _, err := pool.Exec(ctx, schema+tournamentSchema); err != nil {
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
	Capped             bool // final, not rated: a daily cap was reached
	DeltaA, DeltaB     int
	AfterA, AfterB     float64
	TID                int64 // tournament this session decides a set of (0 = none)
	TKey               int   // that set's key
	TRated             bool  // the tournament's rated setting (true for ordinary sessions)
}

const matchCols = `id, a_discord, b_discord, a_pid, b_pid, mtype, started_at, ended_at, duration_s, claim_a, claim_b, first_at, state,
	outcome, final_at, final_by, voided_by, rated, delta_a, delta_b, after_a, after_b, created_at, capped, t_id, t_key, t_rated`

func scanMatch(row pgx.Row) (*Match, error) {
	var m Match
	var apid, bpid int64
	var first, final *time.Time
	err := row.Scan(&m.ID, &m.A, &m.B, &apid, &bpid, &m.MType, &m.StartedAt, &m.EndedAt, &m.DurationS, &m.Report.ClaimA, &m.Report.ClaimB,
		&first, &m.Report.State, &m.Report.Outcome, &final, &m.Report.FinalBy, &m.Report.VoidedBy, &m.Rated, &m.DeltaA, &m.DeltaB,
		&m.AfterA, &m.AfterB, &m.Report.CreatedAt, &m.Capped, &m.TID, &m.TKey, &m.TRated)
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
	return &m, nil
}

// InsertMatch stores a session in m.Report.State (pending, or skipped for a short one; empty = pending).
// ok=false when the session was already recorded.
func (s *Store) InsertMatch(ctx context.Context, m *Match) (bool, error) {
	state := m.Report.State
	if state == "" {
		state = StatePending
	}
	tag, err := s.pool.Exec(ctx, `INSERT INTO matches (id, a_discord, b_discord, a_pid, b_pid, mtype, started_at, ended_at, duration_s, state)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (id) DO NOTHING`,
		m.ID, m.A, m.B, int64(m.APID), int64(m.BPID), m.MType, m.StartedAt, m.EndedAt, m.DurationS, state)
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
		final_by = $8, voided_by = $9 WHERE id = $1`, m.ID, r.ClaimA, r.ClaimB, nullTime(r.FirstAt), r.State, r.Outcome, nullTime(r.FinalAt),
		r.FinalBy, r.VoidedBy)
	return err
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

func (s *Store) FinalMatches(ctx context.Context) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' ORDER BY id`)
}

// History: a player's latest matches.
func (s *Store) History(ctx context.Context, discordID string, limit int) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE a_discord = $1 OR b_discord = $1 ORDER BY id DESC LIMIT $2`, discordID, limit)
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
			battle_draws, last_rated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, p.DiscordID, p.Rating, p.Rated, p.Wins, p.Losses,
			p.Draws, p.BattleWins, p.BattleLosses, p.BattleDraws, nullTime(p.LastRatedAt)); err != nil {
			return nil, err
		}
	}
	var changed []int64
	for _, m := range finals {
		d := deltas[m.ID]
		if d.Rated == m.Rated && d.Capped == m.Capped && d.DeltaA == m.DeltaA && d.DeltaB == m.DeltaB &&
			int(d.AfterA) == int(m.AfterA) && int(d.AfterB) == int(m.AfterB) {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE matches SET rated = $2, delta_a = $3, delta_b = $4, after_a = $5, after_b = $6, capped = $7
			WHERE id = $1`, m.ID, d.Rated, d.DeltaA, d.DeltaB, d.AfterA, d.AfterB, d.Capped); err != nil {
			return nil, err
		}
		changed = append(changed, m.ID)
	}
	// Sessions no longer final (voided) lose their numbers.
	if _, err := tx.Exec(ctx, `UPDATE matches SET rated = false, delta_a = 0, delta_b = 0, capped = false
		WHERE state <> 'final' AND (rated OR capped)`); err != nil {
		return nil, err
	}
	return changed, tx.Commit(ctx)
}

func (s *Store) Ratings(ctx context.Context) (map[string]*PlayerRating, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, rating, rated, wins, losses, draws, battle_wins, battle_losses, battle_draws,
		last_rated_at FROM ratings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*PlayerRating{}
	for rows.Next() {
		var p PlayerRating
		var last *time.Time
		if err := rows.Scan(&p.DiscordID, &p.Rating, &p.Rated, &p.Wins, &p.Losses, &p.Draws, &p.BattleWins, &p.BattleLosses,
			&p.BattleDraws, &last); err != nil {
			return nil, err
		}
		if last != nil {
			p.LastRatedAt = *last
		}
		out[p.DiscordID] = &p
	}
	return out, rows.Err()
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
)

// EventKinds in display order.
var EventKinds = []string{EventLinkStarted, EventLinkDone, EventLinkExpired, EventReportPosted, EventReportAnswered, EventFinal,
	EventDisputed, EventExpired, EventVoided}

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

// RatedSessionXP: match XP (win/draw/loss) per player from rated sessions that started in [from, to) (zero from = no lower bound).
func (s *Store) RatedSessionXP(ctx context.Context, from, to time.Time) (map[string]int, error) {
	// outcome is "s<A battle wins>-<B battle wins>-<draws>" from A's side (score.go); per side: more wins = XPWin,
	// fewer = XPLoss, equal = XPDraw.
	rows, err := s.pool.Query(ctx, `WITH r AS (
		SELECT a_discord, b_discord, split_part(substr(outcome, 2), '-', 1)::int AS aw, split_part(substr(outcome, 2), '-', 2)::int AS bw
		FROM matches WHERE state = 'final' AND rated AND outcome LIKE 's%' AND ($1::timestamptz IS NULL OR started_at >= $1) AND started_at < $2)
	SELECT d, sum(xp)::int FROM (
		SELECT a_discord AS d, CASE WHEN aw > bw THEN $3::int WHEN aw < bw THEN $5::int ELSE $4::int END AS xp FROM r
		UNION ALL
		SELECT b_discord, CASE WHEN bw > aw THEN $3::int WHEN bw < aw THEN $5::int ELSE $4::int END FROM r
	) x GROUP BY d`, nullTime(from), to, XPWin, XPDraw, XPLoss)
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

// SeasonResultOf: a player's result in season; ok=false when none.
func (s *Store) SeasonResultOf(ctx context.Context, season int, discordID string) (SeasonResult, bool, error) {
	r := SeasonResult{DiscordID: discordID}
	err := s.pool.QueryRow(ctx, `SELECT xp, rank FROM season_results WHERE season = $1 AND discord_id = $2`, season, discordID).Scan(&r.XP, &r.Rank)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

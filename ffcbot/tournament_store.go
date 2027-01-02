package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Tournament and per-server settings storage (2026-12-09). Created by the idempotent schema in OpenStore.
const tournamentSchema = `
CREATE TABLE IF NOT EXISTS guild_settings (
	guild_id text PRIMARY KEY,
	links_channel text NOT NULL DEFAULT '', battle_channel text NOT NULL DEFAULT '', leaderboard_channel text NOT NULL DEFAULT '',
	modqueue_channel text NOT NULL DEFAULT '', tournament_channel text NOT NULL DEFAULT '', mod_role text NOT NULL DEFAULT '',
	champion_role text NOT NULL DEFAULT '', champion_holder text NOT NULL DEFAULT '',
	updated_by text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS tournaments (
	id bigserial PRIMARY KEY,
	guild_id text NOT NULL, name text NOT NULL, format text NOT NULL, best_of int NOT NULL, rated boolean NOT NULL,
	bracket_reset boolean NOT NULL DEFAULT false, seeding text NOT NULL DEFAULT 'elo',
	state text NOT NULL DEFAULT 'signup',            -- signup | running | finished | cancelled
	signup_deadline timestamptz, round_hours int NOT NULL DEFAULT 0, swiss_rounds int NOT NULL DEFAULT 0, round int NOT NULL DEFAULT 0,
	created_by text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), started_at timestamptz, finished_at timestamptz,
	champion text NOT NULL DEFAULT '', bracket_channel text NOT NULL DEFAULT '', bracket_msg text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS tournaments_active_idx ON tournaments (guild_id) WHERE state IN ('signup', 'running');
CREATE TABLE IF NOT EXISTS tournament_players (
	tournament_id bigint NOT NULL REFERENCES tournaments(id) ON DELETE CASCADE, discord_id text NOT NULL,
	seed int NOT NULL DEFAULT 0, rating double precision NOT NULL DEFAULT 1000, dropped boolean NOT NULL DEFAULT false,
	joined_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (tournament_id, discord_id)
);
CREATE TABLE IF NOT EXISTS tournament_matches (
	tournament_id bigint NOT NULL REFERENCES tournaments(id) ON DELETE CASCADE, key int NOT NULL,
	bracket text NOT NULL, round int NOT NULL, src text NOT NULL DEFAULT '',
	a text NOT NULL DEFAULT '', b text NOT NULL DEFAULT '', state text NOT NULL,
	winner text NOT NULL DEFAULT '', loser text NOT NULL DEFAULT '', a_wins int NOT NULL DEFAULT 0, b_wins int NOT NULL DEFAULT 0,
	forfeit boolean NOT NULL DEFAULT false, not_needed boolean NOT NULL DEFAULT false, session_id bigint NOT NULL DEFAULT 0,
	decided_by text NOT NULL DEFAULT '', ready_a boolean NOT NULL DEFAULT false, ready_b boolean NOT NULL DEFAULT false,
	playable_at timestamptz, deadline timestamptz, flagged boolean NOT NULL DEFAULT false,
	msg_channel text NOT NULL DEFAULT '', msg_id text NOT NULL DEFAULT '',
	PRIMARY KEY (tournament_id, key)
);
-- A battle session that decides a tournament set (bot match id -> tournament match).
ALTER TABLE guild_settings ADD COLUMN IF NOT EXISTS weekly_scope text NOT NULL DEFAULT '';
ALTER TABLE matches ADD COLUMN IF NOT EXISTS t_id bigint NOT NULL DEFAULT 0;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS t_key int NOT NULL DEFAULT 0;
ALTER TABLE matches ADD COLUMN IF NOT EXISTS t_rated boolean NOT NULL DEFAULT true;
-- 2026-12-09 v2: log channel, deadline reminders, pairing edit hashes, tie flags, check-in.
ALTER TABLE guild_settings ADD COLUMN IF NOT EXISTS log_channel text NOT NULL DEFAULT '';
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS remind_half boolean NOT NULL DEFAULT false;
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS remind_hour boolean NOT NULL DEFAULT false;
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS msg_hash text NOT NULL DEFAULT '';
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS tie_flagged boolean NOT NULL DEFAULT false;
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS check_in_minutes int NOT NULL DEFAULT 0;
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS checkin_ends timestamptz;
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS checkin_channel text NOT NULL DEFAULT '';
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS checkin_msg text NOT NULL DEFAULT '';
ALTER TABLE tournament_players ADD COLUMN IF NOT EXISTS checked_in boolean NOT NULL DEFAULT false;
-- 2026-12-12 batch 14: no-show auto-forfeit (0 = off) and its double no-show flag.
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS noshow_minutes int NOT NULL DEFAULT 0;
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS noshow_flagged boolean NOT NULL DEFAULT false;
-- batch 177: the highest tier allowed ('' = no limit).
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS tier_limit text NOT NULL DEFAULT '';
-- batch 198: the results a set had with other players, and since when battles count for a set that is played again.
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS history jsonb;
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS counts_from timestamptz;
-- batch 198: the best of a set was decided with before that setting was edited (0 = the tournament's).
ALTER TABLE tournament_matches ADD COLUMN IF NOT EXISTS best_of int NOT NULL DEFAULT 0;
-- batch 198: the organizer's other rules (TRules); {} = the usual ones.
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS rules jsonb NOT NULL DEFAULT '{}';
-- batch 198: it starts by itself only at a time after this one (NULL = its creation): TConfSnap.autoAt.
ALTER TABLE tournaments ADD COLUMN IF NOT EXISTS auto_from timestamptz;
`

const (
	TStateSignup    = "signup"
	TStateCheckIn   = "checkin" // sign-ups closed, players press Check in until CheckInEnds
	TStateRunning   = "running"
	TStateFinished  = "finished"
	TStateCancelled = "cancelled"
)

// Tournament is a tournaments row.
type Tournament struct {
	// reopened (batch 100): set while a finished tournament is worked out again after a correction; the champion and end
	// it had. Not stored.
	reopened       *finishedAs
	why            string // what may change its champion now, for the post about it ("a match was fixed"). Not stored.
	ID             int64
	GuildID, Name  string
	Format         string
	BestOf         int
	Rated          bool
	BracketReset   bool
	Seeding        string // "elo" | "random"
	State          string
	SignupDeadline time.Time
	RoundHours     int
	SwissRounds    int
	Round          int // current Swiss round
	CreatedBy      string
	CreatedAt      time.Time
	StartedAt      time.Time
	FinishedAt     time.Time
	Champion       string
	BracketChannel string
	BracketMsg     string
	CheckInMinutes int       // 0 = no check-in
	CheckInEnds    time.Time // during TStateCheckIn
	CheckInChannel string
	CheckInMsg     string
	NoShowMinutes  int    // 0 = off; else a player not Ready this long after the set opened forfeits (NoShowAction)
	TierLimit      string // batch 177: the highest format tier allowed ("" = no limit; tierlimit.go)

	Rules    TRules    // tournament_rules.go
	AutoFrom time.Time // when its start time was last set, or its start undone (zero = never): TConfSnap.autoAt

	SignupsOver bool // not stored: the sign-up deadline has passed (noteSignups, before a post is written)
	SignupsFull bool // not stored: as many players as the limit (renderTournament)
}

// noteSignups sets SignupsOver as of now (batch 148).
func (t *Tournament) noteSignups(now time.Time) {
	t.SignupsOver = t.State == TStateSignup && !t.SignupDeadline.IsZero() && now.After(t.SignupDeadline)
}

// TPlayer is a tournament_players row.
type TPlayer struct {
	ID        string
	Seed      int
	Rating    float64
	Dropped   bool
	CheckedIn bool
}

const tCols = `id, guild_id, name, format, best_of, rated, bracket_reset, seeding, state, signup_deadline, round_hours, swiss_rounds,
	round, created_by, created_at, started_at, finished_at, champion, bracket_channel, bracket_msg, check_in_minutes, checkin_ends,
	checkin_channel, checkin_msg, noshow_minutes, tier_limit, rules::text, auto_from`

func scanTournament(row pgx.Row) (*Tournament, error) {
	var t Tournament
	var sd, st, fi, ce, af *time.Time
	var rules string
	if err := row.Scan(&t.ID, &t.GuildID, &t.Name, &t.Format, &t.BestOf, &t.Rated, &t.BracketReset, &t.Seeding, &t.State, &sd,
		&t.RoundHours, &t.SwissRounds, &t.Round, &t.CreatedBy, &t.CreatedAt, &st, &fi, &t.Champion, &t.BracketChannel, &t.BracketMsg,
		&t.CheckInMinutes, &ce, &t.CheckInChannel, &t.CheckInMsg, &t.NoShowMinutes, &t.TierLimit, &rules, &af); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(rules), &t.Rules); err != nil {
		return nil, err
	}
	if ce != nil {
		t.CheckInEnds = *ce
	}
	if af != nil {
		t.AutoFrom = *af
	}
	if sd != nil {
		t.SignupDeadline = *sd
	}
	if st != nil {
		t.StartedAt = *st
	}
	if fi != nil {
		t.FinishedAt = *fi
	}
	return &t, nil
}

func (r TRules) json() string {
	data, _ := json.Marshal(r)
	return string(data)
}

// ErrActiveTournament: the server already has a tournament in signup or running.
var ErrActiveTournament = errors.New("active tournament exists")

// CreateTournament inserts t (state signup). One active tournament per server.
func (s *Store) CreateTournament(ctx context.Context, t *Tournament) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "tournament:"+t.GuildID); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM tournaments WHERE guild_id = $1 AND state IN ('signup', 'checkin', 'running')`, t.GuildID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrActiveTournament
	}
	err = tx.QueryRow(ctx, `INSERT INTO tournaments (guild_id, name, format, best_of, rated, bracket_reset, seeding, signup_deadline,
		round_hours, swiss_rounds, created_by, check_in_minutes, noshow_minutes, tier_limit, rules) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb)
		RETURNING id, created_at`,
		t.GuildID, t.Name, t.Format, t.BestOf, t.Rated, t.BracketReset, t.Seeding, nullTime(t.SignupDeadline), t.RoundHours, t.SwissRounds,
		t.CreatedBy, t.CheckInMinutes, t.NoShowMinutes, t.TierLimit, t.Rules.json()).Scan(&t.ID, &t.CreatedAt)
	if err != nil {
		return err
	}
	t.State = TStateSignup
	return tx.Commit(ctx)
}

// ActiveTournament: the server's tournament in signup or running (nil when none).
func (s *Store) ActiveTournament(ctx context.Context, guildID string) (*Tournament, error) {
	t, err := scanTournament(s.pool.QueryRow(ctx, `SELECT `+tCols+` FROM tournaments WHERE guild_id = $1 AND state IN ('signup', 'checkin', 'running')
		ORDER BY id DESC LIMIT 1`, guildID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// LatestTournament: the server's newest tournament of any state (nil when none).
func (s *Store) LatestTournament(ctx context.Context, guildID string) (*Tournament, error) {
	t, err := scanTournament(s.pool.QueryRow(ctx, `SELECT `+tCols+` FROM tournaments WHERE guild_id = $1 ORDER BY id DESC LIMIT 1`, guildID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

func (s *Store) Tournament(ctx context.Context, id int64) (*Tournament, error) {
	return scanTournament(s.pool.QueryRow(ctx, `SELECT `+tCols+` FROM tournaments WHERE id = $1`, id))
}

// TournamentsOf: every tournament player id signed up for or played a set in (any state).
func (s *Store) TournamentsOf(ctx context.Context, id string) ([]*Tournament, error) {
	return s.tournamentsWhere(ctx, `WHERE id IN (SELECT tournament_id FROM tournament_players WHERE discord_id = $1
		UNION SELECT tournament_id FROM tournament_matches WHERE a = $1 OR b = $1) ORDER BY id`, id)
}

// RunningTournaments: every tournament in state running.
func (s *Store) RunningTournaments(ctx context.Context) ([]*Tournament, error) {
	return s.tournamentsIn(ctx, TStateRunning)
}

// CheckInTournaments: every tournament in its check-in phase.
func (s *Store) CheckInTournaments(ctx context.Context) ([]*Tournament, error) {
	return s.tournamentsIn(ctx, TStateCheckIn)
}

func (s *Store) tournamentsIn(ctx context.Context, state string) ([]*Tournament, error) {
	return s.tournamentsWhere(ctx, `WHERE state = $1 ORDER BY id`, state)
}

func (s *Store) tournamentsWhere(ctx context.Context, where string, args ...any) ([]*Tournament, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+tCols+` FROM tournaments `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Tournament
	for rows.Next() {
		t, err := scanTournament(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTournament writes the mutable columns.
func (s *Store) SaveTournament(ctx context.Context, t *Tournament) error {
	_, err := s.pool.Exec(ctx, `UPDATE tournaments SET state = $2, round = $3, swiss_rounds = $4, started_at = $5, finished_at = $6,
		champion = $7, bracket_channel = $8, bracket_msg = $9, checkin_ends = $10, checkin_channel = $11, checkin_msg = $12 WHERE id = $1`,
		t.ID, t.State, t.Round, t.SwissRounds, nullTime(t.StartedAt), nullTime(t.FinishedAt), t.Champion, t.BracketChannel, t.BracketMsg,
		nullTime(t.CheckInEnds), t.CheckInChannel, t.CheckInMsg)
	return err
}

// AddPlayer: ok=false when already in.
func (s *Store) AddPlayer(ctx context.Context, tid int64, id string, rating float64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO tournament_players (tournament_id, discord_id, rating) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`, tid, id, rating)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) RemovePlayer(ctx context.Context, tid int64, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM tournament_players WHERE tournament_id = $1 AND discord_id = $2`, tid, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) Players(ctx context.Context, tid int64) ([]TPlayer, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, seed, rating, dropped, checked_in FROM tournament_players WHERE tournament_id = $1
		ORDER BY seed, joined_at, discord_id`, tid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TPlayer
	for rows.Next() {
		var p TPlayer
		if err := rows.Scan(&p.ID, &p.Seed, &p.Rating, &p.Dropped, &p.CheckedIn); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SavePlayers writes seeds, ratings and dropped flags.
func (s *Store) SavePlayers(ctx context.Context, tid int64, ps []TPlayer) error {
	for _, p := range ps {
		if _, err := s.pool.Exec(ctx, `UPDATE tournament_players SET seed = $3, rating = $4, dropped = $5, checked_in = $6
			WHERE tournament_id = $1 AND discord_id = $2`, tid, p.ID, p.Seed, p.Rating, p.Dropped, p.CheckedIn); err != nil {
			return err
		}
	}
	return nil
}

// SaveTMatches upserts every match of tournament tid.
func (s *Store) SaveTMatches(ctx context.Context, tid int64, ms []*TMatch) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := saveTMatchesTx(ctx, tx, tid, ms); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SaveTournamentAndTMatches saves tournament t's row and its sets ms in one transaction (batch 52, bot audit T4).
func (s *Store) SaveTournamentAndTMatches(ctx context.Context, t *Tournament, ms []*TMatch) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := saveTMatchesTx(ctx, tx, t.ID, ms); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tournaments SET state = $2, round = $3, swiss_rounds = $4, started_at = $5, finished_at = $6,
		champion = $7, bracket_channel = $8, bracket_msg = $9, checkin_ends = $10, checkin_channel = $11, checkin_msg = $12 WHERE id = $1`,
		t.ID, t.State, t.Round, t.SwissRounds, nullTime(t.StartedAt), nullTime(t.FinishedAt), t.Champion, t.BracketChannel, t.BracketMsg,
		nullTime(t.CheckInEnds), t.CheckInChannel, t.CheckInMsg); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// saveTMatchesTx is SaveTMatches inside tx (batch 52).
func saveTMatchesTx(ctx context.Context, tx pgx.Tx, tid int64, ms []*TMatch) error {
	for _, m := range ms {
		src, _ := json.Marshal([2]Source{m.SrcA, m.SrcB})
		if _, err := tx.Exec(ctx, `INSERT INTO tournament_matches (tournament_id, key, bracket, round, src, a, b, state, winner, loser,
			a_wins, b_wins, forfeit, not_needed, session_id, decided_by, ready_a, ready_b, playable_at, deadline, flagged, msg_channel, msg_id,
			remind_half, remind_hour, msg_hash, tie_flagged, noshow_flagged, more_time, history, counts_from, best_of)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30::jsonb, $31, $32)
			ON CONFLICT (tournament_id, key) DO UPDATE SET bracket = EXCLUDED.bracket, round = EXCLUDED.round, src = EXCLUDED.src,
			a = EXCLUDED.a, b = EXCLUDED.b, state = EXCLUDED.state, winner = EXCLUDED.winner, loser = EXCLUDED.loser,
			a_wins = EXCLUDED.a_wins, b_wins = EXCLUDED.b_wins, forfeit = EXCLUDED.forfeit, not_needed = EXCLUDED.not_needed,
			session_id = EXCLUDED.session_id, decided_by = EXCLUDED.decided_by, ready_a = EXCLUDED.ready_a, ready_b = EXCLUDED.ready_b,
			playable_at = EXCLUDED.playable_at, deadline = EXCLUDED.deadline, flagged = EXCLUDED.flagged,
			msg_channel = EXCLUDED.msg_channel, msg_id = EXCLUDED.msg_id, remind_half = EXCLUDED.remind_half,
			remind_hour = EXCLUDED.remind_hour, msg_hash = EXCLUDED.msg_hash, tie_flagged = EXCLUDED.tie_flagged,
			noshow_flagged = EXCLUDED.noshow_flagged, more_time = EXCLUDED.more_time,
			history = EXCLUDED.history, counts_from = EXCLUDED.counts_from, best_of = EXCLUDED.best_of`,
			tid, m.Key, m.Bracket, m.Round, string(src), m.A, m.B, m.State, m.Winner, m.Loser, m.AWins, m.BWins, m.Forfeit, m.NotNeeded,
			m.SessionID, m.DecidedBy, m.ReadyA, m.ReadyB, nullTime(m.PlayableAt), nullTime(m.Deadline), m.Flagged, m.MsgChannel, m.MsgID,
			m.RemindHalf, m.RemindHour, m.MsgHash, m.TieFlagged, m.NoShowFlagged, m.MoreTime,
			historyJSON(m.History), nullTime(m.CountsFrom), m.Bo); err != nil {
			return err
		}
	}
	return nil
}

// TMatches: every match of tournament tid, by key.
func (s *Store) TMatches(ctx context.Context, tid int64) ([]*TMatch, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, bracket, round, src, a, b, state, winner, loser, a_wins, b_wins, forfeit, not_needed,
		session_id, decided_by, ready_a, ready_b, playable_at, deadline, flagged, msg_channel, msg_id, remind_half, remind_hour, msg_hash,
		tie_flagged, noshow_flagged, more_time, history::text, counts_from, best_of FROM tournament_matches WHERE tournament_id = $1 ORDER BY key`, tid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TMatch
	for rows.Next() {
		var m TMatch
		var src string
		var pa, dl, cf *time.Time
		var hist *string
		if err := rows.Scan(&m.Key, &m.Bracket, &m.Round, &src, &m.A, &m.B, &m.State, &m.Winner, &m.Loser, &m.AWins, &m.BWins,
			&m.Forfeit, &m.NotNeeded, &m.SessionID, &m.DecidedBy, &m.ReadyA, &m.ReadyB, &pa, &dl, &m.Flagged, &m.MsgChannel, &m.MsgID,
			&m.RemindHalf, &m.RemindHour, &m.MsgHash, &m.TieFlagged, &m.NoShowFlagged, &m.MoreTime,
			&hist, &cf, &m.Bo); err != nil {
			return nil, err
		}
		var srcs [2]Source
		if src != "" {
			_ = json.Unmarshal([]byte(src), &srcs)
		}
		m.SrcA, m.SrcB = srcs[0], srcs[1]
		if hist != nil {
			_ = json.Unmarshal([]byte(*hist), &m.History)
		}
		if cf != nil {
			m.CountsFrom = *cf
		}
		if pa != nil {
			m.PlayableAt = *pa
		}
		if dl != nil {
			m.Deadline = *dl
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

// SaveTState saves a whole tournament in one transaction (batch 198): its row with the settings, exactly these players and
// exactly these sets.
func (s *Store) SaveTState(ctx context.Context, st TState) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	t := &st.T
	if _, err := tx.Exec(ctx, `UPDATE tournaments SET name = $2, format = $3, best_of = $4, seeding = $5, signup_deadline = $6, round_hours = $7,
		swiss_rounds = $8, check_in_minutes = $9, noshow_minutes = $10, tier_limit = $11, state = $12, round = $13, started_at = $14, finished_at = $15,
		champion = $16, bracket_channel = $17, bracket_msg = $18, checkin_ends = $19, checkin_channel = $20, checkin_msg = $21, rules = $22::jsonb, auto_from = $23 WHERE id = $1`,
		t.ID, t.Name, t.Format, t.BestOf, t.Seeding, nullTime(t.SignupDeadline), t.RoundHours, t.SwissRounds, t.CheckInMinutes, t.NoShowMinutes, t.TierLimit,
		t.State, t.Round, nullTime(t.StartedAt), nullTime(t.FinishedAt), t.Champion, t.BracketChannel, t.BracketMsg, nullTime(t.CheckInEnds), t.CheckInChannel,
		t.CheckInMsg, t.Rules.json(), nullTime(t.AutoFrom)); err != nil {
		return err
	}
	ids := make([]string, 0, len(st.Ps))
	for _, p := range st.Ps {
		ids = append(ids, p.ID)
		if _, err := tx.Exec(ctx, `INSERT INTO tournament_players (tournament_id, discord_id, seed, rating, dropped, checked_in) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (tournament_id, discord_id) DO UPDATE SET seed = EXCLUDED.seed, rating = EXCLUDED.rating, dropped = EXCLUDED.dropped,
			checked_in = EXCLUDED.checked_in`, t.ID, p.ID, p.Seed, p.Rating, p.Dropped, p.CheckedIn); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tournament_players WHERE tournament_id = $1 AND discord_id <> ALL($2)`, t.ID, ids); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tournament_matches WHERE tournament_id = $1 AND key >= $2`, t.ID, len(st.Ms)); err != nil {
		return err
	}
	if err := saveTMatchesTx(ctx, tx, t.ID, st.Ms); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// TournamentSessions: the matches attached to tournament tid by set key, in order.
func (s *Store) TournamentSessions(ctx context.Context, tid int64) (map[int][]*Match, error) {
	ms, err := s.queryMatches(ctx, `WHERE t_id = $1 ORDER BY started_at, id`, tid)
	if err != nil {
		return nil, err
	}
	out := map[int][]*Match{}
	for _, m := range ms {
		out[m.TKey] = append(out[m.TKey], m)
	}
	return out, nil
}

// DetachSessions takes tournament tid's matches off its sets (the start was undone). They keep the negative number: still
// tournament matches, never rated. Returns their ids.
func (s *Store) DetachSessions(ctx context.Context, tid int64) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `UPDATE matches SET t_id = -t_id WHERE t_id = $1 RETURNING id`, tid)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// AttachSessions is DetachSessions taken back.
func (s *Store) AttachSessions(ctx context.Context, tid int64, ids []int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE matches SET t_id = $1 WHERE t_id = -$1::bigint AND id = ANY($2)`, tid, ids)
	return err
}

func init() {
	// The history of a set names its players (and the mod who decided it): it follows a deleted or moved account.
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if _, err := tx.Exec(ctx, `UPDATE tournament_matches SET history = replace(history::text, '"' || $1::text || '"', '"' || $2::text || '"')::jsonb
			WHERE strpos(history::text, '"' || $1::text || '"') > 0`, from, to); err != nil || !forget {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE tournament_matches SET history = replace(history::text, '"mod:' || $1::text || '"', '"mod:' || $2::text || '"')::jsonb
			WHERE strpos(history::text, '"mod:' || $1::text || '"') > 0`, from, to)
		return err
	})
}

// SetMatchTournament marks battle session matchID as deciding set key of tournament tid; rated is the tournament's
// setting (rated tournament sets skip the daily caps; unrated ones never change Elo).
func (s *Store) SetMatchTournament(ctx context.Context, matchID, tid int64, key int, rated bool) error {
	_, err := s.pool.Exec(ctx, `UPDATE matches SET t_id = $2, t_key = $3, t_rated = $4 WHERE id = $1`, matchID, tid, key, rated)
	return err
}

// MatchTournament: the tournament set a session decides (tid 0 = none).
func (s *Store) MatchTournament(ctx context.Context, matchID int64) (tid int64, key int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT t_id, t_key FROM matches WHERE id = $1`, matchID).Scan(&tid, &key)
	return
}

// GuildSettings are a server's /setup overrides (empty = use the config file).
type GuildSettings struct {
	GuildID                                         string
	LinksChannel, BattleChannel, LeaderboardChannel string
	ModQueueChannel, TournamentChannel, ModRole     string
	ChampionRole, ChampionHolder                    string
	WeeklyScope                                     string // "", "global" or "server" (/setup)
	LogChannel                                      string // mod log (/setup)
	ModRoles                                        string // batch 199: every mod role, with commas ("" = only ModRole, or the file)
}

func (s *Store) AllGuildSettings(ctx context.Context) (map[string]GuildSettings, error) {
	rows, err := s.pool.Query(ctx, `SELECT guild_id, links_channel, battle_channel, leaderboard_channel, modqueue_channel,
		tournament_channel, mod_role, champion_role, champion_holder, weekly_scope, log_channel, mod_roles FROM guild_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]GuildSettings{}
	for rows.Next() {
		var g GuildSettings
		if err := rows.Scan(&g.GuildID, &g.LinksChannel, &g.BattleChannel, &g.LeaderboardChannel, &g.ModQueueChannel,
			&g.TournamentChannel, &g.ModRole, &g.ChampionRole, &g.ChampionHolder, &g.WeeklyScope, &g.LogChannel, &g.ModRoles); err != nil {
			return nil, err
		}
		out[g.GuildID] = g
	}
	return out, rows.Err()
}

// SetGuildChannels stores /setup values; empty arguments keep what was stored.
func (s *Store) SetGuildChannels(ctx context.Context, g GuildSettings, by string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO guild_settings (guild_id, links_channel, battle_channel, leaderboard_channel,
		modqueue_channel, tournament_channel, mod_role, weekly_scope, updated_by, updated_at, log_channel, mod_roles) VALUES ($1, $2, $3, $4, $5, $6, $7, $9, $8, now(), $10, $11)
		ON CONFLICT (guild_id) DO UPDATE SET
		links_channel = COALESCE(NULLIF(EXCLUDED.links_channel, ''), guild_settings.links_channel),
		battle_channel = COALESCE(NULLIF(EXCLUDED.battle_channel, ''), guild_settings.battle_channel),
		leaderboard_channel = COALESCE(NULLIF(EXCLUDED.leaderboard_channel, ''), guild_settings.leaderboard_channel),
		modqueue_channel = COALESCE(NULLIF(EXCLUDED.modqueue_channel, ''), guild_settings.modqueue_channel),
		tournament_channel = COALESCE(NULLIF(EXCLUDED.tournament_channel, ''), guild_settings.tournament_channel),
		mod_role = COALESCE(NULLIF(EXCLUDED.mod_role, ''), guild_settings.mod_role),
		mod_roles = COALESCE(NULLIF(EXCLUDED.mod_roles, ''), guild_settings.mod_roles),
		weekly_scope = COALESCE(NULLIF(EXCLUDED.weekly_scope, ''), guild_settings.weekly_scope),
		log_channel = COALESCE(NULLIF(EXCLUDED.log_channel, ''), guild_settings.log_channel),
		updated_by = EXCLUDED.updated_by, updated_at = now()`,
		g.GuildID, g.LinksChannel, g.BattleChannel, g.LeaderboardChannel, g.ModQueueChannel, g.TournamentChannel, g.ModRole, by,
		g.WeeklyScope, g.LogChannel, g.ModRoles)
	return err
}

// SetChampion stores a server's champion role and current holder.
func (s *Store) SetChampion(ctx context.Context, guildID, roleID, holder string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO guild_settings (guild_id, champion_role, champion_holder) VALUES ($1, $2, $3)
		ON CONFLICT (guild_id) DO UPDATE SET champion_role = EXCLUDED.champion_role, champion_holder = EXCLUDED.champion_holder`,
		guildID, roleID, holder)
	return err
}

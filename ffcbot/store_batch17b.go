package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Batch 17b tables (social features). Idempotent: created on every start by OpenStore, like the rest of the schema.
// Board message ids, ping times and the like are meta rows (lfb_channel:<guild>, ...), not tables.
const schema17b = `
-- 2026-12-12 batch 17b: who is looking for a battle right now (lfb.go). One row per Discord account, global.
CREATE TABLE IF NOT EXISTS lfb_entries (
	discord_id text PRIMARY KEY,
	profile_id bigint NOT NULL,
	name text NOT NULL DEFAULT '',          -- in-game name of that profile when they pressed the button
	friend_code text NOT NULL DEFAULT '',
	since timestamptz NOT NULL,
	expires_at timestamptz NOT NULL
);
-- Rematch? presses, one per battle post (rematch.go).
CREATE TABLE IF NOT EXISTS rematches (
	match_id bigint NOT NULL, guild_id text NOT NULL, by_discord text NOT NULL, at timestamptz NOT NULL,
	PRIMARY KEY (match_id, guild_id)
);
-- Badges (achievements.go), computed from history; a run only adds rows (ON CONFLICT DO NOTHING).
CREATE TABLE IF NOT EXISTS achievements (
	discord_id text NOT NULL, badge text NOT NULL,
	earned_at timestamptz NOT NULL,                -- when the history shows it was reached
	created_at timestamptz NOT NULL DEFAULT now(), -- when the bot stored it (the weekly post announces by this)
	announce boolean NOT NULL DEFAULT true,        -- false: found by the first run over old history, never announced
	PRIMARY KEY (discord_id, badge)
);
CREATE INDEX IF NOT EXISTS achievements_created_idx ON achievements (created_at);
-- Rating-tier roles (tiers.go): who opted in (/settings rating_tier), and the roles per server (found by id).
-- gone: the account was deleted or transferred; its row stays until its tier roles were removed everywhere.
CREATE TABLE IF NOT EXISTS rating_tier_optin (
	discord_id text PRIMARY KEY, on_ boolean NOT NULL, gone boolean NOT NULL DEFAULT false, updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS tier_roles (guild_id text NOT NULL, name text NOT NULL, role_id text NOT NULL, PRIMARY KEY (guild_id, name));
-- The /help error table, editable by mods (errorcodes_db.go); seeded from the Go table, never overwritten by the seed.
CREATE TABLE IF NOT EXISTS error_codes (
	from_code int NOT NULL, to_code int NOT NULL,
	title text NOT NULL, fix text NOT NULL, dns boolean NOT NULL DEFAULT false, src text NOT NULL DEFAULT '',
	edited_by text NOT NULL DEFAULT '', edited_at timestamptz,
	PRIMARY KEY (from_code, to_code)
);
`

// memberRewriteHooks run inside RewriteMember's transaction (/forget-me: forget=true, to is a tombstone; /mod
// transfer: forget=false). Each batch 17b table that holds a member's Discord id registers one, so store.go only
// carries the loop.
var memberRewriteHooks = []func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error{
	// Looking-for-battle entries are short-lived: dropped either way (the new account presses the button again).
	func(ctx context.Context, tx pgx.Tx, from, _ string, _ bool) error {
		_, err := tx.Exec(ctx, `DELETE FROM lfb_entries WHERE discord_id = $1`, from)
		return err
	},
	// Who pressed Rematch?: follows the account (a tombstone after /forget-me).
	func(ctx context.Context, tx pgx.Tx, from, to string, _ bool) error {
		_, err := tx.Exec(ctx, `UPDATE rematches SET by_discord = $2 WHERE by_discord = $1`, from, to)
		return err
	},
	// The champion a finished tournament had last (finishKey, "<time>|<discord id>"): follows the account like
	// tournaments.champion.
	func(ctx context.Context, tx pgx.Tx, from, to string, _ bool) error {
		_, err := tx.Exec(ctx, `UPDATE meta SET value = split_part(value, '|', 1) || '|' || $2::text
			WHERE starts_with(key, $3) AND split_part(value, '|', 2) = $1`, from, to, finishPrefix)
		return err
	},
	// Badges: deleted by /forget-me; moved by a transfer (the new account's own rows win on a clash).
	func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if !forget {
			if _, err := tx.Exec(ctx, `INSERT INTO achievements (discord_id, badge, earned_at, created_at, announce)
				SELECT $2, badge, earned_at, created_at, announce FROM achievements WHERE discord_id = $1
				ON CONFLICT (discord_id, badge) DO NOTHING`, from, to); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM achievements WHERE discord_id = $1`, from)
		return err
	},
	// The mod named as the last editor of an /error row follows the account, like matches.voided_by.
	func(ctx context.Context, tx pgx.Tx, from, to string, _ bool) error {
		_, err := tx.Exec(ctx, `UPDATE error_codes SET edited_by = $2 WHERE edited_by = $1`, from, to)
		return err
	},
	// Tier opt-in: a transfer carries it to the new account; the old account's row is marked gone either way, so the
	// next tier check removes its roles and then deletes the row.
	func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if !forget {
			if _, err := tx.Exec(ctx, `INSERT INTO rating_tier_optin (discord_id, on_) SELECT $2, on_ FROM rating_tier_optin
				WHERE discord_id = $1 AND NOT gone ON CONFLICT (discord_id) DO NOTHING`, from, to); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE rating_tier_optin SET on_ = false, gone = true, updated_at = now() WHERE discord_id = $1`, from)
		return err
	},
}

// LFBEntry is one lfb_entries row.
type LFBEntry struct {
	DiscordID  string
	ProfileID  uint32
	Name       string
	FriendCode string
	Since      time.Time
	ExpiresAt  time.Time
	Tier       string // batch 22: what they want to battle ("" = any tier)
	Ranked     bool   `json:"-"` // for the board line only (rankedAmong), not stored
}

// SetLFB adds or refreshes a member's entry (a refresh keeps "since", restarts the time and sets the tier; batch 60:
// a refresh never shortens a longer stay picked with the stay buttons, find60.go).
// fresh=true when they weren't looking before (an expired entry not yet swept counts as gone), so the board may ping.
func (s *Store) SetLFB(ctx context.Context, e LFBEntry) (fresh bool, err error) {
	if _, err := s.pool.Exec(ctx, `DELETE FROM lfb_entries WHERE discord_id = $1 AND expires_at <= $2`, e.DiscordID, e.Since); err != nil {
		return false, err
	}
	err = s.pool.QueryRow(ctx, `INSERT INTO lfb_entries (discord_id, profile_id, name, friend_code, since, expires_at, tier)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (discord_id) DO UPDATE SET profile_id = EXCLUDED.profile_id, name = EXCLUDED.name,
			friend_code = EXCLUDED.friend_code, expires_at = GREATEST(lfb_entries.expires_at, EXCLUDED.expires_at), tier = EXCLUDED.tier
		RETURNING (xmax = 0)`, e.DiscordID, int64(e.ProfileID), e.Name, e.FriendCode, e.Since, e.ExpiresAt, e.Tier).Scan(&fresh)
	return fresh, err
}

// RemoveLFB drops the entries of the given members; n = how many were there.
func (s *Store) RemoveLFB(ctx context.Context, ids ...string) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM lfb_entries WHERE discord_id = ANY($1)`, ids)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// LFBEntries: everyone looking at now, longest waiting first.
func (s *Store) LFBEntries(ctx context.Context, now time.Time) ([]LFBEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, profile_id, name, friend_code, since, expires_at, tier FROM lfb_entries
		WHERE expires_at > $1 ORDER BY since, discord_id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LFBEntry
	for rows.Next() {
		var e LFBEntry
		var pid int64
		if err := rows.Scan(&e.DiscordID, &pid, &e.Name, &e.FriendCode, &e.Since, &e.ExpiresAt, &e.Tier); err != nil {
			return nil, err
		}
		e.ProfileID = uint32(pid)
		out = append(out, e)
	}
	return out, rows.Err()
}

// RematchUsed: Rematch? was pressed on match id's post in guild.
func (s *Store) RematchUsed(ctx context.Context, id int64, guild string) (bool, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM rematches WHERE match_id = $1 AND guild_id = $2`, id, guild).Scan(&n)
	return n > 0, err
}

// AddRematch records a press; ok=false when that post already had one.
func (s *Store) AddRematch(ctx context.Context, id int64, guild, by string, at time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO rematches (match_id, guild_id, by_discord, at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (match_id, guild_id) DO NOTHING`, id, guild, by, at)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// FirstLinks: each account's first finished link request (state linked).
func (s *Store) FirstLinks(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, min(created_at) FROM link_requests WHERE state = 'linked' GROUP BY discord_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// Achievement is an achievements row.
type Achievement struct {
	DiscordID, Badge    string
	EarnedAt, CreatedAt time.Time
	Announce            bool
}

// AddAchievements stores the badges not stored yet (created_at = now; announce as given); n = how many were new.
func (s *Store) AddAchievements(ctx context.Context, e Earned, announce bool, now time.Time) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	n := 0
	for id, bs := range e {
		for badge, at := range bs {
			tag, err := tx.Exec(ctx, `INSERT INTO achievements (discord_id, badge, earned_at, created_at, announce) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (discord_id, badge) DO NOTHING`, id, badge, at, now, announce)
			if err != nil {
				return 0, err
			}
			n += int(tag.RowsAffected())
		}
	}
	return n, tx.Commit(ctx)
}

func (s *Store) queryAchievements(ctx context.Context, where string, args ...any) ([]Achievement, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, badge, earned_at, created_at, announce FROM achievements `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Achievement
	for rows.Next() {
		var a Achievement
		if err := rows.Scan(&a.DiscordID, &a.Badge, &a.EarnedAt, &a.CreatedAt, &a.Announce); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AchievementsOf: a player's badges, oldest first.
func (s *Store) AchievementsOf(ctx context.Context, id string) ([]Achievement, error) {
	return s.queryAchievements(ctx, `WHERE discord_id = $1 ORDER BY earned_at, badge`, id)
}

// NewAchievements: badges to announce stored in [from, to], oldest first (to included: a run just before the weekly
// post stores them at that moment).
func (s *Store) NewAchievements(ctx context.Context, from, to time.Time) ([]Achievement, error) {
	return s.queryAchievements(ctx, `WHERE announce AND created_at >= $1 AND created_at <= $2 ORDER BY created_at, discord_id, badge`, from, to)
}

// FinalsBetween: final matches that started in [from, to), oldest first.
func (s *Store) FinalsBetween(ctx context.Context, from, to time.Time) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' AND started_at >= $1 AND started_at < $2 ORDER BY started_at, id`, from, to)
}

// FinalizedBetween: final matches that became final in [from, to), by start. Batch 132 (DF-8): the weekly highlights use it,
// so a match whose score is settled after the weekly post counts in the next one instead of never.
//
// Batch 148: a correction makes a match final again now, so an old match a mod corrects is left out: it was in its own week. A match
// gets its result by itself within seasonSettleAfter of its start.
func (s *Store) FinalizedBetween(ctx context.Context, from, to time.Time) ([]*Match, error) {
	return s.queryMatches(ctx, `WHERE state = 'final' AND COALESCE(final_at, started_at) >= $1 AND COALESCE(final_at, started_at) < $2
		AND started_at >= $3 ORDER BY started_at, id`, from, to, from.Add(-seasonSettleAfter))
}

// LinkedBetween: accounts whose first finished link request was made in [from, to), in that order.
func (s *Store) LinkedBetween(ctx context.Context, from, to time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id FROM link_requests WHERE state = 'linked' GROUP BY discord_id
		HAVING min(created_at) >= $1 AND min(created_at) < $2 ORDER BY min(created_at), discord_id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// TierOptInRow is a rating_tier_optin row.
type TierOptInRow struct {
	ID       string
	On, Gone bool
}

// SetTierOptIn saves a member's /settings rating_tier.
func (s *Store) SetTierOptIn(ctx context.Context, id string, on bool) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO rating_tier_optin (discord_id, on_) VALUES ($1, $2)
		ON CONFLICT (discord_id) DO UPDATE SET on_ = EXCLUDED.on_, gone = false, updated_at = now()`, id, on)
	return err
}

// TierOptIn: whether a member opted in (false when never asked).
func (s *Store) TierOptIn(ctx context.Context, id string) (bool, error) {
	var on bool
	err := s.pool.QueryRow(ctx, `SELECT on_ FROM rating_tier_optin WHERE discord_id = $1 AND NOT gone`, id).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return on, err
}

// TierOptIns: every row (opted in, opted out, gone).
func (s *Store) TierOptIns(ctx context.Context) ([]TierOptInRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, on_, gone FROM rating_tier_optin ORDER BY discord_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TierOptInRow
	for rows.Next() {
		var r TierOptInRow
		if err := rows.Scan(&r.ID, &r.On, &r.Gone); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DropGoneTierOptIns deletes the rows of deleted or transferred accounts (after their roles were removed).
func (s *Store) DropGoneTierOptIns(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM rating_tier_optin WHERE gone`)
	return err
}

// TierRoles: tier name -> role id in guild.
func (s *Store) TierRoles(ctx context.Context, guildID string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, role_id FROM tier_roles WHERE guild_id = $1`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, id string
		if err := rows.Scan(&n, &id); err != nil {
			return nil, err
		}
		out[n] = id
	}
	return out, rows.Err()
}

// SetTierRole stores a tier's role id in guild.
func (s *Store) SetTierRole(ctx context.Context, guildID, name, roleID string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO tier_roles (guild_id, name, role_id) VALUES ($1, $2, $3)
		ON CONFLICT (guild_id, name) DO UPDATE SET role_id = EXCLUDED.role_id`, guildID, name, roleID)
	return err
}

// SeedErrorCodes adds the built-in rows that aren't in error_codes yet (a mod's edit is never overwritten).
func (s *Store) SeedErrorCodes(ctx context.Context, table []ErrorEntry) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, e := range table {
		if _, err := tx.Exec(ctx, `INSERT INTO error_codes (from_code, to_code, title, fix, dns, src) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (from_code, to_code) DO NOTHING`, e.From, e.To, e.Title, e.Fix, e.DNS, e.Src); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ErrorRows: the whole /error table, by code range.
func (s *Store) ErrorRows(ctx context.Context) ([]ErrorRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT from_code, to_code, title, fix, dns, src, edited_by, edited_at FROM error_codes ORDER BY from_code, to_code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ErrorRow
	for rows.Next() {
		var r ErrorRow
		var at *time.Time
		if err := rows.Scan(&r.From, &r.To, &r.Title, &r.Fix, &r.DNS, &r.Src, &r.EditedBy, &at); err != nil {
			return nil, err
		}
		if at != nil {
			r.EditedAt = *at
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveErrorRow writes a mod's title and steps for [from, to] (a new single-code row when there is none).
func (s *Store) SaveErrorRow(ctx context.Context, from, to int, title, fix, by string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO error_codes (from_code, to_code, title, fix, src, edited_by, edited_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (from_code, to_code) DO UPDATE SET title = EXCLUDED.title, fix = EXCLUDED.fix, edited_by = EXCLUDED.edited_by,
			edited_at = EXCLUDED.edited_at`, from, to, title, fix, errEditedSrcNew, by, at)
	return err
}

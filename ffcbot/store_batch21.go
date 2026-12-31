package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Batch 21 (owner: "Is there any way to remove the main and side server divide?", design approved "Yes"): every
// approved server is equal; each linked player has a HOME server (where battle reports ping them); a mod decision
// is atomic in the database (the first one wins). Idempotent schema, run on every start (OpenStore).
const schema21 = `
-- home_servers: the server where a player is pinged (batch 21). source: 'link' (where they linked), 'default' (the
-- legacy main server, for links from before batch 21 whose server is unknown) or 'user' (/settings home_server).
CREATE TABLE IF NOT EXISTS home_servers (
	discord_id text PRIMARY KEY,
	guild_id text NOT NULL,
	source text NOT NULL DEFAULT 'link',
	updated_at timestamptz NOT NULL DEFAULT now()
);
-- decided_in: the server whose mod settled, voided or corrected the match (shown on the other servers' queue posts).
ALTER TABLE matches ADD COLUMN IF NOT EXISTS decided_in text NOT NULL DEFAULT '';
-- restore_decisions: the first mod to resolve or dismiss an R-code (kind 'close') or undo its restore (kind 'undo')
-- claims it here before asking the game server; a later attempt from any server is told who decided where.
CREATE TABLE IF NOT EXISTS restore_decisions (
	ref bigint NOT NULL,
	kind text NOT NULL,
	action text NOT NULL,
	mod_id text NOT NULL,
	guild_id text NOT NULL,
	at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (ref, kind)
);
`

// Home-server sources.
const (
	HomeFromLink    = "link"
	HomeFromDefault = "default"
	HomeFromUser    = "user"
)

// BackfillHomes gives every known player without a home server one (idempotent; ON CONFLICT DO NOTHING keeps a
// row that exists): the server of their FIRST finished link, else defaultGuild (the server flagged "main" in the
// config; "" = skip those). Known players: finished links, ratings and both sides of every match; deleted players
// ("(deleted player)" stand-ins, tombstonePrefix) never get one. Returns how many rows were added.
func (s *Store) BackfillHomes(ctx context.Context, defaultGuild string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO home_servers (discord_id, guild_id, source)
		SELECT DISTINCT ON (discord_id) discord_id, guild_id, 'link' FROM link_requests
		WHERE state = 'linked' AND discord_id NOT LIKE 'forgotten-%'
		ORDER BY discord_id, created_at, request_id
		ON CONFLICT (discord_id) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	n := tag.RowsAffected()
	if defaultGuild == "" {
		return n, nil
	}
	tag, err = s.pool.Exec(ctx, `INSERT INTO home_servers (discord_id, guild_id, source)
		SELECT id, $1, 'default' FROM (
			SELECT discord_id AS id FROM ratings
			UNION SELECT a_discord FROM matches UNION SELECT b_discord FROM matches) p
		WHERE id <> '' AND id NOT LIKE 'forgotten-%'
		ON CONFLICT (discord_id) DO NOTHING`, defaultGuild)
	if err != nil {
		return n, err
	}
	return n + tag.RowsAffected(), nil
}

// Home: a player's stored home server ("" when none) and how it was set.
func (s *Store) Home(ctx context.Context, id string) (guild, source string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT guild_id, source FROM home_servers WHERE discord_id = $1`, id).Scan(&guild, &source)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return guild, source, err
}

// SetHome stores a player's home server (source HomeFromUser: their own choice; it replaces any row).
func (s *Store) SetHome(ctx context.Context, id, guild, source string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO home_servers (discord_id, guild_id, source, updated_at) VALUES ($1, $2, $3, now())
		ON CONFLICT (discord_id) DO UPDATE SET guild_id = EXCLUDED.guild_id, source = EXCLUDED.source, updated_at = now()`, id, guild, source)
	return err
}

// SetHomeIfNone stores the server a player linked in as their home, unless they already have one (a later link in
// another server, or a backfilled default, never moves it; /settings home_server does).
func (s *Store) SetHomeIfNone(ctx context.Context, id, guild string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO home_servers (discord_id, guild_id, source) VALUES ($1, $2, 'link')
		ON CONFLICT (discord_id) DO NOTHING`, id, guild)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SaveReportIf writes the report columns and decided_in only while the stored state is still expect: the database
// decides which of two concurrent decisions wins (batch 21: mods of every server see the same dispute). ok=false
// when the state had changed (nothing written).
func (s *Store) SaveReportIf(ctx context.Context, m *Match, expect string) (bool, error) {
	r := m.Report
	tag, err := s.pool.Exec(ctx, `UPDATE matches SET claim_a = $2, claim_b = $3, first_at = $4, state = $5, outcome = $6, final_at = $7,
		final_by = $8, voided_by = $9, disputed_at = $10, disputed_by = $11, confirm_a = $12, confirm_b = $13, long_window = $14,
		decided_in = $15, tier = $17, contest_by = $18, contest_claim = $19, contest_at = $20, contest_state = $21,
		contest_backs = $22 WHERE id = $1 AND state = $16`,
		m.ID, r.ClaimA, r.ClaimB, nullTime(r.FirstAt), r.State, r.Outcome, nullTime(r.FinalAt), r.FinalBy, r.VoidedBy, nullTime(r.DisputedAt),
		r.DisputedBy, r.ConfirmA, r.ConfirmB, r.LongWindow, m.DecidedIn, expect, ClaimTier(r.Outcome), r.ContestBy, r.ContestClaim,
		nullTime(r.ContestAt), r.ContestState, r.ContestBacks)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RestoreDecision is a restore_decisions row.
type RestoreDecision struct {
	Ref                  int64
	Kind, Action         string
	ModID, GuildID       string
	At                   time.Time
	Existing, NotClaimed bool // set by ClaimRestoreDecision: someone else had it (Existing); a database error (NotClaimed)
}

// Restore decision kinds: resolve and dismiss close a review; undo reverses a resolve.
const (
	RestoreKindClose = "close"
	RestoreKindUndo  = "undo"
)

// ClaimRestoreDecision: the first mod to act on (ref, kind) gets it (ok=true); otherwise the row that won.
func (s *Store) ClaimRestoreDecision(ctx context.Context, ref int64, kind, action, mod, guild string) (RestoreDecision, bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO restore_decisions (ref, kind, action, mod_id, guild_id) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (ref, kind) DO NOTHING`, ref, kind, action, mod, guild)
	if err != nil {
		return RestoreDecision{}, false, err
	}
	if tag.RowsAffected() == 1 {
		return RestoreDecision{Ref: ref, Kind: kind, Action: action, ModID: mod, GuildID: guild}, true, nil
	}
	var d RestoreDecision
	err = s.pool.QueryRow(ctx, `SELECT ref, kind, action, mod_id, guild_id, at FROM restore_decisions WHERE ref = $1 AND kind = $2`, ref, kind).
		Scan(&d.Ref, &d.Kind, &d.Action, &d.ModID, &d.GuildID, &d.At)
	d.Existing = true
	return d, false, err
}

// RestoresToUndo: the newest n requests whose friend code was given back and not taken back since.
func (s *Store) RestoresToUndo(ctx context.Context, n int) ([]RestoreDecision, error) {
	rows, err := s.pool.Query(ctx, `SELECT ref, kind, action, mod_id, guild_id, at FROM restore_decisions d
		WHERE kind = $1 AND action = 'resolve' AND NOT EXISTS (SELECT 1 FROM restore_decisions u WHERE u.ref = d.ref AND u.kind = $2)
		ORDER BY at DESC, ref DESC LIMIT $3`, RestoreKindClose, RestoreKindUndo, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RestoreDecision
	for rows.Next() {
		var d RestoreDecision
		if err := rows.Scan(&d.Ref, &d.Kind, &d.Action, &d.ModID, &d.GuildID, &d.At); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ReleaseRestoreDecision drops a claim whose game-server call failed (nothing was decided).
func (s *Store) ReleaseRestoreDecision(ctx context.Context, ref int64, kind, mod string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM restore_decisions WHERE ref = $1 AND kind = $2 AND mod_id = $3`, ref, kind, mod)
	return err
}

func init() {
	// /forget-me drops the home server; /mod bot transfer moves it (the new account's own row wins).
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if !forget {
			if _, err := tx.Exec(ctx, `INSERT INTO home_servers (discord_id, guild_id, source, updated_at)
				SELECT $2, guild_id, source, updated_at FROM home_servers WHERE discord_id = $1
				ON CONFLICT (discord_id) DO NOTHING`, from, to); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM home_servers WHERE discord_id = $1`, from)
		return err
	})
}

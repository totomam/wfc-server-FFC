package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Batch 23 (owner: the official vivosaur names, the community tier list as the start, and "Mods of the server will
// supply the image"). Idempotent schema, run on every start (OpenStore).
const schema23 = `
-- tier_list_image: the tier-list picture the mods upload with /mod tier-image (tierimage.go). One row at most (id = 1,
-- the latest upload), the bytes kept here so /tierlist works after the Discord message is deleted.
CREATE TABLE IF NOT EXISTS tier_list_image (
	id int PRIMARY KEY CHECK (id = 1),
	content_type text NOT NULL,
	data bytea NOT NULL,
	uploaded_by text NOT NULL DEFAULT '',
	uploaded_at timestamptz NOT NULL DEFAULT now()
);
`

const (
	// tierSeedMeta: set once the roster's tiers were put in vivosaur_tiers; never seeded again (mods own the list).
	tierSeedMeta = "vivosaur_tiers_seeded"
	tierSeedBy   = "seed (community list 2026-11-20)"
)

func init() {
	// The uploader of the tier-list image follows the account, like vivosaur_tiers.updated_by.
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, _ bool) error {
		_, err := tx.Exec(ctx, `UPDATE tier_list_image SET uploaded_by = $2 WHERE uploaded_by = $1`, from, to)
		return err
	})
}

// NormaliseVivoTiers renames rows whose name is a roster name in another spelling (the long name, or other
// capitals) to the canonical short name. When both spellings have a row, the one updated last is kept. Idempotent:
// a second run changes nothing. n = rows renamed or merged.
func (s *Store) NormaliseVivoTiers(ctx context.Context, r *Roster) (n int, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, `SELECT name, updated_at FROM vivosaur_tiers ORDER BY name FOR UPDATE`)
	if err != nil {
		return 0, err
	}
	type row struct {
		name string
		at   time.Time
	}
	var all []row
	byLower := map[string]row{}
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.name, &x.at); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, x)
		byLower[strings.ToLower(x.name)] = x
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, x := range all {
		short, known := r.Canonical(x.name)
		if !known || short == x.name {
			continue
		}
		if other, ok := byLower[strings.ToLower(short)]; ok && other.name != x.name {
			// Both spellings are listed: keep the newer entry under the short name.
			if !x.at.After(other.at) {
				if _, err := tx.Exec(ctx, `DELETE FROM vivosaur_tiers WHERE name = $1`, x.name); err != nil {
					return 0, err
				}
				n++
				continue
			}
			if _, err := tx.Exec(ctx, `DELETE FROM vivosaur_tiers WHERE name = $1`, other.name); err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE vivosaur_tiers SET name = $2 WHERE name = $1`, x.name, short); err != nil {
			return 0, err
		}
		byLower[strings.ToLower(short)] = row{name: short, at: x.at}
		n++
	}
	return n, tx.Commit(ctx)
}

// SeedVivoTiers puts every roster entry's tier in vivosaur_tiers once (ON CONFLICT DO NOTHING: a mod's entry is
// never overwritten), then sets the tierSeedMeta marker so it never runs again. seeded=false when the marker was
// already there; n = rows inserted.
func (s *Store) SeedVivoTiers(ctx context.Context, r *Roster, at time.Time) (n int, seeded bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// One seed at a time (two starts at once): lock the marker's key.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(23023)`); err != nil {
		return 0, false, err
	}
	var done bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM meta WHERE key = $1)`, tierSeedMeta).Scan(&done); err != nil {
		return 0, false, err
	}
	if done {
		return 0, false, nil
	}
	for _, v := range r.List {
		tag, err := tx.Exec(ctx, `INSERT INTO vivosaur_tiers (name, tier, updated_by, updated_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT ((lower(name))) DO NOTHING`, v.Short, v.Tier, tierSeedBy, at)
		if err != nil {
			return 0, false, err
		}
		n += int(tag.RowsAffected())
	}
	if _, err := tx.Exec(ctx, `INSERT INTO meta (key, value) VALUES ($1, $2)`, tierSeedMeta, at.UTC().Format(time.RFC3339)); err != nil {
		return 0, false, err
	}
	return n, true, tx.Commit(ctx)
}

// nigoTier was a tier of its own on the community list; since batch 198 it is S+.
const nigoTier = "Nigo"

// DropNigoTier moves what is still listed in the tier "Nigo" to S+. No mod can pick that tier any more, so it touches no
// later edit and a second run changes nothing.
func (s *Store) DropNigoTier(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE vivosaur_tiers SET tier = 'S+' WHERE tier = $1`, nigoTier)
	return tag.RowsAffected(), err
}

// TierImage is the tier_list_image row.
type TierImage struct {
	ContentType string
	Data        []byte
	UploadedBy  string
	UploadedAt  time.Time
}

// SetTierImage replaces the tier-list image (only the latest is kept).
func (s *Store) SetTierImage(ctx context.Context, img TierImage) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO tier_list_image (id, content_type, data, uploaded_by, uploaded_at) VALUES (1, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET content_type = EXCLUDED.content_type, data = EXCLUDED.data,
			uploaded_by = EXCLUDED.uploaded_by, uploaded_at = EXCLUDED.uploaded_at`, img.ContentType, img.Data, img.UploadedBy, img.UploadedAt)
	return err
}

// HasTierImage: an image is stored (without reading its bytes).
func (s *Store) HasTierImage(ctx context.Context) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tier_list_image)`).Scan(&ok)
	return ok, err
}

// TierImageInfo: the stored image without its bytes (batch 36: /tierlist reads the bytes only to upload them once);
// ok=false when there is none.
func (s *Store) TierImageInfo(ctx context.Context) (TierImage, bool, error) {
	var img TierImage
	err := s.pool.QueryRow(ctx, `SELECT content_type, uploaded_by, uploaded_at FROM tier_list_image WHERE id = 1`).
		Scan(&img.ContentType, &img.UploadedBy, &img.UploadedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return img, false, nil
	}
	return img, err == nil, err
}

// TierImageNow: the stored image; ok=false when there is none.
func (s *Store) TierImageNow(ctx context.Context) (TierImage, bool, error) {
	var img TierImage
	err := s.pool.QueryRow(ctx, `SELECT content_type, data, uploaded_by, uploaded_at FROM tier_list_image WHERE id = 1`).
		Scan(&img.ContentType, &img.Data, &img.UploadedBy, &img.UploadedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return img, false, nil
	}
	return img, err == nil, err
}

// ClearTierImage deletes the image; ok=false when there was none.
func (s *Store) ClearTierImage(ctx context.Context) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM tier_list_image`)
	return tag.RowsAffected() > 0, err
}

// prepareTierList (at start): rows typed with a long name get the short name, then the roster's tiers are seeded
// once. Failures are logged; the bot runs on.
func (b *Bot) prepareTierList(ctx context.Context) {
	if b.store == nil {
		return
	}
	if n, err := b.store.NormaliseVivoTiers(ctx, roster); err != nil {
		log.Printf("tier list: normalising names: %v", err)
	} else if n > 0 {
		log.Printf("tier list: %d name(s) changed to the official short name", n)
	}
	if _, own := b.cfg().TierLabel(nigoTier); !own { // a config that names the tier keeps it
		if n, err := b.store.DropNigoTier(ctx); err != nil {
			log.Printf("tier list: the tier Nigo: %v", err)
		} else if n > 0 {
			log.Printf("tier list: %d vivosaur(s) moved from Nigo to S+", n)
		}
	}
	n, seeded, err := b.store.SeedVivoTiers(ctx, roster, b.now())
	switch {
	case err != nil:
		log.Printf("tier list: seeding: %v", err)
	case seeded:
		log.Printf("tier list: seeded %d of %d vivosaurs from the community list (2026-11-20)", n, len(roster.List))
	}
}

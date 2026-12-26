package database

import (
	"errors"
	"fmt"
)

// Personal-data purge (NET-22, ffc-decomp issue #196; batch 28, owner: "I agree with your suggestions"). Rows older
// than the retention period lose their IP addresses only; friend codes, in-game names, raw battle reports and device
// IDs are kept for good (as are ownership checks: the 30-day sweep is gone, ffc_owner_checks.go). The rows
// themselves (match results, events, profiles) stay for stats and moderation.
//   - users: last_ip_address -> '' (last_ip_at older than the cutoff; the Go code scans it as a string, so '' is the
//     "no value" here). last_ingamesn is kept. Profiles under an active ban keep their IP: login.go matches it to
//     stop ban evasion; it is purged once the ban has expired.
//   - events: event_data key ip_address removed, also inside "peers" (qr2 connection-failure events). Device ids
//     (ng_device_id), console friend codes (wii_number, "Friend code") are kept.
//   - ffc_restore_requests (self-service friend-code restore, restore_requests.go): ip -> '' (created_at older
//     than the cutoff). Unlike users.last_ip_address, there's no ban-evasion reason to keep it any longer.
//   - match_results raw reports (report_a / report_b) are no longer cleared (batch 28).
// pg_dump backups hold the same data until they age out (HOSTING.md §8: keep backups <= the retention period).

var purgeEventKeys = []string{"ip_address"} // batch 28: IP addresses only

// Retention conditions. Each appears twice in its batch UPDATE: in the subquery that picks the batch, and again in
// the outer WHERE, which Postgres re-checks on the locked row (READ COMMITTED) - so a row a concurrent login just
// refreshed (new last_ip_at, new IP) is skipped instead of wiped (ops review 2026-12-03).
const (
	condUserIPs = `last_ip_at < now() - make_interval(days => $1) AND last_ip_address <> ''

		AND NOT (COALESCE(has_ban, false) AND (ban_expires IS NULL OR ban_expires > now()))`
	condEvents = `event_time < now() - make_interval(days => $1)
		AND (event_data ?| $2::text[] OR (jsonb_typeof(event_data->'peers') = 'array' AND EXISTS (
			SELECT 1 FROM jsonb_array_elements(event_data->'peers') p WHERE jsonb_typeof(p) = 'object' AND p ?| $2::text[])))`
	condRestoreRequestIPs = `created_at < now() - make_interval(days => $1) AND ip <> ''`

	purgeUserIPs = `UPDATE public.users SET last_ip_address = ''
		WHERE profile_id IN (SELECT profile_id FROM public.users WHERE ` + condUserIPs + ` LIMIT ` + purgeBatchSQL + `)
		AND ` + condUserIPs
	purgeEvents = `UPDATE public.events SET event_data = CASE
			WHEN jsonb_typeof(event_data->'peers') = 'array' THEN jsonb_set(event_data - $2::text[], '{peers}',
				(SELECT COALESCE(jsonb_agg(CASE WHEN jsonb_typeof(p) = 'object' THEN p - $2::text[] ELSE p END), '[]'::jsonb)
				 FROM jsonb_array_elements(event_data->'peers') p))
			ELSE event_data - $2::text[] END
		WHERE id IN (SELECT id FROM public.events WHERE ` + condEvents + ` LIMIT ` + purgeBatchSQL + `)
		AND ` + condEvents
	purgeRestoreRequestIPs = `UPDATE public.ffc_restore_requests SET ip = ''
		WHERE id IN (SELECT id FROM public.ffc_restore_requests WHERE ` + condRestoreRequestIPs + ` LIMIT ` + purgeBatchSQL + `)
		AND ` + condRestoreRequestIPs
)

// LoginHistoryDays (batch 171, owner 2026-12-26): how long the login history is kept, whatever the retention of IP addresses
// is. It is of no use for the server or the battle bot after that; playtime and battles are stored apart from it.
const LoginHistoryDays = 2 * 365

const condLoginHistory = `event_type IN ('logged_in', 'logged_out', 'received_login_info') AND event_time < now() - make_interval(days => $1)`

const purgeLoginHistory = `DELETE FROM public.events WHERE id IN (SELECT id FROM public.events WHERE ` + condLoginHistory +
	` LIMIT ` + purgeBatchSQL + `)`

// PurgeLoginHistory deletes the login events older than LoginHistoryDays, in batches like PurgePersonalData.
func (c *Connection) PurgeLoginHistory() (int64, error) {
	var n int64
	for range purgeMaxLoops {
		ctx, cancel := c.callCtx()
		tag, err := c.pool.Exec(ctx, purgeLoginHistory, LoginHistoryDays)
		cancel()
		if err != nil {
			return n, err
		}
		n += tag.RowsAffected()
		if tag.RowsAffected() < purgeBatch {
			break
		}
	}
	return n, nil
}

// PurgeResult counts the rows changed per table (batch 28: match_results is no longer purged).
type PurgeResult struct {
	Users, Events, RestoreRequests int64
}

// purgeBatch: rows changed per statement. Each batch is its own short statement (autocommit): the database role
// has statement_timeout 8 s and lock_timeout 4 s (ops 2026-12-02), and a batch holds its row locks for well under a
// second, so logins / reports that touch the same rows wait briefly instead of failing. A rerun continues where an
// interrupted purge stopped (the WHERE clauses only match rows still holding personal data).
const (
	purgeBatch    = 2000
	purgeBatchSQL = "2000"
	purgeMaxLoops = 100000 // safety stop: 200 M rows per table
)

// PurgePersonalData clears IP addresses older than days (> 0), table by table in batches of purgeBatch rows.
func (c *Connection) PurgePersonalData(days int) (PurgeResult, error) {
	var r PurgeResult
	if days <= 0 {
		return r, fmt.Errorf("retention days must be > 0, got %d", days)
	}
	steps := []struct {
		name string
		q    string
		args []any
		n    *int64
	}{
		{"users", purgeUserIPs, []any{days}, &r.Users},
		{"events", purgeEvents, []any{days, purgeEventKeys}, &r.Events},
		{"ffc_restore_requests", purgeRestoreRequestIPs, []any{days}, &r.RestoreRequests},
	}
	// A step that stops below purgeBatch rows ends that table for tonight; rows a concurrent writer refreshes meanwhile
	// are picked up by the next run (ops re-review 2026-12-03: fine).
	var errs []error
	for _, st := range steps {
		for i := 0; i < purgeMaxLoops; i++ {
			ctx, cancel := c.callCtx()
			tag, err := c.pool.Exec(ctx, st.q, st.args...)
			cancel()
			if err != nil { // only this table's step fails; the other tables are still purged
				errs = append(errs, fmt.Errorf("%s: %w", st.name, err))
				break
			}
			*st.n += tag.RowsAffected()
			if tag.RowsAffected() < purgeBatch {
				break
			}
		}
	}
	return r, errors.Join(errs...)
}

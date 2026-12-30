package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Batch 27 database tests (FFCBOT_TEST_PG): the /error rows the owner's instructions cover move to the new text only
// while unedited; running it again changes nothing; /error then shows the owner's text with the owner contact.
func TestBatch27ErrorUpdatePostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, "DELETE FROM error_codes"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM error_codes") })
	// A database seeded before batch 27: the old built-in rows.
	if err := s.SeedErrorCodes(ctx, errorDefaultsBefore27); err != nil {
		t.Fatal(err)
	}
	// A mod edited 60000; 23502 was changed by hand without an editor (still never overwritten: its text differs).
	if err := s.SaveErrorRow(ctx, 60000, 60000, "Mod title", "Mod steps {restore_url}", "4242", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, "UPDATE error_codes SET fix = 'hand edit' WHERE from_code = 23502"); err != nil {
		t.Fatal(err)
	}
	n, err := s.UpdateErrorDefaults27(ctx)
	if err != nil || n != len(errorDefaultsBefore27)-2 {
		t.Fatal(n, err)
	}
	if n, err := s.UpdateErrorDefaults27(ctx); err != nil || n != 0 {
		t.Fatal("not idempotent", n, err)
	}
	rows, _ := s.ErrorRows(ctx)
	get := func(from, to int) ErrorRow {
		for _, r := range rows {
			if r.From == from && r.To == to {
				return r
			}
		}
		t.Fatal("no row", from, to)
		return ErrorRow{}
	}
	if r := get(60000, 60000); r.Fix != "Mod steps {restore_url}" || r.EditedBy != "4242" {
		t.Fatal(r)
	}
	if r := get(23502, 23502); r.Fix != "hand edit" {
		t.Fatal(r)
	}
	if r := get(20110, 20110); r.Fix != "DNS wrong or still on auto. Recheck the DNS." || r.EditedBy != "" {
		t.Fatal(r)
	}
	if r := get(60001, 60999); !strings.Contains(r.Fix, ownerContactToken) {
		t.Fatal(r)
	}
	// Through the bot: the seed adds the new 50000-59999 row, the update runs, /error shows the owner's text.
	if _, err := s.pool.Exec(ctx, "UPDATE error_codes SET fix = $1, edited_by = '' WHERE from_code = 60000", errorDefaultsBefore27[0].Fix); err != nil {
		t.Fatal(err)
	}
	b.b17.errSeeded, b.b17.errTable = false, nil
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "error", strOpt("code", "60000")))
	out := sentText(fd.take())
	if !strings.Contains(out, "Mod title") || !strings.Contains(out, DefaultRestoreURL) || !strings.Contains(out, `"parse":[]`) {
		t.Fatal(out) // the mod's title stays: the row no longer holds the old built-in title and text together
	}
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "error", strOpt("code", "57001")))
	if out := sentText(fd.take()); !strings.Contains(out, "A DS or DS Lite needs an open or WEP network") {
		t.Fatal(out)
	}
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "error", strOpt("code", "23400")))
	if out := sentText(fd.take()); !strings.Contains(out, "then message @totomam directly") || strings.Contains(out, "<@") {
		t.Fatal(out)
	}
}

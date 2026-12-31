package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// The rows nobody edited get the built-in title, text, DNS flag and source, once; a mod's edit and a row that isn't in the table stay.
func TestErrorTextsReachTheTablePostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	clear := func() {
		if _, err := s.pool.Exec(context.Background(), "DELETE FROM error_codes"); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	t.Cleanup(clear)
	var old []ErrorEntry
	for _, e := range ErrorTable {
		if e.From != 57000 {
			e.Title, e.Fix, e.DNS, e.Src = "Old title", "Old steps", !e.DNS, "old"
		}
		old = append(old, e)
	}
	if err := s.SeedErrorCodes(ctx, old); err != nil {
		t.Fatal(err)
	}
	for _, code := range []int{60000, 77777} {
		if err := s.SaveErrorRow(ctx, code, code, "Mod title", "Mod steps {restore_url}", "4242", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []int{len(ErrorTable) - 1, 0} {
		if n, err := s.UpdateErrorTexts(ctx, ErrorTable); err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
	rows, err := s.ErrorRows(ctx)
	if err != nil || len(rows) != len(ErrorTable)+1 {
		t.Fatal(len(rows), err)
	}
	for _, r := range rows {
		if r.From == 60000 || r.From == 77777 {
			if r.Title != "Mod title" || r.Fix != "Mod steps {restore_url}" || r.EditedBy != "4242" {
				t.Fatal(r)
			}
			continue
		}
		if !slices.Contains(ErrorTable, r.ErrorEntry) || r.EditedBy != "" {
			t.Error(r)
		}
	}
	// Through the bot: an old text is replaced before the first answer.
	if _, err := s.pool.Exec(ctx, "UPDATE error_codes SET fix = 'Old steps' WHERE from_code = 80430"); err != nil {
		t.Fatal(err)
	}
	b.b17.errSeeded, b.b17.errTable = false, nil
	for code, want := range map[string]string{"80430": "The game couldn't connect to your opponent.", "60000": "Mod title"} {
		b.cool.Reset()
		b.onInteraction(b.s, slash(testMain, member("1"), "help", strOpt("error", code)))
		if out := sentText(fd.take()); !strings.Contains(out, want) || strings.Contains(out, "Old steps") || !strings.Contains(out, `"parse":[]`) {
			t.Fatal(out)
		}
	}
}

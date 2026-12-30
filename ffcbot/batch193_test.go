package main

import (
	"context"
	"testing"
)

// The live table still says that WPA never works: the rows nobody edited get the new text, once; a mod's row stays.
func TestWiFiSecurityTextReachesTheTablePostgres(t *testing.T) {
	_, _, _, s := dbBot(t)
	ctx := context.Background()
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM error_codes") })
	if _, err := s.pool.Exec(ctx, "DELETE FROM error_codes"); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedErrorCodes(ctx, ErrorTable); err != nil {
		t.Fatal(err)
	}
	tag, err := s.pool.Exec(ctx, "UPDATE error_codes SET fix = $1 WHERE fix = $2", openWiFiFix193, openWiFiFix)
	if err != nil || tag.RowsAffected() < 5 {
		t.Fatal(tag.RowsAffected(), err)
	}
	if _, err := s.pool.Exec(ctx, "UPDATE error_codes SET edited_by = '4242' WHERE from_code = 51100"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{int(tag.RowsAffected()) - 1, 0} {
		if n, err := s.UpdateWiFiTexts(ctx); err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
	var left int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM error_codes WHERE fix = $1", openWiFiFix193).Scan(&left); err != nil || left != 1 {
		t.Fatal(left, err)
	}
}

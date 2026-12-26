package main

import (
	"context"
	"testing"
)

// The Team Plaza rows nobody edited get the new text; an edited one stays.
func TestB164PlazaTexts(t *testing.T) {
	ctx := context.Background()
	s, err := OpenStore(ctx, testPGURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SeedErrorCodes(ctx, ErrorTable); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE error_codes SET fix = $1, edited_by = CASE WHEN from_code = 41155 THEN 'mod' ELSE '' END
		WHERE from_code IN (40455, 40755, 41155)`, plazaFix150); err != nil {
		t.Fatal(err)
	}
	defer s.pool.Exec(ctx, `UPDATE error_codes SET fix = $1, edited_by = '' WHERE from_code IN (40455, 40755, 41155)`, plazaFix) //nolint:errcheck
	if n, err := s.UpdatePlazaTexts(ctx); err != nil || n != 2 {
		t.Fatalf("%d rows changed, want 2 (%v)", n, err)
	}
	if n, err := s.UpdatePlazaTexts(ctx); err != nil || n != 0 {
		t.Fatalf("again: %d rows (%v)", n, err)
	}
}

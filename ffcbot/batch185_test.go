package main

import (
	"context"
	"strings"
	"testing"
)

// A lost Wi-Fi (54000-54299, reported as 54010 in Team Plaza battles) has its own steps, not the ones for joining the Wi-Fi.
func TestLostWiFiText(t *testing.T) {
	for _, code := range []string{"54000", "54010", "054010", "54299"} {
		if s := ErrorTextFor(&Config{}, ErrorTable, code); !strings.Contains(s, "Wi-Fi connection dropped") || !strings.Contains(s, "Play close to the router") ||
			strings.Contains(s, "WEP") {
			t.Error(code, s)
		}
	}
	for _, code := range []string{"53000", "53110", "53299"} { // the connection test failed: nobody was online yet
		if s := ErrorTextFor(&Config{}, ErrorTable, code); !strings.Contains(s, "no internet") || strings.Contains(s, "dropped") || strings.Contains(s, "lost") {
			t.Error(code, s)
		}
	}
}

// The live table had the text for joining the Wi-Fi: it gets the new one, once.
func TestLostWiFiTextReachesTheTablePostgres(t *testing.T) {
	_, _, _, s := dbBot(t)
	ctx := context.Background()
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM error_codes") })
	if _, err := s.pool.Exec(ctx, "DELETE FROM error_codes"); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedErrorCodes(ctx, ErrorTable); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, "UPDATE error_codes SET fix = $1 WHERE from_code = 53000 AND to_code = 54299", openWiFiFix); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1, 0} {
		if n, err := s.UpdateWiFiTexts(ctx); err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
	var fix string
	if err := s.pool.QueryRow(ctx, "SELECT fix FROM error_codes WHERE from_code = 53000 AND to_code = 54299").Scan(&fix); err != nil || fix != droppedWiFiFix {
		t.Fatal(fix, err)
	}
}

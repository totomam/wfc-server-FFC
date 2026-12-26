package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Only our own page asks for a restore: no other website can do it through a visitor's browser.
func TestB167RestoreOrigin(t *testing.T) {
	old := selfRestoreEnabled
	selfRestoreEnabled = true
	defer func() { selfRestoreEnabled = old }()
	for origin, want := range map[string]int{"": 400, "http://example.com": 400, "https://example.com": 400, "https://other.example": 403, "null": 403} {
		r := httptest.NewRequest("POST", "http://example.com/api/ffc/restore_fc", strings.NewReader(`{"ingame_name":" "}`))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		HandleFFCSelfRestoreFC(w, r)
		if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("origin %q: %d, CORS %q", origin, w.Code, w.Header().Get("Access-Control-Allow-Origin"))
		}
	}
}

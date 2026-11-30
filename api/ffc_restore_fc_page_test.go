package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFFCRestoreFCPage(t *testing.T) {
	defer func(enabled bool) { selfRestoreEnabled = enabled }(selfRestoreEnabled)
	selfRestoreEnabled = true

	rec := httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("GET", "/ffc/restore_fc", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatal(rec.Code, rec.Header())
	}
	for _, want := range []string{`"/api/ffc/restore_fc"`, "textContent", "friend_code", "ingame_name"} {
		if !strings.Contains(body, want) {
			t.Fatal("missing", want)
		}
	}
	// no external resources, no innerHTML
	for _, bad := range []string{"http://", "https://", "<script src", "<link", "innerHTML"} {
		if strings.Contains(body, bad) {
			t.Fatal("has", bad)
		}
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("expected X-Frame-Options: DENY on a page that takes input")
	}

	rec = httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("HEAD", "/ffc/restore_fc", nil))
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") == "" {
		t.Fatal("head", rec.Code, rec.Body.Len())
	}

	rec = httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("POST", "/ffc/restore_fc", nil))
	if rec.Code != 405 {
		t.Fatal("post", rec.Code)
	}
}

// R6: off by default (the zero value of selfRestoreEnabled), the page and the endpoint both 404 - not some other
// status that would reveal the feature exists but is disabled.
func TestFFCRestoreFCKillSwitch(t *testing.T) {
	defer func(enabled bool) { selfRestoreEnabled = enabled }(selfRestoreEnabled)
	selfRestoreEnabled = false

	rec := httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("GET", "/ffc/restore_fc", nil))
	if rec.Code != 404 {
		t.Fatalf("page: expected 404 while disabled, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	HandleFFCSelfRestoreFC(rec, httptest.NewRequest("POST", "/api/ffc/restore_fc", strings.NewReader(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`)))
	if rec.Code != 404 {
		t.Fatalf("endpoint: expected 404 while disabled, got %d", rec.Code)
	}
}

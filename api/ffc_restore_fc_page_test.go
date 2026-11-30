package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFFCRestoreFCPage(t *testing.T) {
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

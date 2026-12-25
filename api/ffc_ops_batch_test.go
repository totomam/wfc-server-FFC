package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"wwfc/database"
	"wwfc/ffclockdown"
)

func TestFFCHealth(t *testing.T) {
	oldPing, oldOnline, oldNow := ffcHealthPing, ffcHealthOnline, ffcNow
	t.Cleanup(func() {
		ffcHealthPing, ffcHealthOnline, ffcNow = oldPing, oldOnline, oldNow
		ffcHealthCache = FFCHealth{}
	})
	ffcHealthCache = FFCHealth{}
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	ffcNow = func() time.Time { return now }
	pings := 0
	var pingErr error
	ffcHealthPing = func() error { pings++; return pingErr }
	ffcHealthOnline = func() (int, int) { return 7, 2 }

	get := func() (int, FFCHealth, string) {
		rec := httptest.NewRecorder()
		HandleFFCHealth(rec, httptest.NewRequest("GET", "/api/ffc/health", nil))
		var h FFCHealth
		if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
			t.Fatal(err, rec.Body.String())
		}
		return rec.Code, h, rec.Body.String()
	}
	code, h, body := get()
	if code != 200 || !h.OK || !h.DB || h.Online != 7 || h.Matchmaking != 2 || h.Commit == "" {
		t.Fatal(code, body)
	}
	for _, k := range []string{"name", "pid", "ip"} {
		if strings.Contains(body, `"`+k) {
			t.Fatal("health must carry counts only:", body)
		}
	}
	// cached: a second call inside the TTL does not ping again, even if the DB went down meanwhile
	pingErr = errors.New("down")
	if code, _, _ = get(); code != 200 || pings != 1 {
		t.Fatal("expected cached answer", code, pings)
	}
	now = now.Add(ffcHealthTTL)
	if code, h, _ = get(); code != 503 || h.OK || h.DB || pings != 2 {
		t.Fatal("expected 503 after TTL with DB down", code, h, pings)
	}
}

func TestFFCInfoPages(t *testing.T) {
	old := privacyRetentionDays
	t.Cleanup(func() { privacyRetentionDays = old })
	privacyRetentionDays = 365
	for path, h := range map[string]http.HandlerFunc{"/ffc/errors": HandleFFCErrorsPage, "/ffc/bans": HandleFFCBansPage, "/ffc/privacy": HandleFFCPrivacyPage} {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", path, nil))
		body := rec.Body.String()
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatal(path, rec.Code)
		}
		if rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatal(path, "missing security headers")
		}
		if path == "/ffc/privacy" && (!strings.Contains(body, "Scrambled network codes: deleted after 30 days.") || !strings.Contains(body, "Full battle records: kept on the server for 90 days") || !strings.Contains(body, "ask us to remove them") || !strings.Contains(body, "same home connection")) {
			t.Fatal("privacy page: no network history (batch 49)")
		}
		if path == "/ffc/privacy" {
			for _, want := range []string{"in the post for your tournament set", "Discord links: until you unlink", "Server log files: kept for good", "same console or home Wi-Fi"} {
				if !strings.Contains(body, want) {
					t.Errorf("privacy page: %q is missing (batch 135)", want)
				}
			}
		}
		if !strings.Contains(body, "Source code (AGPL-3.0)") || !strings.Contains(body, `href="/ffc/privacy"`) {
			t.Fatal(path, "missing footer")
		}
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "localStorage", "sessionStorage"} {
			if strings.Contains(body, bad) {
				t.Fatal(path, "uses", bad)
			}
		}
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest("POST", path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatal(path, "POST:", rec.Code)
		}
	}
}

func TestFFCErrorsPageContent(t *testing.T) {
	rec := httptest.NewRecorder()
	HandleFFCErrorsPage(rec, httptest.NewRequest("GET", "/ffc/errors", nil))
	body := rec.Body.String()
	for _, want := range []string{"60000", "/ffc/restore_fc", "20100", "23502", "80430", "80431", "86420", "Nintendo DS Connections", "066.042.113.101", `id="q"`} {
		if !strings.Contains(body, want) {
			t.Error("errors page lacks", want)
		}
	}
	// the CSP allows no network access: the page is fully static
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "connect-src") {
		t.Error("errors page needs no connect-src")
	}
}

func TestFFCPrivacyRetention(t *testing.T) {
	if p := ffcPrivacyPage(365); !strings.Contains(p, "IP addresses: cleared after 1 year.") || !strings.Contains(p, "Friend codes, names, battle reports, device IDs and ownership checks: kept.") ||
		!strings.Contains(p, "Never a precise location.") || strings.Contains(p, "erased") || strings.Contains(p, "{{") {
		t.Fatal("365")
	}
	if p := ffcPrivacyPage(365); !strings.Contains(p, "<li>For each console: a scrambled check value") || !strings.Contains(p, "deleted 1 year after") {
		t.Fatal("console check values")
	}
	if p := ffcPrivacyPage(90); !strings.Contains(p, "after 90 days") || strings.Contains(p, "365 days") {
		t.Fatal("90")
	}
	if p := ffcPrivacyPage(0); !strings.Contains(p, "IP addresses: not cleared automatically at the moment") ||
		!strings.Contains(p, "details stay the same: not deleted automatically at the moment.") || strings.Contains(p, "0 days after") || strings.Contains(p, "{{") {
		t.Fatal("0")
	}
	if p := ffcPrivacyPage(365); strings.Contains(p, "[CONTACT") || !strings.Contains(p, `Ask in our Discord: <a href="https://discord.gg/Qrtjxj4"`) {
		t.Fatal("privacy page must give the Discord contact, not the placeholder")
	}
}

func TestFFCBansPageUsesBanInfoOnly(t *testing.T) {
	rec := httptest.NewRecorder()
	HandleFFCBansPage(rec, httptest.NewRequest("GET", "/ffc/bans", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `"/api/baninfo?q="`) {
		t.Fatal("bans page must call /api/baninfo")
	}
	if strings.Contains(body, "/api/ffc/admin") {
		t.Fatal("public page must not touch admin routes")
	}
	// it shows only the friend code, the end date and the public reason
	if strings.Contains(body, "j.name") || strings.Contains(body, "j.pid") {
		t.Fatal("bans page shows more than needed")
	}
}

func TestFFCAdminViews(t *testing.T) {
	oldSecret, oldAlts, oldBans := apiSecret, ffcListAlts, ffcListBans
	t.Cleanup(func() {
		apiSecret, ffcListAlts, ffcListBans = oldSecret, oldAlts, oldBans
		ffclockdown.Set(false)
		resetAuthFails()
	})
	resetAuthFails()
	apiSecret = "s3cret"
	ffcListAlts = func() ([]database.AltGroup, error) {
		return []database.AltGroup{{Basis: "ip", Key: "ip-1", Profiles: []database.AltProfile{{ProfileID: 1}, {ProfileID: 2}}}}, nil
	}
	ffcListBans = func(limit int) ([]database.ActiveBan, error) {
		if limit != 200 {
			t.Errorf("default limit %d", limit)
		}
		return []database.ActiveBan{{ProfileID: 5, Reason: "x"}}, nil
	}
	call := func(h http.HandlerFunc, method, path, body string, secret bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if secret {
			req.Header.Set(SecretHeader, "s3cret")
		}
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}
	if rec := call(HandleFFCAlts, "GET", "/api/ffc/admin/alts", "", false); rec.Code != 401 {
		t.Fatal("alts without secret:", rec.Code)
	}
	if rec := call(HandleFFCAlts, "GET", "/api/ffc/admin/alts", "", true); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ip-1"`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := call(HandleFFCAdminBans, "GET", "/api/ffc/admin/bans", "", true); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"pid":5`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := call(HandleFFCLockdown, "POST", "/api/ffc/admin/lockdown", `{"enabled":true}`, false); rec.Code != 401 || ffclockdown.Enabled() {
		t.Fatal("lockdown without secret must not change anything", rec.Code)
	}
	if rec := call(HandleFFCLockdown, "POST", "/api/ffc/admin/lockdown", `{}`, true); rec.Code != 400 || ffclockdown.Enabled() {
		t.Fatal("lockdown without enabled must be refused", rec.Code)
	}
	if rec := call(HandleFFCLockdown, "POST", "/api/ffc/admin/lockdown", `{"enabled":true}`, true); rec.Code != 200 || !ffclockdown.Enabled() {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := call(HandleFFCLockdown, "GET", "/api/ffc/admin/lockdown", "", true); !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatal(rec.Body.String())
	}
	if rec := call(HandleFFCLockdown, "POST", "/api/ffc/admin/lockdown", `{"enabled":false}`, true); rec.Code != 200 || ffclockdown.Enabled() {
		t.Fatal("lockdown off", rec.Code)
	}
}

func TestFFCAdminUIHoldsNoSecret(t *testing.T) {
	rec := httptest.NewRecorder()
	HandleFFCAdminUI(rec, httptest.NewRequest("GET", "/api/ffc/admin/ui", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `type="password"`) || !strings.Contains(body, `"X-API-Secret":secret`) {
		t.Fatal(rec.Code)
	}
	for _, bad := range []string{"localStorage", "sessionStorage", "innerHTML", "?secret=", "&secret="} {
		if strings.Contains(body, bad) {
			t.Fatal("admin page uses", bad)
		}
	}
}

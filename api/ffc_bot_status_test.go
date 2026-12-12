package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestBotStatus(t *testing.T) {
	withBot(t)
	oldCounts, oldPing, oldOnline, oldNow, oldStart := ffcBotStatusCounts, ffcHealthPing, ffcHealthOnline, ffcNow, ffcProcessStart
	t.Cleanup(func() {
		ffcBotStatusCounts, ffcHealthPing, ffcHealthOnline, ffcNow, ffcProcessStart = oldCounts, oldPing, oldOnline, oldNow, oldStart
		ffcHealthCache = FFCHealth{}
	})
	ffcHealthCache = FFCHealth{}
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	ffcNow = func() time.Time { return now }
	ffcProcessStart = now.Add(-90 * time.Minute)
	ffcHealthPing = func() error { return nil }
	ffcHealthOnline = func() (int, int) { return 5, 3 }
	ffcBotStatusCounts = func() (FFCOnline, int) { return FFCOnline{Online: 5, Matchmaking: 3, InBattle: 2, Vanilla: 3}, 2 }

	if rec := botReq(t, "GET", "/api/ffc/bot/status", "", "", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
		t.Fatal("no key:", rec.Code)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/status", "", testBotKey, "203.0.113.5:5"); rec.Code != http.StatusNotFound {
		t.Fatal("public address:", rec.Code)
	}
	if rec := botReq(t, "POST", "/api/ffc/bot/status", "{}", testBotKey, "127.0.0.1:5"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatal("POST:", rec.Code)
	}
	rec := botReq(t, "GET", "/api/ffc/bot/status", "", testBotKey, "127.0.0.1:5")
	var st FFCBotStatus
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if st.Online != 5 || st.Matchmaking != 3 || st.InBattle != 2 || st.Rooms != 2 || !st.DB || st.Commit == "" || st.UptimeS != 5400 {
		t.Fatalf("%+v", st)
	}
	for _, k := range []string{"name", "pid", "ip", "players"} {
		if strings.Contains(rec.Body.String(), `"`+k) {
			t.Fatal("status must carry counts only:", rec.Body.String())
		}
	}
}

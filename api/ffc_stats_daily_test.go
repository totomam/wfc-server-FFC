package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"wwfc/database"
)

func TestFFCAdminStatsDaily(t *testing.T) {
	apiSecret = "s3cret"
	oldS, oldNow := ffcStatsSince, ffcNow
	defer func() { ffcStatsSince, ffcNow = oldS, oldNow }()
	ffcNow = func() time.Time { return time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC) } // 10 AM ET, server day Dec 7
	var gotDay, gotTime time.Time
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	ffcStatsSince = func(fromDay, fromTime time.Time) (database.StatsDaily, error) {
		gotDay, gotTime = fromDay, fromTime
		return database.StatsDaily{
			Snapshots: []database.SnapshotRow{{Day: "2026-12-06", DistinctPlayers: 18, PeakOnline: 15, Sessions: 18, Logins: 46}},
			Searches: []database.Search{
				{StartedAt: at("2026-12-07T01:00:00Z"), Outcome: database.SearchMatched, WaitMS: 6000},     // 8 PM ET Dec 6
				{StartedAt: at("2026-12-07T02:00:00Z"), Outcome: database.SearchCancelled, WaitMS: 80000},  // Dec 6
				{StartedAt: at("2026-12-07T03:00:00Z"), Outcome: database.SearchCancelled, WaitMS: 120000}, // Dec 6
				{StartedAt: at("2026-12-07T12:00:00Z"), Outcome: database.SearchTimeout, WaitMS: 900000},   // 7 AM ET Dec 7
			},
		}, nil
	}
	rec := httptest.NewRecorder()
	HandleFFCAdminStatsDaily(rec, httptest.NewRequest("GET", "/api/ffc/admin/stats_daily", nil))
	if rec.Code == 200 {
		t.Fatal("no secret accepted")
	}
	rec = httptest.NewRecorder()
	HandleFFCAdminStatsDaily(rec, adminGET("/api/ffc/admin/stats_daily?days=2", "s3cret"))
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// days=2: from server day Dec 6, whose 06:00 ET start is 11:00 UTC.
	if gotDay.Format("2006-01-02") != "2026-12-06" || !gotTime.Equal(time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)) {
		t.Fatal(gotDay, gotTime)
	}
	var out struct {
		Days      int              `json:"days"`
		Downloads []any            `json:"downloads"`
		Snapshots []map[string]any `json:"snapshots"`
		Searches  []searchDay      `json:"searches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Days != 2 || out.Downloads == nil || len(out.Snapshots) != 1 || len(out.Searches) != 2 {
		t.Fatal(rec.Body.String())
	}
	s := out.Searches[0]
	if s.Day != "2026-12-06" || s.Searches != 3 || s.Matched != 1 || s.Cancelled != 2 || s.MedianWaitS != 80 || s.MedianMatchWaitS != 6 {
		t.Fatalf("%+v", s)
	}
	if out.Searches[1].Day != "2026-12-07" || out.Searches[1].Timeout != 1 {
		t.Fatalf("%+v", out.Searches[1])
	}
	rec = httptest.NewRecorder()
	HandleFFCAdminStatsDaily(rec, adminGET("/api/ffc/admin/stats_daily?days=9999", "s3cret"))
	if !strings.Contains(rec.Body.String(), `"days":120`) {
		t.Fatal(rec.Body.String())
	}
}

func TestPrivacyCountryLine(t *testing.T) {
	defer func() { privacyCountryTotals = false }()
	if p := ffcPrivacyPage(365); strings.Contains(p, "country") || strings.Contains(p, "{{") {
		t.Fatal("country line without country totals")
	}
	privacyCountryTotals = true
	if p := ffcPrivacyPage(365); !strings.Contains(p, "logins came from each country") || strings.Contains(p, "{{") {
		t.Fatal("country line missing")
	}
}

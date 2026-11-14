package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wwfc/database"
	"wwfc/ffcstats"
)

func TestFFCAdminMatchesHandler(t *testing.T) {
	apiSecret = "s3cret"
	oldL, oldV, oldU := ffcAdminMatchesDB, ffcVoidMatchDB, ffcUnvoidMatchDB
	defer func() { ffcAdminMatchesDB, ffcVoidMatchDB, ffcUnvoidMatchDB = oldL, oldV, oldU }()
	var gotPid uint32
	var gotLimit int
	ffcAdminMatchesDB = func(pid uint32, limit int) ([]database.AdminMatch, error) {
		gotPid, gotLimit = pid, limit
		m := database.AdminMatch{Match: ffcstats.Match{ID: 7, PidA: 1, PidB: 2, WinnerPid: 2, Status: "forfeit"},
			Stored: "single", Reporter: 2, PairSeen: true, Source: "abandon"}
		return []database.AdminMatch{m}, nil
	}
	voided := map[int64]bool{}
	ffcVoidMatchDB = func(id int64, note string) (string, error) {
		if id == 99 {
			return "", database.ErrNoMatch
		}
		if voided[id] {
			return "", database.ErrMatchState
		}
		voided[id] = true
		return "single", nil
	}
	ffcUnvoidMatchDB = func(id int64) (string, error) {
		if !voided[id] {
			return "", database.ErrMatchState
		}
		delete(voided, id)
		return "single", nil
	}
	rec := httptest.NewRecorder()
	HandleFFCAdminMatches(rec, httptest.NewRequest("GET", "/api/ffc/admin/matches", nil))
	if rec.Code != 401 {
		t.Fatal("no secret:", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleFFCAdminMatches(rec, adminGET("/api/ffc/admin/matches?pid=2&limit=5", "s3cret"))
	var out struct {
		Matches []map[string]any `json:"matches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 || len(out.Matches) != 1 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	m := out.Matches[0]
	if gotPid != 2 || gotLimit != 5 || m["source"] != "abandon" || m["status"] != "forfeit" || m["stored_status"] != "single" ||
		m["reporter_pid"] != float64(2) {
		t.Fatal(gotPid, gotLimit, m)
	}
	rec = httptest.NewRecorder()
	HandleFFCAdminMatches(rec, adminGET("/api/ffc/admin/matches?pid=x", "s3cret"))
	if rec.Code != 400 {
		t.Fatal("bad pid", rec.Code)
	}
	ffcCache[[2]int64{1, 2}] = ffcCacheEntry{at: time.Now()}
	post := func(body string) int {
		rec := httptest.NewRecorder()
		HandleFFCAdminMatches(rec, httptest.NewRequest("POST", "/api/ffc/admin/matches", strings.NewReader(body)))
		return rec.Code
	}
	for _, c := range []struct {
		body string
		want int
	}{
		{`{"secret":"no","id":7,"action":"void"}`, 401},
		{`{"secret":"s3cret","id":0,"action":"void"}`, 400},
		{`{"secret":"s3cret","id":7,"action":"delete"}`, 400},
		{`{"secret":"s3cret","id":99,"action":"void"}`, 404},
		{`{"secret":"s3cret","id":7,"action":"unvoid"}`, 409},
		{`{"secret":"s3cret","id":7,"action":"void","note":"test"}`, 200},
	} {
		if got := post(c.body); got != c.want {
			t.Fatal(c.body, got, c.want)
		}
	}
	if len(ffcCache) != 0 {
		t.Fatal("cache not cleared")
	}
	if c := post(`{"secret":"s3cret","id":7,"action":"void"}`); c != 409 {
		t.Fatal("void twice", c)
	}
	if c := post(`{"secret":"s3cret","id":7,"action":"unvoid"}`); c != 200 {
		t.Fatal("unvoid", c)
	}
	if c := post(`{"secret":"s3cret","id":7,"action":"void","note":"` + strings.Repeat("x", 201) + `"}`); c != 400 {
		t.Fatal("long note", c)
	}
}

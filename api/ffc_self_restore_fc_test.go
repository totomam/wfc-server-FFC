package api

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"wwfc/database"
	"wwfc/ffclimit"
)

// restoreOverrides saves and restores every ffcRestore*/ffcSelfRestore* package var a test replaces.
func restoreOverrides(t *testing.T) {
	t.Helper()
	selfServiceRestore, now, undo, list := ffcSelfServiceRestore, ffcSelfRestoreNow, ffcRestoreUndo, ffcRestoreList
	t.Cleanup(func() {
		ffcSelfServiceRestore = selfServiceRestore
		ffcSelfRestoreNow = now
		ffcRestoreUndo = undo
		ffcRestoreList = list
	})
}

func postSelfRestore(body string) (int, string) {
	return postSelfRestoreFrom(body, "203.0.113.50:1234")
}

func postSelfRestoreFrom(body, addr string) (int, string) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/ffc/restore_fc", strings.NewReader(body))
	req.RemoteAddr = addr
	HandleFFCSelfRestoreFC(rec, req)
	return rec.Code, rec.Body.String()
}

func TestFFCSelfRestoreFC(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true) // this test isn't about the rate limit
	defer ffclimit.Disabled.Store(false)

	const newPID, oldPID = 1000000777, 123456789

	var nextResult database.SelfServiceRestoreResult
	var nextErr error
	var gotFriendCode string
	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		gotFriendCode = friendCode
		if name != "Nate" {
			return database.SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
		}
		return nextResult, nextErr
	}

	// Wrong name: no candidate profile at all.
	if c, b := postSelfRestore(`{"friend_code":"0000-0000-0001","ingame_name":"Someone Else"}`); c != 404 {
		t.Fatalf("wrong name: code=%d body=%s", c, b)
	}

	// Right name, wrong friend code - the DB layer is what decides this now, so the handler only has to pass the
	// reason through.
	nextResult = database.SelfServiceRestoreResult{NewProfileID: newPID, Reason: "invalid_friend_code"}
	if c, b := postSelfRestore(`{"friend_code":"0000-0000-0001","ingame_name":"Nate"}`); c != 400 || !strings.Contains(b, "invalid_friend_code") {
		t.Fatalf("bad code: code=%d body=%s", c, b)
	}

	// Success.
	nextResult = database.SelfServiceRestoreResult{Success: true, OldProfileID: oldPID, NewProfileID: newPID, GsbrCode: "VDEE"}
	if c, b := postSelfRestore(`{"friend_code":"2243-3829-9392","ingame_name":"Nate"}`); c != 200 || !strings.Contains(b, "123456789") {
		t.Fatalf("success case: code=%d body=%s", c, b)
	}
	if gotFriendCode != "2243-3829-9392" {
		t.Fatalf("expected the friend code to reach the DB layer unmodified, got %q", gotFriendCode)
	}

	// Already restored.
	nextResult = database.SelfServiceRestoreResult{NewProfileID: newPID, Reason: "already_restored"}
	if c, b := postSelfRestore(`{"friend_code":"2243-3829-9392","ingame_name":"Nate"}`); c != 409 || !strings.Contains(b, "already_restored") {
		t.Fatalf("already restored: code=%d body=%s", c, b)
	}
}

func TestFFCSelfRestoreFCDatabaseError(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{}, errors.New("database unavailable")
	}

	if c, b := postSelfRestore(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`); c != 500 || !strings.Contains(b, "database_error") {
		t.Fatalf("db error: code=%d body=%s", c, b)
	}
}

func TestFFCSelfRestoreFCAmbiguous(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{Reason: "ambiguous_profile"}, nil
	}

	if c, b := postSelfRestore(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`); c != 404 || !strings.Contains(b, "ambiguous_profile") {
		t.Fatalf("ambiguous: code=%d body=%s", c, b)
	}
}

func TestFFCSelfRestoreFCRateLimited(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(false)
	ffclimit.Reset()
	defer ffclimit.Reset()

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
	}

	body := `{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`
	var last int
	for i := 0; i < int(ffclimit.FFCRestoreFC.Burst)+1; i++ {
		last, _ = postSelfRestore(body)
	}
	if last != 429 {
		t.Fatalf("expected 429 once the per-IP burst is exhausted, got %d", last)
	}
}

// One IP spamming past its own per-IP limit must not drain the global bucket that every other IP shares -
// checking the global bucket first let it do exactly that, since Allow's left operand of || always ran
// regardless of the right side's state.
func TestFFCSelfRestoreFCPerIPCheckedBeforeGlobal(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(false)
	ffclimit.Reset()
	defer ffclimit.Reset()

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
	}

	body := `{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`

	// Exhaust the attacker's own per-IP limit, then keep hammering well past the global burst - under the old
	// "global checked first" ordering, every one of these extra requests would still have taken a global token.
	for i := 0; i < int(ffclimit.FFCRestoreFCGlobal.Burst)+10; i++ {
		postSelfRestoreFrom(body, "203.0.113.66:1")
	}

	// A different IP, which has never made a request before, must still get through the global bucket.
	if c, b := postSelfRestoreFrom(body, "198.51.100.9:1"); c == 429 {
		t.Fatalf("an unrelated IP was rate limited because another IP's excess requests drained the global bucket: %d %s", c, b)
	}
}

func TestFFCRestoreFCUndo(t *testing.T) {
	restoreOverrides(t)
	apiSecret = "s3cret"

	post := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		HandleFFCRestoreFCUndo(rec, httptest.NewRequest("POST", "/api/ffc/admin/restore_fc/undo", strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}

	if c, _ := post(`{"secret":"wrong","id":1}`); c != 401 {
		t.Fatalf("wrong secret: %d", c)
	}

	ffcRestoreUndo = func(id int64) (uint32, uint32, error) { return 0, 0, database.ErrRestoreRequestNotFound }
	if c, b := post(`{"secret":"s3cret","id":404}`); c != 404 || !strings.Contains(b, "restore_request_not_found") {
		t.Fatalf("not found: code=%d body=%s", c, b)
	}

	ffcRestoreUndo = func(id int64) (uint32, uint32, error) { return 123456789, 1000000777, nil }
	if c, b := post(`{"secret":"s3cret","id":1}`); c != 200 || !strings.Contains(b, "1000000777") {
		t.Fatalf("undo success: code=%d body=%s", c, b)
	}
}

func TestFFCRestoreFCRequestsList(t *testing.T) {
	restoreOverrides(t)
	apiSecret = "s3cret"

	rec := httptest.NewRecorder()
	HandleFFCRestoreFCRequests(rec, httptest.NewRequest("GET", "/api/ffc/admin/restore_fc/requests", nil))
	if rec.Code != 401 {
		t.Fatalf("no secret: %d", rec.Code)
	}

	ffcRestoreList = func(limit int) ([]database.RestoreRequest, error) {
		if limit != 50 {
			t.Fatalf("expected the default limit 50, got %d", limit)
		}
		return []database.RestoreRequest{
			{ID: 1, OldProfileID: 123456789, NewProfileID: 1000000777, Status: "success", CreatedAt: time.Unix(1700000000, 0)},
			{ID: 2, NewProfileID: 1000000778, Status: "rejected", Reason: "invalid_friend_code", CreatedAt: time.Unix(1700000001, 0)},
		}, nil
	}
	rec = httptest.NewRecorder()
	HandleFFCRestoreFCRequests(rec, adminGET("/api/ffc/admin/restore_fc/requests", "s3cret"))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "123456789") || !strings.Contains(body, "invalid_friend_code") {
		t.Fatalf("list: code=%d body=%s", rec.Code, body)
	}
	if strings.Contains(body, `"ip"`) {
		t.Fatalf("the list response must never include an ip field: %s", body)
	}

	ffcRestoreList = func(limit int) ([]database.RestoreRequest, error) {
		if limit != ffcRestoreRequestsListMax {
			t.Fatalf("expected the limit to be capped at %d, got %d", ffcRestoreRequestsListMax, limit)
		}
		return nil, nil
	}
	rec = httptest.NewRecorder()
	HandleFFCRestoreFCRequests(rec, adminGET("/api/ffc/admin/restore_fc/requests?limit=99999", "s3cret"))
	if rec.Code != 200 {
		t.Fatalf("capped limit: %d %s", rec.Code, rec.Body.String())
	}
}

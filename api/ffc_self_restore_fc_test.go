package api

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/logging"
)

// restoreOverrides saves and restores every ffcRestore*/ffcSelfRestore* package var a test replaces, and enables
// the feature (off by default, R6's kill switch) so these tests exercise its actual behavior rather than 404.
func restoreOverrides(t *testing.T) {
	t.Helper()
	selfServiceRestore, now, undo, list, enabled := ffcSelfServiceRestore, ffcSelfRestoreNow, ffcRestoreUndo, ffcRestoreList, selfRestoreEnabled
	countRejectionReasons := ffcCountRestoreRejectionReasons
	reviews, resolve, dismiss := ffcRestoreReviews, ffcRestoreResolve, ffcRestoreDismiss
	selfRestoreEnabled = true
	t.Cleanup(func() {
		ffcRestoreReviews, ffcRestoreResolve, ffcRestoreDismiss = reviews, resolve, dismiss
		ffcSelfServiceRestore = selfServiceRestore
		ffcSelfRestoreNow = now
		ffcRestoreUndo = undo
		ffcRestoreList = list
		ffcCountRestoreRejectionReasons = countRejectionReasons
		selfRestoreEnabled = enabled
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

	const newPID, oldPID = 1900000777, 123456789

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

	// Wrong name: no candidate profile at all -> not_found, never with a reference code (no row was written).
	if c, b := postSelfRestore(`{"friend_code":"0000-0000-0001","ingame_name":"Someone Else"}`); c != ffcRestoreGenericErrorStatus || b != restoreRejectBody(ffcRestoreCategoryNotFound, "") {
		t.Fatalf("wrong name: code=%d body=%s", c, b)
	}

	// Right name, wrong friend code - the DB layer decides this; the handler maps it to check_code with the row's
	// reference code.
	nextResult = database.SelfServiceRestoreResult{NewProfileID: newPID, Reason: "invalid_friend_code", RequestID: 41}
	if c, b := postSelfRestore(`{"friend_code":"0000-0000-0001","ingame_name":"Nate"}`); c != ffcRestoreGenericErrorStatus || b != restoreRejectBody(ffcRestoreCategoryCheckCode, "R-41") {
		t.Fatalf("bad code: code=%d body=%s", c, b)
	}

	// Success. Second review of 88fdb96: restored_profile_id/throwaway_profile_id must mean the same thing here
	// as everywhere else this feature responds - restored_profile_id is always the decoded, old/real ID.
	nextResult = database.SelfServiceRestoreResult{Success: true, OldProfileID: oldPID, NewProfileID: newPID, GsbrCode: "VDEE"}
	c, b := postSelfRestore(`{"friend_code":"2243-3829-9392","ingame_name":"Nate"}`)
	if c != 200 || !strings.Contains(b, "123456789") {
		t.Fatalf("success case: code=%d body=%s", c, b)
	}
	if !strings.Contains(b, `"restored_profile_id":123456789`) || !strings.Contains(b, `"throwaway_profile_id":1900000777`) {
		t.Fatalf("expected restored_profile_id=%d and throwaway_profile_id=%d, got %s", oldPID, newPID, b)
	}
	if gotFriendCode != "2243-3829-9392" {
		t.Fatalf("expected the friend code to reach the DB layer unmodified, got %q", gotFriendCode)
	}

	// Already restored -> needs_admin with its reference code.
	nextResult = database.SelfServiceRestoreResult{NewProfileID: newPID, Reason: "already_restored", RequestID: 42}
	if c, b := postSelfRestore(`{"friend_code":"2243-3829-9392","ingame_name":"Nate"}`); c != ffcRestoreGenericErrorStatus || b != restoreRejectBody(ffcRestoreCategoryNeedsAdmin, "R-42") {
		t.Fatalf("already restored: code=%d body=%s", c, b)
	}
}

// Batch 24 (owner): a save that already has its old friend code gets its own answer, already_restored_save, with the
// R-code of the attempt's row - and nothing else: no profile id, friend code or name.
func TestFFCSelfRestoreFCAlreadyRestoredSave(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{NewProfileID: 123456789, GsbrCode: "VDEE", Reason: database.ReasonAlreadyRestoredSave, RequestID: 77}, nil
	}
	c, b := postSelfRestore(`{"friend_code":"2243-3829-9392","ingame_name":"Nate"}`)
	want := `{"category":"already_restored_save","error":"restore_failed","ref":"R-77"}`
	if c != ffcRestoreGenericErrorStatus || b != want {
		t.Fatalf("already restored save: code=%d body=%s, want %s", c, b, want)
	}
	for _, bad := range []string{"123456789", "2243", "Nate", "VDEE"} {
		if strings.Contains(b, bad) {
			t.Fatalf("answer carries %q: %s", bad, b)
		}
	}
}

// restoreRejectBody is the exact body replyRestoreRejected produces for a category and reference code.
func restoreRejectBody(category, ref string) string {
	rec := httptest.NewRecorder()
	replyRestoreRejected(rec, category, ref)
	return rec.Body.String()
}

// The anti-enumeration property, as it stands since the three categories (ops 2026-12-05): the internal reason
// never reaches the client, only its category; every reason that isn't no_matching_profile or invalid_friend_code
// - including any reason added later - is needs_admin, and two such reasons with the same reference code are
// byte-identical, so the client can't tell e.g. "friend code in use" from "ambiguous". The rate limiter still
// answers with the bare generic rejection.
func TestFFCSelfRestoreFCRejectionCategories(t *testing.T) {
	restoreOverrides(t)

	cases := []struct {
		reason, category string
	}{
		{"no_matching_profile", ffcRestoreCategoryNotFound},
		{"invalid_friend_code", ffcRestoreCategoryCheckCode},
		{"ambiguous_profile", ffcRestoreCategoryNeedsAdmin},
		{"already_restored", ffcRestoreCategoryNeedsAdmin},
		{"friend_code_in_reserved_range", ffcRestoreCategoryNeedsAdmin},
		{"friend_code_in_use", ffcRestoreCategoryNeedsAdmin},
		{"friend_code_has_leftover_data", ffcRestoreCategoryNeedsAdmin},
		{"invalid_profile", ffcRestoreCategoryNeedsAdmin},
		{"restore_conflict", ffcRestoreCategoryNeedsAdmin},
		{"device_limit", ffcRestoreCategoryNeedsAdmin}, // batch 24 (a pending review in practice; see the review tests)
		// Batch 24: the one reason whose category is its own name, on purpose (owner: a specific answer).
		{"already_restored_save", ffcRestoreCategoryAlreadyRestored},
		{"some_reason_added_later", ffcRestoreCategoryNeedsAdmin},
		{"", ffcRestoreCategoryNeedsAdmin},
	}

	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			ffclimit.Disabled.Store(true)
			defer ffclimit.Disabled.Store(false)
			ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
				return database.SelfServiceRestoreResult{NewProfileID: 1900000777, Reason: tc.reason, RequestID: 7}, nil
			}
			c, b := postSelfRestore(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`)
			wantRef := "R-7"
			if tc.category == ffcRestoreCategoryNotFound {
				wantRef = "" // never a reference code for not_found, even if one were set
			}
			if c != ffcRestoreGenericErrorStatus || b != restoreRejectBody(tc.category, wantRef) {
				t.Fatalf("reason %q: code=%d body=%s", tc.reason, c, b)
			}
			if tc.reason != "" && tc.reason != tc.category && strings.Contains(b, tc.reason) {
				t.Fatalf("reason %q leaked to the client: %s", tc.reason, b)
			}
			if strings.Contains(b, "1900000777") {
				t.Fatalf("profile id leaked to the client: %s", b)
			}
			if !strings.Contains(b, `"error":"restore_failed"`) {
				t.Fatalf("generic error field missing: %s", b)
			}
		})
	}

	// No row written (RequestID 0): no reference code in any category.
	t.Run("no_row", func(t *testing.T) {
		ffclimit.Disabled.Store(true)
		defer ffclimit.Disabled.Store(false)
		ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
			return database.SelfServiceRestoreResult{Reason: "ambiguous_profile"}, nil
		}
		if c, b := postSelfRestore(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`); c != ffcRestoreGenericErrorStatus || strings.Contains(b, "ref") {
			t.Fatalf("unexpected ref without a row: code=%d body=%s", c, b)
		}
	})

	// Batch 137: the rate limiter's rejection says so (before, it looked like wrong details to the player). The attempt was
	// not looked at, so it says nothing about the details; no reference and no Retry-After header.
	t.Run("rate_limited", func(t *testing.T) {
		ffclimit.Disabled.Store(false)
		ffclimit.Reset()
		defer ffclimit.Reset()
		ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
			t.Fatal("should not reach the DB layer once rate limited")
			return database.SelfServiceRestoreResult{}, nil
		}
		body := `{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`
		for i := 0; i < int(ffclimit.FFCRestoreFC.Burst); i++ {
			ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
				return database.SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
			}
			postSelfRestore(body)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/ffc/restore_fc", strings.NewReader(body))
		req.RemoteAddr = "203.0.113.50:1234"
		ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
			t.Fatal("should not reach the DB layer once rate limited")
			return database.SelfServiceRestoreResult{}, nil
		}
		HandleFFCSelfRestoreFC(rec, req)
		if rec.Code != ffcRestoreGenericErrorStatus || strings.TrimSpace(rec.Body.String()) != `{"category":"rate_limited","error":"restore_failed"}` {
			t.Fatalf("rate limit answer: code=%d body=%s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Retry-After") != "" {
			t.Fatalf("Retry-After header: %q", rec.Header().Get("Retry-After"))
		}
	})
}

func TestFFCSelfRestoreFCDatabaseError(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{}, errors.New("database unavailable")
	}

	// A genuine server-side fault is not a "rejection reason" about the player's input, so it stays distinct.
	if c, b := postSelfRestore(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`); c != 500 || !strings.Contains(b, "database_error") {
		t.Fatalf("db error: code=%d body=%s", c, b)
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
	var lastBody string
	for i := 0; i < int(ffclimit.FFCRestoreFC.Burst)+1; i++ {
		last, lastBody = postSelfRestore(body)
	}
	// Batch 137: "rate_limited", which says nothing about the details typed in.
	if last != ffcRestoreGenericErrorStatus || strings.TrimSpace(lastBody) != `{"category":"rate_limited","error":"restore_failed"}` {
		t.Fatalf("expected rate_limited once the per-IP burst is exhausted, got %d %s", last, lastBody)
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

	var reachedDBLayer bool
	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		reachedDBLayer = true
		return database.SelfServiceRestoreResult{Reason: "no_matching_profile"}, nil
	}

	body := `{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`

	// Exhaust the attacker's own per-IP limit, then keep hammering well past the global burst - under the old
	// "global checked first" ordering, every one of these extra requests would still have taken a global token.
	for i := 0; i < int(ffclimit.FFCRestoreFCGlobal.Burst)+10; i++ {
		postSelfRestoreFrom(body, "203.0.113.66:1")
	}

	// A different IP, which has never made a request before, must still get through the global bucket and reach
	// the DB layer. The rejection response is now the same generic one either way (R5), so reachedDBLayer - not
	// the HTTP status - is what actually distinguishes "rate limited" from "got through".
	reachedDBLayer = false
	postSelfRestoreFrom(body, "198.51.100.9:1")
	if !reachedDBLayer {
		t.Fatal("an unrelated IP was rate limited because another IP's excess requests drained the global bucket")
	}
}

// Code audit of release 2dcfbc3, tier 3 item 8: every rejection, not just every success, must produce its own
// ffc_self_restore_rejected event carrying the real reason - server-side only, never sent to the client (see
// TestFFCSelfRestoreFCRejectionsAreIndistinguishable) - so an operator can count rejection reasons.
func TestFFCSelfRestoreFCRejectedEmitsEvent(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{NewProfileID: 1900000777, Reason: "invalid_friend_code"}, nil
	}

	// logging.Event dispatches callbacks via "go callback.Function(...)" (logging/event.go), so the callback
	// must hand its result back over a channel rather than a plain map the test reads right after the call.
	ch := make(chan map[string]any, 1)
	logging.RegisterEventCallback([]string{"ffc_self_restore_rejected"}, func(eventType string, eventData map[string]any) {
		select {
		case ch <- eventData:
		default:
		}
	})

	postSelfRestore(`{"friend_code":"0000-0000-0001","ingame_name":"Nate"}`)

	var ev map[string]any
	select {
	case ev = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("expected an ffc_self_restore_rejected event")
	}
	if ev["reason"] != "invalid_friend_code" {
		t.Fatalf("expected reason=invalid_friend_code, got %v", ev["reason"])
	}
	if ev["throwaway_profile_id"] != uint32(1900000777) {
		t.Fatalf("expected throwaway_profile_id=1900000777, got %v", ev["throwaway_profile_id"])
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

	ffcRestoreUndo = func(id int64, force bool) (uint32, uint32, error) { return 0, 0, database.ErrRestoreRequestNotFound }
	if c, b := post(`{"secret":"s3cret","id":404}`); c != 404 || !strings.Contains(b, "restore_request_not_found") {
		t.Fatalf("not found: code=%d body=%s", c, b)
	}

	ffcRestoreUndo = func(id int64, force bool) (uint32, uint32, error) { return 123456789, 1900000777, nil }
	if c, b := post(`{"secret":"s3cret","id":1}`); c != 200 || !strings.Contains(b, "1900000777") {
		t.Fatalf("undo success: code=%d body=%s", c, b)
	}
	// Second review of 88fdb96: this reply used to have old_profile_id/profile_id swapped relative to the
	// self-service success reply's own old_profile_id/profile_id. restored_profile_id/throwaway_profile_id must
	// now mean the same thing here as there: restored_profile_id is the ID UndoRestore's oldPID return holds.
	if c, b := post(`{"secret":"s3cret","id":1}`); c != 200 ||
		!strings.Contains(b, `"restored_profile_id":123456789`) || !strings.Contains(b, `"throwaway_profile_id":1900000777`) {
		t.Fatalf("expected restored_profile_id=123456789 and throwaway_profile_id=1900000777, got code=%d body=%s", c, b)
	}

	// Second review of 88fdb96: ErrRestoreHasActivity (database/restore_requests.go) must surface as its own
	// distinct, refused response - not the generic database_error, and not a silent 200 that moved the profile
	// back anyway.
	ffcRestoreUndo = func(id int64, force bool) (uint32, uint32, error) {
		if force {
			t.Fatal("force must not reach the DB layer unless the admin actually asked for it")
		}
		return 123456789, 1900000777, database.ErrRestoreHasActivity
	}
	if c, b := post(`{"secret":"s3cret","id":1}`); c != 409 || !strings.Contains(b, "restore_has_activity") {
		t.Fatalf("expected a refused 409 restore_has_activity, got code=%d body=%s", c, b)
	}

	// Second independent review: an explicit "force":true must reach UndoRestore's force parameter, and only
	// then does the same previously-refused undo succeed.
	var gotForce bool
	ffcRestoreUndo = func(id int64, force bool) (uint32, uint32, error) {
		gotForce = force
		if !force {
			return 123456789, 1900000777, database.ErrRestoreHasActivity
		}
		return 123456789, 1900000777, nil
	}
	if c, b := post(`{"secret":"s3cret","id":1,"force":true}`); c != 200 {
		t.Fatalf("forced undo: code=%d body=%s", c, b)
	}
	if !gotForce {
		t.Fatal("expected force:true in the request body to reach ffcRestoreUndo as force=true")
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
			{ID: 1, OldProfileID: 123456789, NewProfileID: 1900000777, Status: "success", CreatedAt: time.Unix(1700000000, 0),
				InGameName: "Nate", FriendCode: "2243-3829-9392", Undone: true, Forced: true},
			{ID: 2, NewProfileID: 1900000778, Status: "rejected", Reason: "invalid_friend_code", CreatedAt: time.Unix(1700000001, 0),
				InGameName: "Someone Else", FriendCode: "0000-0000-0001"},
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
	// Second review of 88fdb96: the admin list must show who an attempt was actually for, and its field names
	// must mean the same thing as the self-service/undo replies' own restored_profile_id/throwaway_profile_id -
	// not the old_profile_id/new_profile_id pair this endpoint used to use, which had restored_profile_id's old
	// meaning but the opposite key spelling.
	if !strings.Contains(body, `"restored_profile_id":123456789`) || !strings.Contains(body, `"throwaway_profile_id":1900000777`) {
		t.Fatalf("expected restored_profile_id/throwaway_profile_id keys, got %s", body)
	}
	if strings.Contains(body, `"old_profile_id"`) || strings.Contains(body, `"new_profile_id"`) {
		t.Fatalf("old_profile_id/new_profile_id must not appear in the renamed response: %s", body)
	}
	if !strings.Contains(body, `"ingame_name":"Nate"`) || !strings.Contains(body, `"friend_code":"2243-3829-9392"`) {
		t.Fatalf("expected ingame_name and friend_code in the list response: %s", body)
	}
	// Second independent review, forced-undo follow-up: the admin list must show which undos were forced.
	if !strings.Contains(body, `"forced":true`) || !strings.Contains(body, `"forced":false`) {
		t.Fatalf("expected both a forced:true and a forced:false row: %s", body)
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

// Code audit of release 2dcfbc3, tier 3 item 8: "I can't tell why a restore was rejected" - this is the admin
// endpoint that answers "how many of each reason", without paging through HandleFFCRestoreFCRequests by hand.
func TestFFCRestoreFCRejectionsStats(t *testing.T) {
	restoreOverrides(t)
	apiSecret = "s3cret"

	rec := httptest.NewRecorder()
	HandleFFCRestoreFCRejections(rec, httptest.NewRequest("GET", "/api/ffc/admin/restore_fc/rejections", nil))
	if rec.Code != 401 {
		t.Fatalf("no secret: %d", rec.Code)
	}

	var gotSince time.Time
	ffcCountRestoreRejectionReasons = func(since time.Time) (map[string]int64, error) {
		gotSince = since
		return map[string]int64{"invalid_friend_code": 3, "no_matching_profile": 12}, nil
	}

	before := time.Now()
	rec = httptest.NewRecorder()
	HandleFFCRestoreFCRejections(rec, adminGET("/api/ffc/admin/restore_fc/rejections", "s3cret"))
	after := time.Now()
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `"invalid_friend_code":3`) || !strings.Contains(body, `"no_matching_profile":12`) {
		t.Fatalf("default: code=%d body=%s", rec.Code, body)
	}
	if !strings.Contains(body, `"hours":24`) {
		t.Fatalf("expected the default 24h window, got %s", body)
	}
	// since must be ~24h before "now", somewhere between "now" sampled just before and just after the handler ran.
	if gotSince.Before(before.Add(-24*time.Hour)) || gotSince.After(after.Add(-24*time.Hour)) {
		t.Fatalf("expected since to be ~24h before now, got %v (window [%v, %v])", gotSince, before.Add(-24*time.Hour), after.Add(-24*time.Hour))
	}

	rec = httptest.NewRecorder()
	HandleFFCRestoreFCRejections(rec, adminGET("/api/ffc/admin/restore_fc/rejections?hours=999999", "s3cret"))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"hours":720`) {
		t.Fatalf("expected the window capped at %dh, got code=%d body=%s", ffcRestoreRejectionStatsMaxHours, rec.Code, rec.Body.String())
	}

	ffcCountRestoreRejectionReasons = func(since time.Time) (map[string]int64, error) {
		return nil, errors.New("database unavailable")
	}
	rec = httptest.NewRecorder()
	HandleFFCRestoreFCRejections(rec, adminGET("/api/ffc/admin/restore_fc/rejections", "s3cret"))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "database_error") {
		t.Fatalf("db error: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// Batch 37 (C2b): an ambiguous attempt with no candidate online answers category go_online (with the R-code); one with
// candidates online keeps needs_admin. The page has the go-online text.
func TestSelfRestoreGoOnlineCategory(t *testing.T) {
	if c := ffcRestoreResultCategory(database.SelfServiceRestoreResult{Reason: "ambiguous_profile", NoCandidateOnline: true, PendingReview: true}); c != "go_online" {
		t.Fatal(c)
	}
	if c := ffcRestoreResultCategory(database.SelfServiceRestoreResult{Reason: "ambiguous_profile", PendingReview: true}); c != "needs_admin" {
		t.Fatal(c)
	}
	if !strings.Contains(ffcRestoreFCHTML, "Go online with your new save (Nintendo WFC settings") || !strings.Contains(ffcRestoreFCHTML, `cat==="go_online"`) {
		t.Fatal("page lacks the go_online text")
	}
}

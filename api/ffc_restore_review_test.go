package api

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
)

// Batch 12 audit item A: an ambiguous attempt kept for mod review answers the player exactly like any other
// needs_admin reason with that reference code - byte for byte - and never names a candidate profile.
func TestFFCSelfRestorePendingReviewLooksLikeNeedsAdmin(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{Reason: "ambiguous_profile", RequestID: 12, Candidates: 2, PendingReview: true, NewReview: true}, nil
	}
	c, b := postSelfRestore(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`)
	if c != ffcRestoreGenericErrorStatus || b != restoreRejectBody(ffcRestoreCategoryNeedsAdmin, "R-12") {
		t.Fatalf("pending review: code=%d body=%s", c, b)
	}
	for _, leak := range []string{"ambiguous", "review", "candidate", "pending"} {
		if strings.Contains(b, leak) {
			t.Fatalf("%q leaked to the player: %s", leak, b)
		}
	}
}

// Batch 24: a valid attempt over the per-console speed limit is kept for mod review too, and answers the player the
// same way: needs_admin + R-code, byte for byte, nothing that says "limit" or "device".
func TestFFCSelfRestoreDeviceLimitLooksLikeNeedsAdmin(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{Reason: database.ReasonDeviceLimit, RequestID: 13, Candidates: 1, PendingReview: true, NewReview: true}, nil
	}
	c, b := postSelfRestore(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`)
	if c != ffcRestoreGenericErrorStatus || b != restoreRejectBody(ffcRestoreCategoryNeedsAdmin, "R-13") {
		t.Fatalf("device limit review: code=%d body=%s", c, b)
	}
	for _, leak := range []string{"device", "limit", "review", "candidate", "pending"} {
		if strings.Contains(b, leak) {
			t.Fatalf("%q leaked to the player: %s", leak, b)
		}
	}
}

func adminReq(method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == "GET" {
		req.Header.Set(SecretHeader, "s3cret")
	}
	switch path {
	case "/api/ffc/admin/restore_fc/reviews":
		HandleFFCRestoreFCReviews(rec, req)
	default:
		HandleFFCRestoreFCReview(rec, req)
	}
	return rec
}

func TestFFCRestoreFCReviewsList(t *testing.T) {
	restoreOverrides(t)
	secret := apiSecret
	apiSecret = "s3cret"
	t.Cleanup(func() { apiSecret = secret })

	created := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	var gotLimit int
	ffcRestoreReviews = func(limit int) ([]database.RestoreReview, error) {
		gotLimit = limit
		return []database.RestoreReview{{Ref: 12, InGameName: "Nate", FriendCode: "1234-5678-9012", CreatedAt: created,
			Candidates: []database.RestoreReviewCandidate{
				{RequestID: 12, ThrowawayProfileID: 1900000001, ProfileCreatedAt: &created},
				{RequestID: 13, ThrowawayProfileID: 1900000002},
			}}}, nil
	}

	rec := adminReq("GET", "/api/ffc/admin/restore_fc/reviews", "")
	if rec.Code != 200 || gotLimit != 50 {
		t.Fatalf("code=%d limit=%d body=%s", rec.Code, gotLimit, rec.Body.String())
	}
	var out struct {
		Reviews []struct {
			Ref        string `json:"ref"`
			ID         int64  `json:"id"`
			Candidates []struct {
				ThrowawayProfileID uint32     `json:"throwaway_profile_id"`
				ProfileCreatedAt   *time.Time `json:"profile_created_at"`
			} `json:"candidates"`
		} `json:"reviews"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reviews) != 1 || out.Reviews[0].Ref != "R-12" || out.Reviews[0].ID != 12 || len(out.Reviews[0].Candidates) != 2 ||
		out.Reviews[0].Candidates[1].ThrowawayProfileID != 1900000002 || out.Reviews[0].Candidates[1].ProfileCreatedAt != nil {
		t.Fatalf("unexpected list: %s", rec.Body.String())
	}

	// Admin only.
	rec = httptest.NewRecorder()
	HandleFFCRestoreFCReviews(rec, httptest.NewRequest("GET", "/api/ffc/admin/restore_fc/reviews", nil))
	if rec.Code != 401 {
		t.Fatalf("no secret: %d", rec.Code)
	}
}

func TestFFCRestoreFCReviewResolveAndDismiss(t *testing.T) {
	restoreOverrides(t)
	secret := apiSecret
	apiSecret = "s3cret"
	t.Cleanup(func() { apiSecret = secret })

	var gotRef int64
	var gotPID uint32
	var nextResult database.SelfServiceRestoreResult
	var nextErr error
	ffcRestoreResolve = func(ref int64, pid uint32) (database.SelfServiceRestoreResult, error) {
		gotRef, gotPID = ref, pid
		return nextResult, nextErr
	}
	dismissed := int64(0)
	ffcRestoreDismiss = func(ref int64) (int64, error) {
		dismissed = ref
		if ref == 99 {
			return 0, database.ErrRestoreReviewClosed
		}
		return 2, nil
	}

	// The ref as the player posts it, in either case, or as a number.
	nextResult = database.SelfServiceRestoreResult{Success: true, OldProfileID: 123456789, NewProfileID: 1900000002, GsbrCode: "VDEE", RequestID: 13}
	for _, ref := range []string{`"R-12"`, `" r-12 "`, `12`, `"12"`} {
		rec := adminReq("POST", "/api/ffc/admin/restore_fc/review", `{"secret":"s3cret","ref":`+ref+`,"profile_id":1900000002}`)
		if rec.Code != 200 || gotRef != 12 || gotPID != 1900000002 {
			t.Fatalf("ref %s: code=%d ref=%d pid=%d body=%s", ref, rec.Code, gotRef, gotPID, rec.Body.String())
		}
		b := rec.Body.String()
		if !strings.Contains(b, `"request_id":13`) || !strings.Contains(b, `"restored_profile_id":123456789`) ||
			!strings.Contains(b, `"friend_code":"`+common.CalcFriendCodeString(123456789, "VDEE")+`"`) {
			t.Fatalf("ref %s: body %s", ref, b)
		}
	}

	// Bad requests: no/invalid ref, both or neither of profile_id/dismiss, no secret.
	for _, body := range []string{
		`{"secret":"s3cret","profile_id":1}`,
		`{"secret":"s3cret","ref":"R-x","profile_id":1}`,
		`{"secret":"s3cret","ref":0,"profile_id":1}`,
		`{"secret":"s3cret","ref":"R-12"}`,
		`{"secret":"s3cret","ref":"R-12","profile_id":1,"dismiss":true}`,
	} {
		if rec := adminReq("POST", "/api/ffc/admin/restore_fc/review", body); rec.Code != 400 {
			t.Fatalf("%s: code=%d", body, rec.Code)
		}
	}
	if rec := adminReq("POST", "/api/ffc/admin/restore_fc/review", `{"ref":"R-12","dismiss":true}`); rec.Code != 401 || dismissed != 0 {
		t.Fatalf("no secret: code=%d dismissed=%d", rec.Code, dismissed)
	}

	// A routine refusal reaches the admin with its reason (409); the review stays pending.
	nextResult = database.SelfServiceRestoreResult{Reason: "candidate_has_played"}
	if rec := adminReq("POST", "/api/ffc/admin/restore_fc/review", `{"secret":"s3cret","ref":"R-12","profile_id":5}`); rec.Code != 409 ||
		!strings.Contains(rec.Body.String(), "candidate_has_played") {
		t.Fatalf("refusal: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Error mapping.
	for err, code := range map[error]int{
		database.ErrRestoreReviewNotFound:     404,
		database.ErrRestoreReviewClosed:       409,
		database.ErrRestoreReviewNotCandidate: 400,
		errors.New("boom"):                    500,
	} {
		nextErr = err
		if rec := adminReq("POST", "/api/ffc/admin/restore_fc/review", `{"secret":"s3cret","ref":"R-12","profile_id":5}`); rec.Code != code {
			t.Fatalf("%v: code=%d, want %d", err, rec.Code, code)
		}
	}

	// Dismiss.
	if rec := adminReq("POST", "/api/ffc/admin/restore_fc/review", `{"secret":"s3cret","ref":"R-7","dismiss":true}`); rec.Code != 200 || dismissed != 7 {
		t.Fatalf("dismiss: code=%d dismissed=%d", rec.Code, dismissed)
	}
	if rec := adminReq("POST", "/api/ffc/admin/restore_fc/review", `{"secret":"s3cret","ref":99,"dismiss":true}`); rec.Code != 409 {
		t.Fatalf("dismiss closed: code=%d", rec.Code)
	}
}

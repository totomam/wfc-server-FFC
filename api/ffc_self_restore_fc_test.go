package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
)

// restoreOverrides saves and restores every ffcRestore* package var a test replaces.
func restoreOverrides(t *testing.T) {
	t.Helper()
	findProfile, hasRestore, profileExists, recordAttempt, updatePID, now, undo :=
		ffcRestoreFindProfile, ffcRestoreHasSuccessfulRestore, ffcRestoreProfileExists,
		ffcRestoreRecordAttempt, ffcRestoreUpdatePID, ffcSelfRestoreNow, ffcRestoreUndo
	t.Cleanup(func() {
		ffcRestoreFindProfile = findProfile
		ffcRestoreHasSuccessfulRestore = hasRestore
		ffcRestoreProfileExists = profileExists
		ffcRestoreRecordAttempt = recordAttempt
		ffcRestoreUpdatePID = updatePID
		ffcSelfRestoreNow = now
		ffcRestoreUndo = undo
	})
}

func postSelfRestore(body string) (int, string) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/ffc/restore_fc", strings.NewReader(body))
	req.RemoteAddr = "203.0.113.50:1234"
	HandleFFCSelfRestoreFC(rec, req)
	return rec.Code, rec.Body.String()
}

func TestFFCSelfRestoreFC(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true) // this test isn't about the rate limit
	defer ffclimit.Disabled.Store(false)

	const newPID, oldPID = 1000000777, 123456789
	candidate := database.User{ProfileId: newPID, GsbrCode: "VDEE", LastInGameSn: "Nate"}

	ffcRestoreFindProfile = func(name string, since time.Time) (database.User, error) {
		if name != "Nate" {
			return database.User{}, database.ErrNoRestorableProfile
		}
		return candidate, nil
	}
	ffcRestoreHasSuccessfulRestore = func(pid uint32) (bool, error) { return false, nil }
	ffcRestoreProfileExists = func(pid uint32) (bool, error) { return false, nil }
	var recorded []string
	ffcRestoreRecordAttempt = func(oldPID, newPID uint32, status, reason, ip string) (int64, error) {
		recorded = append(recorded, status+":"+reason)
		return 1, nil
	}
	var updatedTo uint32
	ffcRestoreUpdatePID = func(u *database.User, pid uint32) error {
		updatedTo = pid
		u.ProfileId = pid
		return nil
	}

	fc := common.CalcFriendCodeString(oldPID, "VDEE")

	// Wrong name: no candidate profile at all.
	if c, b := postSelfRestore(`{"friend_code":"` + fc + `","ingame_name":"Someone Else"}`); c != 404 {
		t.Fatalf("wrong name: code=%d body=%s", c, b)
	}

	// Right name, wrong friend code.
	if c, b := postSelfRestore(`{"friend_code":"0000-0000-0001","ingame_name":"Nate"}`); c != 400 || !strings.Contains(b, "invalid_friend_code") {
		t.Fatalf("bad code: code=%d body=%s", c, b)
	}
	if len(recorded) != 1 || recorded[0] != "rejected:invalid_friend_code" {
		t.Fatalf("expected a recorded rejection, got %v", recorded)
	}

	// Success.
	if c, b := postSelfRestore(`{"friend_code":"` + fc + `","ingame_name":"Nate"}`); c != 200 {
		t.Fatalf("success case: code=%d body=%s", c, b)
	}
	if updatedTo != oldPID {
		t.Fatalf("expected UpdateProfileID(%d), got %d", oldPID, updatedTo)
	}
	if recorded[len(recorded)-1] != "success:" {
		t.Fatalf("expected a recorded success, got %v", recorded)
	}

	// Already restored.
	ffcRestoreHasSuccessfulRestore = func(pid uint32) (bool, error) { return true, nil }
	if c, b := postSelfRestore(`{"friend_code":"` + fc + `","ingame_name":"Nate"}`); c != 409 || !strings.Contains(b, "already_restored") {
		t.Fatalf("already restored: code=%d body=%s", c, b)
	}
}

func TestFFCSelfRestoreFCAmbiguous(t *testing.T) {
	restoreOverrides(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)

	ffcRestoreFindProfile = func(name string, since time.Time) (database.User, error) {
		return database.User{}, database.ErrAmbiguousRestorableProfile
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

	ffcRestoreFindProfile = func(name string, since time.Time) (database.User, error) {
		return database.User{}, database.ErrNoRestorableProfile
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

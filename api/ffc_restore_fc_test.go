package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"wwfc/common"
	"wwfc/database"
)

func TestFFCFriendCodePID(t *testing.T) {
	for _, pid := range []uint32{1, 123456789, 999999999} {
		fc := common.CalcFriendCodeString(pid, "VDEE")
		got, ok := ffcFriendCodePID(fc, "VDEE")
		if !ok || got != pid {
			t.Fatalf("%s -> %d %v, want %d", fc, got, ok, pid)
		}
		if got, ok := ffcFriendCodePID(fc[:4]+fc[5:9]+fc[10:], "VDEE"); !ok || got != pid {
			t.Fatal("no-dash form refused", fc)
		}
	}
	good := common.CalcFriendCodeString(123456789, "VDEE")
	bad := []byte(good)
	if bad[13] == '9' {
		bad[13] = '0'
	} else {
		bad[13]++
	}
	for _, c := range []string{string(bad), "1234-5678", "abcd-efgh-ijkl", "", "0000-0000-0000"} {
		if _, ok := ffcFriendCodePID(c, "VDEE"); ok {
			t.Error("accepted", c)
		}
	}
	if _, ok := ffcFriendCodePID(good, "ADAE"); ok {
		t.Error("accepted another game's checksum")
	}
}

// Second review of 88fdb96: the admin direct-restore endpoint's response must use the same
// restored_profile_id/throwaway_profile_id naming as the self-service and undo endpoints - not the
// old_profile_id/profile_id pair that, before this fix, meant the same thing here but a confusingly different
// thing on the undo reply.
func TestFFCRestoreFCFieldNaming(t *testing.T) {
	getProfile, updatePID, secret := ffcRestoreGetProfile, ffcRestoreUpdatePID, apiSecret
	t.Cleanup(func() {
		ffcRestoreGetProfile = getProfile
		ffcRestoreUpdatePID = updatePID
		apiSecret = secret
	})
	apiSecret = "s3cret"

	const throwawayPID, restoredPID = 1000000777, 123456789
	ffcRestoreGetProfile = func(pid uint32) (database.User, bool) {
		return database.User{ProfileId: throwawayPID, GsbrCode: "VDEE"}, true
	}
	ffcRestoreUpdatePID = func(u *database.User, pid uint32) error { return nil }

	fc := common.CalcFriendCodeString(restoredPID, "VDEE")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/ffc/admin/restore_fc", strings.NewReader(
		`{"secret":"s3cret","profile_id":`+"1000000777"+`,"friend_code":"`+fc+`"}`))
	HandleFFCRestoreFC(rec, req)

	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, body)
	}
	if !strings.Contains(body, `"throwaway_profile_id":1000000777`) || !strings.Contains(body, `"restored_profile_id":123456789`) {
		t.Fatalf("expected throwaway_profile_id/restored_profile_id keys, got %s", body)
	}
	if strings.Contains(body, `"old_profile_id"`) || strings.Contains(body, `"profile_id":`) {
		t.Fatalf("old field names must not appear in the renamed response: %s", body)
	}
}

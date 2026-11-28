package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"wwfc/common"
	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// FFC restore an old friend code (ffc-decomp s144-online, human 2026-11-28: keep old friend lists), admin only:
//   POST /api/ffc/admin/restore_fc {"secret","profile_id":N,"friend_code":"1234-5678-9012"}
// A save that was online on another server (Nintendo WFC, Wiimmfi, ...) stores its old profile ID and refuses any other one
// (DWC error 60000: DWCi_GPConnectCallback compares the lc profileid with the save's). The DS never sends that ID, but the
// player can read their friend code in the game, and a friend code is the profile ID + a checksum. profile_id = the profile
// this server made for that save on its failed login (log: "Created new GPCM user: <userid> <gsbrcd> <pid>"). The code's
// checksum must be valid for the profile's game (gsbrcd[:4]); UpdateProfileID refuses IDs >= 1000000000 (this server's own
// range) and IDs another profile already uses. The player then just connects again: same friend code, same friend list.

type ffcRestoreFCRequest struct {
	AuthInfo
	ProfileID  uint32 `json:"profile_id"`
	FriendCode string `json:"friend_code"`
}

var (
	ffcRestoreGetProfile = func(pid uint32) (database.User, bool) { return db.GetProfile(pid) }
	ffcRestoreUpdatePID  = func(u *database.User, pid uint32) error { return db.UpdateProfileID(u, pid) }
)

// ffcFriendCodePID: the profile ID inside a 12-digit friend code, if its checksum is right for gameId.
func ffcFriendCodePID(code, gameId string) (uint32, bool) {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		if r == '-' || r == ' ' {
			return -1
		}
		return 'x'
	}, code)
	if len(digits) != 12 || strings.Contains(digits, "x") || len(gameId) != 4 {
		return 0, false
	}
	fc, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return 0, false
	}
	pid := uint32(fc & 0xffffffff)
	if pid == 0 {
		return 0, false
	}
	want := common.CalcFriendCodeString(pid, gameId)
	if strings.ReplaceAll(want, "-", "") != digits {
		return 0, false
	}
	return pid, true
}

func HandleFFCRestoreFC(w http.ResponseWriter, r *http.Request) {
	var req ffcRestoreFCRequest
	if err := parsePost(r, w, &req, RoleAdmin); err != nil {
		return
	}
	user, ok := ffcRestoreGetProfile(req.ProfileID)
	if !ok || len(user.GsbrCode) < 4 {
		replyError(w, http.StatusNotFound, APIErrorInvalidProfileID)
		return
	}
	pid, ok := ffcFriendCodePID(req.FriendCode, user.GsbrCode[:4])
	if !ok {
		replyError(w, http.StatusBadRequest, "invalid_friend_code")
		return
	}
	old := user.ProfileId
	if err := ffcRestoreUpdatePID(&user, pid); err != nil {
		switch {
		case errors.Is(err, database.ErrReservedProfileIDRange):
			replyError(w, http.StatusBadRequest, "friend_code_in_reserved_range")
		case errors.Is(err, database.ErrProfileIDInUse):
			replyError(w, http.StatusConflict, "friend_code_in_use")
		default:
			replyError(w, http.StatusInternalServerError, "database_error")
		}
		return
	}
	logging.Notice("API", "Restored friend code: profile", aurora.Cyan(old), "->", aurora.Cyan(pid), "gsbrcd", aurora.Cyan(user.GsbrCode))
	replyOK(w, map[string]any{"old_profile_id": old, "profile_id": pid,
		"friend_code": common.CalcFriendCodeString(pid, user.GsbrCode[:4])})
}

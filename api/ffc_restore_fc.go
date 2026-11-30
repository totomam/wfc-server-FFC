package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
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

// Self-service version (audit 2026-11-30): a player whose save was online on another server, and whose first
// login here therefore got a fresh throwaway profile, can restore their own old friend code without an admin -
// as long as the profile that first login made is unambiguously theirs: newly created, unused for a battle, and
// named what they say it's named. Inputs are deliberately just the two things a player actually has: their old
// friend code and their current in-game name.
//   POST /api/ffc/restore_fc {"friend_code":"1234-5678-9012","ingame_name":"..."}

const ffcSelfRestoreWindow = 24 * time.Hour

var (
	ffcRestoreFindProfile = func(name string, since time.Time) (database.User, error) {
		return db.FindRestorableProfile(name, since)
	}
	ffcRestoreHasSuccessfulRestore = func(pid uint32) (bool, error) { return db.HasSuccessfulRestore(pid) }
	ffcRestoreProfileExists        = func(pid uint32) (bool, error) { return db.ProfileExists(pid) }
	ffcRestoreRecordAttempt        = func(oldPID, newPID uint32, status, reason, ip string) (int64, error) {
		return db.RecordRestoreAttempt(oldPID, newPID, status, reason, ip)
	}
	ffcSelfRestoreNow = time.Now
)

type ffcSelfRestoreRequest struct {
	FriendCode string `json:"friend_code"`
	InGameName string `json:"ingame_name"`
}

func HandleFFCSelfRestoreFC(w http.ResponseWriter, r *http.Request) {
	var req ffcSelfRestoreRequest
	if err := parsePost(r, w, &req, RoleNone); err != nil {
		return
	}

	ip := clientIP(r)

	// Global limit first: a botnet of distinct IPs can't bypass it just by spreading out.
	if !ffclimit.Allow(ffclimit.FFCRestoreFCGlobal, "global") || !ffclimit.Allow(ffclimit.FFCRestoreFC, ip) {
		logging.Warn("API", "Self-service restore rate limited")
		w.Header().Set("Retry-After", "60")
		replyError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}

	name := strings.TrimSpace(req.InGameName)
	if name == "" {
		replyError(w, http.StatusBadRequest, "invalid_ingame_name")
		return
	}

	candidate, err := ffcRestoreFindProfile(name, ffcSelfRestoreNow().Add(-ffcSelfRestoreWindow))
	if err != nil {
		reason := "no_matching_profile"
		if errors.Is(err, database.ErrAmbiguousRestorableProfile) {
			reason = "ambiguous_profile"
		}
		logging.Notice("API", "Self-service restore rejected, reason:", aurora.Cyan(reason))
		replyError(w, http.StatusNotFound, APIErrorString(reason))
		return
	}

	newPID := candidate.ProfileId

	reject := func(status int, reason string) {
		if _, dbErr := ffcRestoreRecordAttempt(0, newPID, "rejected", reason, ip); dbErr != nil {
			logging.Error("API", "Failed to record restore attempt:", dbErr)
		}
		logging.Notice("API", "Self-service restore rejected for profile", aurora.Cyan(newPID), "reason:", aurora.Cyan(reason))
		replyError(w, status, APIErrorString(reason))
	}

	if len(candidate.GsbrCode) < 4 {
		reject(http.StatusInternalServerError, "invalid_profile")
		return
	}

	switch already, err := ffcRestoreHasSuccessfulRestore(newPID); {
	case err != nil:
		reject(http.StatusInternalServerError, "database_error")
		return
	case already:
		reject(http.StatusConflict, "already_restored")
		return
	}

	pid, ok := ffcFriendCodePID(req.FriendCode, candidate.GsbrCode[:4])
	if !ok {
		reject(http.StatusBadRequest, "invalid_friend_code")
		return
	}

	if pid >= 1000000000 {
		reject(http.StatusBadRequest, "friend_code_in_reserved_range")
		return
	}

	switch inUse, err := ffcRestoreProfileExists(pid); {
	case err != nil:
		reject(http.StatusInternalServerError, "database_error")
		return
	case inUse:
		reject(http.StatusConflict, "friend_code_in_use")
		return
	}

	if err := ffcRestoreUpdatePID(&candidate, pid); err != nil {
		switch {
		case errors.Is(err, database.ErrReservedProfileIDRange):
			reject(http.StatusBadRequest, "friend_code_in_reserved_range")
		case errors.Is(err, database.ErrProfileIDInUse):
			reject(http.StatusConflict, "friend_code_in_use")
		default:
			reject(http.StatusInternalServerError, "database_error")
		}
		return
	}

	if _, err := ffcRestoreRecordAttempt(pid, newPID, "success", "", ip); err != nil {
		logging.Error("API", "Failed to record successful restore attempt:", err)
	}

	logging.Notice("API", "Self-service restored friend code: profile", aurora.Cyan(newPID), "->", aurora.Cyan(pid),
		"gsbrcd", aurora.Cyan(candidate.GsbrCode))
	logging.Event("ffc_self_restore", map[string]any{"old_profile_id": newPID, "profile_id": pid})

	replyOK(w, map[string]any{"old_profile_id": newPID, "profile_id": pid,
		"friend_code": common.CalcFriendCodeString(pid, candidate.GsbrCode[:4])})
}

// Admin undo for a self-service restore that turned out to be wrong.
//   POST /api/ffc/admin/restore_fc/undo {"secret","id":N}

type ffcRestoreUndoRequest struct {
	AuthInfo
	ID int64 `json:"id"`
}

var ffcRestoreUndo = func(id int64) (oldPID, newPID uint32, err error) { return db.UndoRestore(id) }

func HandleFFCRestoreFCUndo(w http.ResponseWriter, r *http.Request) {
	var req ffcRestoreUndoRequest
	if err := parsePost(r, w, &req, RoleAdmin); err != nil {
		return
	}

	oldPID, newPID, err := ffcRestoreUndo(req.ID)
	if err != nil {
		switch {
		case errors.Is(err, database.ErrRestoreRequestNotFound):
			replyError(w, http.StatusNotFound, "restore_request_not_found")
		case errors.Is(err, database.ErrRestoreAlreadyUndone):
			replyError(w, http.StatusConflict, "already_undone")
		case errors.Is(err, database.ErrProfileIDInUse):
			replyError(w, http.StatusConflict, "friend_code_in_use")
		default:
			replyError(w, http.StatusInternalServerError, "database_error")
		}
		return
	}

	logging.Notice("API", "Undid self-service restore: profile", aurora.Cyan(oldPID), "->", aurora.Cyan(newPID))
	logging.Event("ffc_self_restore_undo", map[string]any{"old_profile_id": oldPID, "profile_id": newPID})
	replyOK(w, map[string]any{"old_profile_id": oldPID, "profile_id": newPID})
}

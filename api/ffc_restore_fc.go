package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wwfc/common"
	"wwfc/database"
	"wwfc/ffccollect"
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

// ffcFriendCodePID: the profile ID inside a 12-digit friend code, if its checksum is right for gameId. The real
// logic now lives in common.FriendCodePID so database/restore_requests.go can decode it inside a transaction too.
func ffcFriendCodePID(code, gameId string) (uint32, bool) {
	return common.FriendCodePID(code, gameId)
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
	// Second review of 88fdb96: old_profile_id/profile_id meant opposite things in different responses on this
	// endpoint's own family (the undo reply had them swapped relative to this one, and the admin list used
	// old_profile_id/new_profile_id with yet another meaning). restored_profile_id/throwaway_profile_id are now
	// used the same way - restored = the decoded ID the save actually used to have, throwaway = the ID this
	// server auto-assigned on the failed login that created the fresh profile - in every response below.
	replyOK(w, map[string]any{"throwaway_profile_id": old, "restored_profile_id": pid,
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
	// ffcSelfServiceRestore runs the whole thing atomically (database/restore_requests.go): finding the one
	// eligible profile, the one-restore check, the friend-code checksum, and the update, all in one transaction
	// with the candidate row locked from the moment it's found. See that file for why this used to be several
	// separate, non-atomic calls.
	ffcSelfServiceRestore = func(name string, since time.Time, friendCode, ip string) (database.SelfServiceRestoreResult, error) {
		return db.SelfServiceRestore(name, since, friendCode, ip)
	}
	ffcSelfRestoreNow = time.Now
)

type ffcSelfRestoreRequest struct {
	FriendCode string `json:"friend_code"`
	InGameName string `json:"ingame_name"`
}

// Rejections reach the client as one of three categories, never as the internal reason (ops 2026-12-05, owner
// approved; before this every rejection was the same bare "restore_failed", which left a player whose case needs an
// admin - e.g. two fresh profiles under one name, "ambiguous_profile" - retrying for hours with no way to know):
//
//	not_found   - no_matching_profile: no fresh, unused profile under that in-game name. Tells the player to
//	              connect from the game first and come back within 24 hours. No reference code: this path writes
//	              no ffc_restore_requests row.
//	check_code  - invalid_friend_code: the friend code's checksum doesn't match. Tells them to check the digits.
//	needs_admin - every other reason (ambiguous, reserved range, in use, leftover data, invalid profile, conflict,
//	              and any reason added later: ffcRestoreCategory defaults here). Tells them to message an admin.
//
// check_code and needs_admin carry a reference code, "R-<ffc_restore_requests id>", so an admin can look the
// attempt (and its real reason) up in the admin list with no back-and-forth.
//
// Why this still keeps R5's anti-enumeration property: the internal reasons that would tell a prober the most
// (friend_code_in_use, friend_code_has_leftover_data, reserved range, ambiguous) all collapse into needs_admin,
// which says nothing about which one it was. Only not_found vs. the rest reveals anything - whether a fresh,
// unused profile exists under that name, i.e. one created in the last 24 hours - and check_code additionally
// implies one did. That is far less than the reason vocabulary, and only about profiles a day old at most.
// Rate limiting still returns the bare generic rejection with no category, and a database error is still a 500
// with no detail; the reason itself stays server-side (log line, ffc_self_restore_rejected event, and the
// ffc_restore_requests row) exactly as before.
const (
	ffcRestoreGenericErrorStatus = http.StatusBadRequest
	ffcRestoreGenericError       = APIErrorString("restore_failed")

	ffcRestoreCategoryNotFound   = "not_found"
	ffcRestoreCategoryCheckCode  = "check_code"
	ffcRestoreCategoryNeedsAdmin = "needs_admin"
)

// ffcRestoreCategory maps an internal rejection reason to the player-facing category. Anything not listed -
// including reasons added in the future - is needs_admin, so a new reason can never leak detail to the client.
func ffcRestoreCategory(reason string) string {
	switch reason {
	case "no_matching_profile":
		return ffcRestoreCategoryNotFound
	case "invalid_friend_code":
		return ffcRestoreCategoryCheckCode
	default:
		return ffcRestoreCategoryNeedsAdmin
	}
}

// ffcRestoreRef formats a reference code for a request row id ("" when there is no row).
func ffcRestoreRef(id int64) string {
	if id <= 0 {
		return ""
	}
	return "R-" + strconv.FormatInt(id, 10)
}

// replyRestoreRejected writes a categorised rejection: 400 {"error":"restore_failed","category":...[,"ref":...]}.
// "error" stays the same generic value as before so older clients still see a plain failure.
func replyRestoreRejected(w http.ResponseWriter, category, ref string) {
	body := map[string]string{"error": string(ffcRestoreGenericError), "category": category}
	if ref != "" && category != ffcRestoreCategoryNotFound {
		body["ref"] = ref
	}
	jsonData, err := json.Marshal(body)
	if err != nil {
		replyError(w, ffcRestoreGenericErrorStatus, ffcRestoreGenericError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(jsonData)))
	w.WriteHeader(ffcRestoreGenericErrorStatus)
	_, _ = w.Write(jsonData)
}

func HandleFFCSelfRestoreFC(w http.ResponseWriter, r *http.Request) {
	if !selfRestoreEnabled {
		http.NotFound(w, r)
		return
	}

	var req ffcSelfRestoreRequest
	if err := parsePost(r, w, &req, RoleNone); err != nil {
		return
	}

	ip := clientIP(r)
	// Keyed by /64 for IPv6: a single residential customer is commonly delegated a whole /64 and can rotate the
	// host part of it at will, which would otherwise bypass a per-exact-address limit for free.
	ipKey := ffclimit.IPv6KeyBy64(ip)

	// Per-IP limits first, then the global one: checking the shared global bucket first let a single abusive IP
	// drain tokens meant for everyone else on every request, even ones that would have been refused by its own
	// per-IP limit anyway (Allow's left operand of || always ran, regardless of the right side's state).
	if !ffclimit.Allow(ffclimit.FFCRestoreFC, ipKey) || !ffclimit.Allow(ffclimit.FFCRestoreFCDaily, ipKey) || !ffclimit.Allow(ffclimit.FFCRestoreFCGlobal, "global") {
		logging.Warn("API", "Self-service restore rate limited")
		ffccollect.RestoreRateLimited()
		replyError(w, ffcRestoreGenericErrorStatus, ffcRestoreGenericError)
		return
	}

	name := strings.TrimSpace(req.InGameName)
	if name == "" {
		replyError(w, http.StatusBadRequest, "invalid_ingame_name")
		return
	}

	result, err := ffcSelfServiceRestore(name, ffcSelfRestoreNow().Add(-ffcSelfRestoreWindow), req.FriendCode, ip)
	if err != nil {
		logging.Error("API", "Self-service restore failed:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}

	if !result.Success {
		if result.NewProfileID != 0 {
			logging.Notice("API", "Self-service restore rejected for profile", aurora.Cyan(result.NewProfileID), "reason:", aurora.Cyan(result.Reason))
		} else {
			logging.Notice("API", "Self-service restore rejected, reason:", aurora.Cyan(result.Reason))
		}
		// Code audit of release 2dcfbc3, tier 3 item 8: every rejection, not just every success, as its own
		// event - the reason was already in the log line above and in ffc_restore_requests (the admin list),
		// but neither is countable/filterable without reading raw log files or paging through every row by
		// hand. This makes "how many of each rejection reason today" a query against the events table.
		logging.Event("ffc_self_restore_rejected", map[string]any{"throwaway_profile_id": result.NewProfileID, "reason": result.Reason})
		ffccollect.RestoreRejected(ffcRestoreCategory(result.Reason), result.Reason == "ambiguous_profile", result.Candidates)
		replyRestoreRejected(w, ffcRestoreCategory(result.Reason), ffcRestoreRef(result.RequestID))
		return
	}
	ffccollect.RestoreSucceeded()

	logging.Notice("API", "Self-service restored friend code: profile", aurora.Cyan(result.NewProfileID), "->", aurora.Cyan(result.OldProfileID),
		"gsbrcd", aurora.Cyan(result.GsbrCode))
	logging.Event("ffc_self_restore", map[string]any{"throwaway_profile_id": result.NewProfileID, "restored_profile_id": result.OldProfileID})

	replyOK(w, map[string]any{"throwaway_profile_id": result.NewProfileID, "restored_profile_id": result.OldProfileID,
		"friend_code": common.CalcFriendCodeString(result.OldProfileID, result.GsbrCode[:4])})
}

// Admin undo for a self-service restore that turned out to be wrong. Force (second independent review): bypasses
// the ErrRestoreHasActivity refusal below, for an admin who has seen that error and decided to move the profile
// back anyway, knowing the match/sake rows it found stay with old_profile_id's next owner rather than following
// the player to new_profile_id.
//   POST /api/ffc/admin/restore_fc/undo {"secret","id":N,"force":true}

type ffcRestoreUndoRequest struct {
	AuthInfo
	ID    int64 `json:"id"`
	Force bool  `json:"force"`
}

var ffcRestoreUndo = func(id int64, force bool) (oldPID, newPID uint32, err error) { return db.UndoRestore(id, force) }

func HandleFFCRestoreFCUndo(w http.ResponseWriter, r *http.Request) {
	var req ffcRestoreUndoRequest
	if err := parsePost(r, w, &req, RoleAdmin); err != nil {
		return
	}

	oldPID, newPID, err := ffcRestoreUndo(req.ID, req.Force)
	if err != nil {
		switch {
		case errors.Is(err, database.ErrRestoreRequestNotFound):
			replyError(w, http.StatusNotFound, "restore_request_not_found")
		case errors.Is(err, database.ErrRestoreAlreadyUndone):
			replyError(w, http.StatusConflict, "already_undone")
		case errors.Is(err, database.ErrProfileIDInUse):
			replyError(w, http.StatusConflict, "friend_code_in_use")
		case errors.Is(err, database.ErrRestoreHasActivity):
			replyError(w, http.StatusConflict, "restore_has_activity")
		default:
			replyError(w, http.StatusInternalServerError, "database_error")
		}
		return
	}

	if req.Force {
		logging.Warn("API", "Undid self-service restore WITH FORCE (activity check bypassed): profile", aurora.Cyan(oldPID), "->", aurora.Cyan(newPID))
	} else {
		logging.Notice("API", "Undid self-service restore: profile", aurora.Cyan(oldPID), "->", aurora.Cyan(newPID))
	}
	logging.Event("ffc_self_restore_undo", map[string]any{"restored_profile_id": oldPID, "throwaway_profile_id": newPID, "forced": req.Force})
	replyOK(w, map[string]any{"restored_profile_id": oldPID, "throwaway_profile_id": newPID})
}

// Admin list of recent restore requests, so an admin can see what to undo. No IP is returned - see the "don't
// log player IPs" note on the ffc_restore_requests table itself (database/restore_requests.go).
//   GET /api/ffc/admin/restore_fc/requests[?limit=N]  (secret via the X-API-Secret header)

const ffcRestoreRequestsListMax = 200

var ffcRestoreList = func(limit int) ([]database.RestoreRequest, error) { return db.ListRestoreRequests(limit) }

func HandleFFCRestoreFCRequests(w http.ResponseWriter, r *http.Request) {
	query, err := parseGet(r, w, RoleAdmin)
	if err != nil {
		return
	}

	limit := 50
	if v := query.Get("limit"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
			limit = n
		}
	}
	if limit > ffcRestoreRequestsListMax {
		limit = ffcRestoreRequestsListMax
	}

	requests, err := ffcRestoreList(limit)
	if err != nil {
		logging.Error("API", "Failed to list restore requests:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}

	type restoreRequestView struct {
		ID           int64     `json:"id"`
		OldProfileID uint32    `json:"restored_profile_id"`
		NewProfileID uint32    `json:"throwaway_profile_id"`
		Status       string    `json:"status"`
		Reason       string    `json:"reason"`
		CreatedAt    time.Time `json:"created_at"`
		Undone       bool      `json:"undone"`
		InGameName   string    `json:"ingame_name"`
		FriendCode   string    `json:"friend_code"`
		// Forced (second independent review): true when this row's undo bypassed the ErrRestoreHasActivity
		// refusal. See the "forced" column comment on ffcRestoreRequestsTable for what that leaves behind.
		Forced bool `json:"forced"`
	}

	out := make([]restoreRequestView, 0, len(requests))
	for _, req := range requests {
		out = append(out, restoreRequestView{
			ID: req.ID, OldProfileID: req.OldProfileID, NewProfileID: req.NewProfileID,
			Status: req.Status, Reason: req.Reason, CreatedAt: req.CreatedAt, Undone: req.Undone,
			InGameName: req.InGameName, FriendCode: req.FriendCode, Forced: req.Forced,
		})
	}

	replyOK(w, map[string]any{"requests": out})
}

// Admin count of self-service restore rejections by reason, since the audit's "I can't tell why a restore was
// rejected" complaint: every rejection is already a row in ffc_restore_requests (via SelfServiceRestore) with its
// reason, but there was no way to see totals without paging through HandleFFCRestoreFCRequests by hand.
//   GET /api/ffc/admin/restore_fc/rejections[?hours=N]  (secret via the X-API-Secret header; default 24h, max 30d)

const ffcRestoreRejectionStatsMaxHours = 30 * 24

var ffcCountRestoreRejectionReasons = func(since time.Time) (map[string]int64, error) { return db.CountRestoreRejectionReasons(since) }

func HandleFFCRestoreFCRejections(w http.ResponseWriter, r *http.Request) {
	query, err := parseGet(r, w, RoleAdmin)
	if err != nil {
		return
	}

	hours := 24
	if v := query.Get("hours"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
			hours = n
		}
	}
	if hours > ffcRestoreRejectionStatsMaxHours {
		hours = ffcRestoreRejectionStatsMaxHours
	}

	since := ffcSelfRestoreNow().Add(-time.Duration(hours) * time.Hour)
	counts, err := ffcCountRestoreRejectionReasons(since)
	if err != nil {
		logging.Error("API", "Failed to count restore rejection reasons:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}

	replyOK(w, map[string]any{"since": since, "hours": hours, "reasons": counts})
}

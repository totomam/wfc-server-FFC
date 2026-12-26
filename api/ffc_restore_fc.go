package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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
// this server made for that save on its failed login (log: "Created new GPCM user: <userid> <game code>-<fingerprint> <pid>"). The code's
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
	logging.Notice("API", "Restored friend code: profile", aurora.Cyan(old), "->", aurora.Cyan(pid), "gsbrcd", aurora.Cyan(common.LogSaveCode(user.GsbrCode)))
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
//	already_restored_save - batch 24 (owner): already_restored_save, the fresh profile that matched the typed name is
//	              a save that already had its old friend code restored. Tells them so, and to ask in the Discord
//	              with the R-code if the game still shows error 60000.
//
// check_code, needs_admin and already_restored_save carry a reference code, "R-<ffc_restore_requests id>", so an admin can look the
// attempt (and its real reason) up in the admin list with no back-and-forth.
//
// Why this still keeps R5's anti-enumeration property: the internal reasons that would tell a prober the most
// (friend_code_in_use, friend_code_has_leftover_data, reserved range, ambiguous) all collapse into needs_admin,
// which says nothing about which one it was. Only not_found vs. the rest reveals anything - whether a fresh,
// unused profile exists under that name, i.e. one created in the last 24 hours - and check_code additionally
// implies one did. That is far less than the reason vocabulary, and only about profiles a day old at most.
// Rate limiting has a category of its own (rate_limited, batch 137) and no reference, and a database error is still a 500
// with no detail; the reason itself stays server-side (log line, ffc_self_restore_rejected event, and the
// ffc_restore_requests row) exactly as before.
//
// Batch 12 (audit item A): an ambiguous attempt is no longer a dead end - it is kept as a pending mod review
// (database/restore_reviews.go) and its ref is the R-code. The answer to the player is deliberately still the same
// needs_admin + ref as every other needs_admin reason, byte for byte: a distinct "pending review" answer would tell a
// prober that two or more fresh profiles share that name, which is exactly what collapsing ambiguous into
// needs_admin hides. The page's needs_admin message says what to do for all of them (post the R-code in the Discord or
// ask a mod there; retrying won't change it), and the same name + friend code gives the same R-code on every retry.
// The candidate profiles never leave the server except through the admin reviews list below. The same goes for a
// valid attempt over the per-console speed limit (batch 24, reason device_limit): a pending review, needs_admin + R-code.
//
// Batch 24: already_restored_save is answered only about a fresh profile (last 24 hours, no match) that matched the
// typed in-game name - never about the friend code, which is not looked up at all on that path - so it says no more
// than check_code already did (a fresh profile under that name exists), plus that it was restored. It names no
// profile, friend code or player; the R-code is the attempt's own row.
const (
	ffcRestoreGenericErrorStatus = http.StatusBadRequest
	ffcRestoreGenericError       = APIErrorString("restore_failed")

	ffcRestoreCategoryNotFound   = "not_found"
	ffcRestoreCategoryCheckCode  = "check_code"
	ffcRestoreCategoryNeedsAdmin = "needs_admin"

	ffcRestoreCategoryAlreadyRestored = database.ReasonAlreadyRestoredSave

	// ffcRestoreCategoryGoOnline (batch 37, C2b): an ambiguous attempt (several fresh profiles under the name) in
	// which none was online. Kept for review as before, but the page tells the player the one step that lets the
	// server pick their save itself: go online with the new save, stay connected, submit again.
	ffcRestoreCategoryGoOnline = "go_online"

	// ffcRestoreCategoryRateLimited (batch 137): too many tries from this address (or in all). The attempt was not looked at,
	// so the answer says nothing about any profile; before, the page told these players to check their details.
	ffcRestoreCategoryRateLimited = "rate_limited"
)

// ffcRestoreResultCategory is ffcRestoreCategory for a whole result (batch 37: go_online).
func ffcRestoreResultCategory(r database.SelfServiceRestoreResult) string {
	if r.Reason == "ambiguous_profile" && r.NoCandidateOnline {
		return ffcRestoreCategoryGoOnline
	}
	return ffcRestoreCategory(r.Reason)
}

// ffcRestoreCategory maps an internal rejection reason to the player-facing category. Anything not listed -
// including reasons added in the future - is needs_admin, so a new reason can never leak detail to the client.
func ffcRestoreCategory(reason string) string {
	switch reason {
	case "no_matching_profile":
		return ffcRestoreCategoryNotFound
	case "invalid_friend_code":
		return ffcRestoreCategoryCheckCode
	case database.ReasonAlreadyRestoredSave:
		return ffcRestoreCategoryAlreadyRestored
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

	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host && o != "https://"+r.Host {
		replyError(w, http.StatusForbidden, "wrong_origin")
		return
	}
	var req ffcSelfRestoreRequest
	if err := parsePost(withoutCORS(r), w, &req, RoleNone); err != nil { // only our own page asks
		return
	}
	name := strings.TrimSpace(req.InGameName)
	if name == "" {
		replyError(w, http.StatusBadRequest, "invalid_ingame_name")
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
		replyRestoreRejected(w, ffcRestoreCategoryRateLimited, "")
		return
	}

	result, err := ffcSelfServiceRestore(name, ffcSelfRestoreNow().Add(-ffcSelfRestoreWindow), req.FriendCode, ip)
	if err != nil {
		logging.Error("API", "Self-service restore failed:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}

	if !result.Success {
		if result.PendingReview {
			// Batch 12: kept for mod review (see the category comment above); its own event, since it is not a
			// rejection any more. No profile ids here: the review itself holds the candidates.
			logging.Notice("API", "Self-service restore kept for mod review", aurora.Cyan(ffcRestoreRef(result.RequestID)),
				"reason:", aurora.Cyan(result.Reason), "candidates:", aurora.Cyan(result.Candidates), "new review:", aurora.Cyan(result.NewReview))
			logging.Event("ffc_self_restore_review", map[string]any{"ref": result.RequestID, "reason": result.Reason, "candidates": result.Candidates, "new_review": result.NewReview})
		} else {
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
		}
		// The daily funnel keeps counting an ambiguous attempt as needs_admin + ambiguous, as before (stats only).
		// already_restored_save (batch 24) has no funnel column of its own: it is counted under needs_admin.
		ffccollect.RestoreRejected(ffcRestoreCategory(result.Reason), strings.HasPrefix(result.Reason, "ambiguous_"), result.Candidates)
		replyRestoreRejected(w, ffcRestoreResultCategory(result), ffcRestoreRef(result.RequestID))
		return
	}
	ffccollect.RestoreSucceeded()

	logging.Notice("API", "Self-service restored friend code: profile", aurora.Cyan(result.NewProfileID), "->", aurora.Cyan(result.OldProfileID),
		"gsbrcd", aurora.Cyan(common.LogSaveCode(result.GsbrCode)))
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
	serveRestoreUndo(w, req.ID, req.Force, ffcActorAdmin, 0)
}

// serveRestoreUndo undoes restore request id for the admin and (batch 13: a review's own success row only, never
// forced) the bot alike. ref is the review the row belongs to, for the event (0 = not via a review).
func serveRestoreUndo(w http.ResponseWriter, id int64, force bool, by string, ref int64) {
	oldPID, newPID, err := ffcRestoreUndo(id, force)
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

	if force {
		logging.Warn("API", "Undid self-service restore WITH FORCE (activity check bypassed): profile", aurora.Cyan(oldPID), "->", aurora.Cyan(newPID), "by", aurora.Cyan(by))
	} else {
		logging.Notice("API", "Undid self-service restore: profile", aurora.Cyan(oldPID), "->", aurora.Cyan(newPID), "by", aurora.Cyan(by))
	}
	ev := map[string]any{"restored_profile_id": oldPID, "throwaway_profile_id": newPID, "forced": force, "by": by}
	if ref != 0 {
		ev["ref"] = ref
	}
	logging.Event("ffc_self_restore_undo", ev)
	replyOK(w, map[string]any{"restored_profile_id": oldPID, "throwaway_profile_id": newPID})
}

// Who acted on a restore, in the events (batch 13): the admin secret is one shared key, so "admin"; the bot's routes
// (ffc_bot_restore.go) pass "discord:<the mod's Discord user id>".
const ffcActorAdmin = "admin"

func ffcActorDiscord(discordID string) string { return "discord:" + discordID }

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
		// ReviewRef (batch 12): the mod review this row belongs to, as its R-code ("" = none).
		ReviewRef string `json:"review_ref,omitempty"`
	}

	out := make([]restoreRequestView, 0, len(requests))
	for _, req := range requests {
		out = append(out, restoreRequestView{
			ID: req.ID, OldProfileID: req.OldProfileID, NewProfileID: req.NewProfileID,
			Status: req.Status, Reason: req.Reason, CreatedAt: req.CreatedAt, Undone: req.Undone,
			InGameName: req.InGameName, FriendCode: req.FriendCode, Forced: req.Forced, ReviewRef: ffcRestoreRef(req.ReviewRef),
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

// Mod review of ambiguous self-service restores (batch 12, audit item A; database/restore_reviews.go). Admin secret,
// like the rest of restore_fc. Batch 13: the Discord bot has the same three operations under its own key
// (ffc_bot_restore.go), through the very same functions below (restoreReviewsView, serveRestoreReview), so a mod's
// pick in Discord is checked exactly like an admin's.
//   GET  /api/ffc/admin/restore_fc/reviews[?limit=N]                 pending reviews, newest first (default 50, max 200)
//   POST /api/ffc/admin/restore_fc/review {"secret","ref":"R-12"|12,"profile_id":N}   restore onto candidate N
//   POST /api/ffc/admin/restore_fc/review {"secret","ref":...,"dismiss":true}         close without restoring
// Candidate details (throwaway profile ids, their creation time, name, first/last day seen, played or not) appear only
// here and in the bot's list, never in any player-facing answer, and never an IP.

var (
	ffcRestoreReviews = func(limit int) ([]database.RestoreReview, error) { return db.ListRestoreReviews(limit) }
	ffcRestoreResolve = func(ref int64, pid uint32) (database.SelfServiceRestoreResult, error) {
		return db.ResolveRestoreReview(ref, pid)
	}
	ffcRestoreDismiss = func(ref int64) (int64, error) { return db.DismissRestoreReview(ref) }
)

func HandleFFCRestoreFCReviews(w http.ResponseWriter, r *http.Request) {
	query, err := parseGet(r, w, RoleAdmin)
	if err != nil {
		return
	}
	serveRestoreReviews(w, query)
}

// restoreReviewCandidateView is one candidate as the admin and the bot list show it. No IP, by construction: the
// database query (queryListRestoreReviews) never reads the ip column.
type restoreReviewCandidateView struct {
	RequestID          int64      `json:"request_id"`
	ThrowawayProfileID uint32     `json:"throwaway_profile_id"`
	ProfileCreatedAt   *time.Time `json:"profile_created_at"` // null: no profile at that ID any more
	// Batch 13: what else helps a mod decide (database.RestoreReviewCandidate).
	InGameName     *string `json:"ingame_name"`    // current name; null with the profile gone
	FirstSeenDay   *string `json:"first_seen_day"` // YYYY-MM-DD server days with recorded playtime; null = none
	LastSeenDay    *string `json:"last_seen_day"`
	HasPlayed      bool    `json:"has_played"` // has match_results: a pick would be refused (candidate_has_played)
	BattleSessions int64   `json:"battle_sessions"`
}

type restoreReviewView struct {
	Ref        string                       `json:"ref"`
	ID         int64                        `json:"id"`
	Reason     string                       `json:"reason"` // ambiguous_profile, device_limit, old_profile_recently_active, profile_already_playing or other_network
	InGameName string                       `json:"ingame_name"`
	FriendCode string                       `json:"friend_code"`
	CreatedAt  time.Time                    `json:"created_at"`
	Candidates []restoreReviewCandidateView `json:"candidates"`
}

func dayString(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format("2006-01-02")
	return &s
}

// serveRestoreReviews answers the pending review list (admin and bot alike).
func serveRestoreReviews(w http.ResponseWriter, query url.Values) {
	limit := 50
	if v := query.Get("limit"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
			limit = n
		}
	}
	if limit > ffcRestoreRequestsListMax {
		limit = ffcRestoreRequestsListMax
	}

	reviews, err := ffcRestoreReviews(limit)
	if err != nil {
		logging.Error("API", "Failed to list restore reviews:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}

	out := make([]restoreReviewView, 0, len(reviews))
	for _, rv := range reviews {
		v := restoreReviewView{Ref: ffcRestoreRef(rv.Ref), ID: rv.Ref, Reason: rv.Reason, InGameName: rv.InGameName, FriendCode: rv.FriendCode, CreatedAt: rv.CreatedAt,
			Candidates: make([]restoreReviewCandidateView, 0, len(rv.Candidates))}
		for _, c := range rv.Candidates {
			v.Candidates = append(v.Candidates, restoreReviewCandidateView{RequestID: c.RequestID, ThrowawayProfileID: c.ThrowawayProfileID,
				ProfileCreatedAt: c.ProfileCreatedAt, InGameName: c.InGameName, FirstSeenDay: dayString(c.FirstSeenDay),
				LastSeenDay: dayString(c.LastSeenDay), HasPlayed: c.HasPlayed, BattleSessions: c.BattleSessions})
		}
		out = append(out, v)
	}
	replyOK(w, map[string]any{"reviews": out})
}

type ffcRestoreReviewRequest struct {
	AuthInfo
	Ref       json.RawMessage `json:"ref"` // "R-12" (as the player posts it) or 12
	ProfileID uint32          `json:"profile_id"`
	Dismiss   bool            `json:"dismiss"`
}

// parseRestoreRef accepts a review ref as the number or as the player's "R-<n>" (case-insensitive, surrounding
// spaces ignored).
func parseRestoreRef(raw json.RawMessage) (int64, bool) {
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, n > 0
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, false
	}
	s = strings.TrimSpace(s)
	if len(s) > 2 && (s[0] == 'R' || s[0] == 'r') && s[1] == '-' {
		s = s[2:]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

func HandleFFCRestoreFCReview(w http.ResponseWriter, r *http.Request) {
	var req ffcRestoreReviewRequest
	if err := parsePost(r, w, &req, RoleAdmin); err != nil {
		return
	}
	serveRestoreReview(w, req.Ref, req.ProfileID, req.Dismiss, ffcActorAdmin)
}

// serveRestoreReview resolves (profileID) or dismisses one review for the admin and the bot alike; by (who acted,
// ffcActorAdmin / ffcActorDiscord) goes into the log line and the ffc_restore_review_closed event.
func serveRestoreReview(w http.ResponseWriter, rawRef json.RawMessage, profileID uint32, dismiss bool, by string) {
	ref, ok := parseRestoreRef(rawRef)
	if !ok || (dismiss == (profileID != 0)) {
		// Exactly one of profile_id / dismiss.
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}

	reviewError := func(err error) {
		switch {
		case errors.Is(err, database.ErrRestoreReviewNotFound):
			replyError(w, http.StatusNotFound, "review_not_found")
		case errors.Is(err, database.ErrRestoreReviewClosed):
			replyError(w, http.StatusConflict, "review_closed")
		case errors.Is(err, database.ErrRestoreReviewNotCandidate):
			replyError(w, http.StatusBadRequest, "not_a_candidate")
		default:
			logging.Error("API", "Restore review", aurora.Cyan(ffcRestoreRef(ref)), "failed:", err)
			replyError(w, http.StatusInternalServerError, "database_error")
		}
	}

	if dismiss {
		n, err := ffcRestoreDismiss(ref)
		if err != nil {
			reviewError(err)
			return
		}
		logging.Notice("API", "Restore review", aurora.Cyan(ffcRestoreRef(ref)), "dismissed by", aurora.Cyan(by), "-", aurora.Cyan(n), "candidate row(s) closed")
		logging.Event("ffc_restore_review_closed", map[string]any{"ref": ref, "outcome": "dismissed", "by": by})
		replyOK(w, map[string]any{"ref": ffcRestoreRef(ref), "dismissed": true})
		return
	}

	result, err := ffcRestoreResolve(ref, profileID)
	if err != nil {
		reviewError(err)
		return
	}
	if !result.Success {
		// A routine refusal (the candidate played, was restored elsewhere, the friend code is in use, ...): the
		// review stays pending; the reason goes to the admin, who can pick another candidate or dismiss it.
		logging.Notice("API", "Restore review", aurora.Cyan(ffcRestoreRef(ref)), "pick of profile", aurora.Cyan(profileID), "by", aurora.Cyan(by), "refused:", aurora.Cyan(result.Reason))
		replyError(w, http.StatusConflict, APIErrorString(result.Reason))
		return
	}
	logging.Notice("API", "Restore review", aurora.Cyan(ffcRestoreRef(ref)), "resolved by", aurora.Cyan(by), "- profile", aurora.Cyan(result.NewProfileID), "->", aurora.Cyan(result.OldProfileID),
		"gsbrcd", aurora.Cyan(common.LogSaveCode(result.GsbrCode)))
	logging.Event("ffc_restore_review_closed", map[string]any{"ref": ref, "outcome": "restored",
		"throwaway_profile_id": result.NewProfileID, "restored_profile_id": result.OldProfileID, "by": by})
	// request_id is the success row's id: the one /api/ffc/admin/restore_fc/undo takes.
	replyOK(w, map[string]any{"ref": ffcRestoreRef(ref), "request_id": result.RequestID, "throwaway_profile_id": result.NewProfileID,
		"restored_profile_id": result.OldProfileID, "friend_code": common.CalcFriendCodeString(result.OldProfileID, result.GsbrCode[:4])})
}

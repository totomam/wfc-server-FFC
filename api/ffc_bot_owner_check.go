package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Ownership checks for the Discord bot (batch 14; database/ffc_owner_checks.go, FFC.md "Ownership checks"). Same
// guard as every bot route (botGuard: loopback, X-Bot-Key, the bot's own failed-key limit). The bot decides who may
// ask (a restore check: main-server mods, ffcbot/verify.go); the server checks what is asked and records who asked.
//
//	POST /api/ffc/bot/owner_check/start {"kind":"verify","discord_id","friend_code"}
//	     -> the profile must be linked to discord_id; check_id, challenge_code, expires_at, name
//	POST /api/ffc/bot/owner_check/start {"kind":"restore","discord_id","mod_id","ref","profile_id"}
//	     -> profile_id must be a candidate of pending review ref (R-code); discord_id = the player asked to prove it
//	GET  /api/ffc/bot/owner_check/status?id=N  -> state verified|connected|pending|expired, friend_at, login_at,
//	     login_count, presented_old
//	GET  /api/ffc/bot/owner_checks?refs=R-12,R-13  -> the restore checks of those reviews, newest first
//
// Nothing here returns or stores an IP.

var ownerCheckDB interface {
	StartVerifyCheck(discordID, friendCode string, now time.Time) (database.OwnerCheckStart, error)
	StartRestoreCheck(ref int64, pid uint32, discordID, modID string, now time.Time) (database.OwnerCheckStart, error)
	OwnerCheckByID(id int64, now time.Time) (database.OwnerCheck, error)
	OwnerChecksForReviews(refs []int64, now time.Time) ([]database.OwnerCheck, error)
}

func HandleFFCBotOwnerCheckStart(w http.ResponseWriter, r *http.Request) {
	if ownerCheckDB == nil {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Kind       string          `json:"kind"`
		DiscordID  string          `json:"discord_id"`
		FriendCode string          `json:"friend_code"`
		ModID      string          `json:"mod_id"`
		Ref        json.RawMessage `json:"ref"`
		ProfileID  uint32          `json:"profile_id"`
	}
	if !botReadJSON(w, r, &req) {
		return
	}
	var res database.OwnerCheckStart
	var err error
	switch req.Kind {
	case "verify":
		res, err = ownerCheckDB.StartVerifyCheck(req.DiscordID, req.FriendCode, ffcNow())
	case "restore":
		ref, ok := parseRestoreRef(req.Ref)
		if !ok || req.ProfileID == 0 || !database.ValidDiscordID(req.ModID) || !database.ValidDiscordID(req.DiscordID) {
			replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
			return
		}
		res, err = ownerCheckDB.StartRestoreCheck(ref, req.ProfileID, req.DiscordID, req.ModID, ffcNow())
		if err == nil {
			logging.Notice("API", "Ownership check", aurora.Cyan(res.CheckID), "for restore review", aurora.Cyan(ffcRestoreRef(ref)),
				"candidate", aurora.Cyan(req.ProfileID), "player", aurora.Cyan(req.DiscordID), "by", aurora.Cyan("discord:"+req.ModID))
		}
	default:
		replyError(w, http.StatusBadRequest, APIErrorString(database.ErrOwnerCheckBadKind.Error()))
		return
	}
	switch {
	case err == nil:
		if req.Kind == "verify" {
			logging.Notice("API", "Ownership check", aurora.Cyan(res.CheckID), "(verify) for profile", aurora.Cyan(res.ProfileID), "by", aurora.Cyan(req.DiscordID))
		}
		replyOK(w, res)
	case errors.Is(err, database.ErrRestoreReviewNotFound):
		replyError(w, http.StatusNotFound, "review_not_found")
	case errors.Is(err, database.ErrBadDiscordID), errors.Is(err, database.ErrLinkBadFriendCode),
		errors.Is(err, database.ErrOwnerCheckNotLinked), errors.Is(err, database.ErrOwnerCheckTooMany),
		errors.Is(err, database.ErrLinkNoChallenge), errors.Is(err, database.ErrOwnerCheckReviewClosed),
		errors.Is(err, database.ErrOwnerCheckNotCandidate), errors.Is(err, database.ErrOwnerCheckCandidateGone):
		replyError(w, http.StatusConflict, APIErrorString(err.Error()))
	default:
		logging.Error("API", "Ownership check start:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
	}
}

func HandleFFCBotOwnerCheckStatus(w http.ResponseWriter, r *http.Request) {
	if ownerCheckDB == nil {
		http.NotFound(w, r)
		return
	}
	if !botGet(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil || id <= 0 {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	o, err := ownerCheckDB.OwnerCheckByID(id, ffcNow())
	switch {
	case errors.Is(err, database.ErrOwnerCheckNotFound):
		replyError(w, http.StatusNotFound, "not_found")
	case err != nil:
		replyError(w, http.StatusInternalServerError, "database_error")
	default:
		replyOK(w, o)
	}
}

func HandleFFCBotOwnerChecks(w http.ResponseWriter, r *http.Request) {
	if ownerCheckDB == nil {
		http.NotFound(w, r)
		return
	}
	if !botGet(w, r) {
		return
	}
	refs, ok := database.ParseReviewRefs(r.URL.Query().Get("refs"))
	if !ok {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	checks, err := ownerCheckDB.OwnerChecksForReviews(refs, ffcNow())
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{"checks": checks})
}

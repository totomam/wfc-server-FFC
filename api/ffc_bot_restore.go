package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Restore reviews from the Discord bot (batch 13; owner: Discord mods should list and resolve pending restore reviews
// without the admin secret). The same three operations as the admin restore_fc review routes, under botGuard (loopback,
// X-Bot-Key, the bot's own failed-key limit), and through the very same functions - serveRestoreReviews,
// serveRestoreReview, serveRestoreUndo and the database calls behind them - so every check is identical: the bot can't
// pick anything the admin route would refuse. The bot decides who may ask (main-server mods, ffcbot/restore.go); the
// server only records who did:
//
//	GET  /api/ffc/bot/restore_reviews[?limit=N]                          -> pending reviews, as the admin list
//	POST /api/ffc/bot/restore_review {"mod_id","ref","profile_id":N}     -> restore onto candidate N
//	POST /api/ffc/bot/restore_review {"mod_id","ref","dismiss":true}     -> close without restoring
//	POST /api/ffc/bot/restore_review/undo {"mod_id","ref"}               -> undo the review's restore
//
// mod_id is the acting mod's Discord user id, required, and goes into the events (by = "discord:<id>") and log lines.
// Undo takes the R-code, not a request id, so the bot can only undo a restore a review made (the review's success
// row, database.ReviewRestoreRequestID), and never with force: undoing past ErrRestoreHasActivity stays admin-only.
// No route here returns an IP (the list query never reads the ip column).

var ffcRestoreReviewRequestID = func(ref int64) (int64, error) { return db.ReviewRestoreRequestID(ref) }

func HandleFFCBotRestoreReviews(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	serveRestoreReviews(w, r.URL.Query())
}

func HandleFFCBotRestoreReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModID     string          `json:"mod_id"`
		Ref       json.RawMessage `json:"ref"`
		ProfileID uint32          `json:"profile_id"`
		Dismiss   bool            `json:"dismiss"`
	}
	if !botReadJSON(w, r, &req) {
		return
	}
	if !database.ValidDiscordID(req.ModID) {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	serveRestoreReview(w, req.Ref, req.ProfileID, req.Dismiss, ffcActorDiscord(req.ModID))
}

func HandleFFCBotRestoreReviewUndo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModID string          `json:"mod_id"`
		Ref   json.RawMessage `json:"ref"`
	}
	if !botReadJSON(w, r, &req) {
		return
	}
	ref, ok := parseRestoreRef(req.Ref)
	if !ok || !database.ValidDiscordID(req.ModID) {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	id, err := ffcRestoreReviewRequestID(ref)
	if err != nil {
		switch {
		case errors.Is(err, database.ErrRestoreReviewNotFound):
			replyError(w, http.StatusNotFound, "review_not_found")
		case errors.Is(err, database.ErrRestoreReviewNotResolved):
			replyError(w, http.StatusConflict, "review_not_resolved")
		default:
			logging.Error("API", "Restore review", aurora.Cyan(ffcRestoreRef(ref)), "undo lookup failed:", err)
			replyError(w, http.StatusInternalServerError, "database_error")
		}
		return
	}
	serveRestoreUndo(w, id, false, ffcActorDiscord(req.ModID), ref)
}

package api

import (
	"errors"
	"net/http"
	"strconv"

	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// FFC match rows for the admin panel (ffc-decomp s138-online, tools/online/online_admin.py "Matches" tab), admin only:
//   GET  /api/ffc/admin/matches?pid=N&limit=N   newest first, every status; stored_status + read-time status
//        (forfeit = a single row past the timeout, counted as the leaderboard does), source ("abandon" = server-made)
//   POST /api/ffc/admin/matches {"secret","id":N,"action":"void","note":"..."}   status -> void (never counted)
//   POST /api/ffc/admin/matches {"secret","id":N,"action":"unvoid"}              back to the stored status
// The public stats cache is dropped on a change, so the leaderboard shows it at once.

type ffcMatchesAdminRequest struct {
	AuthInfo
	ID     int64  `json:"id"`
	Action string `json:"action"`
	Note   string `json:"note"`
}

var (
	ffcAdminMatchesDB = func(pid uint32, limit int) ([]database.AdminMatch, error) { return db.LoadAdminMatches(pid, limit) }
	ffcVoidMatchDB    = func(id int64, note string) (string, error) { return db.VoidMatch(id, note) }
	ffcUnvoidMatchDB  = func(id int64) (string, error) { return db.UnvoidMatch(id) }
)

func HandleFFCAdminMatches(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		q, err := parseGet(r, w, RoleModerator)
		if err != nil {
			return
		}
		var pid uint64
		if s := q.Get("pid"); s != "" {
			if pid, err = strconv.ParseUint(s, 10, 32); err != nil {
				replyError(w, http.StatusBadRequest, APIErrorInvalidProfileID)
				return
			}
		}
		limit, err := strconv.Atoi(q.Get("limit"))
		if err != nil || limit <= 0 || limit > 1000 {
			limit = 100
		}
		rows, err := ffcAdminMatchesDB(uint32(pid), limit)
		if err != nil {
			replyError(w, http.StatusInternalServerError, "database_error")
			return
		}
		replyOK(w, map[string]any{"matches": rows})
		return
	}
	var req ffcMatchesAdminRequest
	if err := parsePost(r, w, &req, RoleModerator); err != nil {
		return
	}
	if req.ID <= 0 || len(req.Note) > 200 {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	var (
		prev string
		err  error
	)
	switch req.Action {
	case "void":
		prev, err = ffcVoidMatchDB(req.ID, req.Note)
	case "unvoid":
		prev, err = ffcUnvoidMatchDB(req.ID)
	default:
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	switch {
	case errors.Is(err, database.ErrNoMatch):
		replyError(w, http.StatusNotFound, "no_such_match")
		return
	case errors.Is(err, database.ErrMatchState):
		replyError(w, http.StatusConflict, "match_state")
		return
	case err != nil:
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	ffcCacheClear()
	logging.Notice("API", "Match", aurora.Cyan(req.ID), aurora.Cyan(req.Action), "status", prev, "note", req.Note)
	replyOK(w, map[string]any{"id": req.ID, "action": req.Action, "status": prev})
}

// ffcCacheClear drops every cached stats window (a voided row must leave the leaderboard now, not after ffcCacheTTL).
func ffcCacheClear() {
	ffcCacheMu.Lock()
	ffcCache = map[[2]int64]ffcCacheEntry{}
	ffcCacheMu.Unlock()
}

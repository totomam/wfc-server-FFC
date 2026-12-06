package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"wwfc/database"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// FFC Discord bot API (ffcbot/, package ffcplay records the data). Loopback only, whatever <adminLoopbackOnly>
// says, and authenticated with the bot's OWN key (header X-Bot-Key; config.xml <discordBot><apiKeyPath>), never the
// admin apiSecret: the bot can link/unlink Discord accounts and read battles and playtime, nothing else. Failed
// keys share the admin failed-auth limit (10/min per IP -> 429). No key configured = every route 404.
//
//   POST /api/ffc/bot/link/start  {"discord_id","friend_code"}        -> request_id, challenge_code, expires_at, name
//   GET  /api/ffc/bot/link/status?id=N                                 -> state pending|linked|expired|failed
//   POST /api/ffc/bot/unlink      {"discord_id","profile_id","mod"}    mod=true: any owner (the bot checks the role)
//   GET  /api/ffc/bot/profiles?discord_id=X   (or ?all=1)              -> linked profiles, names, friend codes
//   GET  /api/ffc/bot/battles?after=ID&limit=N                         -> connected, ended battles, oldest first
//   GET  /api/ffc/bot/playtime?discord_id=X                            -> active seconds all / 7 days / today / per day

const BotKeyHeader = "X-Bot-Key"

var botAPIKey string

// loadBotAPIKey reads the key file (empty path or file = bot API off).
func loadBotAPIKey(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		logging.Error("API", "Discord bot API key", aurora.Cyan(path), "not readable:", err)
		return ""
	}
	k := strings.TrimSpace(string(b))
	if len(k) < 32 {
		logging.Error("API", "Discord bot API key in", aurora.Cyan(path), "is shorter than 32 characters; bot API off")
		return ""
	}
	return k
}

// Test seams.
var (
	botDB interface {
		StartDiscordLink(discordID, friendCode string, now time.Time) (database.LinkStart, error)
		DiscordLinkRequest(id int64, now time.Time) (database.LinkRequestStatus, error)
		UnlinkDiscord(pid uint32, discordID string) (bool, error)
		DiscordProfiles(discordID string) ([]database.DiscordProfile, error)
		BattlesSince(after int64, limit int) ([]database.BotBattle, error)
		PlaytimeForDiscord(discordID string, now time.Time) (database.DiscordPlaytime, error)
	}
)

func botGuard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if botAPIKey == "" || !isLoopbackAddr(r.RemoteAddr) || botDB == nil {
			http.NotFound(w, r)
			return
		}
		ip := clientIP(r)
		if authLimited(ip) {
			w.Header().Set("Retry-After", strconv.Itoa(int(authFailWindow/time.Second)))
			replyError(w, http.StatusTooManyRequests, APIErrorFailedAuthentication)
			return
		}
		got := r.Header.Get(BotKeyHeader)
		if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(botAPIKey)) != 1 {
			authFailed(ip)
			replyError(w, http.StatusUnauthorized, APIErrorFailedAuthentication)
			return
		}
		h(w, r)
	}
}

func botReadJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost {
		replyError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<10))
	if err != nil || json.Unmarshal(body, v) != nil {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return false
	}
	return true
}

func botGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		replyError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return false
	}
	return true
}

func HandleFFCBotLinkStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DiscordID  string `json:"discord_id"`
		FriendCode string `json:"friend_code"`
	}
	if !botReadJSON(w, r, &req) {
		return
	}
	res, err := botDB.StartDiscordLink(req.DiscordID, req.FriendCode, ffcNow())
	switch {
	case err == nil:
		logging.Notice("API", "Discord link started for profile", aurora.Cyan(res.ProfileID), "by", aurora.Cyan(req.DiscordID))
		replyOK(w, res)
	case errors.Is(err, database.ErrLinkAlreadyLinked):
		replyOK(w, map[string]any{"already_yours": true, "profile_id": res.ProfileID, "name": res.Name})
	case errors.Is(err, database.ErrBadDiscordID), errors.Is(err, database.ErrLinkBadFriendCode),
		errors.Is(err, database.ErrLinkUnknownProfile), errors.Is(err, database.ErrLinkOtherAccount),
		errors.Is(err, database.ErrLinkTooManyRequests), errors.Is(err, database.ErrLinkNoChallenge):
		replyError(w, http.StatusConflict, APIErrorString(err.Error()))
	default:
		logging.Error("API", "Discord link start:", err)
		replyError(w, http.StatusInternalServerError, "database_error")
	}
}

func HandleFFCBotLinkStatus(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil || id <= 0 {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	s, err := botDB.DiscordLinkRequest(id, ffcNow())
	if err != nil {
		replyError(w, http.StatusNotFound, "not_found")
		return
	}
	replyOK(w, s)
}

func HandleFFCBotUnlink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DiscordID string `json:"discord_id"`
		ProfileID uint32 `json:"profile_id"`
		Mod       bool   `json:"mod"`
	}
	if !botReadJSON(w, r, &req) {
		return
	}
	owner := req.DiscordID
	if req.Mod {
		owner = ""
	} else if !database.ValidDiscordID(owner) {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	ok, err := botDB.UnlinkDiscord(req.ProfileID, owner)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	if ok {
		logging.Notice("API", "Discord unlink of profile", aurora.Cyan(req.ProfileID), "mod:", aurora.Cyan(req.Mod), "by", aurora.Cyan(req.DiscordID))
	}
	replyOK(w, map[string]any{"unlinked": ok})
}

func HandleFFCBotProfiles(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	q := r.URL.Query()
	id := q.Get("discord_id")
	if q.Get("all") != "1" && !database.ValidDiscordID(id) {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	if q.Get("all") == "1" {
		id = ""
	}
	ps, err := botDB.DiscordProfiles(id)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{"profiles": ps})
}

func HandleFFCBotBattles(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	bs, err := botDB.BattlesSince(after, limit)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{"battles": bs})
}

func HandleFFCBotPlaytime(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	id := r.URL.Query().Get("discord_id")
	if !database.ValidDiscordID(id) {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	p, err := botDB.PlaytimeForDiscord(id, ffcNow())
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, p)
}

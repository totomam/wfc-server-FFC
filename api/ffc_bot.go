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
	"sync"
	"time"
	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// FFC Discord bot API (ffcbot/, package ffcplay records the data). Loopback only, whatever <adminLoopbackOnly>
// says, and authenticated with the bot's OWN key (header X-Bot-Key; config.xml <discordBot><apiKeyPath>), never the
// admin apiSecret: the bot can link/unlink/transfer Discord accounts, read battles, playtime, bans and modded battle
// results, and list/resolve/dismiss/undo restore reviews (batch 13), nothing else. Failed bot keys have their OWN failed-auth limit (10/min per IP -> 429), separate
// from the admin one, so neither can lock the other out. No key configured = every route 404.
//
//   POST /api/ffc/bot/link/start  {"discord_id","friend_code"}        -> request_id, challenge_code, expires_at, name
//   GET  /api/ffc/bot/link/status?id=N                                 -> state pending|linked|expired|failed
//   POST /api/ffc/bot/unlink      {"discord_id","profile_id","mod"}    mod=true: any owner (the bot checks the role)
//   GET  /api/ffc/bot/profiles?discord_id=X   (or ?all=1)              -> linked profiles, names, friend codes
//   GET  /api/ffc/bot/battles?after=ID&limit=N                         -> connected, ended battles, oldest first
//   GET  /api/ffc/bot/playtime?discord_id=X                            -> active seconds all / 7 days / today / per day
//   GET  /api/ffc/bot/banned                                           -> linked profiles with an active ban
//   POST /api/ffc/bot/transfer    {"from","to"}                        -> moves every link of Discord account from to to
//   GET  /api/ffc/bot/results?a=PID&b=PID&from=RFC3339&to=RFC3339      -> confirmed modded-ROM battle results of the pair
//   GET  /api/ffc/bot/restore_reviews, POST restore_review, POST restore_review/undo  -> ffc_bot_restore.go (batch 13)
//   GET  /api/ffc/bot/status                                           -> counts only: online, in battle, rooms, commit, uptime (ffc_bot_status.go, batch 14)
//   POST /api/ffc/bot/owner_check/start, GET owner_check/status, GET owner_checks       -> ffc_bot_owner_check.go (batch 14)
//   GET  /api/ffc/bot/battle_results?after=SEQ&limit=N                 -> replayed per-battle results, seq order (batch 89)
//   GET  /api/ffc/bot/videos, POST /api/ffc/bot/video                  -> ffc_video.go (batch 178)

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
		BannedLinks() ([]database.BannedLink, error)
		TransferDiscord(from, to string) (int64, error)
		ConfirmedResults(a, b uint32, from, to time.Time) ([]database.ModdedResult, error)
		BattleResultsSince(after int64, limit int) ([]database.BattleResult, error) // batch 89
	}
)

// Failed-key limit of the bot API: the same rule as the admin limit (authFailMax per authFailWindow per IP), its
// own counters.
var (
	botAuthMu    sync.Mutex
	botAuthFails = map[string]*authFailEntry{}
)

func botAuthLimited(ip string) bool {
	botAuthMu.Lock()
	defer botAuthMu.Unlock()
	e := botAuthFails[ip]
	if e == nil {
		return false
	}
	if time.Now().After(e.reset) {
		delete(botAuthFails, ip)
		return false
	}
	return e.count >= authFailMax
}

func botAuthFailed(ip string) {
	botAuthMu.Lock()
	defer botAuthMu.Unlock()
	now := time.Now()
	if len(botAuthFails) > 4096 {
		for k, e := range botAuthFails {
			if now.After(e.reset) {
				delete(botAuthFails, k)
			}
		}
	}
	e := botAuthFails[ip]
	if e == nil || now.After(e.reset) {
		e = &authFailEntry{reset: now.Add(authFailWindow)}
		botAuthFails[ip] = e
	}
	e.count++
}

func botGuard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if botAPIKey == "" || !isLoopbackAddr(r.RemoteAddr) || botDB == nil {
			http.NotFound(w, r)
			return
		}
		// Batch 37 (red team B9): the key is checked first, so the right key always passes. Before, ten bad keys from
		// any local process locked the real bot out for a minute. Bad keys are still limited (429 while over the
		// limit); the key is >= 32 random characters, so the limit is not what keeps it from being guessed.
		ip := ffclimit.IPv6KeyBy64(clientIP(r))
		got := r.Header.Get(BotKeyHeader)
		if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(botAPIKey)) != 1 {
			if botAuthLimited(ip) {
				w.Header().Set("Retry-After", strconv.Itoa(int(authFailWindow/time.Second)))
				replyError(w, http.StatusTooManyRequests, APIErrorFailedAuthentication)
				return
			}
			botAuthFailed(ip)
			replyError(w, http.StatusUnauthorized, APIErrorFailedAuthentication)
			return
		}
		h(w, withoutCORS(r)) // batch 37: no CORS header on the loopback bot API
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

// HandleFFCBotBattleResults (batch 89): ffc_battle_results rows with seq > after, oldest first, at most
// database.MaxBattleResultsPage (default 100). The reader keeps the last seq it saw; a re-imported row that changed comes
// again with a new seq. Batch 198: the bot decides Ranked matches with them.
func HandleFFCBotBattleResults(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	q := r.URL.Query()
	after, err := strconv.ParseInt(q.Get("after"), 10, 64)
	if q.Get("after") == "" {
		after, err = 0, nil
	}
	limit, lerr := strconv.Atoi(q.Get("limit"))
	if q.Get("limit") == "" {
		limit, lerr = 0, nil
	}
	if err != nil || after < 0 || lerr != nil || limit < 0 {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	if limit > database.MaxBattleResultsPage {
		limit = database.MaxBattleResultsPage
	}
	rs, err := botDB.BattleResultsSince(after, limit)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	next := after
	if len(rs) > 0 {
		next = rs[len(rs)-1].Seq
	}
	replyOK(w, map[string]any{"results": rs, "next_after": next})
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

func HandleFFCBotBanned(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	bs, err := botDB.BannedLinks()
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{"banned": bs})
}

func HandleFFCBotTransfer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !botReadJSON(w, r, &req) {
		return
	}
	if !database.ValidDiscordID(req.From) || !database.ValidDiscordID(req.To) || req.From == req.To {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	n, err := botDB.TransferDiscord(req.From, req.To)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	logging.Notice("API", "Discord transfer of", aurora.Cyan(n), "link(s) from", aurora.Cyan(req.From), "to", aurora.Cyan(req.To))
	replyOK(w, map[string]any{"moved": n})
}

func HandleFFCBotResults(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	q := r.URL.Query()
	a, errA := strconv.ParseUint(q.Get("a"), 10, 32)
	b, errB := strconv.ParseUint(q.Get("b"), 10, 32)
	from, errF := time.Parse(time.RFC3339, q.Get("from"))
	to, errT := time.Parse(time.RFC3339, q.Get("to"))
	if errA != nil || errB != nil || errF != nil || errT != nil || a == 0 || b == 0 || !to.After(from) || to.Sub(from) > 24*time.Hour {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	rs, err := botDB.ConfirmedResults(uint32(a), uint32(b), from, to)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return
	}
	replyOK(w, map[string]any{"results": rs})
}

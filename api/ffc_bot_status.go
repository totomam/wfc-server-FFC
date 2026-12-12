package api

import (
	"net/http"
	"time"
	"wwfc/gpcm"
	"wwfc/qr2"
)

// Batch 14, Discord bot live status: GET /api/ffc/bot/status (bot key, loopback, botGuard) -> counts only, for the bot's
// presence ("5 online · 2 battling") and its status embed. No names, profile ids or addresses.
//   online, matchmaking, in_battle  the same counts as the public /api/ffc/online (countFFCOnline)
//   rooms                           QR2 groups of the game: open hosts and running matches
//   commit                          the running build (buildRevision), db = the database answers (ffcHealthNow, cached)
//   uptime_s                        seconds since this process started
// The bot asks once a minute.

type FFCBotStatus struct {
	Online      int    `json:"online"`
	Matchmaking int    `json:"matchmaking"`
	InBattle    int    `json:"in_battle"`
	Rooms       int    `json:"rooms"`
	Commit      string `json:"commit"`
	DB          bool   `json:"db"`
	UptimeS     int64  `json:"uptime_s"`
}

var (
	ffcProcessStart = time.Now()
	// ffcBotStatusCounts is replaced in tests.
	ffcBotStatusCounts = func() (FFCOnline, int) {
		groups := qr2.GetGroups([]string{ffcGameName}, []string{}, false)
		c := countFFCOnline(gpcm.OnlinePlayers(ffcGameName), qr2.GetSessionServers(), groups)
		return c, len(groups)
	}
)

func HandleFFCBotStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		replyError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	c, rooms := ffcBotStatusCounts()
	h := ffcHealthNow()
	up := int64(ffcNow().Sub(ffcProcessStart) / time.Second)
	if up < 0 {
		up = 0
	}
	replyOK(w, FFCBotStatus{Online: c.Online, Matchmaking: c.Matchmaking, InBattle: c.InBattle, Rooms: rooms,
		Commit: h.Commit, DB: h.DB, UptimeS: up})
}

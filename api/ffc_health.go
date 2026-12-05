package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Public health endpoint for an outside monitor (ops 2026-12-05, research item P1).
//   GET /api/ffc/health  ->  200 {"ok":true,"db":true,"online":N,"matchmaking":N,"commit":"<sha>","checked":"<RFC3339>"}
//                            503 with "ok":false,"db":false when the database does not answer.
// Counts only: no names, profile ids or addresses. The answer is cached for ffcHealthTTL so a monitor (or many)
// polling it costs one database ping per TTL; the route also has the shared per-IP limit (ffcLimited).

const (
	ffcHealthTTL       = 5 * time.Second
	ffcHealthDBTimeout = 2 * time.Second
)

type FFCHealth struct {
	OK          bool      `json:"ok"`
	DB          bool      `json:"db"`
	Online      int       `json:"online"`
	Matchmaking int       `json:"matchmaking"`
	Commit      string    `json:"commit"`
	Checked     time.Time `json:"checked"`
}

var (
	ffcHealthMu    sync.Mutex
	ffcHealthCache FFCHealth
	// ffcHealthPing / ffcHealthOnline are replaced in tests.
	ffcHealthPing   = func() error { return db.Ping(ffcHealthDBTimeout) }
	ffcHealthOnline = func() (int, int) { c, _ := ffcOnlineNow(); return c.Online, c.Matchmaking }
)

func ffcHealthNow() FFCHealth {
	ffcHealthMu.Lock()
	defer ffcHealthMu.Unlock()
	now := ffcNow()
	if !ffcHealthCache.Checked.IsZero() && now.Sub(ffcHealthCache.Checked) < ffcHealthTTL {
		return ffcHealthCache
	}
	h := FFCHealth{Commit: buildRevision(), Checked: now.UTC()}
	h.DB = ffcHealthPing() == nil
	h.OK = h.DB
	h.Online, h.Matchmaking = ffcHealthOnline()
	ffcHealthCache = h
	return h
}

func HandleFFCHealth(w http.ResponseWriter, r *http.Request) {
	if _, err := parseGet(r, w, RoleNone); err != nil {
		return
	}
	h := ffcHealthNow()
	w.Header().Set("Cache-Control", "no-store")
	if !h.OK {
		body, _ := json.Marshal(h)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(body)
		return
	}
	replyOK(w, h)
}

package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"wwfc/battlebot"
	"wwfc/common"
	"wwfc/ffclimit"
	"wwfc/ffcmatch"
)

// Batch 173, play in the browser (first stage; battlebot/browser.go says how it works):
//   GET  /ffc/play?key=...   the page
//   POST /api/ffc/play       {"key", "op": "info" | "join" | "poll" | "answer" | "team" | "leave", ...}, JSON both ways
// Off, or with a wrong key, both answer 404. A person is known only by the random token the join answers; it stays in that tab. No
// address, name or token is logged or stored here.

const (
	playBodyMax  = 1 << 10
	playPerMin   = 240 // requests per address: two people at one home, one request a second each, and their moves
	playBurst    = 60
	playJoinsMax = 10 // joins per address in playJoinSpan
	playJoinSpan = 10 * time.Minute
)

type playUser struct {
	tokens float64
	last   time.Time
	joins  int
	since  time.Time
}

var (
	playMu    sync.Mutex
	playUsers = map[string]*playUser{}
	playNow   = time.Now
	// PlayBadWord is the server's word filter for names (nas sets it; nil or an error = no name passes).
	PlayBadWord func(word string) (bool, error)
)

// playAllow counts a request of an address; join: also against the limit of new rooms.
func playAllow(ip string, join bool) bool {
	now := playNow()
	playMu.Lock()
	defer playMu.Unlock()
	u := playUsers[ip]
	if u == nil {
		if len(playUsers) >= 2000 {
			for k, v := range playUsers {
				if now.Sub(v.last) > playJoinSpan {
					delete(playUsers, k)
				}
			}
			if len(playUsers) >= 2000 {
				return false
			}
		}
		u = &playUser{tokens: playBurst, last: now, since: now}
		playUsers[ip] = u
	}
	u.tokens = min(playBurst, u.tokens+now.Sub(u.last).Minutes()*playPerMin)
	u.last = now
	if u.tokens < 1 {
		return false
	}
	u.tokens--
	if join {
		if now.Sub(u.since) > playJoinSpan {
			u.joins, u.since = 0, now
		}
		if u.joins++; u.joins > playJoinsMax {
			return false
		}
	}
	return true
}

type playRequest struct {
	Key    string `json:"key"`
	Op     string `json:"op"`
	Token  string `json:"token"`
	Room   int    `json:"room"`
	Name   string `json:"name"`
	Team   int    `json:"team"`
	Have   int    `json:"have"`
	Ask    int    `json:"ask"`
	Kind   string `json:"kind"`
	Move   int    `json:"move"`
	Shift  int    `json:"shift"`
	Three  []int  `json:"three"`
	Answer bool   `json:"yes"`
}

type playTeam struct {
	ID   int      `json:"id"`
	Five []string `json:"five"`
}

type playRoom struct {
	Room int    `json:"room"`
	Code string `json:"code"`    // the friend code for the US and European game
	JP   string `json:"code_jp"` // and for the Japanese one
	Free bool   `json:"free"`
}

// playOrigin: a browser names the page that sends the request; only this server's own page may.
func playOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func HandleFFCPlayPage(w http.ResponseWriter, r *http.Request) {
	if !battlebot.BrowserKeyOK(r.URL.Query().Get("key")) {
		http.NotFound(w, r)
		return
	}
	if !staticPageMethodOK(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	writeStaticPage(w, r, withSourceFooter(ffcPlayHTML), "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
}

func HandleFFCPlay(w http.ResponseWriter, r *http.Request) {
	if !battlebot.BrowserOn() {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var q playRequest
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, playBodyMax))
	if err != nil || mt != "application/json" || json.Unmarshal(body, &q) != nil || !battlebot.BrowserKeyOK(q.Key) || !playOrigin(r) {
		http.NotFound(w, r) // the same answer for everything that does not come from the page
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !playAllow(ffclimit.IPv6KeyBy64(clientIP(r)), q.Op == "join") {
		w.Header().Set("Retry-After", "5")
		replyError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	switch q.Op {
	case "info":
		playInfo(w)
	case "join":
		playJoin(w, q)
	case "poll", "answer", "team", "leave":
		p := battlebot.PersonByToken(q.Token)
		if p == nil {
			replyError(w, http.StatusGone, APIErrorString(battlebot.ErrBrowserGone.Error()))
			return
		}
		switch q.Op {
		case "leave":
			p.Leave()
			replyOK(w, map[string]any{"left": true})
			return
		case "answer":
			err = p.Answer(q.Ask, q.Kind, q.Move, q.Shift, q.Three, q.Answer)
		case "team":
			err = p.SetTeam(q.Team)
		}
		if err != nil {
			playError(w, err)
			return
		}
		v, version, left := p.View(q.Have)
		out := map[string]any{"v": version, "left": left}
		if v != nil {
			out["view"] = v
		}
		replyOK(w, out)
	default:
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
	}
}

func playError(w http.ResponseWriter, err error) {
	status := http.StatusConflict
	switch {
	case errors.Is(err, battlebot.ErrBrowserMove), errors.Is(err, battlebot.ErrBrowserName), errors.Is(err, battlebot.ErrBrowserTeam):
		status = http.StatusBadRequest
	case errors.Is(err, battlebot.ErrBrowserBusy):
		status = http.StatusServiceUnavailable
	case errors.Is(err, battlebot.ErrBrowserTaken), errors.Is(err, battlebot.ErrBrowserStale):
	default:
		replyError(w, http.StatusInternalServerError, "server_error")
		return
	}
	replyError(w, status, APIErrorString(err.Error()))
}

func playInfo(w http.ResponseWriter) {
	names, err := battlebot.BrowserTeams()
	if err != nil {
		playError(w, battlebot.ErrBrowserBusy)
		return
	}
	var teams []playTeam
	for id, five := range names {
		teams = append(teams, playTeam{id, five})
	}
	sort.Slice(teams, func(i, j int) bool { return teams[i].ID < teams[j].ID })
	var rooms []playRoom
	for i, pid := range battlebot.BrowserProfiles() {
		rooms = append(rooms, playRoom{Room: i + 1, Code: common.CalcFriendCodeString(pid, ffcmatch.GameCodeUS),
			JP: common.CalcFriendCodeString(pid, ffcmatch.GameCodeJP), Free: battlebot.PersonOf(pid) == nil})
	}
	replyOK(w, map[string]any{"rooms": rooms, "teams": teams, "wait": int(battlebot.BrowserAnswerWait() / time.Second)})
}

func playJoin(w http.ResponseWriter, q playRequest) {
	pids := battlebot.BrowserProfiles()
	if q.Room < 1 || q.Room > len(pids) {
		playError(w, battlebot.ErrBrowserTaken)
		return
	}
	if !battlebot.ValidBrowserName(q.Name) || playBadName(q.Name) {
		playError(w, battlebot.ErrBrowserName)
		return
	}
	token, err := battlebot.TakeRoom(pids[q.Room-1], q.Name, q.Team)
	if err != nil {
		playError(w, err)
		return
	}
	replyOK(w, map[string]any{"token": token, "code": common.CalcFriendCodeString(pids[q.Room-1], ffcmatch.GameCodeUS),
		"code_jp": common.CalcFriendCodeString(pids[q.Room-1], ffcmatch.GameCodeJP), "room": strconv.Itoa(q.Room)})
}

// playBadName asks the server's word filter; without one no name passes.
func playBadName(name string) bool {
	if PlayBadWord == nil {
		return true
	}
	bad, err := PlayBadWord(name)
	return bad || err != nil
}

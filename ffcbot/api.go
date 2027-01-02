package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ServerAPI is the game server's /api/ffc/bot/* (wwfc api/ffc_bot.go), loopback, header X-Bot-Key.
type ServerAPI struct {
	Base string
	Key  string
	HTTP *http.Client
}

func NewServerAPI(base, key string) *ServerAPI {
	// A new connection per request (batch 33): the game server's port 80 listener (wwfc nas/listener.go) closes a
	// connection after each answer without saying so. A request sent right after on the kept-alive connection was
	// reset; Go retries that for GET but not POST, so unlink, transfer, link and restore actions failed now and then
	// ("Couldn't unlink ... Try again in a minute"). Loopback, so a new connection costs nothing.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	return &ServerAPI{Base: base, Key: key, HTTP: &http.Client{Timeout: 10 * time.Second, Transport: tr}}
}

// APIError is a non-2xx answer; Code is the server's {"error": ...} string.
type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string { return fmt.Sprintf("server API %d %s", e.Status, e.Code) }

func (a *ServerAPI) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.Base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Bot-Key", a.Key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		return &APIError{Status: resp.StatusCode, Code: e.Error}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

type LinkStart struct {
	RequestID     int64     `json:"request_id"`
	ProfileID     uint32    `json:"profile_id"`
	Name          string    `json:"name"`
	ChallengeCode string    `json:"challenge_code"`
	ExpiresAt     time.Time `json:"expires_at"`
	AlreadyYours  bool      `json:"already_yours"`
}

func (a *ServerAPI) LinkStart(ctx context.Context, discordID, friendCode string) (LinkStart, error) {
	var out LinkStart
	err := a.do(ctx, "POST", "/api/ffc/bot/link/start", map[string]string{"discord_id": discordID, "friend_code": friendCode}, &out)
	return out, err
}

type LinkStatus struct {
	RequestID int64  `json:"request_id"`
	DiscordID string `json:"discord_id"`
	ProfileID uint32 `json:"profile_id"`
	State     string `json:"state"`
}

func (a *ServerAPI) LinkStatus(ctx context.Context, id int64) (LinkStatus, error) {
	var out LinkStatus
	err := a.do(ctx, "GET", "/api/ffc/bot/link/status?id="+strconv.FormatInt(id, 10), nil, &out)
	return out, err
}

func (a *ServerAPI) Unlink(ctx context.Context, discordID string, pid uint32, mod bool) (bool, error) {
	var out struct {
		Unlinked bool `json:"unlinked"`
	}
	err := a.do(ctx, "POST", "/api/ffc/bot/unlink", map[string]any{"discord_id": discordID, "profile_id": pid, "mod": mod}, &out)
	return out.Unlinked, err
}

type Profile struct {
	ProfileID  uint32    `json:"profile_id"`
	DiscordID  string    `json:"discord_id"`
	Name       string    `json:"name"`    // in-game name, else the modded leaderboard name
	IGN        string    `json:"ign"`     // the save's in-game name
	LBName     string    `json:"lb_name"` // the modded ROM's leaderboard name
	FriendCode string    `json:"friend_code"`
	Game       string    `json:"game"` // VDEE or VDEJ; "" from a server older than batch 153
	Device     string    `json:"device"`
	LinkedAt   time.Time `json:"linked_at"`
	Banned     bool      `json:"banned"` // an active game-server ban
}

// Profiles: discordID "" = every linked profile.
func (a *ServerAPI) Profiles(ctx context.Context, discordID string) ([]Profile, error) {
	var out struct {
		Profiles []Profile `json:"profiles"`
	}
	q := "all=1"
	if discordID != "" {
		q = "discord_id=" + url.QueryEscape(discordID)
	}
	err := a.do(ctx, "GET", "/api/ffc/bot/profiles?"+q, nil, &out)
	for _, p := range out.Profiles {
		noteGame(p)
	}
	return out.Profiles, err
}

type ServerBattle struct {
	ID           int64     `json:"id"`
	HostPID      uint32    `json:"host_pid"`
	GuestPID     uint32    `json:"guest_pid"`
	HostDiscord  string    `json:"host_discord"`
	GuestDiscord string    `json:"guest_discord"`
	HostName     string    `json:"host_name"`
	GuestName    string    `json:"guest_name"`
	MType        int       `json:"mtype"`
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	DurationS    int64     `json:"duration_s"`
	EndReason    string    `json:"end_reason"`
	HostBanned   bool      `json:"host_banned"`
	GuestBanned  bool      `json:"guest_banned"`
	// Batch 42: the two profiles share a console / a home connection (booleans only; rules42.go).
	SameConsole bool `json:"same_console"`
	SameNetwork bool `json:"same_network"`
	// NoRecord (batch 198): the server has no recording, so no result will come.
	NoRecord bool `json:"no_record"`
}

func (a *ServerAPI) Battles(ctx context.Context, after int64, limit int) ([]ServerBattle, error) {
	var out struct {
		Battles []ServerBattle `json:"battles"`
	}
	err := a.do(ctx, "GET", fmt.Sprintf("/api/ffc/bot/battles?after=%d&limit=%d", after, limit), nil, &out)
	return out.Battles, err
}

type Playtime struct {
	ActiveS int64 `json:"active_s"`
	MatchS  int64 `json:"match_s"`
}

type PlaytimeAll struct {
	All   Playtime         `json:"all"`
	Week  Playtime         `json:"last_7_days"`
	Today Playtime         `json:"today"`
	Days  map[string]int64 `json:"days"`
}

func (a *ServerAPI) Playtime(ctx context.Context, discordID string) (PlaytimeAll, error) {
	var out PlaytimeAll
	err := a.do(ctx, "GET", "/api/ffc/bot/playtime?discord_id="+url.QueryEscape(discordID), nil, &out)
	return out, err
}

// BannedLink is a linked profile with an active game-server ban.
type BannedLink struct {
	ProfileID uint32 `json:"profile_id"`
	DiscordID string `json:"discord_id"`
}

// Banned: every linked profile with an active ban.
func (a *ServerAPI) Banned(ctx context.Context) ([]BannedLink, error) {
	var out struct {
		Banned []BannedLink `json:"banned"`
	}
	err := a.do(ctx, "GET", "/api/ffc/bot/banned", nil, &out)
	return out.Banned, err
}

// Transfer moves every link of Discord account from to to; returns how many moved.
func (a *ServerAPI) Transfer(ctx context.Context, from, to string) (int, error) {
	var out struct {
		Moved int `json:"moved"`
	}
	err := a.do(ctx, "POST", "/api/ffc/bot/transfer", map[string]string{"from": from, "to": to}, &out)
	return out.Moved, err
}

// ModdedResult is one confirmed modded-ROM battle report.
type ModdedResult struct {
	ID        int64     `json:"id"`
	PidA      uint32    `json:"pid_a"`
	PidB      uint32    `json:"pid_b"`
	WinnerPID uint32    `json:"winner_pid"`
	Draw      bool      `json:"draw"`
	CreatedAt time.Time `json:"created_at"`
}

// Results: confirmed modded-ROM battle reports between profiles a and b in [from, to).
func (a *ServerAPI) Results(ctx context.Context, pa, pb uint32, from, to time.Time) ([]ModdedResult, error) {
	var out struct {
		Results []ModdedResult `json:"results"`
	}
	q := url.Values{}
	q.Set("a", strconv.FormatUint(uint64(pa), 10))
	q.Set("b", strconv.FormatUint(uint64(pb), 10))
	q.Set("from", from.UTC().Format(time.RFC3339))
	q.Set("to", to.UTC().Format(time.RFC3339))
	err := a.do(ctx, "GET", "/api/ffc/bot/results?"+q.Encode(), nil, &out)
	return out.Results, err
}

// ModdedScore: the session score (A/B frame: A = profile pidA) from confirmed modded reports; ok=false when there
// are none or one doesn't belong to the pair.
func ModdedScore(rs []ModdedResult, pidA, pidB uint32) (Score, bool) {
	var s Score
	for _, r := range rs {
		switch {
		case r.Draw || r.WinnerPID == 0:
			s.D++
		case r.WinnerPID == pidA:
			s.A++
		case r.WinnerPID == pidB:
			s.B++
		default:
			return Score{}, false
		}
	}
	if s.Total() == 0 || s.A > MaxPerField || s.B > MaxPerField || s.D > MaxPerField {
		return Score{}, false
	}
	return s, true
}

// ---------------------------------------------------------------- restore reviews (batch 13, restore.go)

// RestoreCandidate is one profile a pending restore review could go to (wwfc api/ffc_restore_fc.go). Never an IP.
type RestoreCandidate struct {
	ThrowawayProfileID uint32     `json:"throwaway_profile_id"`
	ProfileCreatedAt   *time.Time `json:"profile_created_at"` // nil: no profile at that id any more
	InGameName         *string    `json:"ingame_name"`
	FirstSeenDay       *string    `json:"first_seen_day"` // YYYY-MM-DD, server days with playtime; nil = none recorded
	LastSeenDay        *string    `json:"last_seen_day"`
	HasPlayed          bool       `json:"has_played"` // the server refuses to pick it (candidate_has_played)
	BattleSessions     int64      `json:"battle_sessions"`
}

// RestoreReview is one pending review: what the player typed on the restore page, and the candidates.
type RestoreReview struct {
	Ref        string             `json:"ref"` // "R-12"
	ID         int64              `json:"id"`
	Reason     string             `json:"reason"` // why the server didn't give the code back by itself (RestoreReasonLine)
	InGameName string             `json:"ingame_name"`
	FriendCode string             `json:"friend_code"` // as typed
	CreatedAt  time.Time          `json:"created_at"`
	Candidates []RestoreCandidate `json:"candidates"`
}

// RestoreReviews: pending reviews, newest first.
func (a *ServerAPI) RestoreReviews(ctx context.Context, limit int) ([]RestoreReview, error) {
	var out struct {
		Reviews []RestoreReview `json:"reviews"`
	}
	err := a.do(ctx, "GET", "/api/ffc/bot/restore_reviews?limit="+strconv.Itoa(limit), nil, &out)
	return out.Reviews, err
}

// RestoreResolved is the server's answer to a resolve: request_id is the success row.
type RestoreResolved struct {
	RequestID          int64  `json:"request_id"`
	ThrowawayProfileID uint32 `json:"throwaway_profile_id"`
	RestoredProfileID  uint32 `json:"restored_profile_id"`
	FriendCode         string `json:"friend_code"`
}

// ResolveRestoreReview restores review ref's friend code onto candidate pid; modID is the acting mod.
func (a *ServerAPI) ResolveRestoreReview(ctx context.Context, ref int64, pid uint32, modID string) (RestoreResolved, error) {
	var out RestoreResolved
	err := a.do(ctx, "POST", "/api/ffc/bot/restore_review", map[string]any{"mod_id": modID, "ref": ref, "profile_id": pid}, &out)
	return out, err
}

// DismissRestoreReview closes review ref without restoring anything.
func (a *ServerAPI) DismissRestoreReview(ctx context.Context, ref int64, modID string) error {
	return a.do(ctx, "POST", "/api/ffc/bot/restore_review", map[string]any{"mod_id": modID, "ref": ref, "dismiss": true}, nil)
}

// UndoRestoreReview undoes the restore review ref made (never forced: the server refuses when there is activity since).
func (a *ServerAPI) UndoRestoreReview(ctx context.Context, ref int64, modID string) error {
	return a.do(ctx, "POST", "/api/ffc/bot/restore_review/undo", map[string]any{"mod_id": modID, "ref": ref}, nil)
}

// CrossRegionOn reports whether the server has cross-region relay play on (public /api/ffc/online, field
// cross_region). /code leaves out the other version's code while it is off, so friends are never handed codes that would make them
// battle direct and crash.
func (a *ServerAPI) CrossRegionOn(ctx context.Context) (bool, error) {
	var out struct {
		CrossRegion bool `json:"cross_region"`
	}
	if err := a.do(ctx, "GET", "/api/ffc/online", nil, &out); err != nil {
		return false, err
	}
	return out.CrossRegion, nil
}

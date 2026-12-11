package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"wwfc/database"
	"wwfc/logging"
)

// Batch 13: the bot's restore review routes. They need the bot key (never the admin secret, and the bot key never
// opens the admin routes), answer exactly what the admin routes answer for the same database outcome, record who
// acted, and only ever undo a review's own restore, never with force.

func botRestoreOverrides(t *testing.T) {
	t.Helper()
	restoreOverrides(t)
	saved := ffcRestoreReviewRequestID
	t.Cleanup(func() { ffcRestoreReviewRequestID = saved })
	secret := apiSecret
	apiSecret = "s3cret"
	t.Cleanup(func() { apiSecret = secret })
}

// adminMuxReq calls an admin route through the real mux (adminGuard included), from loopback.
func adminMuxReq(t *testing.T, method, path, body string, header map[string]string) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	RegisterHandlers(mux)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:9"
	for k, v := range header {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestBotRestoreReviewAuth(t *testing.T) {
	botRestoreOverrides(t)
	withBot(t)
	called := 0
	ffcRestoreReviews = func(limit int) ([]database.RestoreReview, error) { called++; return nil, nil }
	ffcRestoreDismiss = func(ref int64) (int64, error) { called++; return 1, nil }
	ffcRestoreReviewRequestID = func(ref int64) (int64, error) { called++; return 1, nil }
	ffcRestoreUndo = func(id int64, force bool) (uint32, uint32, error) { return 123456789, 1000000002, nil }

	routes := []struct{ method, path, body string }{
		{"GET", "/api/ffc/bot/restore_reviews", ""},
		{"POST", "/api/ffc/bot/restore_review", `{"mod_id":"111","ref":"R-12","dismiss":true}`},
		{"POST", "/api/ffc/bot/restore_review/undo", `{"mod_id":"111","ref":"R-12"}`},
	}
	for _, rt := range routes {
		if rec := botReq(t, rt.method, rt.path, rt.body, "", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
			t.Fatal(rt.path, "no key:", rec.Code)
		}
		if rec := botReq(t, rt.method, rt.path, rt.body, "s3cret", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
			t.Fatal(rt.path, "admin secret as bot key:", rec.Code)
		}
		if rec := botReq(t, rt.method, rt.path, rt.body, testBotKey, "203.0.113.5:5"); rec.Code != http.StatusNotFound {
			t.Fatal(rt.path, "public address:", rec.Code)
		}
		resetBotAuthFails()
	}
	if called != 0 {
		t.Fatal("a refused request reached the database:", called)
	}

	// The bot key does not open the admin routes.
	for _, path := range []string{"/api/ffc/admin/restore_fc/reviews", "/api/ffc/admin/restore_fc/review", "/api/ffc/admin/restore_fc/undo"} {
		method, body := "POST", `{"ref":"R-12","dismiss":true,"id":1}`
		if strings.HasSuffix(path, "reviews") {
			method, body = "GET", ""
		}
		if code, _ := adminMuxReq(t, method, path, body, map[string]string{BotKeyHeader: testBotKey, SecretHeader: testBotKey}); code != http.StatusUnauthorized {
			t.Fatal(path, "bot key on an admin route:", code)
		}
		resetAuthFails()
	}

	// No bot key configured: 404, as every bot route.
	savedKey := botAPIKey
	botAPIKey = ""
	if rec := botReq(t, "GET", "/api/ffc/bot/restore_reviews", "", testBotKey, "127.0.0.1:5"); rec.Code != http.StatusNotFound {
		t.Fatal("no key configured:", rec.Code)
	}
	botAPIKey = savedKey

	// With the key: through.
	for _, rt := range routes {
		if rec := botReq(t, rt.method, rt.path, rt.body, testBotKey, "127.0.0.1:5"); rec.Code != http.StatusOK {
			t.Fatal(rt.path, "with key:", rec.Code, rec.Body.String())
		}
	}
	if called != 3 {
		t.Fatal("calls:", called)
	}
	// Wrong methods.
	if rec := botReq(t, "POST", "/api/ffc/bot/restore_reviews", "{}", testBotKey, "127.0.0.1:5"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatal("POST list:", rec.Code)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/restore_review", "", testBotKey, "127.0.0.1:5"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatal("GET review:", rec.Code)
	}
}

// The list is the admin list, byte for byte, with the batch 13 candidate details and no IP.
func TestBotRestoreReviewsListMatchesAdmin(t *testing.T) {
	botRestoreOverrides(t)
	withBot(t)
	created := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	day1, day2 := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	name := "Nate"
	var gotLimit []int
	ffcRestoreReviews = func(limit int) ([]database.RestoreReview, error) {
		gotLimit = append(gotLimit, limit)
		return []database.RestoreReview{{Ref: 12, InGameName: "Nate", FriendCode: "1234-5678-9012", CreatedAt: created,
			Candidates: []database.RestoreReviewCandidate{
				{RequestID: 12, ThrowawayProfileID: 1000000001, ProfileCreatedAt: &created, InGameName: &name, FirstSeenDay: &day1, LastSeenDay: &day2,
					HasPlayed: true, BattleSessions: 3},
				{RequestID: 13, ThrowawayProfileID: 1000000002},
			}}}, nil
	}
	bot := botReq(t, "GET", "/api/ffc/bot/restore_reviews?limit=500", "", testBotKey, "127.0.0.1:5")
	adminCode, admin := adminMuxReq(t, "GET", "/api/ffc/admin/restore_fc/reviews?limit=500", "", map[string]string{SecretHeader: "s3cret"})
	if bot.Code != 200 || adminCode != 200 || bot.Body.String() != admin {
		t.Fatalf("bot %d %s\nadmin %d %s", bot.Code, bot.Body.String(), adminCode, admin)
	}
	if len(gotLimit) != 2 || gotLimit[0] != ffcRestoreRequestsListMax || gotLimit[1] != ffcRestoreRequestsListMax {
		t.Fatal("limit cap:", gotLimit)
	}
	b := bot.Body.String()
	for _, want := range []string{`"ref":"R-12"`, `"throwaway_profile_id":1000000001`, `"ingame_name":"Nate"`, `"first_seen_day":"2026-12-09"`,
		`"last_seen_day":"2026-12-10"`, `"has_played":true`, `"battle_sessions":3`, `"first_seen_day":null`} {
		if !strings.Contains(b, want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	var raw struct {
		Reviews []map[string]any `json:"reviews"`
	}
	if err := json.Unmarshal(bot.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, rv := range raw.Reviews {
		for k := range rv {
			if strings.Contains(strings.ToLower(k), "ip") {
				t.Fatal("IP-like field in a review:", k)
			}
		}
		for _, c := range rv["candidates"].([]any) {
			for k := range c.(map[string]any) {
				if strings.Contains(strings.ToLower(k), "ip") {
					t.Fatal("IP-like field in a candidate:", k)
				}
			}
		}
	}
}

// Every database outcome of a pick answers the bot exactly as it answers the admin.
func TestBotRestoreReviewSameAnswersAsAdmin(t *testing.T) {
	botRestoreOverrides(t)
	withBot(t)
	var gotRef int64
	var gotPID uint32
	var next database.SelfServiceRestoreResult
	var nextErr error
	ffcRestoreResolve = func(ref int64, pid uint32) (database.SelfServiceRestoreResult, error) {
		gotRef, gotPID = ref, pid
		return next, nextErr
	}
	ffcRestoreDismiss = func(ref int64) (int64, error) {
		gotRef = ref
		if ref == 99 {
			return 0, database.ErrRestoreReviewClosed
		}
		return 2, nil
	}
	both := func(fields string) (botCode int, botBody string, adminCode int, adminBody string) {
		t.Helper()
		rec := botReq(t, "POST", "/api/ffc/bot/restore_review", `{"mod_id":"222",`+fields+`}`, testBotKey, "127.0.0.1:5")
		adminCode, adminBody = adminMuxReq(t, "POST", "/api/ffc/admin/restore_fc/review", `{"secret":"s3cret",`+fields+`}`, nil)
		return rec.Code, rec.Body.String(), adminCode, adminBody
	}
	cases := []struct {
		res database.SelfServiceRestoreResult
		err error
	}{
		{database.SelfServiceRestoreResult{Success: true, OldProfileID: 123456789, NewProfileID: 1000000002, GsbrCode: "VDEE", RequestID: 13}, nil},
		{database.SelfServiceRestoreResult{Reason: "candidate_has_played"}, nil},
		{database.SelfServiceRestoreResult{Reason: "candidate_already_restored"}, nil},
		{database.SelfServiceRestoreResult{Reason: "friend_code_in_use"}, nil},
		{database.SelfServiceRestoreResult{}, database.ErrRestoreReviewNotFound},
		{database.SelfServiceRestoreResult{}, database.ErrRestoreReviewClosed},
		{database.SelfServiceRestoreResult{}, database.ErrRestoreReviewNotCandidate},
		{database.SelfServiceRestoreResult{}, errors.New("boom")},
	}
	for _, c := range cases {
		next, nextErr = c.res, c.err
		gotRef, gotPID = 0, 0
		bc, bb, ac, ab := both(`"ref":"r-12","profile_id":1000000002`)
		if bc != ac || bb != ab || gotRef != 12 || gotPID != 1000000002 {
			t.Fatalf("%+v %v: bot %d %s, admin %d %s", c.res, c.err, bc, bb, ac, ab)
		}
	}
	for _, fields := range []string{
		`"ref":"R-12","dismiss":true`, `"ref":99,"dismiss":true`, // ok, closed
		`"ref":"R-x","profile_id":1`, `"ref":"R-12"`, `"ref":"R-12","profile_id":1,"dismiss":true`, // bad requests
	} {
		bc, bb, ac, ab := both(fields)
		if bc != ac || bb != ab {
			t.Fatalf("%s: bot %d %s, admin %d %s", fields, bc, bb, ac, ab)
		}
	}
	// The bot must say which mod acts.
	for _, body := range []string{`{"ref":"R-12","dismiss":true}`, `{"mod_id":"","ref":"R-12","dismiss":true}`, `{"mod_id":"x1","ref":"R-12","dismiss":true}`} {
		if rec := botReq(t, "POST", "/api/ffc/bot/restore_review", body, testBotKey, "127.0.0.1:5"); rec.Code != http.StatusBadRequest {
			t.Fatal(body, rec.Code)
		}
	}
}

var (
	botEventsOnce sync.Once
	botEventsMu   sync.Mutex
	botEvents     []map[string]any
)

// discordEvents registers (once per test binary; logging has no unregister) a callback that keeps the restore events
// a Discord mod caused, and returns what it has after waiting for n of them (callbacks run on their own goroutines).
func discordEvents(t *testing.T, n int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		botEventsMu.Lock()
		got := append([]map[string]any(nil), botEvents...)
		botEventsMu.Unlock()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBotRestoreReviewRecordsWhoAndUndo(t *testing.T) {
	botRestoreOverrides(t)
	withBot(t)
	botEventsOnce.Do(func() {
		logging.RegisterEventCallback([]string{"ffc_restore_review_closed", "ffc_self_restore_undo"}, func(eventType string, data map[string]any) {
			if by, _ := data["by"].(string); strings.HasPrefix(by, "discord:9") {
				botEventsMu.Lock()
				botEvents = append(botEvents, map[string]any{"type": eventType, "by": by, "ref": data["ref"], "forced": data["forced"]})
				botEventsMu.Unlock()
			}
		})
	})
	botEventsMu.Lock()
	botEvents = nil
	botEventsMu.Unlock()

	ffcRestoreResolve = func(ref int64, pid uint32) (database.SelfServiceRestoreResult, error) {
		return database.SelfServiceRestoreResult{Success: true, OldProfileID: 123456789, NewProfileID: pid, GsbrCode: "VDEE", RequestID: 13}, nil
	}
	ffcRestoreDismiss = func(ref int64) (int64, error) { return 2, nil }
	var undoID int64
	var undoForce bool
	ffcRestoreUndo = func(id int64, force bool) (uint32, uint32, error) {
		undoID, undoForce = id, force
		return 123456789, 1000000002, nil
	}
	lookup := map[int64]error{12: nil, 404: database.ErrRestoreReviewNotFound, 409: database.ErrRestoreReviewNotResolved, 500: errors.New("boom")}
	ffcRestoreReviewRequestID = func(ref int64) (int64, error) {
		if err := lookup[ref]; err != nil {
			return 0, err
		}
		return 13, nil
	}

	lo := "127.0.0.1:5"
	if rec := botReq(t, "POST", "/api/ffc/bot/restore_review", `{"mod_id":"901","ref":"R-12","profile_id":1000000002}`, testBotKey, lo); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"request_id":13`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := botReq(t, "POST", "/api/ffc/bot/restore_review", `{"mod_id":"902","ref":"R-14","dismiss":true}`, testBotKey, lo); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// Undo by R-code: the review's success row, never forced (a "force" in the body is ignored).
	if rec := botReq(t, "POST", "/api/ffc/bot/restore_review/undo", `{"mod_id":"903","ref":"R-12","force":true,"id":77}`, testBotKey, lo); rec.Code != 200 ||
		undoID != 13 || undoForce {
		t.Fatal(rec.Code, rec.Body.String(), undoID, undoForce)
	}
	for ref, code := range map[int64]int{404: 404, 409: 409, 500: 500} {
		rec := botReq(t, "POST", "/api/ffc/bot/restore_review/undo", `{"mod_id":"903","ref":`+strconv.FormatInt(ref, 10)+`}`, testBotKey, lo)
		if rec.Code != code {
			t.Fatal(ref, rec.Code, rec.Body.String())
		}
	}
	// The undo's own refusals are the admin undo's.
	for err, want := range map[error]string{database.ErrRestoreHasActivity: "restore_has_activity", database.ErrRestoreAlreadyUndone: "already_undone",
		database.ErrProfileIDInUse: "friend_code_in_use"} {
		ffcRestoreUndo = func(id int64, force bool) (uint32, uint32, error) { return 0, 0, err }
		if rec := botReq(t, "POST", "/api/ffc/bot/restore_review/undo", `{"mod_id":"903","ref":12}`, testBotKey, lo); rec.Code != 409 ||
			!strings.Contains(rec.Body.String(), want) {
			t.Fatal(want, rec.Code, rec.Body.String())
		}
	}
	for _, body := range []string{`{"ref":"R-12"}`, `{"mod_id":"903"}`, `{"mod_id":"903","ref":"R-0"}`} {
		if rec := botReq(t, "POST", "/api/ffc/bot/restore_review/undo", body, testBotKey, lo); rec.Code != 400 {
			t.Fatal(body, rec.Code)
		}
	}

	evs := discordEvents(t, 3)
	want := map[string]bool{"ffc_restore_review_closed discord:901": false, "ffc_restore_review_closed discord:902": false, "ffc_self_restore_undo discord:903": false}
	for _, e := range evs {
		k := e["type"].(string) + " " + e["by"].(string)
		if _, ok := want[k]; ok {
			want[k] = true
		}
		if e["type"] == "ffc_self_restore_undo" && (e["ref"] != int64(12) || e["forced"] != false) {
			t.Fatalf("undo event: %+v", e)
		}
	}
	for k, seen := range want {
		if !seen {
			t.Fatalf("no event %q in %+v", k, evs)
		}
	}
}

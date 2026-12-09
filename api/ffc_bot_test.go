package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wwfc/database"
)

type fakeBotDB struct {
	unlinkOwner string
	unlinkPID   uint32
	moved       string
	resultsQ    [2]uint32
}

func (f *fakeBotDB) StartDiscordLink(discordID, friendCode string, now time.Time) (database.LinkStart, error) {
	switch friendCode {
	case "taken":
		return database.LinkStart{}, database.ErrLinkOtherAccount
	case "mine":
		return database.LinkStart{ProfileID: 5, Name: "Tyra", AlreadyYours: true}, database.ErrLinkAlreadyLinked
	}
	return database.LinkStart{RequestID: 9, ProfileID: 5, Name: "Tyra", ChallengeCode: "1234-5678-9012", ExpiresAt: now.Add(15 * time.Minute)}, nil
}
func (f *fakeBotDB) DiscordLinkRequest(id int64, now time.Time) (database.LinkRequestStatus, error) {
	return database.LinkRequestStatus{RequestID: id, State: "pending"}, nil
}
func (f *fakeBotDB) UnlinkDiscord(pid uint32, discordID string) (bool, error) {
	f.unlinkOwner, f.unlinkPID = discordID, pid
	return true, nil
}
func (f *fakeBotDB) DiscordProfiles(discordID string) ([]database.DiscordProfile, error) {
	return []database.DiscordProfile{{ProfileID: 5, DiscordID: "111"}}, nil
}
func (f *fakeBotDB) BattlesSince(after int64, limit int) ([]database.BotBattle, error) {
	return []database.BotBattle{{ID: after + 1}}, nil
}
func (f *fakeBotDB) PlaytimeForDiscord(discordID string, now time.Time) (database.DiscordPlaytime, error) {
	return database.DiscordPlaytime{All: database.Playtime{ActiveS: 60}}, nil
}
func (f *fakeBotDB) BannedLinks() ([]database.BannedLink, error) {
	return []database.BannedLink{{ProfileID: 7, DiscordID: "333"}}, nil
}
func (f *fakeBotDB) TransferDiscord(from, to string) (int64, error) {
	f.moved = from + ">" + to
	return 2, nil
}
func (f *fakeBotDB) ConfirmedResults(a, b uint32, from, to time.Time) ([]database.ModdedResult, error) {
	f.resultsQ = [2]uint32{a, b}
	return []database.ModdedResult{{ID: 1, PidA: a, PidB: b, WinnerPID: a}}, nil
}

const testBotKey = "0123456789abcdef0123456789abcdef-test"

func botReq(t *testing.T, method, path, body, key, remote string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	RegisterHandlers(mux)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remote
	if key != "" {
		req.Header.Set(BotKeyHeader, key)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func withBot(t *testing.T) *fakeBotDB {
	t.Helper()
	f := &fakeBotDB{}
	savedKey, savedDB := botAPIKey, botDB
	botAPIKey, botDB = testBotKey, f
	resetAuthFails()
	resetBotAuthFails()
	t.Cleanup(func() { botAPIKey, botDB = savedKey, savedDB; resetAuthFails(); resetBotAuthFails() })
	return f
}

func TestBotAPIGuard(t *testing.T) {
	// No key configured: 404 even from loopback with a key.
	savedKey := botAPIKey
	botAPIKey = ""
	if rec := botReq(t, "GET", "/api/ffc/bot/battles", "", testBotKey, "127.0.0.1:5"); rec.Code != http.StatusNotFound {
		t.Fatal("no key:", rec.Code)
	}
	botAPIKey = savedKey

	withBot(t)
	if rec := botReq(t, "GET", "/api/ffc/bot/battles", "", testBotKey, "203.0.113.5:5"); rec.Code != http.StatusNotFound {
		t.Fatal("public address:", rec.Code)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/battles", "", "", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
		t.Fatal("no key header:", rec.Code)
	}
	// The admin secret is not the bot key.
	if rec := botReq(t, "GET", "/api/ffc/bot/battles", "", apiSecret+"x", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
		t.Fatal("wrong key:", rec.Code)
	}
	oldMax := authFailMax
	authFailMax = 10 // secret_test.go raises it for the other tests
	defer func() { authFailMax = oldMax }()
	for i := 0; i < authFailMax; i++ {
		botReq(t, "GET", "/api/ffc/bot/battles", "", "wrong", "127.0.0.1:6")
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/battles", "", testBotKey, "127.0.0.1:6"); rec.Code != http.StatusTooManyRequests {
		t.Fatal("rate limit:", rec.Code)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/battles?after=41", "", testBotKey, "[::1]:5"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":42`) {
		t.Fatal("ok:", rec.Code, rec.Body.String())
	}
}

func TestBotAPIHandlers(t *testing.T) {
	f := withBot(t)
	lo := "127.0.0.1:9"
	rec := botReq(t, "POST", "/api/ffc/bot/link/start", `{"discord_id":"111","friend_code":"0000-0000-0005"}`, testBotKey, lo)
	var ls database.LinkStart
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ls) != nil || ls.ChallengeCode != "1234-5678-9012" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec = botReq(t, "POST", "/api/ffc/bot/link/start", `{"discord_id":"111","friend_code":"taken"}`, testBotKey, lo); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "linked_to_other_account") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec = botReq(t, "POST", "/api/ffc/bot/link/start", `{"discord_id":"111","friend_code":"mine"}`, testBotKey, lo); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"already_yours":true`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec = botReq(t, "GET", "/api/ffc/bot/link/start", "", testBotKey, lo); rec.Code != http.StatusMethodNotAllowed {
		t.Fatal("GET start:", rec.Code)
	}
	if rec = botReq(t, "GET", "/api/ffc/bot/link/status?id=9", "", testBotKey, lo); rec.Code != 200 || !strings.Contains(rec.Body.String(), "pending") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// Owner unlink keeps the owner; mod unlink clears it.
	botReq(t, "POST", "/api/ffc/bot/unlink", `{"discord_id":"111","profile_id":5}`, testBotKey, lo)
	if f.unlinkOwner != "111" || f.unlinkPID != 5 {
		t.Fatal(f)
	}
	botReq(t, "POST", "/api/ffc/bot/unlink", `{"discord_id":"999","profile_id":5,"mod":true}`, testBotKey, lo)
	if f.unlinkOwner != "" {
		t.Fatal("mod unlink kept an owner filter")
	}
	if rec = botReq(t, "POST", "/api/ffc/bot/unlink", `{"discord_id":"x1","profile_id":5}`, testBotKey, lo); rec.Code != http.StatusBadRequest {
		t.Fatal("bad discord id:", rec.Code)
	}
	if rec = botReq(t, "GET", "/api/ffc/bot/profiles?discord_id=111", "", testBotKey, lo); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec = botReq(t, "GET", "/api/ffc/bot/profiles", "", testBotKey, lo); rec.Code != http.StatusBadRequest {
		t.Fatal("profiles without id:", rec.Code)
	}
	if rec = botReq(t, "GET", "/api/ffc/bot/playtime?discord_id=111", "", testBotKey, lo); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"active_s":60`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

func TestLoadBotAPIKey(t *testing.T) {
	dir := t.TempDir()
	short := filepath.Join(dir, "short")
	good := filepath.Join(dir, "good")
	os.WriteFile(short, []byte("abc\n"), 0o600)        //nolint:errcheck
	os.WriteFile(good, []byte(testBotKey+"\n"), 0o600) //nolint:errcheck
	if loadBotAPIKey("") != "" || loadBotAPIKey(filepath.Join(dir, "missing")) != "" || loadBotAPIKey(short) != "" {
		t.Fatal("bad key file accepted")
	}
	if loadBotAPIKey(good) != testBotKey {
		t.Fatal("good key not read")
	}
}

func resetBotAuthFails() {
	botAuthMu.Lock()
	botAuthFails = map[string]*authFailEntry{}
	botAuthMu.Unlock()
}

// The bot API and the admin API count failed keys separately: wrong bot keys don't lock out the admin API and
// wrong admin secrets don't lock out the bot.
func TestBotAPIOwnAuthLimit(t *testing.T) {
	withBot(t)
	oldMax := authFailMax
	authFailMax = 10
	defer func() { authFailMax = oldMax }()
	for i := 0; i < authFailMax; i++ {
		botReq(t, "GET", "/api/ffc/bot/battles", "", "wrong", "127.0.0.1:7")
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/battles", "", testBotKey, "127.0.0.1:7"); rec.Code != http.StatusTooManyRequests {
		t.Fatal("bot limit:", rec.Code)
	}
	if authLimited("127.0.0.1") {
		t.Fatal("bot failures counted against the admin API")
	}
	resetBotAuthFails()
	for i := 0; i < authFailMax; i++ {
		authFailed("127.0.0.1")
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/battles", "", testBotKey, "127.0.0.1:8"); rec.Code != http.StatusOK {
		t.Fatal("admin failures locked out the bot:", rec.Code)
	}
}

func TestBotAPIBansTransferResults(t *testing.T) {
	f := withBot(t)
	lo := "127.0.0.1:9"
	if rec := botReq(t, "GET", "/api/ffc/bot/banned", "", testBotKey, lo); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"discord_id":"333"`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := botReq(t, "POST", "/api/ffc/bot/transfer", `{"from":"111","to":"222"}`, testBotKey, lo); rec.Code != 200 || f.moved != "111>222" ||
		!strings.Contains(rec.Body.String(), `"moved":2`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{"from":"111","to":"111"}`, `{"from":"x","to":"222"}`, `{}`} {
		if rec := botReq(t, "POST", "/api/ffc/bot/transfer", body, testBotKey, lo); rec.Code != http.StatusBadRequest {
			t.Fatal(body, rec.Code)
		}
	}
	ok := "/api/ffc/bot/results?a=5&b=6&from=2026-12-08T00:00:00Z&to=2026-12-08T03:00:00Z"
	if rec := botReq(t, "GET", ok, "", testBotKey, lo); rec.Code != 200 || f.resultsQ != [2]uint32{5, 6} || !strings.Contains(rec.Body.String(), `"winner_pid":5`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	for _, bad := range []string{
		"/api/ffc/bot/results?a=5&b=6&from=2026-12-08T03:00:00Z&to=2026-12-08T00:00:00Z", // to before from
		"/api/ffc/bot/results?a=5&b=6&from=2026-12-01T00:00:00Z&to=2026-12-08T00:00:00Z", // window over 24 h
		"/api/ffc/bot/results?a=0&b=6&from=2026-12-08T00:00:00Z&to=2026-12-08T03:00:00Z",
		"/api/ffc/bot/results?a=5&b=6",
	} {
		if rec := botReq(t, "GET", bad, "", testBotKey, lo); rec.Code != http.StatusBadRequest {
			t.Fatal(bad, rec.Code)
		}
	}
}

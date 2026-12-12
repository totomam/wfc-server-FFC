package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"wwfc/database"
)

// Batch 14 ownership-check routes: the bot guard (loopback, bot key, not the admin secret), input checks, the
// database answers mapped to codes, and nothing that looks like an IP in any answer.

type fakeOwnerDB struct {
	restoreArgs string
	refs        []int64
}

func (f *fakeOwnerDB) StartVerifyCheck(discordID, friendCode string, now time.Time) (database.OwnerCheckStart, error) {
	switch friendCode {
	case "notmine":
		return database.OwnerCheckStart{}, database.ErrOwnerCheckNotLinked
	case "busy":
		return database.OwnerCheckStart{}, database.ErrOwnerCheckTooMany
	}
	return database.OwnerCheckStart{CheckID: 7, Kind: "verify", ProfileID: 5, ChallengeCode: "1234-5678-9012", ExpiresAt: now.Add(database.OwnerCheckTTL)}, nil
}

func (f *fakeOwnerDB) StartRestoreCheck(ref int64, pid uint32, discordID, modID string, now time.Time) (database.OwnerCheckStart, error) {
	f.restoreArgs = strings.Join([]string{ffcRestoreRef(ref), strconv.FormatUint(uint64(pid), 10), discordID, modID}, " ")
	switch pid {
	case 404:
		return database.OwnerCheckStart{}, database.ErrRestoreReviewNotFound
	case 409:
		return database.OwnerCheckStart{}, database.ErrOwnerCheckNotCandidate
	}
	return database.OwnerCheckStart{CheckID: 8, Kind: "restore", ProfileID: pid, ChallengeCode: "1234-5678-9012", ExpiresAt: now.Add(database.OwnerCheckTTL)}, nil
}

func (f *fakeOwnerDB) OwnerCheckByID(id int64, now time.Time) (database.OwnerCheck, error) {
	if id == 99 {
		return database.OwnerCheck{}, database.ErrOwnerCheckNotFound
	}
	return database.OwnerCheck{CheckID: id, Kind: "verify", State: "verified"}, nil
}

func (f *fakeOwnerDB) OwnerChecksForReviews(refs []int64, now time.Time) ([]database.OwnerCheck, error) {
	f.refs = refs
	return []database.OwnerCheck{{CheckID: 8, Kind: "restore", Ref: "R-12", State: "connected", LoginCount: 2}}, nil
}

func withOwnerDB(t *testing.T) *fakeOwnerDB {
	t.Helper()
	withBot(t)
	f := &fakeOwnerDB{}
	saved := ownerCheckDB
	ownerCheckDB = f
	t.Cleanup(func() { ownerCheckDB = saved })
	return f
}

func TestBotOwnerCheckAuth(t *testing.T) {
	withOwnerDB(t)
	body := `{"kind":"verify","discord_id":"111","friend_code":"x"}`
	if rec := botReq(t, "POST", "/api/ffc/bot/owner_check/start", body, testBotKey, "203.0.113.5:5"); rec.Code != http.StatusNotFound {
		t.Fatal("public address:", rec.Code)
	}
	if rec := botReq(t, "POST", "/api/ffc/bot/owner_check/start", body, "", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
		t.Fatal("no key:", rec.Code)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/owner_check/status?id=1", "", apiSecret+"x", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
		t.Fatal("admin secret is not the bot key:", rec.Code)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/owner_checks?refs=12", "", "wrong", "127.0.0.1:5"); rec.Code != http.StatusUnauthorized {
		t.Fatal("wrong key:", rec.Code)
	}
	// Bot API configured but the owner-check database missing (older start): 404, like a server without the routes.
	ownerCheckDB = nil
	if rec := botReq(t, "GET", "/api/ffc/bot/owner_check/status?id=1", "", testBotKey, "127.0.0.1:5"); rec.Code != http.StatusNotFound {
		t.Fatal("no db:", rec.Code)
	}
}

func TestBotOwnerCheckRoutes(t *testing.T) {
	f := withOwnerDB(t)
	post := func(body string) (int, string) {
		rec := botReq(t, "POST", "/api/ffc/bot/owner_check/start", body, testBotKey, "127.0.0.1:5")
		return rec.Code, rec.Body.String()
	}
	if c, b := post(`{"kind":"verify","discord_id":"111","friend_code":"1234-5678-9012"}`); c != 200 || !strings.Contains(b, `"challenge_code":"1234-5678-9012"`) || !strings.Contains(b, `"check_id":7`) {
		t.Fatal(c, b)
	}
	if c, b := post(`{"kind":"verify","discord_id":"111","friend_code":"notmine"}`); c != 409 || !strings.Contains(b, "not_linked") {
		t.Fatal(c, b)
	}
	if c, b := post(`{"kind":"verify","discord_id":"111","friend_code":"busy"}`); c != 409 || !strings.Contains(b, "too_many_checks") {
		t.Fatal(c, b)
	}
	if c, _ := post(`{"kind":"other"}`); c != 400 {
		t.Fatal("bad kind:", c)
	}
	if c, _ := post(`{"kind":"restore","discord_id":"111","mod_id":"","ref":"R-12","profile_id":5}`); c != 400 {
		t.Fatal("restore needs a mod:", c)
	}
	if c, _ := post(`{"kind":"restore","discord_id":"111","mod_id":"42","ref":"nope","profile_id":5}`); c != 400 {
		t.Fatal("bad ref:", c)
	}
	if c, b := post(`{"kind":"restore","discord_id":"111","mod_id":"42","ref":"R-12","profile_id":1000000044}`); c != 200 || f.restoreArgs != "R-12 1000000044 111 42" || !strings.Contains(b, `"kind":"restore"`) {
		t.Fatal(c, b, f.restoreArgs)
	}
	if c, b := post(`{"kind":"restore","discord_id":"111","mod_id":"42","ref":12,"profile_id":404}`); c != 404 || !strings.Contains(b, "review_not_found") {
		t.Fatal(c, b)
	}
	if c, b := post(`{"kind":"restore","discord_id":"111","mod_id":"42","ref":12,"profile_id":409}`); c != 409 || !strings.Contains(b, "not_a_candidate") {
		t.Fatal(c, b)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/owner_check/start", "", testBotKey, "127.0.0.1:5"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatal("GET start:", rec.Code)
	}

	if rec := botReq(t, "GET", "/api/ffc/bot/owner_check/status?id=3", "", testBotKey, "127.0.0.1:5"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"verified"`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/owner_check/status?id=99", "", testBotKey, "127.0.0.1:5"); rec.Code != 404 {
		t.Fatal("swept check:", rec.Code)
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/owner_check/status?id=x", "", testBotKey, "127.0.0.1:5"); rec.Code != 400 {
		t.Fatal("bad id:", rec.Code)
	}
	rec := botReq(t, "GET", "/api/ffc/bot/owner_checks?refs=R-12,13", "", testBotKey, "127.0.0.1:5")
	if rec.Code != 200 || len(f.refs) != 2 || f.refs[0] != 12 || f.refs[1] != 13 || !strings.Contains(rec.Body.String(), `"state":"connected"`) {
		t.Fatal(rec.Code, rec.Body.String(), f.refs)
	}
	if strings.Contains(rec.Body.String(), `"ip`) {
		t.Fatal("no ip field:", rec.Body.String())
	}
	if rec := botReq(t, "GET", "/api/ffc/bot/owner_checks?refs=", "", testBotKey, "127.0.0.1:5"); rec.Code != 400 {
		t.Fatal("no refs:", rec.Code)
	}
}

package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFFCRestoreFCPage(t *testing.T) {
	defer func(enabled bool) { selfRestoreEnabled = enabled }(selfRestoreEnabled)
	selfRestoreEnabled = true

	rec := httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("GET", "/ffc/restore_fc", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatal(rec.Code, rec.Header())
	}
	for _, want := range []string{
		`"/api/ffc/restore_fc"`, "textContent", "friend_code", "ingame_name",
		"Fix error 60000 - restore your friend code", "Getting error 60000?",
		"Your old friend code (12 digits, two groups of 6, for example 123456 789012. Dashes and spaces are optional.)",
		`placeholder="123456 789012"`, "fmtFC(res.d.friend_code)", `d.slice(0,6)+" "+d.slice(6)`,
		"Your in-game name, just as the game shows it.",
		`autocapitalize="off" autocorrect="off" spellcheck="false"`, `id="n-ja"`, `"/api/ffc/crosscode?code="`, `id="cc"`, "1. Get your old friend code back", "2. Get a code for friends with the other game", "2. 別バージョンの友だち用コードを作成", `href="/ffc/crossplay#ja"`, "変換する", "ゲーム内の名前", "ともだちコードを復旧する",
		"Restore my friend code", "Working...",
		"Done! Your friend code is now ", ". Go back to the game and connect again.",
		"That didn't work. Please check:\\n",
		"- the friend code is the one from your OLD server, all 12 digits;\\n",
		"- your in-game name is exactly as it is on your save;\\n",
		"- you have logged in on this server once before restoring;\\n",
		"- you waited a minute after logging in, then tried again.\\n",
		"Still stuck? Message \"+OWNER+\" in our Discord: ",
		"Can't reach the server right now. Please try again in a minute.",
		"https://discord.gg/Qrtjxj4", `createElement("a")`, "noopener noreferrer",
	} {
		if !strings.Contains(body, want) {
			t.Fatal("missing", want)
		}
	}
	// The failure path must never show the server's own error code/reason to the player.
	for _, bad := range []string{"Could not restore:", "res.d.error", "res.d&&res.d.error"} {
		if strings.Contains(body, bad) {
			t.Fatal("has", bad)
		}
	}
	// The failure message echoes no player data: showFailure takes no arguments and reads neither the form
	// fields nor the response body.
	fail := body[strings.Index(body, "function showFailure(){"):strings.Index(body, `form.addEventListener("submit"`)]
	for _, bad := range []string{"getElementById(\"fc\")", "getElementById(\"sn\")", ".value", "res.d", "fmtFC"} {
		if strings.Contains(fail, bad) {
			t.Fatal("failure message echoes player data:", bad)
		}
	}
	// No external resources other than the one Discord link, which is a player-clicked navigation target built
	// as a real <a> via DOM calls (never innerHTML) - not an auto-loaded resource.
	for _, bad := range []string{"http://", "<script src", "<link", "innerHTML", "<img"} {
		if strings.Contains(body, bad) {
			t.Fatal("has", bad)
		}
	}
	// Category messages (ops 2026-12-05): one per category, each with its next step; the reference code is only
	// shown after checking it is R-<digits>, and no form field is read back.
	for _, want := range []string{
		`cat==="not_found"`, `cat==="check_code"`, `cat==="needs_admin"`,
		"We couldn't find a recent connection with that in-game name. Connect from the game first (you'll get error ",
		"60000), then come back within 24 hours. Check that the name is just as the game shows it.\\n",
		"Already played a match or already restored? Message \"+OWNER+\" in our Discord: ",
		"That friend code doesn't look right. Check all 12 digits of your OLD friend code as shown in the game.",
		"Still stuck? Message \"+OWNER+\" in our Discord with this code: ",
		"This one needs \"+OWNER+\" to finish it. Your request is saved as \"+r+\". Message \"+OWNER+\" in our Discord with that ",
		"This one needs \"+OWNER+\" to finish it. Message \"+OWNER+\" in our Discord: ",
		`/^R-[0-9]+$/.test(ref)`,
		// Batch 24 (owner's text).
		`cat==="already_restored_save"`,
		`cat==="rate_limited"`, "Wait 20 minutes, then try once more.", " rate_limited:\"", // batch 137
		"This save already has its old friend code. If the game still shows error 60000, message \"+OWNER+\" in our Discord with your R-code",
		"Each save is restored once. Have more than one old save?",
		"showCategory(res.d.category,res.d.ref))){showFailure()}",
	} {
		if !strings.Contains(body, want) {
			t.Fatal("missing", want)
		}
	}
	cat := body[strings.Index(body, "function showCategory("):strings.Index(body, `form.addEventListener("submit"`)]
	for _, bad := range []string{"getElementById(\"fc\")", "getElementById(\"sn\")", ".value", "res.d", "innerHTML"} {
		if strings.Contains(cat, bad) {
			t.Fatal("category message echoes player data:", bad)
		}
	}
	if !strings.Contains(body, sourceFooterHTML()) {
		t.Fatal("no source footer")
	}
	if n := strings.Count(strings.Replace(body, sourceFooterHTML(), "", 1), "https://"); n != 1 {
		t.Fatalf("expected exactly one https:// (the Discord link), got %d", n)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("expected X-Frame-Options: DENY on a page that takes input")
	}

	rec = httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("HEAD", "/ffc/restore_fc", nil))
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") == "" {
		t.Fatal("head", rec.Code, rec.Body.Len())
	}

	rec = httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("POST", "/ffc/restore_fc", nil))
	if rec.Code != 405 {
		t.Fatal("post", rec.Code)
	}
}

// R6: off by default (the zero value of selfRestoreEnabled), the page and the endpoint both 404 - not some other
// status that would reveal the feature exists but is disabled.
func TestFFCRestoreFCKillSwitch(t *testing.T) {
	defer func(enabled bool) { selfRestoreEnabled = enabled }(selfRestoreEnabled)
	selfRestoreEnabled = false

	rec := httptest.NewRecorder()
	HandleFFCRestoreFCPage(rec, httptest.NewRequest("GET", "/ffc/restore_fc", nil))
	if rec.Code != 404 {
		t.Fatalf("page: expected 404 while disabled, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	HandleFFCSelfRestoreFC(rec, httptest.NewRequest("POST", "/api/ffc/restore_fc", strings.NewReader(`{"friend_code":"1234-5678-9012","ingame_name":"Nate"}`)))
	if rec.Code != 404 {
		t.Fatalf("endpoint: expected 404 while disabled, got %d", rec.Code)
	}
}

// Batch 28 (owner: "Instead of a mod it has to be specifically me"; "My username is @totomam not @toto"): the page
// names the owner (config.xml ownerContactName, default @totomam) instead of a mod, as a JS string put in with
// createTextNode; a configured name is JSON-quoted (no way out of the string or into HTML).
func TestBatch28RestorePageOwner(t *testing.T) {
	defer func(enabled bool, owner string) { selfRestoreEnabled, ownerContactName = enabled, owner }(selfRestoreEnabled, ownerContactName)
	selfRestoreEnabled = true
	get := func() string {
		rec := httptest.NewRecorder()
		HandleFFCRestoreFCPage(rec, httptest.NewRequest("GET", "/ffc/restore_fc", nil))
		return rec.Body.String()
	}
	body := get()
	if !strings.Contains(body, `var OWNER="@totomam";`) || strings.Contains(body, "{{OWNER_CONTACT}}") || strings.Contains(body, "<@") {
		t.Fatal("owner contact missing")
	}
	low := strings.ToLower(body)
	for _, bad := range []string{"a mod", "ask a mod", "mods", "post that code", "toto (", "ask for help in our discord"} {
		if strings.Contains(low, bad) {
			t.Fatal("still says", bad)
		}
	}
	if n := strings.Count(body, "\"+OWNER+\" in our Discord"); n < 5 {
		t.Fatal("owner named", n, "times")
	}
	ownerContactName = `x"</script><b>`
	if body := get(); !strings.Contains(body, `var OWNER="x\"\u003c/script\u003e\u003cb\u003e";`) || strings.Contains(body, "</script><b>") {
		t.Fatal("owner name not quoted")
	}
	ownerContactName = ""
	if body := get(); !strings.Contains(body, `var OWNER="@totomam";`) {
		t.Fatal("empty name: no default")
	}
}

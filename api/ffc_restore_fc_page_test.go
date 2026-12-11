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
		"Your in-game name (exactly as it appears in the game, capital letters included)",
		"Restore my friend code", "Working...",
		"Done! Your friend code is now ", ". Go back to the game and connect again.",
		"That didn't work. Please check:\\n",
		"- the friend code is the one from your OLD server, all 12 digits;\\n",
		"- your in-game name is exactly as it is on your save;\\n",
		"- you have logged in on this server once before restoring;\\n",
		"- you waited a minute after logging in, then tried again.\\n",
		"Still stuck? Ask for help in our Discord: ",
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
		"60000), then come back within 24 hours. Check the name's spelling and capital letters.\\n",
		"Already played a match or already restored? Ask for help in our Discord: ",
		"That friend code doesn't look right. Check all 12 digits of your OLD friend code as shown in the game.",
		"Still stuck? Message us on Discord with this code: ",
		"This one needs a mod to finish it. Your request is saved as \"+r+\". Post that code in our Discord or ask a mod ",
		"This one needs a mod to finish it. Ask a mod in our Discord: ",
		`/^R-[0-9]+$/.test(ref)`,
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

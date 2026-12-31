package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 14 ownership checks: /restore check (batch 16; was /restore-review action:Check) against the fake game server and fake Discord
// of restore_test.go. No DMs, steps edited in place, mod gate, nothing mod-only in the public post.

// withoutCheckReads drops the ownership-check reads (batch 14) the restore commands now make next to their own calls.
func withoutCheckReads(reqs []string) []string {
	var out []string
	for _, r := range reqs {
		// Batch 54: the own-restore check reads the mod's profiles too.
		if !strings.HasPrefix(r, "GET /api/ffc/bot/owner_checks") && !strings.HasPrefix(r, "GET /api/ffc/bot/profiles") &&
			!strings.HasPrefix(r, "GET /api/ffc/bot/restore_reviews") { // the prompt's reason (restoreReason)
			out = append(out, r)
		}
	}
	return out
}

func userOpt(name, id string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionUser, Value: id}
}

// noDM: nothing went to a DM channel (users/@me/channels creates one).
func noDM(t *testing.T, calls []discordCall) {
	t.Helper()
	for _, c := range calls {
		if strings.Contains(c.Path, "/users/@me/channels") {
			t.Fatal("DM channel opened:", c)
		}
	}
}

// waitFor polls fd until a call's text contains want (the watcher runs in its own goroutine).
func waitFor(t *testing.T, fd *fakeDiscord, want string) []discordCall {
	t.Helper()
	var seen []discordCall
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		seen = append(seen, fd.take()...)
		if strings.Contains(sentText(seen), want) {
			return seen
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never sent %q: %s", want, sentText(seen))
	return nil
}

func TestRestoreCheck(t *testing.T) {
	saved := ownerPollEvery
	ownerPollEvery = 10 * time.Millisecond
	defer func() { ownerPollEvery = saved }()
	b, fd, fs := restoreTestBot(t)
	exp := time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)
	mod := member(testMod, testModRole)
	check := func(m *discordgo.Member, guild string, opts ...*discordgo.ApplicationCommandInteractionDataOption) {
		all := append([]*discordgo.ApplicationCommandInteractionDataOption{strOpt("ref", "R-12")}, opts...)
		b.onInteraction(b.s, slash(guild, m, "restore", subOpt("check", all...)))
	}

	// Not a mod (of the server it is run in): refused before the game server.
	check(member("111"), testMain, intOpt("profile", 1900000001), userOpt("player", "111"))
	check(member("111"), testOff, intOpt("profile", 1900000001), userOpt("player", "111"))
	if reqs := fs.take(); len(reqs) != 0 {
		t.Fatal("non-mod reached the server:", reqs)
	}
	fd.take()
	// Missing player.
	check(mod, testMain, intOpt("profile", 1900000001))
	if out := sentText(fd.take()); !strings.Contains(out, "Pick the save in `profile:`") {
		t.Fatal(out)
	}

	fs.answers["/api/ffc/bot/owner_check/start"] = answer(200, `{"check_id":8,"kind":"restore","profile_id":1900000001,"challenge_code":"9991-0000-0002","expires_at":"`+exp+`"}`)
	fs.answers["/api/ffc/bot/owner_check/status"] = answer(200, `{"check_id":8,"state":"pending"}`)
	check(mod, testMain, intOpt("profile", 1900000001), userOpt("player", "111"))
	calls := waitFor(t, fd, "Posted the steps")
	noDM(t, calls)
	reqs := fs.take()
	if len(reqs) < 1 || !strings.Contains(reqs[0], `"kind":"restore"`) || !strings.Contains(reqs[0], `"mod_id":"`+testMod+`"`) ||
		!strings.Contains(reqs[0], `"discord_id":"111"`) || !strings.Contains(reqs[0], `"ref":12`) {
		t.Fatal(reqs)
	}
	var public string
	for _, c := range calls {
		if c.Method == "POST" && strings.Contains(c.Path, "/channels/public/messages") {
			public = c.Body
		}
	}
	if !strings.Contains(public, "999100 000002") || !strings.Contains(public, "R-12") || !strings.Contains(public, `"users":["111"]`) {
		t.Fatal("public post:", public)
	}
	if strings.Contains(public, "1900000001") || strings.Contains(public, "123456 789012") {
		t.Fatal("mod-only data in the public post:", public)
	}
	if posts := modLogPosts(calls); len(posts) != 1 || strings.Contains(posts[0], "1900000001") {
		t.Fatal("mod log:", posts)
	}
	// The console connects (stuck in 60000): the public post is edited, without a ping.
	fs.mu.Lock()
	fs.answers["/api/ffc/bot/owner_check/status"] = answer(200, `{"check_id":8,"state":"connected","login_count":1}`)
	fs.mu.Unlock()
	calls = waitFor(t, fd, "Your console connected")
	for _, c := range calls {
		if c.Method == "PATCH" && strings.Contains(c.Path, "/channels/public/messages/1") && !strings.Contains(c.Body, `"parse":[]`) {
			t.Fatal("edit may ping:", c.Body)
		}
	}
	fs.mu.Lock()
	fs.answers["/api/ffc/bot/owner_check/status"] = answer(200, `{"check_id":8,"state":"verified"}`)
	fs.mu.Unlock()
	waitFor(t, fd, "was added in the game")

	// Server refusals map to the restore texts.
	fs.answers["/api/ffc/bot/owner_check/start"] = answer(409, `{"error":"not_a_candidate"}`)
	check(mod, testMain, intOpt("profile", 5), userOpt("player", "111"))
	if out := sentText(fd.take()); !strings.Contains(out, "isn't one of R-12's saves") {
		t.Fatal(out)
	}
	fs.answers["/api/ffc/bot/owner_check/start"] = answer(409, `{"error":"too_many_checks"}`)
	check(mod, testMain, intOpt("profile", 1900000001), userOpt("player", "111"))
	if out := sentText(fd.take()); !strings.Contains(out, "has 5 checks open") {
		t.Fatal(out)
	}
	fs.answers["/api/ffc/bot/owner_check/start"] = nil // older server: 404 without a code
	check(mod, testMain, intOpt("profile", 1900000001), userOpt("player", "111"))
	if out := sentText(fd.take()); !strings.Contains(out, "can't do this yet") || strings.Contains(out, "batch") {
		t.Fatal(out)
	}
	fs.take()
}

func TestRestoreCheckExpires(t *testing.T) {
	saved := ownerPollEvery
	ownerPollEvery = 10 * time.Millisecond
	defer func() { ownerPollEvery = saved }()
	b, fd, fs := restoreTestBot(t)
	exp := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	fs.answers["/api/ffc/bot/owner_check/start"] = answer(200, `{"check_id":8,"kind":"restore","profile_id":1900000001,"challenge_code":"9991-0000-0002","expires_at":"`+exp+`"}`)
	fs.answers["/api/ffc/bot/owner_check/status"] = answer(200, `{"check_id":8,"state":"expired"}`)
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "restore", subOpt("check", strOpt("ref", "R-12"),
		intOpt("profile", 1900000001), userOpt("player", "111"))))
	noDM(t, waitFor(t, fd, "ended without seeing your console"))
}

func TestRestoreReviewsShowChecks(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`) // batch 54: the own-restore check
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, reviewsJSON)
	fs.answers["/api/ffc/bot/owner_checks"] = answer(200, `{"checks":[
		{"check_id":9,"kind":"restore","discord_id":"111","profile_id":1900000001,"ref":"R-12","state":"connected","login_count":2,"presented_old":true},
		{"check_id":8,"kind":"restore","discord_id":"111","profile_id":1900000001,"ref":"R-12","state":"verified","friend_at":"2026-12-12T01:00:00Z"},
		{"check_id":7,"kind":"restore","discord_id":"222","profile_id":1900000002,"ref":"R-12","state":"expired"}]}`)
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "restore", subOpt("list")))
	reqs := fs.take()
	if len(reqs) != 2 || !strings.HasPrefix(reqs[1], "GET /api/ffc/bot/owner_checks") {
		t.Fatal(reqs)
	}
	calls := fd.take()
	checkPrivate(t, calls)
	out := sentText(calls)
	for _, want := range []string{"added the check code", "their console only connected, 2 times", "asked for the friend code they typed", "expired: nothing seen"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %q: %s", want, out)
		}
	}
	// The resolve prompt names the latest check of that candidate.
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "restore", subOpt("resolve", strOpt("ref", "R-12"), intOpt("profile", 1900000002))))
	if out := sentText(fd.take()); !strings.Contains(out, "Proof: check expired") { // batch 43: plain words
		t.Fatal(out)
	}
	fs.take()
	_ = http.StatusOK
}

package main

import (
	"strings"
	"testing"
)

// Batch 38 (owner-approved, 2026-12-15). Database tests (…Postgres) need FFCBOT_TEST_PG.

func TestBatch38RestoreResolveModsOnly(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/restore_review"] = answer(200, `{"ref":"R-12","request_id":13,"throwaway_profile_id":1900000001,"restored_profile_id":123456789,"friend_code":"1234-5678-9012"}`)
	fs.answers["/api/ffc/bot/owner_checks"] = answer(200, `{"checks":[]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	// Batch 54 (owner: "There are no owner and head mods, just mods"): only a non-mod is refused.
	player := member("5252")
	b.onInteraction(b.s, slash(testOff, player, "restore", subOpt("resolve", strOpt("request", "R-12"), intOpt("save", 1900000001))))
	b.onInteraction(b.s, button(testOff, player, rrvNow("rrv:resolve:12:1900000001:5252")))
	b.onInteraction(b.s, button(testOff, player, b17Prefix+"rr:12:1900000001"))
	out := sentText(fd.take())
	if strings.Count(out, "Only members with the") != 3 || strings.Contains(out, "rrv:resolve") {
		t.Fatal(out)
	}
	for _, r := range fs.take() {
		if strings.Contains(r, "/api/ffc/bot/restore_review") {
			t.Fatal("a player's resolve reached the game server:", r)
		}
	}
	plain := member("5151", testModRole) // a mod of the offshoot only (no roles in the main server): now gets the confirm
	b.onInteraction(b.s, slash(testOff, plain, "restore", subOpt("resolve", strOpt("request", "R-12"), intOpt("save", 1900000001))))
	if out := sentText(fd.take()); !strings.Contains(out, "rrv:resolve:12:1900000001:5151") {
		t.Fatal(out)
	}
	fs.take()
	// Dismiss stays open to every mod.
	fs.answers["/api/ffc/bot/restore_review/dismiss"] = answer(200, `{}`)
	b.onInteraction(b.s, slash(testOff, plain, "restore", subOpt("dismiss", strOpt("request", "R-14"))))
	if out := sentText(fd.take()); strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	// A main-server mod gets the confirm and can resolve.
	head := member(testMod, testModRole)
	b.onInteraction(b.s, slash(testMain, head, "restore", subOpt("resolve", strOpt("request", "R-12"), intOpt("save", 1900000001))))
	if out := sentText(fd.take()); !strings.Contains(out, "rrv:resolve:12:1900000001:"+testMod) {
		t.Fatal(out)
	}
	fs.take()
	b.onInteraction(b.s, button(testMain, head, rrvNow("rrv:resolve:12:1900000001:"+testMod)))
	n := 0
	for _, r := range fs.take() {
		if strings.HasPrefix(r, "POST /api/ffc/bot/restore_review ") {
			n++
		}
	}
	if n != 1 {
		t.Fatal("head mod's resolve:", n)
	}
	fd.take()
}

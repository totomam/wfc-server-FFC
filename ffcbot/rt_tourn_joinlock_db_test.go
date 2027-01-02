package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// RT (tournaments): /tournament join and the bracket post's Sign up button (any member, no cooldown) called the game
// server (Profiles, the ban list) while holding the bot-wide b.mu. With the game server slow (10 s client timeout),
// every press froze all match reports, buttons and the tick for up to 10 s. Batch 36: the calls run outside it.
func TestRTTournJoinHoldsGlobalLockDuringAPIPostgres(t *testing.T) {
	b, rd, fs, s := b17cBot(t)
	ctx := context.Background()
	b.onInteraction(b.s, tCreate(b, testOff, member("9", testModRole), tConf("Cup", FormatSwiss, 1)))
	tr, err := s.ActiveTournament(ctx, testOff)
	if err != nil || tr == nil {
		t.Fatal(err, sent17(rd.take()))
	}
	lockedDuringAPI := false
	check := func(inner func(http.ResponseWriter)) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			if b.mu.TryLock() {
				b.mu.Unlock()
			} else {
				lockedDuringAPI = true
			}
			inner(w)
		}
	}
	fs.mu.Lock()
	fs.answers["/api/ffc/bot/profiles"] = check(fs.answers["/api/ffc/bot/profiles"])
	fs.answers["/api/ffc/bot/banned"] = check(answer(200, `{"banned":[]}`))
	fs.mu.Unlock()
	rd.take()
	b.onInteraction(b.s, button(testOff, member("1001"), b17Prefix+"sj:"+itoa64(tr.ID)))
	if lockedDuringAPI {
		t.Fatal("BUG: b.mu (the bot-wide lock) is held while the game server is asked for the joining player's profiles")
	}
	if out := sent17(rd.take()); !strings.Contains(out, "You're in **Cup**") {
		t.Fatal(out)
	}
	if ps, _ := s.Players(ctx, tr.ID); len(ps) != 1 {
		t.Fatal("not joined", ps)
	}
}

package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Linking another game says what the player is now: nobody who is Ranked reads that they are Casual.
func TestLinkedSaysTheChoicePostgres(t *testing.T) {
	b, fd, fs, s := modesBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"}]}`)
	cfg := *b.cfg()
	cfg.Guilds[0].LinksChannel, cfg.AnnounceLinks = "links", true
	b.cfgp.Store(&cfg)
	post := func() string {
		t.Helper()
		fd.take()
		b.announceLink(ctx, LinkRequest{RequestID: 9, DiscordID: "111", GuildID: testMain, ProfileID: 5})
		out := sentText(fd.take())
		if !strings.Contains(out, "linked **Nate**") {
			t.Fatalf("no post: %s", out)
		}
		return out
	}
	check := func(when, want, not string) {
		t.Helper()
		for where, text := range map[string]string{"private answer": b.linkedText(ctx, "111", "Nate")} {
			if want != "" && !strings.Contains(text, want) || strings.Contains(text, not) {
				t.Errorf("%s, %s: %s", when, where, text)
			}
		}
	}
	if out := post(); strings.Contains(out, "You're") { // everybody reads the post
		t.Error(out)
	}
	check("never chose", "You're **Casual** now", "You're **Ranked**")
	if err := s.SetMode(ctx, "111", true, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	check("Ranked", "You're **Ranked**", "Casual")
	modesOn(b, false)
	check("switched off", "", "Ranked")
}

// A Ranked player who joined a server later gets the role there when they open their settings; nobody else does.
func TestRankedRoleInALaterServerPostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	if _, err := s.pool.Exec(ctx, `DELETE FROM member_modes`); err != nil {
		t.Fatal(err)
	}
	modesOn(b, true)
	if err := s.SetMeta(ctx, rankedRoleKey+testOff, "7"); err != nil {
		t.Fatal(err)
	}
	rd.set("GET /api/v9/guilds/"+testOff+"/roles", 200, `[{"id":"7","name":"Ranked"}]`)
	open := func(roles ...string) int {
		t.Helper()
		rd.take()
		b.onInteraction(b.s, slash(testOff, member("111", roles...), "settings"))
		out := sentText(rd.take())
		if !strings.Contains(out, "Matches: **") {
			t.Fatalf("no settings card: %s", out)
		}
		return strings.Count(out, "PUT /api/v9/guilds/"+testOff+"/members/111/roles/7 ")
	}
	if n := open(); n != 0 {
		t.Errorf("a Casual player got the role %d times", n)
	}
	if err := s.SetMode(ctx, "111", true, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 1 {
		t.Errorf("a Ranked player without the role: %d", n)
	}
	if n := open("7"); n != 0 {
		t.Errorf("a Ranked player who has it: %d", n)
	}
}

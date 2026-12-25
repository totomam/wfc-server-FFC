package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Batch 149 (owner): nobody else sees the XP of a hidden player, because their playtime can be worked out from it. The /profile card
// is public, so it is private there for the player's own call too; More stats answers privately and shows it to them.
func TestHiddenPlayersXPPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/playtime"] = answer(200, fmt.Sprintf(`{"all":{"active_s":7200},"last_7_days":{"active_s":7200},"days":{"%s":7200}}`,
		b.now().Add(-6*time.Hour).In(dstNY).Format("2006-01-02")))
	card := func(viewer string) string {
		t.Helper()
		b.onInteraction(b.s, slash(testMain, member(viewer), "profile", userOpt("player", "111")))
		return sentText(fd.take())
	}
	more := func(viewer string) string {
		t.Helper()
		b.onInteraction(b.s, button(testMain, member(viewer), morePrefix+"111"))
		return sentText(fd.take())
	}
	shown := func(out string) bool { return strings.Contains(out, "XP to Level") }
	private := func(out string) bool {
		return strings.Contains(out, "XP private") && !shown(out) && !strings.Contains(out, "▰") && !strings.Contains(out, "▱") && !strings.Contains(out, " 72 XP")
	}
	for viewer, out := range map[string]string{"222 card": card("222"), "111 card": card("111"), "222 more": more("222"), "111 more": more("111")} {
		if !shown(out) || strings.Contains(out, "XP private") {
			t.Errorf("not hidden, %s: %s", viewer, out)
		}
	}
	if err := s.SetSettings(ctx, "111", MemberSettings{HideBoard: true, Reminders: true}); err != nil {
		t.Fatal(err)
	}
	for viewer, out := range map[string]string{"333 card": card("333"), "444 card": card("444"), "222 more": more("222")} {
		if !private(out) || !strings.Contains(out, "Level 1") {
			t.Errorf("hidden, %s: %s", viewer, out)
		}
	}
	b2, fd2, fs2, s2 := dbBot(t) // /profile has a limit of one per person in 10 s
	fs2.answers["/api/ffc/bot/playtime"] = fs.answers["/api/ffc/bot/playtime"]
	if err := s2.SetSettings(ctx, "111", MemberSettings{HideBoard: true, Reminders: true}); err != nil {
		t.Fatal(err)
	}
	b2.onInteraction(b2.s, slash(testMain, member("111"), "profile"))
	if out := sentText(fd2.take()); !private(out) || !strings.Contains(out, "Level 1") {
		t.Errorf("hidden, their own card: %s", out)
	}
	if err := s.SetSettings(ctx, "111", MemberSettings{HideBoard: true, Reminders: true}); err != nil {
		t.Fatal(err)
	}
	if out := more("111"); !shown(out) || !strings.Contains(out, "72 XP") || !strings.Contains(out, "Playtime: 2.0 h") {
		t.Errorf("their own More stats: %s", out)
	}
}

func TestHideXPCard(t *testing.T) {
	for _, level := range []int{3, MaxRank} {
		h := ProfileCard{Name: "Nate", Level: level, XP: 365, HideXP: true, Rating: 1032}.Headline()
		if !strings.HasPrefix(h, fmt.Sprintf("**Level %d** · XP private\n", level)) || strings.Contains(h, "%") || strings.Contains(h, "Playtime") || !strings.Contains(h, "**Rating 1032**") {
			t.Errorf("level %d: %s", level, h)
		}
	}
}

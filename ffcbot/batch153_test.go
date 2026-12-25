package main

import (
	"context"
	"fmt"
	"testing"
)

// Batch 153: a friend code that is the same in both versions of the game belongs to the version the game server names.
func TestCodeSameInBothVersionsPostgres(t *testing.T) {
	var twins []uint32
	for pid := uint32(600000000); len(twins) < 3; pid++ {
		if friendCodeFor(pid, gameEnglish) == friendCodeFor(pid, gameJapanese) {
			twins = append(twins, pid)
		}
	}
	code := func(i int) string { return friendCodeFor(twins[i], gameEnglish) }
	const us, jp = 600000101, 600000201
	usCode, jpCode := friendCodeFor(us, gameEnglish), friendCodeFor(jp, gameJapanese)

	if _, g := codeVersion(code(0)); g != "" {
		t.Fatalf("guessed %q", g)
	}
	if got := codeFor(code(0), jpCode); got != jpCode {
		t.Errorf("a viewer whose game isn't known: %s changed to %s", jpCode, got)
	}

	b, _, fs, _ := dbBot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, fmt.Sprintf(`{"profiles":[{"profile_id":%d,"discord_id":"1","friend_code":%q,"game":"VDEJ"},
		{"profile_id":%d,"discord_id":"2","friend_code":%q,"game":"VDEE"},{"profile_id":%d,"discord_id":"3","friend_code":%q}]}`,
		twins[0], code(0), twins[1], code(1), twins[2], code(2)))
	if _, err := b.api.Profiles(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{gameJapanese, gameEnglish, ""} { // the third: a server that doesn't say it
		if _, g := codeVersion(code(i)); g != want {
			t.Errorf("player %d: %q, want %q", i, g, want)
		}
	}
	if got := codeFor(code(0), usCode); got != friendCodeFor(us, gameJapanese) {
		t.Errorf("the Japanese player is shown %s", got)
	}
	if got := codeFor(code(0), jpCode); got != jpCode {
		t.Errorf("the Japanese player is shown %s for another Japanese player", got)
	}
	if got := codeFor(code(1), jpCode); got != friendCodeFor(jp, gameEnglish) {
		t.Errorf("the US player is shown %s", got)
	}
}

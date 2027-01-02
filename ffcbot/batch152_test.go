package main

import (
	"strings"
	"testing"
	"time"
)

// Batch 152: a friend code is shown as the player who has to add it needs it.
func TestCodesAcrossVersions(t *testing.T) {
	const us1, us2, jp, jp2 = 600000101, 600000102, 600000201, 600000202
	c := func(pid uint32, g string) string { return friendCodeFor(pid, g) }
	for _, w := range []struct{ viewer, code, want string }{
		{c(us1, gameEnglish), c(us2, gameEnglish), c(us2, gameEnglish)},
		{c(us1, gameEnglish), c(jp, gameJapanese), c(jp, gameEnglish)},
		{c(jp, gameJapanese), c(us1, gameEnglish), c(us1, gameJapanese)},
		{c(jp, gameJapanese), c(jp2, gameJapanese), c(jp2, gameJapanese)},
		{"", c(jp, gameJapanese), c(jp, gameJapanese)}, // not linked: nothing to go by
		{c(us1, gameEnglish), "", ""},
		{c(us1, gameEnglish), "999999999999", "999999999999"},
		{fmtFC(c(us1, gameEnglish)), fmtFC(c(jp, gameJapanese)), c(jp, gameEnglish)}, // with the space
	} {
		if got := codeFor(w.viewer, w.code); got != w.want {
			t.Errorf("%q for %q: %q, want %q", w.code, w.viewer, got, w.want)
		}
	}

	tr := &Tournament{ID: 3, Name: "Cup", BestOf: 3}
	m := &TMatch{State: TMPlayable, A: "1", B: "2"}
	txt := PairingText(tr, m, map[string]string{"1": c(us1, gameEnglish), "2": c(jp, gameJapanese)})
	if !strings.Contains(txt, "<@1> `"+fmtFC(c(us1, gameJapanese))+"` · <@2> `"+fmtFC(c(jp, gameEnglish))+"`") {
		t.Error(txt)
	}

	// A player with both versions keeps the plain code for a friend of either.
	both := []Profile{{Name: "U", FriendCode: c(us1, gameEnglish)}, {Name: "J", FriendCode: c(jp2, gameJapanese)}}
	theirs := []Profile{{Name: "Yuki", FriendCode: c(jp, gameJapanese)}}
	if out := FriendCodesText("Yuki", theirs, both); !strings.Contains(out, "**Yuki**: `"+fmtFC(c(jp, gameJapanese))+"`") ||
		!strings.Contains(out, "U `"+fmtFC(c(us1, gameJapanese))+"` · J `"+fmtFC(c(jp2, gameJapanese))+"`") {
		t.Error(out)
	}
	if out := FriendCodesText("Yuki", theirs, both[:1]); !strings.Contains(out, "**Yuki**: `"+fmtFC(c(jp, gameEnglish))+"`") {
		t.Error(out)
	}
	if theirs[0].FriendCode != c(jp, gameJapanese) {
		t.Error("the caller's list was changed")
	}

	e := LFBEntry{DiscordID: "1", Name: "Yuki", FriendCode: c(jp, gameJapanese), Since: time.Unix(0, 0)}
	if l := LFBLine(e, "Yuki"); !strings.Contains(l, "`"+fmtFC(c(jp, gameJapanese))+"` (Japanese game; US game: `"+fmtFC(c(jp, gameEnglish))+"`)") {
		t.Error(l)
	}
	e.FriendCode = c(us1, gameEnglish)
	if l := LFBLine(e, "Yuki"); !strings.Contains(l, "`"+fmtFC(c(us1, gameEnglish))+"` (US game; Japanese game: `"+fmtFC(c(us1, gameJapanese))+"`)") {
		t.Error(l)
	}
}

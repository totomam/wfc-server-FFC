package main

import (
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestBothCodes(t *testing.T) {
	const pid = uint32(1234567)
	us := friendCodeFor(pid, gameEnglish)
	jp := friendCodeFor(pid, gameJapanese)
	if us == "" || jp == "" || us == jp {
		t.Fatalf("bad codes us=%q jp=%q", us, jp)
	}
	for _, own := range []string{us, jp, fmtFC(us)} {
		if a, b, ok := bothCodes(own); !ok || a != us || b != jp {
			t.Fatalf("%q: %q %q %v", own, a, b, ok)
		}
	}
	if _, _, ok := bothCodes("999999999999"); ok {
		t.Fatal("codes for something neither version shows")
	}
}

// /code and My friend code: one line per version while battles between the versions are on; off or unreadable: only the own code.
func TestCodeBothVersions(t *testing.T) {
	b, fd, fs := b17Bot(t)
	us, jp := friendCodeFor(5, gameEnglish), friendCodeFor(5, gameJapanese)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1","name":"Ren","friend_code":"`+us+`"}]}`)
	both := "**Ren**\\nUS game: `" + fmtFC(us) + "`\\nJapanese game: `" + fmtFC(jp) + "`\\n-# You must add each other."
	for _, c := range []struct {
		code       int
		body, want string
	}{{200, `{"cross_region":true}`, both}, {200, `{"cross_region":false}`, "**Ren**: `" + fmtFC(us) + "`"}, {500, `{}`, "**Ren**: `" + fmtFC(us) + "`"}} {
		fs.answers["/api/ffc/online"] = answer(c.code, c.body)
		for _, i := range []*discordgo.InteractionCreate{slash(testMain, member("1"), "code"), slash(testMain, member("1"), "crosscode"), button(testMain, member("1"), "ux:p:code")} {
			b.cool.Reset()
			b.onInteraction(b.s, i)
			if out := b55Calls(fd.take()); !strings.Contains(out, c.want) || strings.Contains(out, fmtFC(jp)) != (c.want == both) {
				t.Errorf("%s: %s", c.body, out)
			}
		}
	}
	// No game: the button.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "code"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "ux:p:link") {
		t.Error(out)
	}
}

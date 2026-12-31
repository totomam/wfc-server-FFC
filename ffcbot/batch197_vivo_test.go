package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// The person who used /vivo turns the public card, several times in a row; anybody else gets a private copy that turns in place.
func TestVivoCardTurnsForItsOwner(t *testing.T) {
	b, fd, _ := b17Bot(t)
	by := func(user string) *discordgo.Message {
		return &discordgo.Message{InteractionMetadata: &discordgo.MessageInteractionMetadata{User: &discordgo.User{ID: user}}}
	}
	private := by("7")
	private.Flags = discordgo.MessageFlagsEphemeral
	press := func(user string, m *discordgo.Message, id string, values ...string) string {
		i := button(testMain, member(user), id)
		if len(values) > 0 {
			i = selectMenu(testMain, member(user), id, false, values...)
		}
		i.Message = m
		b.onInteraction(b.s, i)
		calls := fd.take()
		if len(calls) != 1 {
			t.Fatalf("%s: %d calls", id, len(calls))
		}
		return sentText(calls)
	}
	idOf := func(out, action string) string {
		id := regexp.MustCompile(`vivo:` + action + `:[^"]*`).FindString(out)
		if id == "" {
			t.Fatalf("no %s in %s", action, out)
		}
		return id
	}
	turned := func(out string, public bool) {
		t.Helper()
		if !strings.Contains(out, `"type":7`) || !strings.Contains(out, `"attachments":[]`) || strings.Contains(out, `"flags":64`) == public {
			t.Fatal(out)
		}
	}

	out := press("5", by("5"), "vivo:rank:1:20:silver_arms", "5")
	turned(out, true)
	out = press("5", by("5"), idOf(out, "fossil"), "silver_legs")
	turned(out, true)
	if !strings.Contains(out, "**Rank 5** · Silver fossil (legs)") || !strings.Contains(out, "attachment://model.png") {
		t.Fatal(out)
	}
	out = press("5", by("5"), idOf(out, "skills"))
	turned(out, true)
	if !strings.Contains(out, "Rank 5 · Silver fossil (legs)") || strings.Contains(out, "model.png") || !strings.Contains(out, `filename="medal.png"`) {
		t.Fatal("rank and fossil lost, or the picture of the old page is still there:", out)
	}
	out = press("5", by("5"), idOf(out, "stats"))
	turned(out, true)
	if !strings.Contains(out, "**Rank 5** · Silver fossil (legs)") || !strings.Contains(out, `filename="model.png"`) {
		t.Fatal(out)
	}

	for _, m := range []*discordgo.Message{by("5"), {}, nil} { // another person's card, or nobody named
		out = press("7", m, "vivo:skills:1:5:silver_legs")
		if !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) || strings.Contains(out, `"attachments"`) {
			t.Fatal(out)
		}
	}
	out = press("7", private, idOf(out, "more"))
	turned(out, false)
	if !strings.Contains(out, "vivo:stats:1:5:silver_legs") {
		t.Fatal(out)
	}
}

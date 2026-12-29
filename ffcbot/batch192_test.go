package main

import (
	"strings"
	"testing"
)

// /vivo page: is optional, offers the three pages of the card and changes nothing for those who leave it out.
func TestVivoPageOption(t *testing.T) {
	if len(vivoCommand.Options) != 2 {
		t.Fatal(len(vivoCommand.Options), "options")
	}
	o := vivoCommand.Options[1]
	if o.Name != "page" || o.Required || len(o.Choices) != 3 || len(o.Description) > 100 {
		t.Fatalf("%+v", o)
	}
	for k, want := range []string{"stats", "skills", "more"} {
		if o.Choices[k].Value != want {
			t.Errorf("choice %d: %v", k, o.Choices[k].Value)
		}
	}
}

// The public card opens on the page asked for; an unknown one, as from an old command list, gives Stats.
func TestVivoPagePublicPostgres(t *testing.T) {
	b, g, _, _ := b21Bot(t)
	b.cool.Reset()
	for user, c := range map[string]struct{ page, has, not string }{
		"1921": {"", `"custom_id":"vivo:stats:`, "Nightmare Combo"},
		"1922": {"skills", "Nightmare Combo", "Crit chance"},
		"1923": {"more", "Super evolution", "Nightmare Combo"},
		"1924": {"stats", "Crit chance", "Nightmare Combo"},
		"1925": {"nonsense", "Crit chance", "Nightmare Combo"},
	} {
		if c.page == "" {
			b.onInteraction(b.s, slash(testMain, member(user), "vivo", strOpt("name", "Gorgo")))
		} else {
			b.onInteraction(b.s, slash(testMain, member(user), "vivo", strOpt("name", "Gorgo"), strOpt("page", c.page)))
		}
		out := g.out21()
		if !strings.Contains(out, c.has) || strings.Contains(out, c.not) || strings.Contains(out, `"flags":64`) {
			t.Errorf("page %q: %.900s", c.page, out)
		}
	}
}

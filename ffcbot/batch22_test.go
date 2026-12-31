package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

// Batch 22 (owner: a tier choice on the looking-for-battle board and a vivosaur tier list): the pure parts.

func TestBatch22TierLabels(t *testing.T) {
	c := &Config{}
	if fmt.Sprint(c.Tiers()) != "[S+ S A B C D D* E F]" { // batch 23
		t.Fatal(c.Tiers())
	}
	if l, ok := c.TierLabel(" a "); !ok || l != "A" {
		t.Fatal(l, ok)
	}
	if _, ok := c.TierLabel("Z"); ok {
		t.Fatal("Z is no label")
	}
	if errs := ValidTierLabels(DefaultTierLabels); len(errs) != 0 {
		t.Fatal(errs)
	}
	if errs := ValidTierLabels([]string{"S+", "Top", "Meta picks", "1234567890123456"}); len(errs) != 0 {
		t.Fatal(errs)
	}
	for _, bad := range [][]string{
		{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K"}, // 11
		{"12345678901234567"}, // 17 characters
		{"@everyone"}, {"<@1>"}, {""}, {" S"}, {"A", "a"},
	} {
		if errs := ValidTierLabels(bad); len(errs) == 0 {
			t.Errorf("%q accepted", bad)
		}
	}
	c = &Config{Batch22: Batch22{TierLabels: []string{"S", "S"}, VivosaurNames: []string{"Aeros", "<@1>"}}}
	if errs := c.validateBatch22(); len(errs) != 2 {
		t.Fatal(errs)
	}
	c.TierLabels, c.VivosaurNames = []string{"S+", "S"}, []string{"Aeros", "Spinax", "T-Rex"}
	if errs := c.validateBatch22(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if l, ok := c.TierLabel("s+"); !ok || l != "S+" || fmt.Sprint(c.Tiers()) != "[S+ S]" {
		t.Fatal(l, ok)
	}
	// The example config loads with the new key.
	ex, err := LoadConfig("ffcbot.example.json")
	if err != nil || fmt.Sprint(ex.Tiers()) != "[S+ S A B C D D* E F]" {
		t.Fatal(err)
	}
}

func TestBatch22Sanitise(t *testing.T) {
	for in, want := range map[string]string{
		"  Mega   Ptera \n":                    "Mega Ptera",
		"<@123> Aeros":                         "123 Aeros",
		"@everyone":                            "everyone",
		"Spi​nax":                              "Spinax",
		"`T-Rex`":                              "T-Rex",
		"ABCDEFGHIJKLMNOPQRSTUVWXYZ abcdefghi": "ABCDEFGHIJKLMNOPQRSTUVWXYZ abcde",
		"   ":                                  "",
	} {
		if got := SanitizeVivoName(in); got != want || utf8.RuneCountInString(got) > vivoNameMax {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	if n := SanitizeVivoNote(strings.Repeat("ab ", 60)); utf8.RuneCountInString(n) > vivoNoteMax || strings.HasSuffix(n, " ") {
		t.Fatal(n)
	}
	for in, want := range map[string]string{
		"**Mono** <@222> fire\n": "Mono 222 fire",
		"@here S+ teams":         "here S+ teams",
		"__[x](http://y)__":      "xhttp://y",
		"  \t ":                  "",
		strings.Repeat("a", 50):  strings.Repeat("a", 40),
		"> # Big":                "Big",
	} {
		if got := SanitizeLFBTier(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestBatch22VivoMatches(t *testing.T) {
	names := []string{"Spinax", "Aeros", "Raeros", "Aerosaur"}
	cs := VivoMatches(names, map[string]string{"Aeros": "Aeros · S tier"}, nil, " AE")
	var got []string
	for _, c := range cs {
		got = append(got, c.Name+"="+fmt.Sprint(c.Value))
	}
	if fmt.Sprint(got) != "[Aeros · S tier=Aeros Aerosaur=Aerosaur Raeros=Raeros]" {
		t.Fatal(got)
	}
	var many []string
	for k := 0; k < 40; k++ {
		many = append(many, fmt.Sprintf("V%d", k))
	}
	if len(VivoMatches(many, nil, nil, "")) != 25 {
		t.Fatal("at most 25")
	}
}

func TestBatch22LFBTierText(t *testing.T) {
	since := time.Unix(1765569600, 0)
	e := LFBEntry{DiscordID: "1", Name: "Nate", FriendCode: "999100000123", Since: since, Tier: "A tier"}
	if got := LFBLine(e, "Nate"); got != "• **Nate** · `999100 000123` · wants: A tier · since <t:1765569600:R>\n" {
		t.Fatalf("%q", got)
	}
	e.Tier = ""
	if got := LFBLine(e, "Nate"); got != "• **Nate** · `999100 000123` · since <t:1765569600:R>\n" {
		t.Fatalf("%q", got)
	}
	if got := LFBPingText("Nate", "77", "A tier"); got != "**Nate** wants to battle (A tier)! <@&77> · friend code on the board" {
		t.Fatalf("%q", got)
	}
	if got := LFBPingText("Nate", "77", ""); got != "**Nate** wants to battle! <@&77> · friend code on the board" {
		t.Fatalf("%q", got)
	}
	// No user mention gets into the ping line, whatever the name or the typed tier.
	for _, s := range []string{LFBPingText("<@123>", "77", SanitizeLFBTier("<@456> @everyone")), LFBPingText("@here", "77", "<@789>")} {
		if strings.Contains(s, "<@1") || strings.Contains(s, "<@4") || strings.Contains(s, "<@7") || strings.Contains(s, "@everyone") ||
			strings.Contains(s, "@here") && !strings.Contains(s, `\@here`) {
			t.Fatalf("%q", s)
		}
	}
	// A full board of long tiers stays under Discord's limit with its footer.
	var es []LFBEntry
	for k := 0; k < 40; k++ {
		es = append(es, LFBEntry{DiscordID: fmt.Sprint(k), Name: "Someone with a long name", FriendCode: "123456789012", Since: since,
			Tier: strings.Repeat("x", lfbTierMax)})
	}
	out := LFBBoardText(es, nil, 3)
	if utf8.RuneCountInString(out) > 1990 || !strings.Contains(out, "more\n") || !strings.HasSuffix(out, HelpRef(HelpFinding)) ||
		!strings.Contains(out, "wants: "+strings.Repeat("x", lfbTierMax)) {
		t.Fatal(utf8.RuneCountInString(out), out)
	}
	// The select: Any tier, one per label, Other….
	sel := LFBTierSelect([]string{"S", "A"}, 5, "A tier")[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	var opts []string
	for _, o := range sel.Options {
		opts = append(opts, fmt.Sprintf("%s=%s:%v", o.Label, o.Value, o.Default))
	}
	if sel.CustomID != "lfb:tier:5" || fmt.Sprint(opts) != "[Any tier=any:false S tier=t:S:false A tier=t:A:true Other…=other:false]" {
		t.Fatal(sel.CustomID, opts)
	}
	sel = LFBTierSelect([]string{"S"}, 5, "Mono fire")[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if !sel.Options[2].Default || sel.Options[0].Default {
		t.Fatal(sel.Options)
	}
	m := LFBTierModal("5")
	in := m.Components[0].(discordgo.ActionsRow).Components[0].(discordgo.TextInput)
	if m.CustomID != "lfbtier:5" || in.MaxLength != 40 || !in.Required || in.Style != discordgo.TextInputShort {
		t.Fatal(m)
	}
}

// The help text: the tier choice in "Finding a battle", the tier list in its own topic.
func TestBatch22Help(t *testing.T) {
	if s := HelpTopic(nil, HelpFinding); !strings.Contains(s, "**Other…**") || !strings.Contains(s, "pick a tier") {
		t.Fatal(s)
	}
	if s := HelpTopic(nil, HelpTierList); !strings.Contains(s, "`/tierlist`") || !strings.Contains(s, "`/vivo`") || strings.Contains(s, "vivosaur:<name>") { // batch 25
		t.Fatal(s)
	}
	if helpLabel(HelpTierList) == "" || len(helpTopics) > 25 {
		t.Fatal("topic list")
	}
}

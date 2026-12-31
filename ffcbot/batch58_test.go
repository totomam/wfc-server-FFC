package main

import (
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 58: the mods' who-won card (U12, M24), the add card (U12 enter, WR-M39), Fix this match (M20), the
// dashboard-only disagreements (U7): texts, buttons, permissions without a database.

// b58Rows: the buttons of each row (a select counts as 1), and every custom id.
func b58Rows(comps []discordgo.MessageComponent) ([]int, []string) {
	var rows []int
	var ids []string
	for _, c := range comps {
		r, ok := c.(discordgo.ActionsRow)
		if !ok {
			continue
		}
		rows = append(rows, len(r.Components))
		for _, x := range r.Components {
			switch v := x.(type) {
			case discordgo.Button:
				ids = append(ids, v.CustomID)
			case discordgo.SelectMenu:
				ids = append(ids, v.CustomID)
			}
		}
	}
	return rows, ids
}

func b58Plain(t *testing.T, text string) {
	t.Helper()
	low := strings.ToLower(text)
	if hasEmoji(text) || strings.Count(text, "\n") > 4 || strings.Contains(low, "click") || strings.Contains(low, "press") ||
		strings.Contains(low, "tap ") || strings.Contains(low, "void") || strings.Contains(low, "head mod") || strings.Contains(low, "<@") {
		t.Fatalf("wording: %q", text)
	}
}

func TestBatch58FixCard(t *testing.T) {
	m := &Match{ID: 12, A: "111", B: "222"}
	m.Report = Report{State: StateFinal, Outcome: ClaimWithTier(sc(3, 1, 0), "A")}
	text, comps := ModFixCard(m, "Nate", "Tyra", "A", "9")
	b58Plain(t, text)
	if !strings.HasPrefix(text, "**Fix match #12: Nate vs Tyra**\nNow: Nate 3–1 Tyra · A tier.\nWho won? Tier: **A tier**") ||
		!strings.Contains(text, "Only the tier is wrong? Pick the tier, then the same winner: the score stays.") {
		t.Fatal(text)
	}
	rows, ids := b58Rows(comps)
	want := []string{"x58:w:12:a:A:9", "x58:w:12:b:A:9", "x58:w:12:d:A:9", "x58:w:12:n:A:9", "x58:w:12:e:A:9", "x58:t:12:9"}
	if len(rows) != 3 || rows[0] != 3 || rows[1] != 2 || rows[2] != 1 || strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatal(rows, ids)
	}
	r0 := comps[0].(discordgo.ActionsRow).Components
	if r0[0].(discordgo.Button).Label != "Nate won" || r0[1].(discordgo.Button).Label != "Tyra won" || r0[2].(discordgo.Button).Label != "Draw" ||
		comps[1].(discordgo.ActionsRow).Components[1].(discordgo.Button).Label != "Add exact score" {
		t.Fatal(r0)
	}
	sel := comps[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if len(sel.Options) != 9 || !sel.Options[3].Default || sel.Options[3].Value != "A" {
		t.Fatal(sel.Options)
	}
	// No tier; the other states' Now line.
	for st, now := range map[string]string{StatePending: "Now: not final yet.", StateDisputed: "Now: the players' scores differ.",
		StateExpired: "Now: dropped (nobody reported a score)."} {
		m := &Match{ID: 13, Report: Report{State: st}}
		text, comps := ModFixCard(m, "Nate", "Tyra", "", "9")
		if !strings.Contains(text, now) || !strings.Contains(text, "Tier: none (pick one below if they played a tier)") {
			t.Fatal(text)
		}
		if _, ids := b58Rows(comps); ids[0] != "x58:w:13:a:none:9" {
			t.Fatal(ids)
		}
	}
	// A tournament battle: no tier select, the set note.
	tm := &Match{ID: 14, TID: 3, Report: Report{State: StateFinal, Outcome: ClaimDNF}}
	text, comps = ModFixCard(tm, "Nate", "Tyra", "A", "9")
	if rows, ids := b58Rows(comps); len(rows) != 2 || ids[0] != "x58:w:14:a:none:9" || !strings.Contains(text, "Now: it didn't finish.") ||
		!strings.Contains(text, "set result is updated too") || strings.Contains(text, "Tier") {
		t.Fatal(text, ids)
	}
	// Long names stay within Discord's limits.
	_, comps = ModFixCard(m, strings.Repeat("N", 90), "Tyra", "", "9")
	if l := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).Label; len([]rune(l)) > 80 {
		t.Fatal(l)
	}
}

// M24: a winner pick keeps the reported battle counts with that winner; otherwise 1–0 / 0–1 / one draw.
func TestBatch58FixClaim(t *testing.T) {
	m := &Match{Report: Report{State: StateFinal, Outcome: ClaimWithTier(sc(3, 1, 0), "A"), ClaimA: sc(3, 1, 0), ClaimB: sc(1, 2, 1)}}
	for pick, want := range map[string]string{fixA: sc(3, 1, 0), fixB: sc(1, 2, 1), fixDraw: sc(0, 0, 1), fixDNF: ClaimDNF} {
		if got, ok := ModFixClaim(m, pick); !ok || got != want {
			t.Fatal(pick, got)
		}
	}
	open := &Match{Report: Report{State: StateDisputed, ClaimA: sc(2, 2, 0), ClaimB: ClaimDNF}}
	if got, _ := ModFixClaim(open, fixDraw); got != sc(2, 2, 0) {
		t.Fatal(got)
	}
	if got, _ := ModFixClaim(open, fixA); got != sc(1, 0, 0) {
		t.Fatal(got)
	}
	if _, ok := ModFixClaim(m, "x"); ok {
		t.Fatal("unknown pick")
	}
}

func TestBatch58ExactForm(t *testing.T) {
	f := exactForm("x58:f:12:A:9", "Match #12: the exact score", "Nate", "Tyra", Score{A: 3, B: 1})
	if f.CustomID != "x58:f:12:A:9" || f.Title != "Match #12: the exact score" || len(f.Components) != 3 {
		t.Fatal(f)
	}
	in := func(k int) discordgo.TextInput {
		return f.Components[k].(discordgo.ActionsRow).Components[0].(discordgo.TextInput)
	}
	if in(0).Label != "Nate's wins" || in(0).Value != "3" || in(1).Label != "Tyra's wins" || in(1).Value != "1" || in(2).Required || in(2).Value != "0" {
		t.Fatal(in(0), in(1), in(2))
	}
	if f := exactForm("x", "t", "Nate", "Tyra", Score{}); f.Components[0].(discordgo.ActionsRow).Components[0].(discordgo.TextInput).Value != "" {
		t.Fatal("prefilled without a score")
	}
}

func TestBatch58EnterCard(t *testing.T) {
	at := time.Date(2026, 12, 16, 21, 0, 0, 0, time.UTC)
	text, comps := EnterCard(7, "Nate", "Tyra", at, "", "9")
	b58Plain(t, text)
	rows, ids := b58Rows(comps)
	if !strings.HasPrefix(text, "**Add a match: Nate vs Tyra**\nPlayed <t:") || len(rows) != 3 || rows[0] != 3 || rows[1] != 1 ||
		strings.Join(ids, ",") != "x58:n:7:a:none:9,x58:n:7:b:none:9,x58:n:7:d:none:9,x58:n:7:e:none:9,x58:nt:7:9" {
		t.Fatal(text, ids)
	}
	text, comps = EnterPrompt(7, "Nate", "Tyra", at, ClaimWithTier(sc(1, 0, 0), "B"), "9")
	b58Plain(t, text)
	if !strings.HasPrefix(text, "**Add match: Nate 1–0 Tyra (B tier), played <t:") || !strings.Contains(text, "Nothing changes until you select **Yes**.") {
		t.Fatal(text)
	}
	r := comps[0].(discordgo.ActionsRow).Components
	if len(r) != 2 || r[0].(discordgo.Button).Label != "Yes, add it" || r[0].(discordgo.Button).CustomID != "x58:ny:7:9" ||
		r[1].(discordgo.Button).Label != "Don't add it" || r[1].(discordgo.Button).CustomID != "x58:nk:9" {
		t.Fatal(r)
	}
}

// The waiting add cards: only their mod, one Yes, and they run out.
func TestBatch58EnterState(t *testing.T) {
	var s b58State
	now := time.Now()
	k := s.add(&enterReq{A: "1", B: "2", Mod: "9", Made: now}, now)
	if _, ok := s.get(k, "8", now); ok {
		t.Fatal("other mod")
	}
	if _, ok := s.take(k, "9", now); ok {
		t.Fatal("Yes before a pick")
	}
	s.setClaim(k, sc(1, 0, 0))
	if r, ok := s.take(k, "9", now); !ok || r.Claim != sc(1, 0, 0) {
		t.Fatal(r)
	}
	if _, ok := s.take(k, "9", now); ok {
		t.Fatal("second Yes")
	}
	k = s.add(&enterReq{Mod: "9", Made: now}, now)
	if _, ok := s.get(k, "9", now.Add(enterTTL+time.Minute)); ok {
		t.Fatal("too old")
	}
	s.add(&enterReq{Mod: "9", Made: now.Add(enterTTL + 2*time.Minute)}, now.Add(enterTTL+2*time.Minute))
	if s.enters[k] != nil {
		t.Fatal("old card kept")
	}
}

// WR-M39: "yesterday 9pm" and "2 hours ago" read as past times.
func TestBatch58PastWords(t *testing.T) {
	loc := b55NY(t)
	now := time.Date(2026, 12, 17, 22, 7, 0, 0, loc)
	for typed, want := range map[string]string{"yesterday 9pm": "2026-12-16 21:00", "Yesterday at 9:30 PM": "2026-12-16 21:30",
		"yesterday": "2026-12-16 20:00", "2 hours ago": "2026-12-17 20:07", "30 min ago": "2026-12-17 21:37", "1 day ago": "2026-12-16 22:07"} {
		at, ok := ParseWhen(typed, now, loc)
		if !ok || whenValue(at, loc) != want {
			t.Fatal(typed, at)
		}
	}
	if cs := PastWhenChoices("yesterday 9pm", now, loc); cs[0][1] != "2026-12-16 21:00" {
		t.Fatal(cs)
	}
	if _, ok := ParseWhen("yesterday 25pm", now, loc); ok {
		t.Fatal("bad clock read")
	}
}

// U12: fix-score's and enter's numbers are optional (left out = the card); the rest of the command is unchanged.
func TestBatch58CommandOptions(t *testing.T) {
	for _, sub := range matchCommand.Options {
		if sub.Name != "fix-score" && sub.Name != "enter" {
			continue
		}
		for _, o := range sub.Options {
			switch o.Name {
			case "a_wins", "b_wins":
				if o.Required || !strings.Contains(o.Description, "leave out to pick who won with buttons") || len(o.Description) > 100 {
					t.Fatal(sub.Name, o.Name, o.Description)
				}
			case "match", "a", "b":
				if !o.Required {
					t.Fatal(sub.Name, o.Name)
				}
			}
		}
		// Discord: required options first.
		seenOptional := false
		for _, o := range sub.Options {
			if !o.Required {
				seenOptional = true
			} else if seenOptional {
				t.Fatal(sub.Name, "required after optional")
			}
		}
	}
	if _, d, _ := HowToModAnswer("fix", ""); !strings.Contains(d, "**Apps → "+FixMatchMenu+"**") {
		t.Fatal(d)
	}
	if h := HelpTopic(&GuildConfig{GuildID: "1"}, HelpMods); !strings.Contains(h, "On a battle post: **Apps → Fix this match**.") {
		t.Fatal(h)
	}
}

// U7: the 48-hour reminder points to the dashboard where there is one.
func TestBatch58ReminderText(t *testing.T) {
	m := &Match{ID: 12, A: "1", B: "2"}
	if s := DisputeReminderText(m, false); !strings.HasSuffix(s, "the score has waited over 48 hours for a mod.") {
		t.Fatal(s)
	}
	if s := DisputeReminderText(m, true); !strings.HasSuffix(s, "48 hours for a mod. Decide it on the Mod dashboard post in #mod.") {
		t.Fatal(s)
	}
	_, ids := b58Rows([]discordgo.MessageComponent{AnotherScoreRow(12, "9")})
	if len(ids) != 1 || ids[0] != "x58:o:12:9" {
		t.Fatal(ids)
	}
}

// Permissions without a database: players are refused, another mod's card isn't theirs, broken ids are out of date,
// and Fix this match is for mods.
func TestBatch58Permissions(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	mod, other, player := member(testMod, testModRole), member("777", testModRole), member("111")
	for _, id := range []string{"x58:w:12:a:none:" + testMod, "x58:o:12:" + testMod, "x58:n:1:a:none:" + testMod, "x58:ny:1:" + testMod} {
		b.onInteraction(b.s, button(testMain, player, id))
		if out := sentText(fd.take()); !strings.Contains(out, "Only mods can do that.") {
			t.Fatal(id, out)
		}
		b.onInteraction(b.s, button(testMain, other, id))
		if out := sentText(fd.take()); !strings.Contains(out, NotYourButtonText) {
			t.Fatal(id, out)
		}
	}
	for _, id := range []string{"x58:w:12:a:" + testMod, "x58:zz:" + testMod, "x58:w:x:a:none:" + testMod, "x58:w:12:a:Q:" + testMod} {
		b.onInteraction(b.s, button(testMain, mod, id))
		if out := sentText(fd.take()); !strings.Contains(out, StaleButtonText) && !strings.Contains(out, StaleCardText) {
			t.Fatal(id, out)
		}
	}
	// A waiting add card that isn't there (a restart): out of date.
	b.onInteraction(b.s, button(testMain, mod, "x58:ny:99:"+testMod))
	if out := sentText(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, menu(testMain, player, FixMatchMenu, discordgo.MessageApplicationCommand, "m1", nil))
	if out := sentText(fd.take()); !strings.Contains(out, "Only mods can do that.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, menu(testMain, mod, FixMatchMenu, discordgo.MessageApplicationCommand, "m1", nil))
	calls := fd.take()
	checkPrivate(t, calls)
	if out := sentText(calls); !strings.Contains(out, NotMatchPostText) {
		t.Fatal(out)
	}
}

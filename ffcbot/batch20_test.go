package main

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Batch 20 (owner: "way wordy and just a wall of text"; rules approved "Yes"): every player-facing help topic and
// panel answer is short: at most 8 lines (title included) and 600 characters. The data policy is the one exception
// (each period must stay listed): at most 10 lines and 850 characters.
func TestBatch20ShortHelp(t *testing.T) {
	check := func(name, s string, maxLines, maxChars int) {
		t.Helper()
		if n := strings.Count(s, "\n") + 1; n > maxLines {
			t.Errorf("%s: %d lines (max %d):\n%s", name, n, maxLines, s)
		}
		if n := utf8.RuneCountInString(s); n > maxChars {
			t.Errorf("%s: %d characters (max %d):\n%s", name, n, maxChars, s)
		}
	}
	for _, g := range []*GuildConfig{{Main: true}, {}} {
		for _, tp := range helpTopics {
			s := HelpTopic(g, tp.Value)
			switch tp.Value {
			case HelpMods: // mod-only: clarity over line counts
				continue
			case HelpPolicy:
				check(tp.Value, s, 10, 920) // batch 171: with the address of the whole policy
			default:
				check(tp.Value, s, 8, 600)
			}
			if strings.Contains(strings.ToLower(s), "session") {
				t.Errorf("%s says session: %s", tp.Value, s)
			}
		}
	}
	check("index", HelpIndex(false), 8, 600)
	check("index (mods)", HelpIndex(true), 8, 600)
	check("dns", DNSText("66.42.113.101"), 8, 600)
	check("panel", PanelMessage("12 online · 3 battling").Embeds[0].Description, 5, 300)
	rb, _, _ := ReadBack("123456789012")
	check("read-back", rb, 5, 300)
	main := &GuildConfig{GuildID: "m", Main: true, LinksChannel: "L", BattleChannel: "B"}
	check("link steps", LinkStepsText(main, "Nate", "999100000123", true), 8, 600)
	check("rules more", rulesMore(), 5, 300)
}

// Each rule is explained in one topic only (batch 20 rule 3).
func TestBatch20OneHome(t *testing.T) {
	homes := map[string]string{
		"**24 h**":              HelpDeadlines,
		"Nobody reports within": HelpDeadlines,
		"**Score is wrong**":    HelpDeadlines,
		"**2+ minute**":         HelpBattles,
		"new day at <t:":        HelpRating, // batch 55 (U22): a Discord time
		"36 XP":                 HelpLevels,
		"never** change":        HelpTournaments,
		"I want to battle":      HelpFinding,
		"/help error:<code>":    HelpConnection,
		"Auto-obtain DNS":       HelpConnection, // batch 29: /dns folded into the connection topic
		"never DMs":             HelpData,
		"(it never sends any)":  HelpPolicy,
		"/settings home_server": HelpBattles,  // batch 21
		"**Other…**":            HelpFinding,  // batch 22
		"/tierlist":             HelpTierList, // batch 22
		"/vivo":                 HelpTierList, // batch 25
	}
	g := &GuildConfig{Main: true}
	for phrase, home := range homes {
		for _, tp := range helpTopics {
			s := HelpTopic(g, tp.Value)
			if tp.Value == HelpMods {
				continue
			}
			if has := strings.Contains(s, phrase); has != (tp.Value == home) {
				t.Errorf("%q: in %s = %v (its home is %s)", phrase, tp.Value, has, home)
			}
		}
	}
	// The owner rules stay true in the text.
	if !strings.Contains(HelpText(g), "never DMs") || !strings.Contains(DataPolicyText(), "locations") {
		t.Error("owner rules")
	}
	// Batch 21: every server gets the same text; pings only in your home server; no "main server" anywhere.
	for _, tp := range helpTopics {
		if a, b := HelpTopic(&GuildConfig{}, tp.Value), HelpTopic(&GuildConfig{Main: true}, tp.Value); a != b ||
			strings.Contains(strings.ToLower(a), "main server") || strings.Contains(a, "48 h") {
			t.Errorf("%s: %q", tp.Value, a)
		}
	}
	if !strings.Contains(HelpTopic(nil, HelpBattles), "only in your **home server**") || !strings.Contains(HelpTopic(nil, HelpBattles), "/settings home_server") {
		t.Error("battles: home-server pings")
	}
}

// The topic buttons open their topic privately (a new private card under a public post, the same card turned on a
// private one).
func TestBatch20HelpButtons(t *testing.T) {
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, button(testMain, member("1"), "ux:ht:"+HelpDeadlines))
	out := sentText(fd.take())
	if !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) || !strings.Contains(out, "Report deadlines") ||
		!strings.Contains(out, "ux:ht:"+HelpBattles) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("1"), "ux:ht:"+HelpMods))
	if out := sentText(fd.take()); strings.Contains(out, "/mod unlink-player") || !strings.Contains(out, "How it works") {
		t.Fatal(out)
	}
	if e := topicEmbed(HelpTopic(nil, HelpRating)); e.Title != "Rating" || strings.HasPrefix(e.Description, "**") {
		t.Fatal(e)
	}
	if n := len(RulesEmbeds(&GuildConfig{Main: true})); n != len(rulesTopics)+1 {
		t.Fatal(n)
	}
	total := 0
	for _, e := range RulesEmbeds(&GuildConfig{}) {
		total += utf8.RuneCountInString(e.Title + e.Description)
	}
	if total > 6000 {
		t.Fatal("rules post over Discord's 6000 characters:", total)
	}
}

// Batch 20 (owner: "Change to nobody reports in 24 hours instead of 7 days"): an unreported match expires after the
// report window: 24 h, 48 h when a player isn't in the main server (LongWindow set when it is recorded). The
// reminder comes 6 h before. A match with one answer never expires: the one-sided rule makes it count.
func TestBatch20Expiry(t *testing.T) {
	long := &Report{EndedAt: t0, State: StatePending, LongWindow: true}
	if long.Tick(t0.Add(ReportWindowLong-time.Minute)) || long.ReminderDue(t0.Add(41*time.Hour)) != ReminderNone ||
		long.ReminderDue(t0.Add(42*time.Hour)) != ReminderStale {
		t.Fatal("long window", long.State)
	}
	if !long.Tick(t0.Add(ReportWindowLong)) || long.State != StateExpired {
		t.Fatal(long.State)
	}
	// One answer: it counts after its own window, never expires.
	r := &Report{EndedAt: t0, State: StatePending}
	if !r.Answer(ClaimA, sc(2, 1, 0), t0.Add(23*time.Hour)) || r.Tick(t0.Add(30*time.Hour)) || r.State != StateWaiting {
		t.Fatal(r.State)
	}
	if !r.Tick(t0.Add(47*time.Hour)) || r.State != StateFinal || r.Outcome != sc(2, 1, 0) {
		t.Fatal(r.State)
	}
	// A session that had 48 h (a player outside the main server) still takes a first answer at hour 30, even when that
	// answer sets the one-sided window to 24 h (the silent player is in the main server).
	r = &Report{EndedAt: t0, State: StatePending, LongWindow: true}
	if !r.AnswerWith(ClaimA, sc(1, 0, 0), t0.Add(30*time.Hour), false) || r.State != StateWaiting || r.LongWindow {
		t.Fatal(r.State, r.LongWindow)
	}
	if !r.Tick(t0.Add(54*time.Hour)) || r.State != StateFinal {
		t.Fatal(r.State)
	}
	if s := HelpTopic(nil, HelpDeadlines); !strings.Contains(s, "Nobody reports within **24 h**? The match is dropped.") ||
		strings.Contains(s, "7 days") || strings.Contains(s, "48 h") {
		t.Fatal(s)
	}
}

// Owner: "Maybe do tap or press? Or maybe a different neutral word": buttons and menus say "Select".
func TestBatch20Select(t *testing.T) {
	texts := []string{HelpIndex(true), PanelMessage("12 online · 3 battling").Embeds[0].Description}
	for _, tp := range helpTopics {
		texts = append(texts, HelpTopic(&GuildConfig{Main: true}, tp.Value))
	}
	rb, _, _ := ReadBack("123456789012")
	texts = append(texts, rb, BattleText(&Match{ID: 1, A: "1", B: "2", Report: Report{State: StatePending}}))
	for _, s := range texts {
		for _, w := range []string{"Press", "press", "Tap", "tap "} {
			if strings.Contains(s, w) {
				t.Errorf("%q in %s", w, s)
			}
		}
	}
	if !strings.Contains(HelpIndex(false), "3. Select **Report score**") || !strings.Contains(HelpIndex(false), "selects ✓ **Agree**") {
		t.Error(HelpIndex(false))
	}
}

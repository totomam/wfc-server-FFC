package main

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 43 (owner @totomam: "Let's overhaul the mod section ... Ease of use and understanding is key"; "Leave server
// stuff here between you and me, mods are only for moderation and basic troubleshooting").

// The empty dashboard is exactly two lines and the guide button.
func TestBatch43DashboardEmpty(t *testing.T) {
	d := DashData{Now: t0, Integrity: &IntegrityReport{Sessions: 12}} // integrity on, nothing flagged: still empty
	if got := DashboardText(d); got != "**Mod dashboard**\nNothing needs you right now." {
		t.Fatalf("%q", got)
	}
	rows := DashboardButtons(d)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	row := rows[0].(discordgo.ActionsRow).Components
	if len(row) != 1 || row[0].(discordgo.Button).Label != "How to mod" || row[0].(discordgo.Button).CustomID != b17Prefix+"df" {
		t.Fatal(row)
	}
}

// A busy dashboard shows only the sections that have something, in plain words: no match ids, R-codes or profile
// numbers, and a Decide or Review button for each item.
func TestBatch43DashboardBusy(t *testing.T) {
	now := t0
	d := DashData{Now: now, Names: map[string]string{"111": "Nate", "222": "Tyra"},
		Disputes: []*Match{{ID: 4711, A: "111", B: "222", Report: Report{State: StateDisputed, DisputedAt: now.Add(-2 * time.Hour)}}},
		Reviews: []RestoreReview{{Ref: "R-12", ID: 12, InGameName: "Desmond", FriendCode: "123456789012", CreatedAt: now.Add(-time.Hour),
			Candidates: []RestoreCandidate{{ThrowawayProfileID: 1900000044}}}},
		Integrity: &IntegrityReport{Sessions: 40, SameOrigin: []IntegrityRow{{A: "111", B: "222", N: 3, Of: 5}}}}
	text := DashboardText(d)
	want := "**Mod dashboard · 3 things need you**\n\n" +
		"**Scores to decide**\n• Nate and Tyra gave different scores · " + ts(now.Add(-2*time.Hour), "R") + "\n\n" +
		"**Friend-code restore requests**\n• A player lost their friend code (new save) · " + ts(now.Add(-time.Hour), "R") + "\n\n" +
		"**Suspicious matches**\n• Nate and Tyra: 3 matches from one console or home Wi-Fi"
	if text != want {
		t.Fatalf("got\n%s\nwant\n%s", text, want)
	}
	for _, bad := range []string{"Tournament", "Neither player", "#4711", "4711", "R-", "1900000044", "123456789012", "Desmond", "Updated", "privately", "Regulars"} {
		if strings.Contains(text, bad) {
			t.Fatalf("%q in\n%s", bad, text)
		}
	}
	if regexp.MustCompile(`#\d`).MatchString(text) {
		t.Fatal(text)
	}
	var labels []string
	for _, r := range DashboardButtons(d) {
		for _, c := range r.(discordgo.ActionsRow).Components {
			labels = append(labels, c.(discordgo.Button).Label)
		}
	}
	if strings.Join(labels, "|") != "Decide score: Nate vs Tyra|Review|Suspicious matches: details|How to mod" {
		t.Fatal(labels)
	}
	// Owner (batch 43 tweak): the same two players in a disagreement and a tournament match: two different labels;
	// long names are cut to Discord's 80 characters.
	both := DashData{Now: now, Names: d.Names, Disputes: d.Disputes[:1]}
	both.Sets = DashSets(&Tournament{ID: 3, Name: "Cup"}, []*TMatch{{Key: 0, State: TMPlayable, Flagged: true, A: "111", B: "222"}})
	var bl []string
	for _, c := range DashboardButtons(both)[0].(discordgo.ActionsRow).Components {
		bl = append(bl, c.(discordgo.Button).Label)
	}
	if strings.Join(bl, "|") != "Decide score: Nate vs Tyra|Decide set: Nate vs Tyra|How to mod" {
		t.Fatal(bl)
	}
	long := strings.Repeat("N", 100)
	l := decideLabel("Decide set", long, long)
	if n := len([]rune(l)); n > 80 || !strings.HasPrefix(l, "Decide set: NNN") || !strings.Contains(l, "… vs NNN") {
		t.Fatal(n, l)
	}
	// Tournament sets: both kinds, their own sections.
	d = DashData{Now: now, Names: map[string]string{"111": "Nate", "222": "Tyra"}}
	d.Sets = DashSets(&Tournament{ID: 3, Name: "Winter Cup"}, []*TMatch{{Key: 0, State: TMPlayable, Flagged: true, A: "111", B: "222"},
		{Key: 1, State: TMPlayable, NoShowFlagged: true, A: "111", B: "222"}})
	text = DashboardText(d)
	if !strings.Contains(text, "**Mod dashboard · 2 things need you**") ||
		!strings.Contains(text, "**Tournament sets to decide**\n• Winter Cup: Nate vs Tyra · time ran out") ||
		!strings.Contains(text, "**Neither player showed up**\n• Winter Cup: Nate vs Tyra") || strings.Contains(text, "Scores to decide") {
		t.Fatal(text)
	}
	d.Reviews = []RestoreReview{{ID: 12, CreatedAt: now}, {ID: 13, CreatedAt: now}}
	if text := DashboardText(d); !strings.Contains(text, "• R-13: a player lost their friend code (new save)") {
		t.Fatal(text)
	}
	if d1 := (DashData{Now: now, Disputes: []*Match{{ID: 1, A: "111", B: "222", Report: Report{State: StateDisputed}}}}); !strings.Contains(DashboardText(d1), "**Mod dashboard · 1 thing needs you**") {
		t.Fatal(DashboardText(d1))
	}
}

// The decision flows use plain choices.
func TestBatch43DecisionTexts(t *testing.T) {
	m := &Match{ID: 9, A: "1", B: "2", StartedAt: t0, DurationS: 600,
		Report: Report{State: StateDisputed, ClaimA: sc(3, 1, 0), ClaimB: sc(2, 3, 0), DisputedAt: t0}}
	var labels []string
	for _, c := range ModQueueButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components {
		labels = append(labels, c.(discordgo.Button).Label)
	}
	if strings.Join(labels, "|") != "Nate's score is right: Nate 3–1 Tyra|Tyra's score is right: Nate 2–3 Tyra|Cancel the match" {
		t.Fatal(labels)
	}
	if s := ModQueueText(m); !strings.HasPrefix(s, "**Score disagreement:**") || !strings.HasSuffix(s, "Which score is right?") ||
		strings.Contains(s, "#9") || strings.Contains(s, "Settle") || strings.Contains(s, "claim") {
		t.Fatal(s)
	}
	r := RestoreReview{Ref: "R-12", ID: 12, InGameName: "Nate", FriendCode: "123456789012", CreatedAt: t0,
		Candidates: []RestoreCandidate{{ThrowawayProfileID: 1900000001, ProfileCreatedAt: &t0, BattleSessions: 2}, {ThrowawayProfileID: 1900000002, ProfileCreatedAt: &t0, HasPlayed: true}}}
	text, comps := RestoreDecide(r, []OwnerCheck{{Ref: "R-12", ProfileID: 1900000001, State: "verified"}})
	if strings.Contains(text, "1900000001") || !strings.Contains(text, "request R-12") || strings.Count(text, "\n") > 5 ||
		!strings.Contains(text, "**Nate wants their old friend code back**") || !strings.Contains(text, "• Save 1: started") ||
		!strings.Contains(text, "proved: their console added the check code") || !strings.Contains(text, "• Save 2: has played matches") ||
		!strings.Contains(text, "Giving it moves the old friend code onto that save") {
		t.Fatal(text)
	}
	row := comps[0].(discordgo.ActionsRow).Components
	if len(row) != 2 || row[0].(discordgo.Button).Label != "Give code to this save" || row[0].(discordgo.Button).CustomID != b17Prefix+"rr:12:1900000001" ||
		row[1].(discordgo.Button).Label != "Not theirs: close" || row[1].(discordgo.Button).CustomID != b17Prefix+"rd:12" {
		t.Fatal(row)
	}
	r.Candidates[1] = RestoreCandidate{ThrowawayProfileID: 1900000003, ProfileCreatedAt: &t0}
	_, comps = RestoreDecide(r, nil)
	if row := comps[0].(discordgo.ActionsRow).Components; len(row) != 3 || row[1].(discordgo.Button).Label != "Give code to save 2" {
		t.Fatal(row)
	}
}

// The dashboard's Review and "Not theirs" buttons, end to end: private answers, the dismiss reaches the game server
// and the mod log; a player is refused.
func TestBatch43ReviewButtons(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, reviewsJSON)
	fs.answers["/api/ffc/bot/owner_checks"] = answer(200, `{"checks":[]}`)
	fs.answers["/api/ffc/bot/restore_review"] = answer(200, `{}`)
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, button(testMain, mod, b17Prefix+"dr:12"))
	calls := fd.take()
	checkPrivate(t, calls)
	out := sentText(calls)
	if !strings.Contains(out, "wants their old friend code back") || strings.Contains(out, "1900000001 ") || !strings.Contains(out, "Not theirs: close") {
		t.Fatal(out)
	}
	fs.take()
	b.onInteraction(b.s, button(testMain, member("1"), b17Prefix+"rd:12"))
	if out := sentText(fd.take()); !strings.Contains(out, "Only mods") {
		t.Fatal(out)
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal(r)
	}
	b.onInteraction(b.s, button(testMain, mod, b17Prefix+"rd:12"))
	calls = fd.take()
	checkPrivate(t, calls)
	if r := fs.take(); len(r) != 1 || !strings.Contains(r[0], `"dismiss":true`) {
		t.Fatal(r)
	}
	if logs := modLogPosts(calls); len(logs) != 1 || !strings.Contains(logs[0], "closed restore request") {
		t.Fatal(logs)
	}
	if !strings.Contains(sentText(calls), "Closed R-12: nothing was given back") {
		t.Fatal(sentText(calls))
	}
}

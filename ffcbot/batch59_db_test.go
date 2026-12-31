package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Batch 59 database tests (FFCBOT_TEST_PG): the create card and its forms, Edit with Undo, players added / taken off /
// checked in by hand with Undo, the set card (a score with its confirm, +24 hours with Undo, Nudge), My next set,
// Tournament news and its ping, the bracket post as plain lines; permissions on each.

// b59Key: the draft key in the card's ids (x59:dc:<key>:<mod>).
func b59Key(t *testing.T, calls []discordCall) string {
	t.Helper()
	id := b58ID(calls, "x59:dc:")
	if id == "" {
		t.Fatal("no card:", sent17(calls))
	}
	return strings.Split(id, ":")[2]
}

// U11: create with only the name: the card, its menus and forms, then Create; the typed options still work.
func TestBatch59CreateCardPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	omod := member("9", testModRole)
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Winter Cup"))))
	calls := rd.take()
	key := b59Key(t, calls)
	if out := sent17(calls); !strings.Contains(out, "**New tournament: Winter Cup**") || !strings.Contains(out, "Sets: 5 days each") ||
		!strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	if tr, _ := s.ActiveTournament(ctx, testOff); tr != nil {
		t.Fatal("created before Create")
	}
	id := func(kind string) string { return "x59:" + kind + ":" + key + ":9" }
	// A player, and another mod, can't use it.
	b.onInteraction(b.s, button(testOff, member("1001"), id("dc")))
	if out := sent17(rd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, member("10", testModRole), id("dc")))
	if out := sent17(rd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, id("df"), true, FormatSwiss))
	if out := sent17(rd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "Swiss · best of 3") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, id("db"), true, "5"))
	if out := sent17(rd.take()); !strings.Contains(out, "Swiss · best of 5") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, id("dl"), true, "B")) // batch 177
	if out := sent17(rd.take()); !strings.Contains(out, "ier limit: B tier and lower") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, id("dd"), true, "type"))
	if out := sent17(rd.take()); !strings.Contains(out, `"type":9`) || !strings.Contains(out, id("dtm")) {
		t.Fatal(out)
	}
	at := b.now().Add(48 * time.Hour).Truncate(time.Minute)
	b.onInteraction(b.s, modal(testOff, omod, id("dtm"), map[string]string{"n": "Spring Cup", "c": whenValue(at, b.zone()), "s": ""}))
	if out := sent17(rd.take()); !strings.Contains(out, "**New tournament: Spring Cup**") || !strings.Contains(out, fmt.Sprintf("sign-ups close <t:%d:f>", at.Unix())) {
		t.Fatal(out)
	}
	// More options: a group, a setting, its value; a typed one; Back to the card.
	set := func(label, v, typed string) string {
		t.Helper()
		n := -1
		for k, o := range tOptions {
			if o.label == label {
				n = k
			}
		}
		b.onInteraction(b.s, button(testOff, omod, id("dm")))
		b.onInteraction(b.s, selectMenu(testOff, omod, id("m"+strconv.Itoa(tOptions[n].group)), true, strconv.Itoa(n)))
		if out := sent17(rd.take()); !strings.Contains(out, "**More options: Spring Cup**") || !strings.Contains(out, "**"+label+"**") {
			t.Fatal(out)
		}
		b.onInteraction(b.s, selectMenu(testOff, omod, "x59:mv:"+key+":"+strconv.Itoa(n)+":9", true, v))
		if v == "type" {
			if out := sent17(rd.take()); !strings.Contains(out, `"type":9`) {
				t.Fatal(out)
			}
			b.onInteraction(b.s, modal(testOff, omod, "x59:mf:"+key+":"+strconv.Itoa(n)+":9", map[string]string{"v": typed}))
		}
		return sent17(rd.take())
	}
	if out := set("Time for each set", "type", "99 days"); !strings.Contains(out, "that can't be read") || !strings.Contains(out, "Time for each set: 5 days") {
		t.Fatal(out)
	}
	if out := set("Time for each set", "type", "3 days"); !strings.Contains(out, "-# Time for each set: 3 days.") {
		t.Fatal(out)
	}
	set("Ready time", "v15", "")
	set("Swiss rounds", "v3", "")
	set("Equal points", "vbattles", "")
	b.onInteraction(b.s, selectMenu(testOff, omod, "x59:mv:"+key+":0:9", true, "v-5"))
	if out := sent17(rd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, id("bk")))
	if out := sent17(rd.take()); !strings.Contains(out, "Sets: 3 days each · check-in: none · Ready time: 15 minutes") || !strings.Contains(out, "3 Swiss rounds") ||
		!strings.Contains(out, "equal points: battles first") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, id("dc")))
	out := sent17(rd.take())
	if !strings.Contains(out, "Created **Spring Cup**.") || !strings.Contains(out, `"label":"Open sign-up post"`) {
		t.Fatal(out)
	}
	tr, _ := s.ActiveTournament(ctx, testOff)
	if tr == nil || tr.Name != "Spring Cup" || tr.Format != FormatSwiss || tr.BestOf != 5 || tr.RoundHours != 72 || tr.NoShowMinutes != 15 || tr.Rules != (TRules{Ties: TiesBattles}) ||
		tr.SwissRounds != 3 || tr.TierLimit != "B" || !tr.BracketReset || tr.Rated || !sameTime(tr.SignupDeadline, at) {
		t.Fatalf("%+v", tr)
	}
	if a := lastAction(t, s); a.Kind != ActTournament || a.Target != fmt.Sprint(tr.ID) || !strings.Contains(a.Summary, "created the tournament **Spring Cup**") {
		t.Fatalf("%+v", a)
	}
	b.onInteraction(b.s, button(testOff, omod, id("dc"))) // the card is used up
	if out := sent17(rd.take()); !strings.Contains(out, "This card is out of date.") {
		t.Fatal(out)
	}
	// While one runs, a new card isn't offered.
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Other"))))
	if out := sent17(rd.take()); !strings.Contains(out, "already has a tournament in sign-ups or running: **Spring Cup**") {
		t.Fatal(out)
	}
	// Mod tools → Tournament → New tournament: the name form, then the card.
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x17:tc:%d:9", tr.ID)))
	rd.take()
	b.onInteraction(b.s, selectMenu(testOff, omod, "x57:go:tournament", true))
	if out := sent17(rd.take()); !strings.Contains(out, "No tournament here right now.") || !strings.Contains(out, `"custom_id":"x59:new:9"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, "x59:new:9"))
	if out := sent17(rd.take()); !strings.Contains(out, `"type":9`) || !strings.Contains(out, `"custom_id":"x59:nm:9"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modal(testOff, omod, "x59:nm:9", map[string]string{"n": "Summer Cup"}))
	if out := sent17(rd.take()); !strings.Contains(out, "**New tournament: Summer Cup**") || !strings.Contains(out, "Double elimination · best of 3") {
		t.Fatal(out)
	}
}

// M40: Edit before the start: the card with the tournament's values; Save; Undo puts the old settings back; after
// the start it's refused.
func TestBatch59EditPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	omod := member("9", testModRole)
	b.onInteraction(b.s, tCreate(b, testOff, omod, tConf("Winter Cup", FormatDoubleElim, 3)))
	tr, _ := s.ActiveTournament(ctx, testOff)
	for _, p := range []string{"1001", "1002"} {
		_, _ = s.AddPlayer(ctx, tr.ID, p, 1000)
	}
	rd.take()
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:ed:%d:9", tr.ID)))
	calls := rd.take()
	key := b59Key(t, calls)
	if out := sent17(calls); !strings.Contains(out, "**Edit tournament: Winter Cup** (2 players stay signed up)") || !strings.Contains(out, `"label":"Save changes"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, "x59:dc:"+key+":9"))
	if out := sent17(rd.take()); !strings.Contains(out, "Nothing changed") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, "x59:db:"+key+":9", true, "5"))
	rd.take()
	b.onInteraction(b.s, button(testOff, omod, "x59:dc:"+key+":9"))
	calls = rd.take()
	if out := sent17(calls); !strings.Contains(out, "Saved **Winter Cup**: best of 3 → 5.") || len(undoIDs(calls)) == 0 ||
		countCalls(calls, "PATCH", "/channels/tch/messages/") == 0 {
		t.Fatal(out)
	}
	if cur, _ := s.Tournament(ctx, tr.ID); cur.BestOf != 5 || cur.State != TStateSignup {
		t.Fatalf("%+v", cur)
	}
	if ps, _ := s.Players(ctx, tr.ID); len(ps) != 2 {
		t.Fatal("players lost", ps)
	}
	a := lastAction(t, s)
	if a.Kind != ActTEdit || len(undoIDs(calls)) != 2 || undoIDs(calls)[0] != fmt.Sprintf("x57:u:%d", a.ID) {
		t.Fatalf("%+v %v", a, undoIDs(calls))
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x57:u:%d", a.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "**Undo this?**") || !strings.Contains(out, "The settings go back to: **Winter Cup** · Double elimination · best of 3") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x57:uy:%d:9", a.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	if cur, _ := s.Tournament(ctx, tr.ID); cur.BestOf != 3 {
		t.Fatal(cur.BestOf)
	}
	// A card opened before the start can't save after it; Edit is refused then.
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:ed:%d:9", tr.ID)))
	key = b59Key(t, rd.take())
	b.onInteraction(b.s, selectMenu(testOff, omod, "x59:db:"+key+":9", true, "1"))
	rd.take()
	b55Do(t, b, rd.take, tPress(b, testOff, omod, "st"))
	rd.take()
	b.onInteraction(b.s, button(testOff, omod, "x59:dc:"+key+":9"))
	if out := sent17(rd.take()); !strings.Contains(out, "The tournament has started meanwhile") {
		t.Fatal(out)
	}
	if cur, _ := s.Tournament(ctx, tr.ID); cur.BestOf != 3 {
		t.Fatal(cur.BestOf)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:ed:%d:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "(it has started: the format stays)") {
		t.Fatal(out)
	}
}

func b59Players(t *testing.T, s *Store, tid int64) map[string]TPlayer {
	t.Helper()
	ps, err := s.Players(context.Background(), tid)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]TPlayer{}
	for _, p := range ps {
		out[p.ID] = p
	}
	return out
}

// M41 + M46: add a player (a linked game), take one off, check one in by hand; each logged with Undo; a mod who plays
// in it, their own account and a player are refused.
func TestBatch59PlayersPostgres(t *testing.T) {
	b, rd, fs, s := b17cBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[]}`)
	omod := member("9", testModRole)
	b.onInteraction(b.s, tCreate(b, testOff, omod, tConf("Winter Cup", FormatSwiss, 3, func(c *TConfSnap) { c.CheckIn = 30 })))
	tr, _ := s.ActiveTournament(ctx, testOff)
	rd.take()
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:pl:%d:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "**Winter Cup: players** (0)") || !strings.Contains(out, fmt.Sprintf(`"custom_id":"x59:pa:%d:9"`, tr.ID)) {
		t.Fatal(out)
	}
	add := fmt.Sprintf("x59:pa:%d:9", tr.ID)
	b.onInteraction(b.s, selectMenu(testOff, omod, add, true, "1001"))
	calls := rd.take()
	if out := sent17(calls); !strings.Contains(out, "Added **") || len(undoIDs(calls)) != 2 {
		t.Fatal(out)
	}
	if ps := b59Players(t, s, tr.ID); len(ps) != 1 || ps["1001"].CheckedIn {
		t.Fatal(ps)
	}
	addAct := lastAction(t, s)
	b.onInteraction(b.s, selectMenu(testOff, omod, add, true, "1001"))
	if out := sent17(rd.take()); !strings.Contains(out, "is already in.") {
		t.Fatal(out)
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b.onInteraction(b.s, selectMenu(testOff, omod, add, true, "1009"))
	if out := sent17(rd.take()); !strings.Contains(out, "has no linked game") {
		t.Fatal(out)
	}
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1001","name":"A","friend_code":"123456789012"}]}`)
	for _, p := range []string{"1002", "1003"} {
		_, _ = s.AddPlayer(ctx, tr.ID, p, 1000)
	}
	// Undo the add: not from another server (tournaments belong to one); here 1001 comes off.
	b.onInteraction(b.s, button(testMain, omod, fmt.Sprintf("x57:uy:%d:9", addAct.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "That's another server's tournament: undo it there.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x57:uy:%d:9", addAct.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	if ps := b59Players(t, s, tr.ID); len(ps) != 2 {
		t.Fatal(ps)
	}
	// Take one off; Undo puts them back.
	b.onInteraction(b.s, selectMenu(testOff, omod, fmt.Sprintf("x59:pd:%d:9", tr.ID), true, "1003"))
	if out := sent17(rd.take()); !strings.Contains(out, "Took **") {
		t.Fatal(out)
	}
	rm := lastAction(t, s)
	if ps := b59Players(t, s, tr.ID); len(ps) != 1 || rm.Kind != ActTRemove || rm.A != "1003" {
		t.Fatal(ps, rm)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x57:u:%d", rm.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "<@1003> goes back on the tournament's list.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x57:uy:%d:9", rm.ID)))
	rd.take()
	if ps := b59Players(t, s, tr.ID); len(ps) != 2 {
		t.Fatal(ps)
	}
	// Check in by hand before check-in: refused.
	b.onInteraction(b.s, selectMenu(testOff, omod, fmt.Sprintf("x59:pc:%d:9", tr.ID), true, "1002"))
	if out := sent17(rd.take()); !strings.Contains(out, "Check-in hasn't opened yet.") {
		t.Fatal(out)
	}
	// Open check-in (from the tournament card's Open check-in… prompt).
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:st:%d:9", tr.ID)))
	calls = rd.take()
	if yes := b55YesID(calls); yes != fmt.Sprintf("x17:ts:%d:signup:9", tr.ID) || !strings.Contains(sent17(calls), "**Open check-in for Winter Cup?**") {
		t.Fatal(sent17(calls))
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x17:ts:%d:signup:9", tr.ID)))
	rd.take()
	b.onInteraction(b.s, selectMenu(testOff, omod, fmt.Sprintf("x59:pc:%d:9", tr.ID), true, "1002"))
	calls = rd.take()
	if out := sent17(calls); !strings.Contains(out, "Checked **") || countCalls(calls, "PATCH", "/channels/tch/messages/") < 2 {
		t.Fatal(out) // the check-in post and the bracket post follow
	}
	ci := lastAction(t, s)
	if ps := b59Players(t, s, tr.ID); !ps["1002"].CheckedIn || ci.Kind != ActTCheckIn {
		t.Fatal(ps, ci)
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, fmt.Sprintf("x59:pc:%d:9", tr.ID), true, "1002"))
	if out := sent17(rd.take()); !strings.Contains(out, "is checked in already.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x57:uy:%d:9", ci.ID)))
	rd.take()
	if ps := b59Players(t, s, tr.ID); ps["1002"].CheckedIn {
		t.Fatal("undo check-in")
	}
	// Added during check-in: checked in at once.
	b.onInteraction(b.s, selectMenu(testOff, omod, add, true, "1004"))
	if out := sent17(rd.take()); !strings.Contains(out, "(checked in)") {
		t.Fatal(out)
	}
	if ps := b59Players(t, s, tr.ID); !ps["1004"].CheckedIn {
		t.Fatal(ps)
	}
	// A player is refused.
	b.onInteraction(b.s, selectMenu(testOff, member("1003"), fmt.Sprintf("x59:pd:%d:1003", tr.ID), true, "1002"))
	if out := sent17(rd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	if ps := b59Players(t, s, tr.ID); len(ps) != 3 {
		t.Fatal(ps)
	}
}

// U13 + M43 + M44: the set card from Mod tools and the dashboard: +24 hours with Undo, Nudge (asks; pings only the two;
// once per 30 minutes), a score (asks; decided by the mod), Remove a player…; never on the mod's own set. U21: the
// bracket post is plain lines.
func TestBatch59SetCardPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	omod := member("9", testModRole)
	tr := b17Start(t, b, rd, s, FormatDoubleElim)
	calls := rd.take()
	for _, c := range calls {
		if c.Method == "PATCH" && strings.Contains(c.Body, "Winners round 1") && strings.Contains(c.Body, "```") {
			t.Fatal("the bracket post is a code block:", c.Body)
		}
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, "x57:go:tournament", true))
	if out := sent17(rd.take()); !strings.Contains(out, "**Winter Cup** · running") || !strings.Contains(out, fmt.Sprintf(`"custom_id":"x59:sp:%d:9"`, tr.ID)) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testOff, omod, fmt.Sprintf("x59:sp:%d:9", tr.ID), true, "0"))
	if out := sent17(rd.take()); !strings.Contains(out, "**Winter Cup · set 1:") || !strings.Contains(out, "No time limit.") ||
		!strings.Contains(out, fmt.Sprintf(`"custom_id":"x59:sr:%d:0:2:1:9"`, tr.ID)) {
		t.Fatal(out)
	}
	// Without a deadline there is nothing to extend: no first deadline that could make a player lose.
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sx:%d:0:9", tr.ID)))
	ms, _ := s.TMatches(ctx, tr.ID)
	if out := sent17(rd.take()); !strings.Contains(out, "it needs no more time") || !ms[0].Deadline.IsZero() || ms[0].MoreTime != 0 {
		t.Fatal(out, ms[0])
	}
	// +24 hours, then Undo.
	ms[0].Deadline = b.now().Add(time.Hour)
	if err := s.SaveTMatches(ctx, tr.ID, ms); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sx:%d:0:9", tr.ID)))
	calls = rd.take()
	if out := sent17(calls); !strings.Contains(out, "Done: 24 hours more.") || !strings.Contains(out, "A mod gave set 1 24 hours more") || len(undoIDs(calls)) != 2 {
		t.Fatal(out)
	}
	ms, _ = s.TMatches(ctx, tr.ID)
	if ms[0].MoreTime != 24 || ms[0].Deadline.Sub(b.now()) < 24*time.Hour || ms[0].Deadline.Sub(b.now()) > 26*time.Hour {
		t.Fatalf("%+v", ms[0])
	}
	ext := lastAction(t, s)
	if ext.Kind != ActTMoreTime || ext.A != ms[0].A || ext.B != ms[0].B {
		t.Fatalf("%+v", ext)
	}
	// A mod who plays the set can undo it too, and open its card (batch 198).
	b.onInteraction(b.s, button(testOff, member(ms[0].A, testModRole), fmt.Sprintf("x57:u:%d", ext.ID)))
	if out := sent17(rd.take()); strings.Contains(out, UndoOwnText) || !strings.Contains(out, fmt.Sprintf("x57:uy:%d:%s", ext.ID, ms[0].A)) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testOff, member(ms[0].A, testModRole), fmt.Sprintf("x59:sp:%d:%s", tr.ID, ms[0].A), true, "0"))
	if out := sent17(rd.take()); strings.Contains(out, OwnMatchText) || !strings.Contains(out, "x59:sn:") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x57:uy:%d:9", ext.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	if ms, _ := s.TMatches(ctx, tr.ID); ms[0].MoreTime != 0 || ms[0].Deadline.Sub(b.now()) > 2*time.Hour {
		t.Fatalf("%+v", ms[0])
	}
	// Nudge: asks; Yes posts once, pinging only the two players.
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sn:%d:0:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "**Send a reminder for set 1?**") || !strings.Contains(out, fmt.Sprintf(`"custom_id":"x59:sny:%d:0:9"`, tr.ID)) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sny:%d:0:9", tr.ID)))
	calls = rd.take()
	posted := ""
	for _, c := range calls {
		if c.Method == "POST" && strings.HasSuffix(c.Path, "/messages") && strings.Contains(c.Body, "a reminder from the mods") {
			posted = c.Body
		}
	}
	if !strings.Contains(posted, fmt.Sprintf(`"users":["%s","%s"]`, ms[0].A, ms[0].B)) || strings.Contains(posted, `"roles"`) || strings.Contains(posted, "everyone") ||
		!strings.Contains(sent17(calls), "The reminder is in <#") {
		t.Fatal(sent17(calls))
	}
	if a := lastAction(t, s); a.Kind != ActTournament || !strings.Contains(a.Summary, "sent a reminder for **Winter Cup** set 1") {
		t.Fatalf("%+v", a)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sny:%d:0:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "Set 1 got a reminder") || !strings.Contains(out, "One every 30 minutes.") {
		t.Fatal(out)
	}
	// A score: asks; Don't change it; Yes decides it 2–1.
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sr:%d:0:2:1:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "wins 2–1 against") || !strings.Contains(out, `"label":"Don't change it"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, "x59:k:9"))
	if out := sent17(rd.take()); !strings.Contains(out, "Nothing changed.") {
		t.Fatal(out)
	}
	if ms, _ := s.TMatches(ctx, tr.ID); ms[0].State != TMPlayable {
		t.Fatal("decided before Yes")
	}
	b.onInteraction(b.s, button(testOff, member("10", testModRole), fmt.Sprintf("x59:sy:%d:0:2:1:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sy:%d:0:2:1:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "Set 1 is now") {
		t.Fatal(out)
	}
	if ms, _ := s.TMatches(ctx, tr.ID); ms[0].State != TMDone || ms[0].AWins != 2 || ms[0].BWins != 1 || ms[0].DecidedBy != "mod:9" {
		t.Fatalf("%+v", ms[0])
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sy:%d:0:2:1:9", tr.ID))) // pressed again
	if out := sent17(rd.take()); !strings.Contains(out, "already") {
		t.Fatal(out)
	}
	// Remove a player…: the batch 55 forfeit confirm for either player.
	ms, _ = s.TMatches(ctx, tr.ID)
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x59:sf:%d:1:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "**Who leaves Winter Cup?**") ||
		!strings.Contains(out, fmt.Sprintf(`"custom_id":"x17:tf:%d:%s:9"`, tr.ID, ms[1].A)) || !strings.Contains(out, fmt.Sprintf(`"custom_id":"x59:kt:%d:9"`, tr.ID)) {
		t.Fatal(out)
	}
	// A dashboard button of an old kind says so.
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x17:ta:%d:1:b:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
}

// P34 + P2: My next set (command and the bracket post's button), Tournament news on / off, its ping when sign-ups
// open (only the role), the settings card's button, and /forget-me taking the role.
func TestBatch59NextSetNewsPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	omod := member("9", testModRole)
	tr := b17Start(t, b, rd, s, FormatDoubleElim)
	rd.take()
	b.onInteraction(b.s, slash(testOff, member("1001"), "tournament", subOpt("next-set")))
	out := sent17(rd.take())
	if !strings.Contains(out, "**Your next set: Winter Cup set 1** · Winners round 1 · best of 3") || !strings.Contains(out, "vs **") ||
		!strings.Contains(out, `"flags":64`) || !strings.Contains(out, `"label":"Open set post"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, member("1005"), fmt.Sprintf("x59:ns:%d", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "You're not playing in **Winter Cup**.") {
		t.Fatal(out)
	}
	// Tournament news: off, Turn on (the role is made, not mentionable), Turn off.
	b.onInteraction(b.s, button(testOff, member("1001"), "x59:tn"))
	if out := sent17(rd.take()); !strings.Contains(out, "Tournament news is off.") || !strings.Contains(out, `"custom_id":"x59:tnon:1001"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, member("1001"), "x59:tnon:1001"))
	calls := rd.take()
	if out := sent17(calls); countCalls(calls, "POST", "/guilds/"+testOff+"/roles") != 1 || !strings.Contains(out, `"name":"Tournament news"`) ||
		!strings.Contains(out, `"mentionable":false`) || countCalls(calls, "PUT", "/members/1001/roles/role17") != 1 || !strings.Contains(out, "Tournament news is on") {
		t.Fatal(out)
	}
	if v, _ := s.Meta(ctx, "news_role:"+testOff); v != "role17" {
		t.Fatal(v)
	}
	b.onInteraction(b.s, button(testOff, member("1001", "role17"), "x59:tnoff:1001"))
	if calls := rd.take(); countCalls(calls, "DELETE", "/members/1001/roles/role17") != 1 || !strings.Contains(sent17(calls), "Tournament news is off.") {
		t.Fatal(sent17(calls))
	}
	b.onInteraction(b.s, button(testOff, member("1001"), "x59:tnon:1002"))
	if out := sent17(rd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	// The settings card's button.
	b.onInteraction(b.s, button(testOff, member("1001"), "ux:st:tnon:1001"))
	if calls := rd.take(); countCalls(calls, "PUT", "/members/1001/roles/role17") != 1 || !strings.Contains(sent17(calls), "Tournament news: on") ||
		!strings.Contains(sent17(calls), `"custom_id":"ux:st:tnoff:1001"`) {
		t.Fatal(sent17(calls))
	}
	// A new tournament's sign-ups ping only the role.
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x17:tc:%d:9", tr.ID)))
	rd.take()
	b.onInteraction(b.s, tCreate(b, testOff, omod, tConf("Spring Cup", FormatSwiss, 1)))
	ping := ""
	for _, c := range rd.take() {
		if c.Method == "POST" && strings.HasSuffix(c.Path, "/channels/tch/messages") && strings.Contains(c.Body, "Sign-ups are open") {
			ping = sent17([]discordCall{c})
		}
	}
	if !strings.Contains(ping, "<@&role17> Sign-ups are open for **Spring Cup**.") || !strings.Contains(ping, `"allowed_mentions":{"parse":[],"roles":["role17"],"replied_user":false}`) {
		t.Fatal(ping)
	}
	// /forget-me takes the role away.
	b.dropNewsRoles(ctx, "1001")
	if calls := rd.take(); countCalls(calls, "DELETE", "/guilds/"+testOff+"/members/1001/roles/role17") != 1 {
		t.Fatal(sent17(calls))
	}
}

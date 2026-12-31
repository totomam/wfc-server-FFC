package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Batch 198 with a real database and a fake Discord: corrections, undo and redo, late entries, settings, start and cancel undone.

// yes198: the Yes of a prompt that lists other changes ("" = no such prompt).
func yes198(calls []discordCall) string {
	for _, id := range customIDs(calls) {
		for _, p := range []string{"x59:sz:", "x59:pb:", "x59:sw:"} {
			if strings.HasPrefix(id, p) {
				return id
			}
		}
		if strings.HasPrefix(id, "x59:sg:") && strings.Count(id, ":") == 5 && !strings.Contains(sent17(calls), "Pick the right score") {
			return id
		}
	}
	return ""
}

func (c *cup100) state() TState {
	c.t.Helper()
	st, err := c.b.loadT(context.Background(), c.reload())
	if err != nil {
		c.t.Fatal(err)
	}
	st.Champ = c.tr.Champion
	return st
}

// press: mod 9 uses a button; pick: a menu (v = its value).
func (c *cup100) press(id string) []discordCall {
	c.rd.take()
	c.b.onInteraction(c.b.s, button(testOff, member("9", testModRole), id))
	return c.rd.take()
}

func (c *cup100) pick(id, v string) []discordCall {
	c.rd.take()
	c.b.onInteraction(c.b.s, selectMenu(testOff, member("9", testModRole), id, true, v))
	return c.rd.take()
}

// undo undoes the newest mod action, long after the 24 hours of other actions.
func (c *cup100) undo() string {
	c.t.Helper()
	a := lastAction(c.t, c.s)
	if _, err := c.s.pool.Exec(context.Background(), `UPDATE mod_actions SET at = at - interval '9 days' WHERE id = $1`, a.ID); err != nil {
		c.t.Fatal(err)
	}
	out := sent17(c.press(fmt.Sprintf("x57:u:%d", a.ID)))
	if !strings.Contains(out, "**Undo this?**") {
		c.t.Fatal("no undo prompt: ", out)
	}
	done := sent17(c.press(fmt.Sprintf("x57:uy:%d:9", a.ID)))
	if !strings.Contains(done, "Undone.") {
		c.t.Fatal("not undone: ", done)
	}
	return out + done
}

func (c *cup100) same(what, want string) {
	c.t.Helper()
	st := c.state()
	check198(c.t, what, st)
	if got := results198(st); got != want {
		c.t.Fatalf("%s:\n%s\nwant\n%s", what, got, want)
	}
}

func cup198(t *testing.T, format string) *cup100 {
	b, rd, _, s := b17cBot(t)
	return &cup100{t: t, b: b, rd: rd, s: s, tr: b17Start(t, b, rd, s, format), id: 8100}
}

// The first set corrected after the whole tournament was played, on the card: the mod sees what else changes, says Yes, the bracket
// follows; the undo works after days, and the undo is undone too.
func TestCorrectFirstSetPostgres(t *testing.T) {
	for _, format := range []string{FormatDoubleElim, FormatSwiss, FormatRoundRobin} {
		c := cup198(t, format)
		c.play(nil)
		end, champion := results198(c.state()), c.tr.Champion
		if out := sent17(c.pick("x59:ot:9", fmt.Sprint(c.tr.ID))); !strings.Contains(out, "finished · champion") || !strings.Contains(out, "Change a result…") {
			t.Fatal(out)
		}
		out := sent17(c.pick(fmt.Sprintf("x59:sd:%d:9", c.tr.ID), "0"))
		if !strings.Contains(out, "Now: ") || !strings.Contains(out, "Play it again…") {
			t.Fatal(out)
		}
		calls := c.press(fmt.Sprintf("x59:sr:%d:0:0:2:9", c.tr.ID)) // the first-listed had won
		yes := yes198(calls)
		if format == FormatDoubleElim && (yes == "" || !strings.Contains(sent17(calls), "Open again: set 3")) {
			t.Fatal(sent17(calls))
		}
		if yes == "" {
			yes = fmt.Sprintf("x59:sy:%d:0:0:2:9", c.tr.ID)
		} else {
			// The Yes of a prompt that didn't say so (an old one) asks again.
			if again := c.press(fmt.Sprintf("x59:sy:%d:0:0:2:9", c.tr.ID)); yes198(again) != yes {
				t.Fatal(sent17(again))
			}
		}
		c.same("nothing changed before Yes", end)
		old := c.state().Ms
		calls = c.press(yes)
		out = sent17(calls)
		st := c.state()
		check198(t, "corrected", st)
		if st.Ms[0].Winner != st.Ms[0].B || !strings.Contains(out, "Set 1 is now") || len(undoIDs(calls)) != 2 {
			t.Fatal(dump198(st), out)
		}
		if format == FormatDoubleElim {
			if st.T.State != TStateRunning || !strings.Contains(out, "This set changed because something before it was corrected.") {
				t.Fatal(dump198(st), out)
			}
			if open := st.Ms[2]; open.State != TMPlayable || open.MsgID == "" || open.MsgID == old[2].MsgID || len(open.History) != 1 {
				t.Fatalf("%+v", open)
			}
			if held, _ := c.s.RoleHolders(context.Background(), testOff); len(held) == 0 {
				t.Fatal("nobody has the tournament role")
			}
		} else if st.T.State != TStateFinished {
			t.Fatal(dump198(st))
		}
		fixed := results198(st)
		c.undo()
		c.same("undone", end)
		if c.tr.State != TStateFinished || c.tr.Champion != champion || c.b.guildSettings(testOff).ChampionHolder != champion {
			t.Fatalf("%s %s, role with %s", c.tr.State, c.tr.Champion, c.b.guildSettings(testOff).ChampionHolder)
		}
		if held, _ := c.s.RoleHolders(context.Background(), testOff); len(held) != 0 {
			t.Fatal(held)
		}
		if format == FormatDoubleElim && c.state().Ms[2].MsgID != old[2].MsgID {
			t.Fatal("the old post isn't used again")
		}
		c.undo() // the undo is an action like any other
		c.same("undo undone", fixed)
		if st.T.State == TStateRunning {
			c.play(nil)
			check198(t, "played on", c.state())
		}
		c.rd.take()
		c.b.onInteraction(c.b.s, slash(testOff, member("9", testModRole), "tournament-admin", subOpt("export")))
		if out := sent17(c.rd.take()); !strings.Contains(out, `"decided_by": "mod:9"`) || !strings.Contains(out, `"champion": "`+c.reload().Champion+`"`) {
			t.Fatal("export", out)
		}
	}
}

// A match of the first round is changed after the end (contest or mod), and changed back: everything follows both times.
func TestMatchChangedAfterTheEndPostgres(t *testing.T) {
	c := cup198(t, FormatDoubleElim)
	var first *Match
	ms, _ := c.s.TMatches(context.Background(), c.tr.ID)
	first = c.report(ms[0], StateFinal, sc(2, 0, 0), time.Hour)
	c.changed(first, false)
	c.play(nil)
	end := results198(c.state())
	first.Report.Outcome = sc(0, 2, 0)
	out := c.changed(first, true)
	st := c.state()
	check198(t, "contested", st)
	if st.Ms[0].Winner != st.Ms[0].B || st.T.State != TStateRunning || !strings.Contains(out, "Open again: set 3") {
		t.Fatal(dump198(st), out)
	}
	// A later match of the players set 3 had before: kept with their old result, not given to its players of now.
	old := *st.Ms[2]
	p := old.History[0]
	late := c.report(&TMatch{Key: 2, A: p.A, B: p.B}, StateFinal, sc(2, 0, 0), time.Minute)
	c.changed(late, false)
	if now := c.state().Ms[2]; now.State != TMPlayable || now.AWins+now.BWins != 0 {
		t.Fatalf("%+v", now)
	}
	late.Report.Outcome, late.Report.FinalBy = ClaimDNF, "mod:9"
	c.changed(late, true)
	first.Report.Outcome = sc(2, 0, 0)
	c.changed(first, true)
	c.same("changed back", end)
	// It doesn't count at all: the set is open again.
	first.Report.Outcome, first.Report.FinalBy = ClaimDNF, "mod:9"
	c.changed(first, true)
	if st := c.state(); st.Ms[0].State != TMPlayable || st.T.State != TStateRunning {
		t.Fatal(dump198(st))
	}
}

// Play it again: the old battles don't count any more; undone, they do.
func TestReplaySetPostgres(t *testing.T) {
	c := cup198(t, FormatSwiss)
	ms, _ := c.s.TMatches(context.Background(), c.tr.ID)
	c.changed(c.report(ms[0], StateFinal, sc(2, 1, 0), time.Hour), false)
	was := results198(c.state())
	calls := c.press(fmt.Sprintf("x59:sg:%d:0:1:9", c.tr.ID))
	if !strings.Contains(sent17(calls), "**Play set 1 again?**") || results198(c.state()) != was {
		t.Fatal(sent17(calls))
	}
	calls = c.press(yes198(calls))
	if !strings.Contains(sent17(calls), "Set 1 is open again") {
		t.Fatal(sent17(calls))
	}
	set := c.state().Ms[0]
	if set.State != TMPlayable || set.CountsFrom.IsZero() || !strings.Contains(sent17(calls), "please play it from the start") {
		t.Fatalf("%+v", set)
	}
	c.changed(c.report(set, StateFinal, sc(0, 1, 0), -time.Minute), false)
	if set = c.state().Ms[0]; set.AWins != 0 || set.BWins != 1 {
		t.Fatalf("the old battles count again: %+v", set)
	}
	c.undo()
	st := c.state()
	if st.Ms[0].State != TMDone || st.Ms[0].AWins != 2 || !strings.Contains(was, "2-1 play") {
		t.Fatal(dump198(st), was)
	}
}

// Undo of the start, of that undo, and of a cancel, also next to another tournament.
func TestUndoStartAndCancelPostgres(t *testing.T) {
	ctx := context.Background()
	c := cup198(t, FormatDoubleElim)
	ms, _ := c.s.TMatches(ctx, c.tr.ID)
	started := lastAction(t, c.s)
	m := c.report(ms[0], StateFinal, sc(2, 0, 0), time.Hour)
	c.changed(m, false)
	was := results198(c.state())
	out := sent17(c.press(fmt.Sprintf("x57:u:%d", started.ID)))
	if !strings.Contains(out, "goes back to: sign-ups.") || !strings.Contains(out, "1 result goes with the bracket") {
		t.Fatal(out)
	}
	c.press(fmt.Sprintf("x57:uy:%d:9", started.ID))
	if st := c.state(); st.T.State != TStateSignup || len(st.Ms) != 0 || len(st.Ps) != 4 {
		t.Fatal(st.T.State, len(st.Ms), len(st.Ps))
	}
	if x, _ := c.s.Match(ctx, m.ID); x.TID != -c.tr.ID {
		t.Fatal("its match:", x.TID)
	}
	c.undo()
	if x, _ := c.s.Match(ctx, m.ID); x.TID != c.tr.ID {
		t.Fatal("its match:", x.TID)
	}
	c.same("start put back", was)
	b55Do(t, c.b, c.rd.take, tPress(c.b, testOff, member("9", testModRole), "cx"))
	if c.reload().State != TStateCancelled {
		t.Fatal(c.tr.State)
	}
	cancelled := lastAction(t, c.s)
	c.b.onInteraction(c.b.s, tCreate(c.b, testOff, member("9", testModRole), tConf("Other Cup", FormatSwiss, 3)))
	if out := sent17(c.press(fmt.Sprintf("x57:uy:%d:9", cancelled.ID))); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	c.same("cancel undone", was)
	if c.tr.State != TStateRunning {
		t.Fatal(c.tr.State)
	}
	if held, _ := c.s.RoleHolders(ctx, testOff); len(held) != 4 {
		t.Fatal(held)
	}
	// Both can be used: the player's button of the old one, its card.
	c.rd.take()
	c.b.onInteraction(c.b.s, button(testOff, member("1002"), fmt.Sprintf("x59:ns:%d", c.tr.ID)))
	if out := sent17(c.rd.take()); !strings.Contains(out, "Your next set: Winter Cup") {
		t.Fatal(out)
	}
	if out := sent17(c.press(fmt.Sprintf("x59:ct:%d:9", c.tr.ID))); !strings.Contains(out, "**Winter Cup** · running") || !strings.Contains(out, "Other Cup") {
		t.Fatal(out)
	}
	c.play(nil)
}

// A late entry, seeds and settings after the start, each with its undo; a mod who plays can't.
func TestChangeRunningTournamentPostgres(t *testing.T) {
	c := cup198(t, FormatDoubleElim)
	was := results198(c.state())
	add := fmt.Sprintf("x59:pa:%d:9", c.tr.ID)
	calls := c.pick(add, "1009")
	yes := yes198(calls)
	if !strings.Contains(sent17(calls), "to Winter Cup?** Their first set: set 8 vs") || !strings.HasPrefix(yes, "x59:pb:") {
		t.Fatal(sent17(calls))
	}
	if out := sent17(c.press(yes)); !strings.Contains(out, "<@1009> is in **Winter Cup** now.") {
		t.Fatal(out)
	}
	st := c.state()
	check198(t, "late entry", st)
	if len(st.Ps) != 5 || st.Ms[7].State != TMPlayable || st.Ms[7].MsgID == "" {
		t.Fatal(dump198(st))
	}
	c.undo()
	c.same("taken off again", was)
	// Out and back.
	b55Do(t, c.b, c.rd.take, tRemove(c.b, testOff, member("9", testModRole), "1002"))
	if st := c.state(); !st.player("1002").Dropped {
		t.Fatal(st.Ps)
	}
	calls = c.pick(add, "1002")
	if !strings.Contains(sent17(calls), "**Put ") {
		t.Fatal(sent17(calls))
	}
	c.press(yes198(calls))
	c.same("back in", was)
	c.undo()
	if st := c.state(); !st.player("1002").Dropped {
		t.Fatal("undo of putting back")
	}
	c.undo()
	c.same("back in again", was)
	// Seeds.
	calls = c.pick(fmt.Sprintf("x59:sq:%d:1001:9", c.tr.ID), "1002")
	if !strings.Contains(sent17(calls), "**Swap the places of") {
		t.Fatal(sent17(calls))
	}
	c.press(yes198(calls))
	if st := c.state(); st.player("1002").Seed != 1 || st.Ms[0].A != "1002" {
		t.Fatal(dump198(st))
	}
	c.undo()
	c.same("swapped back", was)
	// Settings.
	calls = c.press(fmt.Sprintf("x59:ed:%d:9", c.tr.ID))
	key := b59Key(t, calls)
	if strings.Contains(sent17(calls), `"x59:df:`) {
		t.Fatal("the format can't change after the start: ", sent17(calls))
	}
	c.pick("x59:db:"+key+":9", "1")
	if out := sent17(c.press("x59:dc:" + key + ":9")); !strings.Contains(out, "Saved **Winter Cup**: best of 3 → 1.") || c.reload().BestOf != 1 {
		t.Fatal(out)
	}
	c.undo()
	if c.reload().BestOf != 3 {
		t.Fatal(c.tr.BestOf)
	}
	c.rd.take()
	c.b.onInteraction(c.b.s, selectMenu(testOff, member("1001", testModRole), fmt.Sprintf("x59:sq:%d:1003:1001", c.tr.ID), true, "1004"))
	if out := sent17(c.rd.take()); !strings.Contains(out, "Yes, swap them") { // a mod who plays in it (batch 198)
		t.Fatal(out)
	}
}

// Seeds before the start: a player moved to a place, by rating again, undone; the start uses them.
func TestSeedsBeforeStartPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	tr := b17Tournament(t, b, s, testOff, "1001", "1002", "1003", "1004")
	c := &cup100{t: t, b: b, rd: rd, s: s, tr: tr}
	order := func() string {
		out := ""
		for _, p := range SeedPlayers(c.state().Ps, c.tr.Seeding, nil) {
			out += p.ID[3:]
		}
		return out
	}
	if order() != "1234" {
		t.Fatal(order())
	}
	if out := sent17(c.pick(fmt.Sprintf("x59:sq:%d:1004:9", tr.ID), "1")); !strings.Contains(out, "Saved: <@1004> is seed 1.") || order() != "4123" {
		t.Fatal(order(), out)
	}
	c.press(fmt.Sprintf("x59:so:%d:0:9", tr.ID))
	if order() != "1234" || c.tr.Seeding != "elo" {
		t.Fatal(order(), c.tr.Seeding)
	}
	c.undo()
	if order() != "4123" || c.tr.Seeding != "manual" {
		t.Fatal(order(), c.tr.Seeding)
	}
	_, _ = s.AddPlayer(ctx, tr.ID, "1005", 3000)
	b55Do(t, b, rd.take, tPress(b, testOff, member("9", testModRole), "st"))
	if got := seedList(c.state().Ps); strings.Join(got, ",") != "1004,1001,1002,1003,1005" {
		t.Fatal(got)
	}
}

// A bracket that started without a second grand final gets it; an account that is deleted leaves the history too.
func TestOldBracketAndForgetPostgres(t *testing.T) {
	ctx := context.Background()
	c := cup198(t, FormatDoubleElim)
	if _, err := c.s.pool.Exec(ctx, `DELETE FROM tournament_matches WHERE tournament_id = $1 AND bracket = 'R'`, c.tr.ID); err != nil {
		t.Fatal(err)
	}
	c.play(nil)
	if last := c.state().Ms; len(last) != 7 || last[6].Bracket != BracketReset || last[6].NotNeeded {
		t.Fatal(dump198(c.state()))
	}
	c.setResult(0, 0, 2)
	var with string
	for _, m := range c.state().Ms {
		if len(m.History) > 0 {
			with = m.History[0].A
		}
	}
	if with == "" {
		t.Fatal("no history")
	}
	to := NewTombstone()
	if err := c.s.RewriteMember(ctx, with, to, true); err != nil {
		t.Fatal(err)
	}
	for _, m := range c.state().Ms {
		for _, p := range m.History {
			if p.A == with || p.B == with || p.Winner == with {
				t.Fatalf("%+v", p)
			}
		}
	}
	check198(t, "after forget", c.state())
}

// A Ready button of before on a set without a time limit answers and goes.
func TestOldReadyButtonPostgres(t *testing.T) {
	c := cup198(t, FormatDoubleElim)
	ms := c.state().Ms
	ms[0].MsgHash = "old"
	if err := c.s.SaveTMatches(context.Background(), c.tr.ID, ms); err != nil {
		t.Fatal(err)
	}
	c.rd.take()
	c.b.onInteraction(c.b.s, button(testOff, member(ms[0].A), fmt.Sprintf("trn:%d:0", c.tr.ID)))
	calls := c.rd.take()
	if out := sent17(calls); !strings.Contains(out, "you don't need **Ready**") || countCalls(calls, "PATCH", "/channels/"+ms[0].MsgChannel+"/messages/") != 1 {
		t.Fatal(out)
	}
	if c.state().Ms[0].ReadyA {
		t.Fatal("stored")
	}
}

// Undo of an older result when the set was changed again since: the prompt says that the newer one goes.
func TestUndoOlderResultWarnsPostgres(t *testing.T) {
	c := cup198(t, FormatRoundRobin)
	c.press(fmt.Sprintf("x59:sy:%d:0:2:0:9", c.tr.ID))
	first := lastAction(t, c.s)
	const warn = "Set 1 was changed again since. That newer result goes too: "
	if out := sent17(c.press(fmt.Sprintf("x57:u:%d", first.ID))); !strings.Contains(out, "**Undo this?**") || strings.Contains(out, warn) {
		t.Fatal(out)
	}
	c.press(fmt.Sprintf("x59:sy:%d:0:0:2:9", c.tr.ID))
	if a := lastAction(t, c.s); a.ID == first.ID || a.Kind != ActTResult {
		t.Fatal(a)
	}
	if out := sent17(c.press(fmt.Sprintf("x57:u:%d", first.ID))); !strings.Contains(out, warn) || !strings.Contains(out, "0–2") {
		t.Fatal(out)
	}
}

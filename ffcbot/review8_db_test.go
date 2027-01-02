package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// What the review of batch 198 found, with a real database.

// played8: a cup whose sets all have a match; the matches by set.
func played8(c *cup100) map[int]*Match {
	c.t.Helper()
	out := map[int]*Match{}
	for n := 0; n < 30 && c.reload().State == TStateRunning; n++ {
		for _, m := range c.state().Ms {
			if m.State == TMPlayable {
				out[m.Key] = c.report(m, StateFinal, sc(2, 0, 0), time.Hour)
				c.changed(out[m.Key], false)
				break
			}
		}
	}
	if c.tr.State != TStateFinished {
		c.t.Fatal(dump198(c.state()))
	}
	return out
}

// edit8: mod 9 saves other settings; how often it is asked doesn't matter.
func (c *cup100) edit8(f func(conf *TConfSnap)) string {
	c.t.Helper()
	conf := confOf(c.reload(), c.b.startsAt(context.Background(), c.tr))
	f(&conf)
	key := c.b.b59.add(tDraft{Mod: "9", Guild: testOff, TID: c.tr.ID, Conf: conf, Started: c.tr.State == TStateRunning || c.tr.State == TStateFinished}, c.b.now())
	out := ""
	for k := 0; k < 2 && !strings.Contains(out, "Saved **"); k++ {
		out = sent17(c.press(fmt.Sprintf("x59:dc:%d:9", key)))
	}
	if c.reload(); !strings.Contains(out, "Saved **") {
		c.t.Fatal(out)
	}
	return out
}

// A match of the first set doesn't count, and that is undone: every later result comes back.
func TestCancelledMatchBackPostgres(t *testing.T) {
	for _, format := range []string{FormatDoubleElim, FormatSwiss, FormatRoundRobin} {
		c := cup198(t, format)
		ms := played8(c)
		end := results198(c.state())
		m := ms[0]
		was := m.Report
		m.Report.State, m.Report.FinalBy = StateVoid, "mod:9"
		c.changed(m, true)
		if st := c.state(); st.Ms[0].State != TMPlayable || st.T.State != TStateRunning {
			t.Fatal(dump198(st))
		}
		m.Report = was
		c.changed(m, true)
		c.same(format+": cancelled and undone", end)
	}
}

// Decided sets keep their result when the best of is edited and one of their matches is looked at again, or cancelled and put back.
func TestUpheldAfterBestOfEditPostgres(t *testing.T) {
	for _, format := range []string{FormatDoubleElim, FormatSwiss, FormatRoundRobin} {
		c := cup198(t, format)
		ms := played8(c)
		end := results198(c.state())
		m := ms[0]
		was := m.Report
		for _, bo := range []int{5, 1} {
			c.edit8(func(conf *TConfSnap) { conf.BestOf = bo })
			for _, x := range ms {
				if out := c.changed(x, true); strings.Contains(out, "open again") {
					t.Fatal(out)
				}
			}
			c.same(fmt.Sprintf("%s: upheld as best of %d", format, bo), end)
			m.Report.State = StateVoid
			c.changed(m, true)
			m.Report = was
			c.changed(m, true)
			c.same(fmt.Sprintf("%s: cancelled and undone as best of %d", format, bo), end)
		}
	}
}

// A double elimination whose set 3 is half played, and gets other players by a correction of set 1; the set as it was, and the action
// that gave it more time.
func half8(t *testing.T) (*cup100, TMatch, ModAction) {
	t.Helper()
	c := cup198(t, FormatDoubleElim)
	c.edit8(func(conf *TConfSnap) { conf.RoundHours = 120 })
	for k := 0; k < 2; k++ {
		c.changed(c.report(c.state().Ms[k], StateFinal, sc(2, 0, 0), time.Minute), false)
	}
	c.changed(c.report(c.state().Ms[2], StateFinal, sc(1, 0, 0), time.Minute), false)
	half := *c.state().Ms[2]
	c.press(fmt.Sprintf("x59:sx:%d:2:9", c.tr.ID))
	more := lastAction(t, c.s)
	yes := yes198(c.press(fmt.Sprintf("x59:sr:%d:0:0:2:9", c.tr.ID)))
	if yes == "" {
		yes = fmt.Sprintf("x59:sy:%d:0:0:2:9", c.tr.ID)
	}
	c.press(yes)
	now := *c.state().Ms[2]
	if samePair(now.A, now.B, half.A, half.B) {
		t.Fatal(now)
	}
	return c, half, more
}

func TestUndoMoreTimeOfAnotherPairPostgres(t *testing.T) {
	c, _, more := half8(t)
	now := *c.state().Ms[2]
	out := sent17(c.press(fmt.Sprintf("x57:uy:%d:9", more.ID)))
	if m := c.state().Ms[2]; strings.Contains(out, "Undone.") || !m.Deadline.Equal(now.Deadline) {
		t.Fatal(out, m.Deadline)
	}
	if a, _, _ := c.s.ModActionByID(context.Background(), more.ID); !a.UndoneAt.IsZero() {
		t.Fatal("the refused undo is used up")
	}
}

// A set that comes back half played has a time limit again.
func TestHalfPlayedSetHasTimePostgres(t *testing.T) {
	c, half, _ := half8(t)
	c.undo()
	if m := c.state().Ms[2]; !samePair(m.A, m.B, half.A, half.B) || m.AWins+m.BWins != 1 || m.Deadline.Before(time.Now().Add(100*time.Hour)) {
		t.Fatalf("%+v", m)
	}
}

// Decided by a match, then by a mod, then the match is cancelled: the undo of the mod's result opens the set.
func TestUndoResultOfCancelledMatchPostgres(t *testing.T) {
	c := cup198(t, FormatRoundRobin)
	m := c.report(c.state().Ms[0], StateFinal, sc(2, 0, 0), time.Minute)
	c.changed(m, false)
	c.press(fmt.Sprintf("x59:sy:%d:0:0:2:9", c.tr.ID))
	m.Report.State, m.Report.FinalBy = StateVoid, "mod:9"
	c.changed(m, true)
	c.undo()
	if x := c.state().Ms[0]; x.State != TMPlayable || x.AWins+x.BWins != 0 {
		t.Fatalf("%+v", x)
	}
}

// at8 undoes action a (the prompt and its Yes) and returns both answers.
func (c *cup100) at8(a ModAction) string {
	c.t.Helper()
	return sent17(c.press(fmt.Sprintf("x57:u:%d", a.ID))) + sent17(c.press(fmt.Sprintf("x57:uy:%d:9", a.ID)))
}

func (c *cup100) ids8() string {
	var out []string
	for _, p := range c.state().Ps {
		s := p.ID
		if p.Dropped {
			s += "-"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// The undo of a check-in and of a start: who left since stays out, who came and what was edited since stays, who hadn't checked in is on
// the list again. The undo of that undo brings the bracket back, without who left and with who came.
func TestUndoStartKeepsWhatCameSincePostgres(t *testing.T) {
	ctx := context.Background()
	b, rd, fs, s := b17cBot(t)
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[]}`)
	mod := member("9", testModRole)
	b.onInteraction(b.s, tCreate(b, testOff, mod, tConf("Cup", FormatSwiss, 3, func(c *TConfSnap) { c.CheckIn = 30 })))
	tr, _ := s.ActiveTournament(ctx, testOff)
	c := &cup100{t: t, b: b, rd: rd, s: s, tr: tr, id: 9100}
	for k, id := range []string{"1001", "1002", "1003", "1004", "1005", "1006"} {
		_, _ = s.AddPlayer(ctx, tr.ID, id, 1100-float64(k))
	}
	c.press(fmt.Sprintf("x17:ts:%d:signup:9", tr.ID))
	open := lastAction(t, s)
	leave := func(id string) {
		b.onInteraction(b.s, button(testOff, member(id), fmt.Sprintf("x17:lv:%d:%s", tr.ID, id)))
		rd.take()
	}
	leave("1006")
	c.pick(fmt.Sprintf("x59:pa:%d:9", tr.ID), "1007")
	c.edit8(func(conf *TConfSnap) { conf.BestOf = 5 })
	if out := c.at8(open); !strings.Contains(out, "6 players stay on the list.") || !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	if c.reload(); c.tr.State != TStateSignup || c.tr.BestOf != 5 || c.ids8() != "1001 1002 1003 1004 1005 1007" || len(CheckedIn(c.state().Ps)) != 0 {
		t.Fatalf("%+v %s", c.tr, c.ids8())
	}
	// Again, with a start: 1005 doesn't check in; 1004 leaves after it.
	c.press(fmt.Sprintf("x17:ts:%d:signup:9", tr.ID))
	for _, id := range []string{"1001", "1002", "1003", "1004", "1007"} {
		_, _ = s.SetCheckedIn(ctx, tr.ID, id, true)
	}
	c.press(fmt.Sprintf("x17:ts:%d:checkin:9", tr.ID))
	start := lastAction(t, s)
	m := c.report(c.state().Ms[0], StateFinal, sc(3, 0, 0), time.Minute)
	c.changed(m, false)
	leave("1004")
	c.edit8(func(conf *TConfSnap) { conf.Name = "Cup B" })
	if out := c.at8(start); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	if c.reload(); c.tr.State != TStateCheckIn || c.tr.Name != "Cup B" || c.tr.SwissRounds != 0 || len(c.state().Ms) != 0 || c.ids8() != "1001 1002 1003 1007 1005" && c.ids8() != "1005 1001 1002 1003 1007" {
		t.Fatalf("%+v %s", c.tr, c.ids8())
	}
	back := lastAction(t, s)
	leave("1003")
	c.pick(fmt.Sprintf("x59:pa:%d:9", tr.ID), "1008")
	if out := c.at8(back); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	st := c.state()
	check198(t, "the bracket is back", st)
	if st.T.State != TStateRunning || !st.player("1003").Dropped || !st.player("1004").Dropped || st.player("1008") == nil || st.player("1008").Dropped || st.Ms[0].AWins+st.Ms[0].BWins != 3 {
		t.Fatal(dump198(st), c.ids8())
	}
}

// Cancel, undo, play on: the undo of that undo cancels it again and keeps what was played; nothing goes back to old results.
func TestCancelTwiceKeepsResultsPostgres(t *testing.T) {
	c := cup198(t, FormatRoundRobin)
	c.press(fmt.Sprintf("x17:tc:%d:9", c.tr.ID))
	c.undo()
	un := lastAction(t, c.s)
	c.changed(c.report(c.state().Ms[0], StateFinal, sc(2, 0, 0), time.Minute), false)
	was := results198(c.state())
	if out := c.at8(un); !strings.Contains(out, "Undone.") || c.reload().State != TStateCancelled {
		t.Fatal(out, c.tr.State)
	}
	c.same("cancelled again", was)
	c.undo()
	c.same("played on in between", was)
	if c.tr.State != TStateRunning {
		t.Fatal(c.tr.State)
	}
}

// An undone start and a new one: the matches of each count for its own bracket, and its end is its own.
func TestTwoStartsPostgres(t *testing.T) {
	c := cup198(t, FormatRoundRobin)
	start := lastAction(t, c.s)
	c.changed(c.report(c.state().Ms[0], StateFinal, sc(1, 0, 0), time.Hour), false)
	first := results198(c.state())
	c.at8(start)
	back := lastAction(t, c.s)
	c.press(fmt.Sprintf("x17:ts:%d:signup:9", c.tr.ID))
	second := c.report(c.state().Ms[0], StateFinal, sc(1, 0, 0), time.Minute)
	c.changed(second, false)
	if x := c.state().Ms[0]; x.AWins != 1 || x.State != TMPlayable {
		t.Fatalf("%+v", x)
	}
	if out := c.at8(back); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	if got := c.reload(); got.State != TStateRunning || results198(c.state()) != first {
		t.Fatal(results198(c.state()), "\nwant\n", first)
	}
	all, _ := c.s.SetSessions(context.Background(), c.tr.ID, 0)
	if len(all) != 1 || all[0].ID == second.ID {
		t.Fatal(len(all), "matches")
	}
}

// Played to its end, the start undone, played again: a new end, told as one.
func TestPlayedToTheEndTwicePostgres(t *testing.T) {
	c := cup198(t, FormatRoundRobin)
	start := lastAction(t, c.s)
	played8(c)
	ended := c.tr.FinishedAt
	role := c.b.guildSettings(testOff).ChampionHolder
	if out := c.at8(start); role == "" || !strings.Contains(out, "Undone.") {
		t.Fatal(role, out)
	}
	if h := c.b.guildSettings(testOff).ChampionHolder; h != "" {
		t.Fatal("the role stayed with ", h)
	}
	back := lastAction(t, c.s)
	c.rd.take()
	c.press(fmt.Sprintf("x17:ts:%d:signup:9", c.tr.ID))
	wins := ""
	for n := 0; n < 9 && c.reload().State == TStateRunning; n++ {
		for _, m := range c.state().Ms {
			if m.State == TMPlayable {
				wins += c.changed(c.report(m, StateFinal, sc(2, 0, 0), time.Minute), false)
				break
			}
		}
	}
	if !strings.Contains(wins, "wins **Winter Cup**") || strings.Contains(wins, "Correction") || !c.tr.FinishedAt.After(ended) {
		t.Fatal(wins, c.tr.FinishedAt)
	}
	// The first end back: its champion has the role, its end is the old one.
	if out := c.at8(back); !strings.Contains(out, "Undone.") || c.reload().State != TStateFinished || !c.tr.FinishedAt.Equal(ended) || c.b.guildSettings(testOff).ChampionHolder != c.tr.Champion {
		t.Fatal(out, c.tr.State, c.tr.FinishedAt)
	}
}

// An undo that can't do anything says why, and works once it can.
func TestUndoWithoutEffectPostgres(t *testing.T) {
	ctx := context.Background()
	b, rd, _, s := b17cBot(t)
	mod := member("9", testModRole)
	b.onInteraction(b.s, tCreate(b, testOff, mod, tConf("Cup", FormatSwiss, 3)))
	tr, _ := s.ActiveTournament(ctx, testOff)
	c := &cup100{t: t, b: b, rd: rd, s: s, tr: tr, id: 9500}
	for _, id := range []string{"1001", "1002", "1003", "1004"} {
		_, _ = s.AddPlayer(ctx, tr.ID, id, 1000)
	}
	c.edit8(func(conf *TConfSnap) { conf.Format = FormatDoubleElim })
	format := lastAction(t, s)
	c.edit8(func(conf *TConfSnap) { conf.Rules.MaxPlayers, conf.BestOf = 8, 5 })
	both := lastAction(t, s)
	c.press(fmt.Sprintf("x17:ts:%d:signup:9", tr.ID))
	start := lastAction(t, s)
	if out := c.at8(format); strings.Contains(out, "Undo this?") || strings.Contains(out, "Undone.") || strings.Count(out, "Undo its start first.") != 2 {
		t.Fatal(out)
	}
	if out := c.at8(both); !strings.Contains(out, "What only counts before the start stays as it is.") || !strings.Contains(out, "Undone.") || c.reload().BestOf != 3 || c.tr.Rules.MaxPlayers != 8 {
		t.Fatal(out)
	}
	c.at8(start)
	if out := c.at8(format); !strings.Contains(out, "Undone.") || c.reload().Format != FormatSwiss {
		t.Fatal(out)
	}
	c.edit8(func(conf *TConfSnap) { conf.Name = "Other" })
	name := lastAction(t, s)
	c.edit8(func(conf *TConfSnap) { conf.Name = "Cup" })
	if out := c.at8(name); !strings.Contains(out, "has those settings already") || strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
}

// Starts by itself: at the time that is shown, also with check-in; not after an undo and an edit, unless a new time is set.
func TestStartsByItselfAsShownPostgres(t *testing.T) {
	ctx := context.Background()
	b, rd, _, s := b17cBot(t)
	mod := member("9", testModRole)
	now := b.now().Truncate(time.Minute)
	b.now = func() time.Time { return now }
	c := &cup100{t: t, b: b, rd: rd, s: s}
	tick := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		rd.take()
		b.tournamentTick(ctx)
		b.checkInTick(ctx)
		return sent17(rd.take())
	}
	start := now.Add(2 * time.Hour)
	b.onInteraction(b.s, tCreate(b, testOff, mod, tConf("Cup", FormatSwiss, 3, func(c *TConfSnap) { c.Deadline, c.StartsAt, c.CheckIn, c.Rules.AutoStart = start, start, 30, true })))
	c.tr, _ = s.ActiveTournament(ctx, testOff)
	out := sent17(rd.take())
	in := start.Add(-30 * time.Minute)
	for _, want := range []string{fmt.Sprintf("Sign-ups close <t:%d:f> · starts <t:%d:f>", in.Unix(), start.Unix()), "Sign-ups close " + WhenConfirm(in)} { // the post, the answer
		if !strings.Contains(out, want) {
			t.Fatalf("%q not in %s", want, out)
		}
	}
	if card := sent17(c.press(fmt.Sprintf("x59:ct:%d:9", c.tr.ID))); !strings.Contains(card, fmt.Sprintf("sign-ups close <t:%d:f>", in.Unix())) || !strings.Contains(card, fmt.Sprintf("Starts <t:%d:f> (by itself)", start.Unix())) {
		t.Fatal(card)
	}
	_, _ = s.AddPlayer(ctx, c.tr.ID, "1001", 1000)
	_, _ = s.AddPlayer(ctx, c.tr.ID, "1002", 1000)
	now = in
	if tick(); c.reload().State != TStateSignup {
		t.Fatal(c.tr.State)
	}
	now = in.Add(20 * time.Second)
	if tick(); c.reload().State != TStateCheckIn || !c.tr.CheckInEnds.Equal(start) {
		t.Fatal(c.tr.State, c.tr.CheckInEnds, start)
	}
	if v, _ := s.Meta(ctx, fmt.Sprintf("auto_start:%d", c.tr.ID)); v != "" {
		t.Fatal("kept as dealt with before it was done: ", v)
	}
	for _, id := range []string{"1001", "1002"} {
		_, _ = s.SetCheckedIn(ctx, c.tr.ID, id, true)
	}
	now = start.Add(time.Second)
	if tick(); c.reload().State != TStateRunning {
		t.Fatal(c.tr.State)
	}
}

// A start that was undone doesn't happen again by an edit, only at a new time that is ahead.
func TestUndoneStartStaysUndonePostgres(t *testing.T) {
	ctx := context.Background()
	b, rd, _, s := b17cBot(t)
	now := b.now().Truncate(time.Minute)
	b.now = func() time.Time { return now }
	c := &cup100{t: t, b: b, rd: rd, s: s}
	tick := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		rd.take()
		b.tournamentTick(ctx)
		return sent17(rd.take())
	}
	start := now.Add(time.Hour)
	b.onInteraction(b.s, tCreate(b, testOff, member("9", testModRole), tConf("Cup", FormatSwiss, 3, func(c *TConfSnap) { c.Deadline, c.StartsAt, c.Rules.AutoStart = start, start, true })))
	c.tr, _ = s.ActiveTournament(ctx, testOff)
	_, _ = s.AddPlayer(ctx, c.tr.ID, "1001", 1000)
	_, _ = s.AddPlayer(ctx, c.tr.ID, "1002", 1000)
	now = start.Add(time.Second)
	if tick(); c.reload().State != TStateRunning {
		t.Fatal(c.tr.State)
	}
	// Back to sign-ups, then edits: a check-in of another length, no start time, only a deadline that has passed.
	as, _ := s.RecentModActions(ctx, 20)
	for _, a := range as {
		if strings.Contains(a.Summary, "started by itself") {
			c.at8(a)
		}
	}
	if c.reload(); c.tr.State != TStateSignup {
		t.Fatal(c.tr.State)
	}
	now = now.Add(10 * time.Minute)
	for _, f := range []func(conf *TConfSnap){func(*TConfSnap) {}, func(conf *TConfSnap) { conf.CheckIn = 15 }, func(conf *TConfSnap) { conf.CheckIn = 0 }, func(conf *TConfSnap) { conf.StartsAt = time.Time{} }} {
		if x := confOf(c.tr, b.startsAt(ctx, c.tr)); !func() bool { y := x; f(&y); return SameConf(x, y) }() {
			c.edit8(f)
		}
		if out := tick(); c.reload().State != TStateSignup || strings.Contains(out, "should start now") || strings.Contains(out, "have closed") {
			t.Fatal(c.tr.State, out)
		}
	}
	// A new time that is ahead counts again.
	next := now.Add(time.Hour)
	c.edit8(func(conf *TConfSnap) { conf.Deadline, conf.StartsAt = time.Time{}, next })
	now = next.Add(time.Second)
	if tick(); c.reload().State != TStateRunning {
		t.Fatal(c.tr.State)
	}
}

// Removing a player says what else changes before anything happens; the new champion is told why, and only a new one is.
func TestRemoveSaysWhatChangesPostgres(t *testing.T) {
	c := cup198(t, FormatRoundRobin)
	played8(c)
	champ, last := c.tr.Champion, ""
	for _, s := range StandingsOf(c.tr, c.state().Ps, c.state().Ms) {
		last = s.ID
	}
	if out := sent17(c.press(fmt.Sprintf("x17:tf:%d:%s:9", c.tr.ID, last))); !strings.Contains(out, "is out of **Winter Cup**") || strings.Contains(out, "Correction") || c.reload().Champion != champ {
		t.Fatal(out)
	}
	calls := c.pick(fmt.Sprintf("x59:fp:%d:9", c.tr.ID), champ)
	yes := b55YesID(calls)
	if out := sent17(calls); !strings.Contains(out, "Champion: ") || strings.Count(yes, ":") != 5 {
		t.Fatal(yes, out)
	}
	// A button without what changes (an older one) asks.
	if out := sent17(c.press(fmt.Sprintf("x17:tf:%d:%s:9", c.tr.ID, champ))); !strings.Contains(out, "Champion: ") || !strings.Contains(out, yes) || c.state().player8(champ).Dropped {
		t.Fatal(out)
	}
	out := sent17(c.press(yes))
	if c.reload().Champion == champ || !strings.Contains(out, "<@"+champ+"> was removed, so <@"+c.tr.Champion+"> is the champion.") || strings.Contains(out, "was fixed") ||
		!strings.Contains(out, `"users":["`+c.tr.Champion+`"]`) {
		t.Fatal(out)
	}
	// Swiss: a round that nobody has played yet is paired again.
	c = cup198(t, FormatSwiss)
	for k := 0; k < 2; k++ {
		c.changed(c.report(c.state().Ms[k], StateFinal, sc(2, 0, 0), time.Minute), false)
	}
	if st := c.state(); st.T.Round != 2 {
		t.Fatal(dump198(st))
	}
	if out := sent17(c.pick(fmt.Sprintf("x59:fp:%d:9", c.tr.ID), c.state().Ms[2].A)); !strings.Contains(out, "Round 2 is paired again: other players in set") {
		t.Fatal(out)
	}
}

func (s TState) player8(id string) TPlayer { return *s.player(id) }

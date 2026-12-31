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

// A match of the first set doesn't count, and that is undone; it is upheld after the best of was edited: nothing that was played is lost.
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

// A set that comes back half played has a time limit; one whose match was cancelled doesn't come back as decided by it; the undo of
// more time is for the set as it was.
func TestSetsComeBackRightPostgres(t *testing.T) {
	ctx := context.Background()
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
	out := sent17(c.press(fmt.Sprintf("x57:uy:%d:9", more.ID)))
	if m := c.state().Ms[2]; strings.Contains(out, "Undone.") || !m.Deadline.Equal(now.Deadline) {
		t.Fatal(out, m.Deadline)
	}
	if a, _, _ := c.s.ModActionByID(ctx, more.ID); !a.UndoneAt.IsZero() {
		t.Fatal("the refused undo is used up")
	}
	c.undo()
	if m := c.state().Ms[2]; !samePair(m.A, m.B, half.A, half.B) || m.AWins+m.BWins != 1 || m.Deadline.Before(time.Now().Add(100*time.Hour)) {
		t.Fatalf("%+v", m)
	}
	// Decided by a match, then by a mod, then the match is cancelled: the undo of the mod's result opens it.
	c = cup198(t, FormatRoundRobin)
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

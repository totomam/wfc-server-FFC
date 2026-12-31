package main

import (
	"strings"
	"testing"
	"time"
)

func TestScheduleIsTrue(t *testing.T) {
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	for _, c := range []struct {
		name                    string
		deadline, starts, check int // minutes from now; 0 = none
		auto                    bool
		closes, start           int
		byItself                bool
	}{
		{"a mod starts it", 60, 120, 30, false, 60, 120, false},
		{"by itself", 0, 120, 0, true, 120, 120, true},
		{"check-in closes sign-ups", 120, 120, 30, true, 90, 120, true},
		{"the deadline is before check-in", 60, 120, 30, true, 60, 120, true},
		{"only a deadline, with check-in", 60, 0, 30, true, 60, 90, true},
		{"no time for check-in before the start", 0, 20, 30, true, 20, 50, true},
		{"no time given", 0, 0, 0, true, 0, 0, false},
	} {
		conf := DefaultConf("Cup")
		conf.AutoFrom, conf.CheckIn, conf.Rules.AutoStart = t0, c.check, c.auto
		if c.deadline > 0 {
			conf.Deadline = at(c.deadline)
		}
		if c.starts > 0 {
			conf.StartsAt = at(c.starts)
		}
		same := func(x time.Time, m int) bool { return m == 0 && x.IsZero() || m > 0 && x.Equal(at(m)) }
		if closes, start, auto := conf.schedule(); !same(closes, c.closes) || !same(start, c.start) || auto != c.byItself {
			t.Errorf("%s: %v %v %v", c.name, closes, start, auto)
		}
	}
	past := DefaultConf("Cup")
	past.AutoFrom, past.StartsAt, past.Rules.AutoStart = at(10), at(5), true
	if l1, l2 := ConfLines(past); !past.autoAt().IsZero() || !strings.Contains(l2, "(you start it)") {
		t.Error("a time that had passed: ", l1, l2)
	}
}

// Round robin: the next round waits for a set of an earlier one that is played again.
func TestRoundRobinWaitsForEarlierRounds(t *testing.T) {
	s := start198(FormatRoundRobin, 6)
	play := func(round int) {
		for _, m := range s.Ms {
			if m.Round == round && m.State == TMPlayable {
				SetResult(m, 2, 0, "play")
			}
		}
		s = s.forward()
	}
	play(1)
	s = plan198(t, s, opReplay(0))
	if s.T.Round == 1 { // nobody had played round 2: it was taken back
		s = start198(FormatRoundRobin, 6)
		play(1)
		for _, m := range s.Ms {
			if m.Round == 2 {
				m.SessionID = 1
				SetResult(m, 2, 0, "play")
				break
			}
		}
		s = plan198(t, s, opReplay(0))
	}
	play(2)
	if s.T.Round != 2 {
		t.Fatal(dump198(s))
	}
	play(1)
	if s.T.Round != 3 {
		t.Fatal(dump198(s))
	}
}

// Another Ready time is for the sets that open from now on; put back, the open sets have theirs again while it isn't up.
func TestReadyTimeEditAndBack(t *testing.T) {
	s := start198(FormatDoubleElim, 4)
	s.T.NoShowMinutes = 30
	s.Ms[0].PlayableAt, s.Ms[1].PlayableAt = t0.Add(-10*time.Minute), t0.Add(-40*time.Minute)
	c := confOf(&s.T, time.Time{})
	was := c
	c.NoShow = 60
	x := plan198(t, s, opConf(c, nil))
	if readyCounts(&x.T, x.Ms[0]) || NoShowAction(x.Ms[0], t0.Add(2*time.Hour), 60, false) != "" {
		t.Fatal(x.Ms[0].MoreTime)
	}
	x = plan198(t, x, opConf(was, nil))
	if !readyCounts(&x.T, x.Ms[0]) || x.Ms[0].MoreTime != 0 || readyCounts(&x.T, x.Ms[1]) {
		t.Fatal(x.Ms[0].MoreTime, x.Ms[1].MoreTime)
	}
}

func TestOpponentsPointsOnlyInSwiss(t *testing.T) {
	c := DefaultConf("Cup")
	c.Rules.Ties = TiesOpponents
	for f, want := range map[string]bool{FormatSwiss: true, FormatRoundRobin: false, FormatDoubleElim: false} {
		c.Format = f
		if s := rulesText(c, true); strings.Contains(s, "opponents") != want {
			t.Error(f, s)
		}
	}
}

// A set that is played again from the start keeps that, also when an earlier set is changed and changed back in between: its battles
// from before never count again.
func TestPlayAgainStaysAfterEarlierChange(t *testing.T) {
	s := start198(FormatDoubleElim, 4)
	SetResult(s.Ms[0], 2, 0, "play")
	SetResult(s.Ms[1], 2, 0, "play")
	s = s.forward()
	a, b := s.Ms[2].A, s.Ms[2].B
	SetResult(s.Ms[2], 2, 0, "play")
	s = plan198(t, s.forward(), opReplay(2))
	from := s.Ms[2].CountsFrom
	if from.IsZero() || s.Ms[2].State != TMPlayable {
		t.Fatal(dump198(s))
	}
	s = plan198(t, s, opResult(0, 0, 2, "mod:9"))
	if samePair(s.Ms[2].A, s.Ms[2].B, a, b) {
		t.Fatal(dump198(s))
	}
	s = plan198(t, s, opResult(0, 2, 0, "mod:9"))
	if m := s.Ms[2]; !samePair(m.A, m.B, a, b) || m.State != TMPlayable || !m.CountsFrom.Equal(from) {
		t.Fatal(m.CountsFrom, dump198(s))
	}
}

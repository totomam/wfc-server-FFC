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

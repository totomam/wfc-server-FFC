package battlebot

import (
	"math/rand"
	"os"
	"slices"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

func sameMax(n int) {
	c := ffcmatch.GetConfig()
	c.BattleBotSameVivosaur = n
	ffcmatch.SetConfigForTest(c)
}

// longest is the longest run of battles with the same vivosaur.
func longest(threes [][3]int) (n int) {
	run := map[int]int{}
	for _, three := range threes {
		for r := range run {
			if !slices.Contains(three[:], r) {
				delete(run, r)
			}
		}
		for _, r := range three {
			run[r]++
			n = max(n, run[r])
		}
	}
	return n
}

// play is what the bot fields in n battles against host, as the relay asks for it.
func play(t *testing.T, host uint32, n int, anyone bool, theirs [5]int) (out [][3]int) {
	t.Helper()
	rng := rand.New(rand.NewSource(3))
	for i := 0; i < n; i++ {
		tm := pickFor(t, host, rng, anyone)
		if got, extras, ok := SameTier(host, theirs, tm, rng); ok {
			tm = got
			if extras != [2]Extra{tm.Bench[0], tm.Bench[1]} {
				t.Fatal("extras", extras, tm.Bench)
			}
		}
		if n := len(slices.Compact(slices.Sorted(slices.Values(tm.Lobby[:])))); n != 5 {
			t.Fatalf("lobby %v", tm.Lobby)
		}
		three := tm.Rows
		if !anyone {
			var err error
			if three, _, err = CounterPick(host, fiveOf(tm), theirs, rng); err != nil {
				t.Fatal(err)
			}
			Remember(host, theirs)
		} else {
			Saw(host, theirs[0], theirs[1], theirs[2])
		}
		Fielded(host, three)
		out = append(out, three)
	}
	return out
}

func TestB194NoVivosaurThreeTimesInARow(t *testing.T) {
	for _, anyone := range []bool{false, true} {
		tierSetup(t)
		sameMax(2)
		c, a := [5]int{9, 12, 40, 42, 43}, [5]int{1, 2, 40, 6, 10}
		for name, theirs := range map[string][5]int{"one C team": c, "one A team": a} { // the hardest case: the same five every time
			ResetMemoryForTest()
			threes := play(t, 7, 30, anyone, theirs)
			run := longest(threes)
			if run > 3 { // only two of the five are left after AAA AAA: one has to play a third time
				t.Errorf("%s, anyone %v: one vivosaur %d times in a row: %v", name, anyone, run, threes)
			}
			ResetMemoryForTest()
			sameMax(-1)
			if run = longest(play(t, 7, 30, anyone, theirs)); run < 20 {
				t.Errorf("%s, anyone %v, no limit: %d in a row", name, anyone, run)
			}
			sameMax(2)
		}
		ResetMemoryForTest()
		if run := longest(play(t, 7, 40, anyone, [5]int{2, 6, 40, 42, 43})); run > 2 { // three B teams
			t.Errorf("B tier, anyone %v: %d in a row", anyone, run)
		}
	}
}

func TestB194Resting(t *testing.T) {
	clock := memorySetup(t, 30, false)
	for range 3 {
		Fielded(7, [3]int{1, 2, 3})
	}
	if r := resting(7); r != nil { // batch 205: off unless set
		t.Fatalf("not set: %v rest", r)
	}
	sameMax(2)
	Fielded(7, [3]int{1, 2, 3})
	if r := resting(7); r != nil {
		t.Fatalf("after one battle %v rest", r)
	}
	Fielded(7, [3]int{4, 2, 1})
	if r := resting(7); !slices.Equal(slices.Sorted(slices.Values(r)), []int{1, 2}) {
		t.Fatalf("after two battles %v rest, want 1 and 2", r)
	}
	if r := resting(8); r != nil {
		t.Fatalf("another player: %v", r)
	}
	Fielded(7, [3]int{4, 5, 6})
	if r := resting(7); !slices.Equal(r, []int{4}) {
		t.Fatalf("1 and 2 have rested, 4 has not: %v", r)
	}
	*clock = clock.Add(8 * 24 * time.Hour)
	if r := resting(7); r != nil {
		t.Fatalf("after eight days %v", r)
	}
	sameMax(1)
	Fielded(7, [3]int{1, 2, 3})
	if r := resting(7); len(r) != 3 {
		t.Fatalf("limit 1: %v", r)
	}
	sameMax(-1)
	if r := resting(7); r != nil {
		t.Fatalf("switched off: %v", r)
	}
	Fielded(7, [3]int{1, 2, 3})
	if len(fielded) != 0 {
		t.Fatal("switched off and still kept")
	}
}

// The pool's teams stay as they were read: a rested three is a copy.
func TestB194PoolUnchanged(t *testing.T) {
	tierSetup(t)
	before := slices.Clone(teamsOfTier("C"))
	bench := slices.Clone(before[0].Bench)
	play(t, 7, 10, true, [5]int{9, 12, 40, 42, 43})
	if after := teamsOfTier("C"); after[0].Rows != before[0].Rows || after[0].Kaseki != before[0].Kaseki || !slices.Equal(after[0].Bench, bench) {
		t.Fatalf("%v, was %v", after[0], before[0])
	}
}

// Silver fossils stay with their vivosaur.
func TestB194Fossils(t *testing.T) {
	tierSetup(t)
	c := teamsOfTier("C")[0] // 18 has 900
	want := map[int]int{}
	for i, r := range c.Rows {
		want[r] = c.Kaseki[i]
	}
	for _, e := range c.Bench {
		want[e.Row] = e.Kaseki
	}
	got := restThree(c, []Team{c}, c.Rows[:2])
	for i, r := range got.Rows {
		if got.Kaseki[i] != want[r] {
			t.Errorf("%d has %d, want %d", r, got.Kaseki[i], want[r])
		}
	}
	for _, e := range got.Bench {
		if e.Kaseki != want[e.Row] {
			t.Errorf("%d has %d, want %d", e.Row, e.Kaseki, want[e.Row])
		}
	}
	if restingIn(got.Rows, c.Rows[:2]) != 0 {
		t.Errorf("%v fields one of %v", got.Rows, c.Rows[:2])
	}
}

// With the live files (FFC_TIER_TEAMS and FFC_TRIO_MODEL): how often one player meets each vivosaur, with and without the limit.
func TestB194RealFiles(t *testing.T) {
	teams, model := os.Getenv("FFC_TIER_TEAMS"), os.Getenv("FFC_TRIO_MODEL")
	if teams == "" || model == "" {
		t.Skip("FFC_TIER_TEAMS and FFC_TRIO_MODEL are not set")
	}
	memorySetup(t, 30, false)
	c := ffcmatch.GetConfig()
	c.BattleBotTierTeams, c.BattleBotCounterPick = teams, model
	ffcmatch.SetConfigForTest(c)
	five := map[string][5]int{}
	for _, tr := range tierRows {
		if ts := teamsOfTier(tr.tier); len(ts) > 0 {
			five[tr.tier] = fiveOf(ts[len(ts)-1])
		}
	}
	for _, anyone := range []bool{false, true} {
		for tier, theirs := range five {
			for _, limit := range []int{-1, 2, 1} {
				ResetMemoryForTest()
				sameMax(limit)
				start := time.Now()
				threes := play(t, 7, 60, anyone, theirs)
				n := map[int]int{}
				top, row := 0, 0
				m, err := LoadTrioModel(model)
				if err != nil {
					t.Fatal(err)
				}
				win := 0.0
				for _, three := range threes {
					sortTrio(&three)
					for _, b := range trios(theirs) {
						win += m.Predict(three, b) / 600
					}
				}
				for _, three := range threes {
					for _, r := range three {
						if n[r]++; n[r] > top {
							top, row = n[r], r
						}
					}
				}
				t.Logf("anyone %-5v tier %-2s limit %2d: longest run %d, most met row %d in %d of 60, %d different, model win chance %.0f%%, %v a battle", anyone, tier, limit, longest(threes), row, top, len(n), 100*win, time.Since(start)/60)
			}
		}
	}
}

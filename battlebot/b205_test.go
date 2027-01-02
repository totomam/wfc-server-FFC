package battlebot

import (
	"math/rand"
	"slices"
	"testing"

	"wwfc/ffcmatch"
)

// Batch 205: every team of the tier comes, whatever the player showed in the last battle.
func TestB205AnyTeamOfTheTier(t *testing.T) {
	tierSetup(t)
	c := [5]int{2, 6, 40, 42, 43}
	Remember(7, c)
	rng, seen := rand.New(rand.NewSource(1)), map[string]bool{}
	n := len(teamsOfTier("B"))
	for range n {
		seen[pickFor(t, 7, rng, false).ID] = true
	}
	if n < 2 || len(seen) != n {
		t.Fatalf("%d of %d teams in %d battles", len(seen), n, n)
	}
}

func TestB205Place(t *testing.T) {
	old := placement
	defer func() { placement = old }()
	placement.Front, placement.Back = map[int]float64{2: .5, 3: -.2}, map[int]float64{3: .4, 1: -.3}
	for three, want := range map[[3]int]struct {
		order [3]int
		form  int
	}{
		{1, 2, 3}: {[3]int{2, 1, 3}, 0}, // 2 alone in front
		{1, 3, 4}: {[3]int{1, 4, 3}, 1}, // 3 alone behind
		{7, 8, 9}: {[3]int{7, 8, 9}, 0}, // unknown: as listed
	} {
		if o, f := Place(three); o != want.order || f != want.form {
			t.Errorf("%v: %v in formation %d, want %v", three, o, f, want)
		}
	}
}

func TestB205Front(t *testing.T) {
	tierSetup(t)
	model := ffcmatch.GetConfig().BattleBotCounterPickPath()
	m, err := LoadTrioModel(model)
	if err != nil {
		t.Skip("no model in this test setup")
	}
	five := [5]int{9, 12, 40, 42, 43}
	pool := teamsOfTier("C")[0]
	before := pool
	got, extras, note, ok := Front(7, pool, [2]Extra{pool.Bench[0], pool.Bench[1]}, five)
	if !ok {
		t.Fatal("not placed")
	}
	p := m.Predict(got.Rows, [3]int(five[:3]))
	for _, a := range trios(fiveOf(pool)) {
		if m.Predict(a, [3]int(five[:3])) > p+1e-9 {
			t.Errorf("%v does better than %v (%s)", a, got.Rows, note)
		}
	}
	if n := slices.Compact(slices.Sorted(slices.Values(got.Lobby[:]))); len(n) != 5 || got.Lobby[3] != extras[0].Row || [3]int(got.Lobby[:3]) != got.Rows {
		t.Errorf("lobby %v, three %v, others %v", got.Lobby, got.Rows, extras)
	}
	fossil := map[int]int{pool.Bench[0].Row: pool.Bench[0].Kaseki, pool.Bench[1].Row: pool.Bench[1].Kaseki}
	for i, r := range pool.Rows {
		fossil[r] = pool.Kaseki[i]
	}
	for i, r := range got.Rows {
		if got.Kaseki[i] != fossil[r] {
			t.Errorf("%d has fossil %d, want %d", r, got.Kaseki[i], fossil[r])
		}
	}
	if pool.Rows != before.Rows || !slices.Equal(pool.Bench, teamsOfTier("C")[0].Bench) {
		t.Error("the pool's team changed")
	}
}

// Levels 1 to 9 do not look at the player's five.
func TestB205LowLevels(t *testing.T) {
	tierSetup(t)
	c := ffcmatch.GetConfig()
	c.BattleBotLadder = true
	five := [5]int{9, 12, 40, 42, 43}
	pool := teamsOfTier("C")[0]
	for level, want := range map[int]bool{1: false, 9: false, 10: true, 20: true} {
		c.BattleBotLadderStart = level
		ffcmatch.SetConfigForTest(c)
		if Adapts(7, five) != want {
			t.Errorf("level %d: adapts %v", level, !want)
		}
		if _, _, _, ok := Front(7, pool, [2]Extra{pool.Bench[0], pool.Bench[1]}, five); ok && !want {
			t.Errorf("level %d: placed", level)
		}
	}
}

// Every level of the ladder draws from all its teams, also in a friend battle with a player whose last five is known.
func TestB205RandomTeamAtEveryLevel(t *testing.T) {
	tierSetup(t)
	c := ffcmatch.GetConfig()
	c.BattleBotLadder = true
	for level := 1; level <= LadderLevels; level++ {
		c.BattleBotLadderStart = level
		ffcmatch.SetConfigForTest(c)
		for _, anyone := range []bool{false, true} {
			ResetMemoryForTest()
			Remember(7, [5]int{2, 6, 40, 42, 43})
			rng, seen, n := rand.New(rand.NewSource(int64(level))), map[string]bool{}, len(teamsFor(7, "B"))
			for range 2 * n {
				seen[pickFor(t, 7, rng, anyone).ID] = true
			}
			if n < 2 || len(seen) != n {
				t.Errorf("level %d, anyone %v: %d of %d teams", level, anyone, len(seen), n)
			}
		}
	}
}

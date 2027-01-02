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
	placement = map[int]float64{2: .5, 3: -.2, 4: .1}
	for three, want := range map[[3]int][3]int{
		{1, 2, 3}: {2, 1, 3},
		{1, 3, 2}: {2, 1, 3},
		{2, 1, 3}: {2, 1, 3},
		{1, 4, 3}: {1, 4, 3}, // not clearly better
		{7, 8, 9}: {7, 8, 9}, // unknown
	} {
		if got := Place(three); got != want {
			t.Errorf("%v: %v, want %v", three, got, want)
		}
	}
	if len(old) < 190 {
		t.Errorf("placement.json has %d vivosaurs", len(old))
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
	got, extras, note, ok := Front(7, pool, [2]Extra{pool.Bench[0], pool.Bench[1]}, five, rand.New(rand.NewSource(1)))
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

// The lower levels pick against the player's five more often with each level, from level 10 on always.
func TestB205LowLevels(t *testing.T) {
	tierSetup(t)
	c := ffcmatch.GetConfig()
	c.BattleBotLadder = true
	rng := rand.New(rand.NewSource(1))
	for level, want := range map[int]int{1: 0, 4: 300, 9: 800, 10: 1000, 20: 1000} {
		c.BattleBotLadderStart = level
		ffcmatch.SetConfigForTest(c)
		n := 0
		for range 1000 {
			if Adapts(7, [5]int{9, 12, 40, 42, 43}, rng) {
				n++
			}
		}
		if n < want-50 || n > want+50 || (want == 0 || want == 1000) && n != want {
			t.Errorf("level %d picks %d times in 1000, want %d", level, n, want)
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

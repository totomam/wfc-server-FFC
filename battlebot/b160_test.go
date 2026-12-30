package battlebot

import (
	"math/rand"
	"slices"
	"testing"

	"wwfc/ffcmatch"
)

func TestB160Avoid(t *testing.T) {
	m := &TrioModel{nv: 220, w: map[int64]float64{}}
	set := func(w map[int]float64) {
		m.w = map[int64]float64{}
		for r, v := range w {
			m.w[int64(r)] = v
		}
	}
	mine, theirs := [5]int{33, 40, 41, 42, 43}, [5]int{50, 51, 52, 53, 54}
	for _, pick := range []func([5]int, [5]int, ...int) ([3]int, float64){m.Best, m.BestByHabit} {
		set(map[int]float64{33: 0.5, 40: 0.3, 41: 0.3, 42: 0.2}) // 33 is a little better than the others
		if a, _ := pick(mine, theirs); !slices.Contains(a[:], 33) {
			t.Fatalf("without the list %v", a)
		}
		if a, _ := pick(mine, theirs, 33, 80, 81); a != [3]int{40, 41, 42} {
			t.Fatalf("with the list %v", a)
		}
		set(map[int]float64{33: 6, 40: 0.3, 41: 0.3, 42: 0.2}) // far better: it is fielded all the same
		if a, w := pick(mine, theirs, 33); !slices.Contains(a[:], 33) || w < 0.8 {
			t.Fatalf("far better and still left out: %v %v", a, w)
		}
	}
}

func TestB160AvoidInRemembered(t *testing.T) {
	memorySetup(t, 30, false)
	c := ffcmatch.GetConfig()
	c.BattleBotAvoid = []int{65} // in the top two rosters of memorySetup
	ffcmatch.SetConfigForTest(c)
	Remember(7, weakFive)
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < rememberBest; i++ {
		tm := pickFor(t, 7, rng, false)
		five := [5]int{tm.Rows[0], tm.Rows[1], tm.Rows[2], tm.Bench[0].Row, tm.Bench[1].Row}
		trio, _, err := CounterPick(7, five, weakFive, rng)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(trio[:], 65) {
			t.Fatalf("%v fields 65", trio)
		}
	}
}

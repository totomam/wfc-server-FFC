package battlebot

import (
	"encoding/json"
	"math/rand"
	"os"
	"testing"
)

// The bot counts on the host's first three, but not when the three that beats them loses badly to the others.
func TestB154BestByHabit(t *testing.T) {
	plainModel(t)
	m := &TrioModel{nv: 220, w: map[int64]float64{}}
	rng := rand.New(rand.NewSource(3))
	for r := 1; r < 220; r++ {
		m.w[int64(r)] = rng.NormFloat64()
	}
	score := func(a [3]int, theirs [5]int) float64 {
		first := [3]int{theirs[0], theirs[1], theirs[2]}
		sortTrio(&first)
		w, h := 2.0, 0.0
		for _, b := range trios(theirs) {
			p := m.Predict(a, b)
			w = min(w, p)
			if b == first {
				h += 0.39 * p
			} else {
				h += 0.61 / 9 * p
			}
		}
		return (h + w) / 2
	}
	for g := 0; g < 50; g++ {
		var mine, theirs [5]int
		perm := rng.Perm(200)
		for i := range mine {
			mine[i], theirs[i] = perm[i]+1, perm[i+5]+1
		}
		best, _ := m.BestByHabit(mine, theirs)
		for _, a := range trios(mine) {
			if score(a, theirs) > score(best, theirs)+1e-9 {
				t.Fatalf("game %d: %v is better than %v", g, a, best)
			}
		}
		theirs[4] = 0 // a preview of four: the plain worst case
		a, _ := m.BestByHabit(mine, theirs)
		if b, _ := m.Best(mine, theirs); a != b {
			t.Fatalf("preview of four: %v, want %v", a, b)
		}
	}
}

// FFC_PICK_CASES: a JSON list of {mine, theirs, rows} answered by the simulator's own "pick" (FFC_PICK_MODEL_NPZ = the model).
func TestB154SamePickAsSimulator(t *testing.T) {
	path := os.Getenv("FFC_PICK_CASES")
	if path == "" {
		t.Skip("FFC_PICK_CASES not set")
	}
	m, err := LoadTrioModel(os.Getenv("FFC_PICK_MODEL_NPZ"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Mine, Theirs [5]int
		Rows         [3]int
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	same, old := 0, 0
	for _, c := range cases {
		sortTrio(&c.Rows)
		got, _ := m.BestByHabit(c.Mine, c.Theirs)
		if got == c.Rows {
			same++
		} else {
			t.Errorf("%v vs %v: %v, the simulator picks %v", c.Mine, c.Theirs, got, c.Rows)
		}
		if b, _ := m.Best(c.Mine, c.Theirs); b == c.Rows {
			old++
		}
	}
	t.Logf("%d of %d as the simulator (the old rule: %d)", same, len(cases), old)
}

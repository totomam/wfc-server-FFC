package battlebot

import (
	"compress/gzip"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"testing"
)

const (
	realTrioModel  = "/opt/ffc-replay/repo/replay/counterpick/trio_model.npz"
	realCPTable    = "/opt/ffc-replay/repo/replay/counterpick/counterpick_150x149.json.gz"
	realTableTeams = "/opt/ffc-replay/repo/replay/tournament_teams_150.json" // the table indexes this file (its "format")
)

// The zero-sum solver on games with known answers.
func TestSolveZeroSum(t *testing.T) {
	// matching pennies: value 0.5, mix 50/50
	v, x := solveZeroSum([][]float64{{1, 0}, {0, 1}})
	if math.Abs(v-0.5) > 1e-9 || math.Abs(x[0]-0.5) > 1e-9 || math.Abs(x[1]-0.5) > 1e-9 {
		t.Fatalf("pennies: %v %v", v, x)
	}
	// a dominant row: value of its worst column
	v, x = solveZeroSum([][]float64{{0.7, 0.6}, {0.4, 0.5}})
	if math.Abs(v-0.6) > 1e-9 || math.Abs(x[0]-1) > 1e-9 {
		t.Fatalf("dominant: %v %v", v, x)
	}
	// rock-paper-scissors in win probabilities: 1/3 each, value 0.5
	v, x = solveZeroSum([][]float64{{0.5, 0, 1}, {1, 0.5, 0}, {0, 1, 0.5}})
	for _, p := range x {
		if math.Abs(p-1.0/3) > 1e-9 {
			t.Fatalf("rps: %v %v", v, x)
		}
	}
	// random games: the mix guarantees the value against every column, and sums to 1
	rng := rand.New(rand.NewSource(3))
	for g := 0; g < 200; g++ {
		M := make([][]float64, 10)
		for i := range M {
			M[i] = make([]float64, 10)
			for j := range M[i] {
				M[i][j] = rng.Float64()
			}
		}
		v, x := solveZeroSum(M)
		sum := 0.0
		for _, p := range x {
			sum += p
		}
		if math.Abs(sum-1) > 1e-6 {
			t.Fatalf("game %d: mix sums to %v", g, sum)
		}
		for j := 0; j < 10; j++ {
			e := 0.0
			for i := 0; i < 10; i++ {
				e += x[i] * M[i][j]
			}
			if e < v-1e-6 {
				t.Fatalf("game %d: column %d gets %v < value %v", g, j, e, v)
			}
		}
	}
}

func TestLobbyRows(t *testing.T) {
	b := make([]byte, 0x2d8)
	for i, r := range []int{24, 108, 124, 10, 32} {
		b[0xf8+0x60*i+0x58] = byte(r)
		b[0xf8+0x60*i+0x59] = 3 // the word's other bytes are not the species
	}
	if r, ok := LobbyRows(b); !ok || r != [5]int{24, 108, 124, 10, 32} {
		t.Fatalf("%v %v", r, ok)
	}
	b[0xf8+0x60*4+0x58] = 0 // four are enough
	if r, ok := LobbyRows(b); !ok || r != [5]int{24, 108, 124, 10, 0} || len(trios(r)) != 4 {
		t.Fatalf("four: %v %v", r, ok)
	}
	b[0xf8+0x60*4+0x58] = 24 // a repeat
	if _, ok := LobbyRows(b); ok {
		t.Fatal("repeated row accepted")
	}
	if _, ok := LobbyRows(b[:0x40]); ok {
		t.Fatal("short body accepted")
	}
}

// With the real model (skipped when it is not on this host): Predict matches predict_trio.py, and Pick's values are
// compared with the tournament session's table.
func TestTrioModelMatchesTable(t *testing.T) {
	m, err := LoadTrioModel(realTrioModel)
	if err != nil {
		t.Skip("no trio model on this host:", err)
	}
	tf, err := os.Open(realCPTable)
	if err != nil {
		t.Skip(err)
	}
	defer tf.Close()
	gz, err := gzip.NewReader(tf)
	if err != nil {
		t.Fatal(err)
	}
	var table any
	if err := json.NewDecoder(gz).Decode(&table); err != nil {
		t.Fatal(err)
	}
	var rows []any
	switch v := table.(type) {
	case []any:
		rows = v
	case map[string]any:
		for _, k := range []string{"pairs", "table", "rows", "data"} {
			if r, ok := v[k].([]any); ok {
				rows = r
			}
		}
	}
	if len(rows) == 0 {
		t.Fatalf("table layout not understood: %T", table)
	}
	data, err := os.ReadFile(realTableTeams)
	if err != nil {
		t.Fatal(err)
	}
	var tf2 struct {
		Teams []struct {
			RosterRows []int `json:"roster_rows"`
		} `json:"teams"`
	}
	if err := json.Unmarshal(data, &tf2); err != nil {
		t.Fatal(err)
	}
	five := func(i int) [5]int {
		var f [5]int
		copy(f[:], tf2.Teams[i].RosterRows)
		return f
	}
	n, worst, sumDiff := 0, 0.0, 0.0
	for k := 0; k < len(rows); k += 97 {
		r := rows[k].([]any)
		a, b, pct := int(r[0].(float64)), int(r[1].(float64)), r[2].(float64)
		v, mix := m.Pick(five(a), five(b))
		if len(mix) == 0 {
			t.Fatalf("pair %d/%d: empty mix", a, b)
		}
		d := math.Abs(v*100 - pct)
		sumDiff += d
		worst = math.Max(worst, d)
		n++
	}
	t.Logf("%d pairs: mean |value - table| %.2f points, worst %.2f", n, sumDiff/float64(n), worst)
	// The table blends in more battles than the model (README), so it is logged, not asserted: measured 9 points on
	// average. The reference value below is predict_trio.predict's own (stdlib transliteration, 2026-12-21).
	if p := m.Predict([3]int{109, 69, 97}, [3]int{53, 55, 75}); math.Abs(p-0.734092926103629) > 1e-6 {
		t.Fatalf("Predict = %v, predict_trio.py gives 0.734092926103629", p)
	}
}

// Best (owner: the best counter every time) is the trio with the highest worst case over the host's ten trios.
func TestBestIsMaximin(t *testing.T) {
	plainModel(t)
	rng := rand.New(rand.NewSource(7))
	m := &TrioModel{nv: 220, w: map[int64]float64{}}
	for r := 1; r < 220; r++ {
		m.w[int64(r)] = rng.NormFloat64()
	}
	for g := 0; g < 50; g++ {
		var mine, theirs [5]int
		perm := rng.Perm(200)
		for i := 0; i < 5; i++ {
			mine[i], theirs[i] = perm[i]+1, perm[i+5]+1
		}
		best, bw := m.Best(mine, theirs)
		for _, a := range trios(mine) {
			w := 2.0
			for _, b := range trios(theirs) {
				w = math.Min(w, m.Predict(a, b))
			}
			if w > bw+1e-12 {
				t.Fatalf("game %d: %v has worst case %v > Best %v (%v)", g, a, w, best, bw)
			}
		}
	}
}

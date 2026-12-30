package battlebot

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"

	"wwfc/ffcmatch"
)

// Batch 87: counter-picking. In a friend battle each side previews five vivosaurs (0x100b4) and then fields three of
// them blind. The bot picks its three from the host's five-vivosaur preview only, never from the host's real setup
// (which reaches the relay first), so it knows no more than a player would.
//
// The model is the tournament session's trio-vs-trio logistic model (ffc-assets replay/counterpick/trio_model.npz,
// from ~1.6M simulator battles; predict_trio.py is the reference): a sparse weight list over vivosaur terms, same-side
// pair terms and cross-side pair terms. Pick builds the 10 x 10 matrix of the bot's trios against the host's trios
// and solves the blind pick as a zero-sum game (the same Nash answer as predict_trio.pick); the bot then samples a
// trio from that mix, so it cannot be read and countered.

// TrioModel is the loaded model.
type TrioModel struct {
	nv int
	w  map[int64]float64
}

var (
	trioMu    sync.Mutex
	trioPath  string
	trioMtime time.Time
	trioModel *TrioModel
	trioErr   error
)

// LoadTrioModel returns the model at path, cached until the file changes. "" means no model (an error).
func LoadTrioModel(path string) (*TrioModel, error) {
	if path == "" {
		return nil, errors.New("no counter-pick model configured")
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	trioMu.Lock()
	defer trioMu.Unlock()
	if path == trioPath && st.ModTime().Equal(trioMtime) {
		return trioModel, trioErr
	}
	trioPath, trioMtime = path, st.ModTime()
	trioModel, trioErr = readTrioModel(path)
	return trioModel, trioErr
}

const maxTrioModelBytes = 16 << 20

func readTrioModel(path string) (*TrioModel, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	arrays := map[string][]byte{}
	descr := map[string]string{}
	for _, f := range zr.File {
		if f.UncompressedSize64 > maxTrioModelBytes {
			return nil, fmt.Errorf("%s too large", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxTrioModelBytes+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		d, data, err := npyData(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", f.Name, err)
		}
		arrays[f.Name], descr[f.Name] = data, d
	}
	nvb, idxb, valb := arrays["NV.npy"], arrays["idx.npy"], arrays["val.npy"]
	if descr["NV.npy"] != "<i8" || descr["idx.npy"] != "<i4" || descr["val.npy"] != "<f4" || len(nvb) != 8 ||
		len(idxb) != len(valb) || len(idxb)%4 != 0 {
		return nil, errors.New("trio model: unexpected arrays (want NV <i8, idx <i4, val <f4 of equal length)")
	}
	m := &TrioModel{nv: int(binary.LittleEndian.Uint64(nvb)), w: make(map[int64]float64, len(idxb)/4)}
	if m.nv <= 0 || m.nv > maxRow+1 {
		return nil, fmt.Errorf("trio model: NV %d", m.nv)
	}
	for i := 0; i < len(idxb); i += 4 {
		k := int64(int32(binary.LittleEndian.Uint32(idxb[i:])))
		m.w[k] = float64(math.Float32frombits(binary.LittleEndian.Uint32(valb[i:])))
	}
	return m, nil
}

var npyDescr = regexp.MustCompile(`'descr':\s*'([^']+)'.*'fortran_order':\s*False`)

// npyData returns a .npy file's dtype and raw data (version 1 or 2 header, C order only).
func npyData(b []byte) (string, []byte, error) {
	if len(b) < 10 || !bytes.HasPrefix(b, []byte("\x93NUMPY")) {
		return "", nil, errors.New("not a .npy file")
	}
	var hl, off int
	switch b[6] {
	case 1:
		hl, off = int(binary.LittleEndian.Uint16(b[8:])), 10
	case 2, 3:
		if len(b) < 12 {
			return "", nil, errors.New("short .npy header")
		}
		hl, off = int(binary.LittleEndian.Uint32(b[8:])), 12
	default:
		return "", nil, errors.New("unknown .npy version")
	}
	if off+hl > len(b) {
		return "", nil, errors.New("short .npy header")
	}
	mm := npyDescr.FindSubmatch(b[off : off+hl])
	if mm == nil {
		return "", nil, errors.New("unsupported .npy header")
	}
	return string(mm[1]), b[off+hl:], nil
}

func (m *TrioModel) get(k int) float64 { return m.w[int64(k)] }

// z is predict_trio._z: a's score against b (a and b sorted).
func (m *TrioModel) z(a, b [3]int) float64 {
	nv := m.nv
	op, oc := nv, nv+nv*nv
	s := 0.0
	for _, x := range a {
		s += m.get(x)
	}
	for _, x := range b {
		s -= m.get(x)
	}
	for i := 0; i < 3; i++ {
		for j := i + 1; j < 3; j++ {
			s += m.get(op + a[i]*nv + a[j])
			s -= m.get(op + b[i]*nv + b[j])
		}
	}
	for _, i := range a {
		for _, j := range b {
			s += m.get(oc+i*nv+j) - m.get(oc+j*nv+i)
		}
	}
	return s
}

// Predict is the probability that trio a beats trio b in one battle (predict_trio.predict).
func (m *TrioModel) Predict(a, b [3]int) float64 {
	sortTrio(&a)
	sortTrio(&b)
	return 1 / (1 + math.Exp(-(m.z(a, b)-m.z(b, a))/2))
}

func sortTrio(t *[3]int) { sort.Ints(t[:]) }

// trios lists the 3-of-5 choices of five rows (sorted, in itertools.combinations order).
func trios(five [5]int) [][3]int {
	var s []int
	for _, r := range five {
		if r != 0 { // batch 96: 0 = an empty slot of a team of three or four
			s = append(s, r)
		}
	}
	sort.Ints(s)
	var out [][3]int
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			for k := j + 1; k < len(s); k++ {
				out = append(out, [3]int{s[i], s[j], s[k]})
			}
		}
	}
	return out
}

// TrioChoice is one trio of a pick mix.
type TrioChoice struct {
	Rows [3]int
	P    float64
}

// Pick solves the blind 3-of-5 pick of mine against theirs: the bot's game value (win probability) and its trio mix
// (weights above 1%, largest first), as predict_trio.pick.
func (m *TrioModel) Pick(mine, theirs [5]int) (float64, []TrioChoice) {
	ta, tb := trios(mine), trios(theirs)
	M := make([][]float64, len(ta))
	for i, a := range ta {
		M[i] = make([]float64, len(tb))
		for j, b := range tb {
			M[i][j] = m.Predict(a, b)
		}
	}
	v, x := solveZeroSum(M)
	var mix []TrioChoice
	for i, p := range x {
		if p > 0.01 {
			mix = append(mix, TrioChoice{ta[i], p})
		}
	}
	sort.SliceStable(mix, func(i, j int) bool { return mix[i].P > mix[j].P })
	return v, mix
}

// avoidCost (batch 160) is what a trio with a species of battle_bot_avoid loses in the pick's comparison: it is still fielded when the
// others are clearly worse. The model rates these species for their status moves, which do little for the bot.
const avoidCost = 0.2

func costOf(trio [3]int, avoid []int) float64 {
	cost := clauseCostOf(trio)
	for _, r := range trio {
		if slices.Contains(avoid, r) {
			return max(cost, avoidCost)
		}
	}
	return cost
}

// Best is the pure maximin trio of mine against theirs: the highest worst-case win probability over the host's ten
// possible trios (ties: the higher average), and that worst case. avoid: see avoidCost.
func (m *TrioModel) Best(mine, theirs [5]int, avoid ...int) ([3]int, float64) {
	return m.best(mine, theirs, avoid, nil)
}

// best is Best without the vivosaurs of rest, if three others are there (batch 194).
func (m *TrioModel) best(mine, theirs [5]int, avoid, rest []int) ([3]int, float64) {
	ta, tb := trios(mine), trios(theirs)
	var best [3]int
	bs, bw, ba := math.Inf(-1), 0.0, -1.0
	for _, a := range ta {
		w, sum := 2.0, 0.0
		for _, b := range tb {
			p := m.Predict(a, b)
			w = math.Min(w, p)
			sum += p
		}
		avg, s := sum/float64(len(tb)), w-costOf(a, avoid)-restCost*float64(restingIn(a, rest))
		if s > bs+1e-12 || (math.Abs(s-bs) <= 1e-12 && avg > ba) {
			best, bs, bw, ba = a, s, w, avg
		}
	}
	return best, bw
}

// habitFirstThree is how often people field the first three of their five (313 picks of 43 players, each player counted once; blind
// it would be one in ten). The other nine trios share the rest.
const habitFirstThree = 0.39

// BestByHabit is the pick rule of ffc_replay 1.16: the trio with the highest average of its win probability against that habit and its
// worst case. A preview of three or four has the plain Best. worst is the chosen trio's worst case. theirs is in the preview's order.
func (m *TrioModel) BestByHabit(mine, theirs [5]int, avoid ...int) ([3]int, float64) {
	return m.bestByHabit(mine, theirs, avoid, nil)
}

func (m *TrioModel) bestByHabit(mine, theirs [5]int, avoid, rest []int) (best [3]int, worst float64) {
	first := [3]int{theirs[0], theirs[1], theirs[2]}
	sortTrio(&first)
	tb := trios(theirs)
	if len(tb) != 10 {
		return m.best(mine, theirs, avoid, rest)
	}
	top := math.Inf(-1)
	for _, a := range trios(mine) {
		w, habit := 2.0, 0.0
		for _, b := range tb {
			p := m.Predict(a, b)
			w = math.Min(w, p)
			if b == first {
				habit += habitFirstThree * p
			} else {
				habit += (1 - habitFirstThree) / 9 * p
			}
		}
		if s := (habit+w)/2 - costOf(a, avoid) - restCost*float64(restingIn(a, rest)); s > top+1e-12 {
			best, worst, top = a, w, s
		}
	}
	return best, worst
}

// Sample draws a trio from a mix (weights renormalised).
func Sample(mix []TrioChoice, rng *rand.Rand) [3]int {
	tot := 0.0
	for _, c := range mix {
		tot += c.P
	}
	r := rng.Float64() * tot
	for _, c := range mix {
		if r < c.P {
			return c.Rows
		}
		r -= c.P
	}
	return mix[len(mix)-1].Rows
}

// solveZeroSum returns the value and the row player's optimal mixed strategy of the matrix game M (row player
// maximises). Entries are win probabilities in [0,1]; they are shifted by +1 so the game value is positive, then the
// column player's LP  max sum(y) s.t. M'y <= 1, y >= 0  is solved by the simplex method (Bland's rule, so it cannot
// cycle). The row strategy is the dual: the reduced costs of the slack columns, scaled by the value.
func solveZeroSum(M [][]float64) (float64, []float64) {
	m, n := len(M), len(M[0])
	// tableau rows: m constraints + objective; columns: n y's + m slacks + rhs
	cols := n + m + 1
	T := make([][]float64, m+1)
	for i := 0; i < m; i++ {
		T[i] = make([]float64, cols)
		for j := 0; j < n; j++ {
			T[i][j] = M[i][j] + 1
		}
		T[i][n+i] = 1
		T[i][cols-1] = 1
	}
	T[m] = make([]float64, cols)
	for j := 0; j < n; j++ {
		T[m][j] = -1
	}
	const eps = 1e-12
	for iter := 0; iter < 10000; iter++ {
		pc := -1
		for j := 0; j < n+m; j++ { // Bland: lowest index with a negative reduced cost
			if T[m][j] < -eps {
				pc = j
				break
			}
		}
		if pc < 0 {
			break
		}
		pr, best := -1, math.Inf(1)
		for i := 0; i < m; i++ {
			if T[i][pc] > eps {
				if r := T[i][cols-1] / T[i][pc]; r < best-eps {
					pr, best = i, r
				}
			}
		}
		if pr < 0 {
			break // unbounded: cannot happen with positive entries
		}
		p := T[pr][pc]
		for j := range T[pr] {
			T[pr][j] /= p
		}
		for i := 0; i <= m; i++ {
			if i != pr && T[i][pc] != 0 {
				f := T[i][pc]
				for j := range T[i] {
					T[i][j] -= f * T[pr][j]
				}
			}
		}
	}
	sum := T[m][cols-1] // = max sum(y) = 1/value
	if sum <= 0 {
		x := make([]float64, m)
		for i := range x {
			x[i] = 1 / float64(m)
		}
		return 0.5, x
	}
	v := 1 / sum
	x := make([]float64, m)
	for i := 0; i < m; i++ {
		x[i] = math.Max(0, T[m][n+i]*v)
	}
	return v - 1, x
}

// CounterPick picks the bot's three of mine against the host's preview five: the trio model's Nash mix, sampled.
// The three keep mine's order (the pool team's own fielded order first). note says what was picked and why.
// host: its resting vivosaurs (repeat.go) stay out.
func CounterPick(host uint32, mine, opp [5]int, rng *rand.Rand) ([3]int, string, error) {
	m, err := LoadTrioModel(ffcmatch.GetConfig().BattleBotCounterPickPath())
	if err != nil {
		return [3]int{}, "", err
	}
	v, mix := m.Pick(mine, opp)
	if len(mix) == 0 {
		return [3]int{}, "", errors.New("empty pick mix")
	}
	// Owner (2026-12-21): "pick the best counters every time". The default is the single best trio: the one whose
	// worst result against any three the host can field is highest (ties: the higher average). battle_bot_counterpick_mix
	// samples the Nash mix instead (less predictable).
	// Batch 154: people field their first three far more often than the others, and the default counts on that.
	avoid := ffcmatch.GetConfig().BattleBotAvoid
	rest := resting(host)
	t, worst := m.bestByHabit(mine, opp, avoid, rest)
	how := "habit"
	if ffcmatch.GetConfig().BattleBotCounterPickWorst {
		t, worst = m.best(mine, opp, avoid, rest)
		how = "best"
	}
	if ffcmatch.GetConfig().BattleBotCounterPickMix {
		fresh := slices.DeleteFunc(slices.Clone(mix), func(c TrioChoice) bool { return restingIn(c.Rows, rest) > 0 })
		if len(fresh) > 0 {
			t, how = Sample(fresh, rng), "mix"
		}
	}
	in := map[int]bool{t[0]: true, t[1]: true, t[2]: true}
	var out [3]int
	n := 0
	for _, r := range mine {
		if in[r] && n < 3 {
			out[n] = r
			n++
		}
	}
	if n != 3 {
		return [3]int{}, "", errors.New("picked trio is not in the bot's five")
	}
	note := fmt.Sprintf("counter-pick (%s) %v vs %v: worst case %.1f%%, game value %.1f%%, mix", how, out, opp, 100*worst, 100*v)
	if len(rest) > 0 {
		note = fmt.Sprintf("resting %v, ", rest) + note
	}
	for _, c := range mix {
		note += fmt.Sprintf(" %v:%.2f", c.Rows, c.P)
	}
	return out, note, nil
}

// LobbyRows reads the species rows of a US console's 0x100b4 lobby body: the low byte of +0x58 of its five 0x60-byte
// vivosaur records at +0xf8 (0 = an empty slot; three are enough). Batch 96: the (1, row) pairs at +0xd4, read before,
// are not what the player brings: 31 of 96 recorded previews differ there.
func LobbyRows(body []byte) ([5]int, bool) {
	const first, size, species = 0xf8, 0x60, 0x58
	var r [5]int
	if len(body) != first+5*size {
		return r, false
	}
	seen, n := map[int]bool{}, 0
	for i := range r {
		row := int(body[first+size*i+species])
		if row == 0 {
			continue
		}
		if row > maxRow || seen[row] {
			return [5]int{}, false
		}
		seen[row] = true
		r[i] = row
		n++
	}
	return r, n >= 3
}

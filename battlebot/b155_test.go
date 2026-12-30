package battlebot

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

// memorySetup: a pool of 60 made-up rosters, two stronger sets, and a model in which a higher row number is stronger.
func memorySetup(t *testing.T, days int, strong bool) (clock *time.Time) {
	t.Helper()
	dir := t.TempDir()
	var pool []string
	for i := 0; i < 60; i++ {
		r := []int{2 + i, 3 + i, 4 + i, 5 + i, 6 + i}
		pool = append(pool, fmt.Sprintf(`{"rows":[%d,%d,%d],"kaseki":[904,904,904],"roster_rows":[%d,%d,%d,%d,%d],"roster_kaseki":[904,904,904,904,904]}`,
			r[0], r[1], r[2], r[0], r[1], r[2], r[3], r[4]))
	}
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c := ffcmatch.Config{BattleBot: true, BattleBotRememberDays: days, BattleBotTeams: []string{write("pool.json", `{"teams":[`+strings.Join(pool, ",")+`]}`)},
		BattleBotCounterPick: write("model", "x")}
	if strong {
		c.BattleBotStrongTeams = write("strong.json", `{"boss":[{"rows":[93,128,137,162,117],"kaseki":[904,904,904,904,904],"base_trio":[128,93,137]}],
			"daily":[{"rows":[98,128,137,162,117],"kaseki":[904,904,904,904,900],"base_trio":[98,128,137]},{"rows":[1,2,3],"kaseki":[904,904,904],"base_trio":[1,2,3]}],
			"daily_easy":[{"rows":[33,140,144,109,138],"kaseki":[904,904,904,904,904],"base_trio":[33,140,144]}]}`)
	}
	ffcmatch.SetConfigForTest(c)
	ResetPoolForTest()
	ResetMemoryForTest()
	m := &TrioModel{nv: 220, w: map[int64]float64{}}
	for r := 1; r < 220; r++ {
		m.w[int64(r)] = float64(r) / 50
	}
	st, err := os.Stat(c.BattleBotCounterPick)
	if err != nil {
		t.Fatal(err)
	}
	trioMu.Lock()
	trioPath, trioMtime, trioModel, trioErr = c.BattleBotCounterPick, st.ModTime(), m, nil
	trioMu.Unlock()
	now := time.Now()
	saved, savedFile := Now, MemoryFile
	Now = func() time.Time { return now }
	t.Cleanup(func() {
		memSaves.Wait()
		MemoryFile = savedFile
		Now = saved
		trioMu.Lock()
		trioPath, trioModel, trioErr = "", nil, nil
		trioMu.Unlock()
		ffcmatch.SetConfigForTest(ffcmatch.Default)
		ResetPoolForTest()
		ResetMemoryForTest()
	})
	return &now
}

func pickFor(t *testing.T, host uint32, rng *rand.Rand, anyone bool) Team {
	t.Helper()
	tm, extras, err := PickTeamFor(host, rng, anyone)
	if err != nil {
		t.Fatal(err)
	}
	if tm.Lobby != [5]int{tm.Rows[0], tm.Rows[1], tm.Rows[2], extras[0].Row, extras[1].Row} {
		t.Fatalf("lobby %v, rows %v, extras %v", tm.Lobby, tm.Rows, extras)
	}
	return tm
}

var weakFive = [5]int{10, 11, 12, 13, 14}

func TestB155RemembersTheLastFive(t *testing.T) {
	clock := memorySetup(t, 30, false)
	plainModel(t)
	rng := rand.New(rand.NewSource(1))
	seen := map[string]int{}
	for i := 0; i < 60; i++ { // an unknown player: all teams in turn
		seen[pickFor(t, 7, rng, false).ID]++
	}
	if len(seen) != 60 {
		t.Fatalf("%d different teams for an unknown player, want 60", len(seen))
	}
	Remember(7, weakFive)
	seen = map[string]int{}
	last := ""
	for i := 0; i < 2*rememberBest; i++ {
		tm := pickFor(t, 7, rng, false)
		if tm.Rows[0] < 2+60-rememberBest {
			t.Fatalf("%v is not one of the best %d", tm.Rows, rememberBest)
		}
		if tm.ID == last {
			t.Fatal("the same team twice in a row")
		}
		last = tm.ID
		seen[tm.ID]++
	}
	if len(seen) != rememberBest {
		t.Errorf("%d different teams, want %d", len(seen), rememberBest)
	}
	for id, n := range seen {
		if n != 2 {
			t.Errorf("%s came %d times, want 2: none again before all were used", id, n)
		}
	}
	others := map[string]bool{}
	for i := 0; i < 60; i++ { // Battle with Anyone, and another player: all teams
		others[pickFor(t, 7, rng, true).ID] = true
	}
	if len(others) != 60 {
		t.Errorf("Battle with Anyone: %d different teams, want 60", len(others))
	}
	*clock = clock.AddDate(0, 0, 31)
	if _, ok := rememberedTeam(7, rng); ok {
		t.Error("still known after 31 days")
	}
}

func TestB155MemoryOffAndSaved(t *testing.T) {
	memorySetup(t, 0, false)
	Remember(7, weakFive)
	if _, ok := rememberedTeam(7, rand.New(rand.NewSource(1))); ok {
		t.Fatal("remembered although it is off")
	}
	memorySetup(t, 30, false)
	MemoryFile = filepath.Join(t.TempDir(), "fives.json")
	Remember(7, weakFive)
	saveMemories()
	st, err := os.Stat(MemoryFile)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st, err)
	}
	ResetMemoryForTest() // a restart
	tm, ok := rememberedTeam(7, rand.New(rand.NewSource(1)))
	if !ok || tm.Rows[0] < 2+60-rememberBest {
		t.Fatalf("after a restart: %v %v", tm.Rows, ok)
	}
	memSaves.Wait() // a late save would repair the file
	if err := os.WriteFile(MemoryFile, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetMemoryForTest()
	if _, ok := rememberedTeam(7, rand.New(rand.NewSource(1))); ok {
		t.Fatal("a team from a broken file")
	}
}

func TestB155StrongerTeams(t *testing.T) {
	if topTier[10] || !topTier[94] || !topTier[98] {
		t.Fatal("the tiers changed: choose other rows")
	}
	for _, c := range []struct {
		name   string
		five   [5]int
		strong bool
		want   bool
	}{
		{"one top tier vivosaur", [5]int{94, 10, 11, 12, 13}, true, false},
		{"two of them", [5]int{94, 98, 10, 11, 12}, true, true},
		{"two, but no file", [5]int{94, 98, 10, 11, 12}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			memorySetup(t, 30, c.strong)
			Remember(7, c.five)
			rng := rand.New(rand.NewSource(1))
			ids := map[string]bool{}
			for i := 0; i < 6; i++ {
				tm := pickFor(t, 7, rng, false)
				ids[tm.ID] = true
				if got := strings.HasPrefix(tm.ID, "strong/"); got != c.want {
					t.Fatalf("brings %s", tm.ID)
				}
				if tm.ID == "strong/boss/1" && tm.Rows != [3]int{128, 93, 137} {
					t.Fatalf("rows %v", tm.Rows)
				}
			}
			if c.want && len(ids) != 2 { // the broken entry and the easy list don't count
				t.Errorf("stronger teams %v", ids)
			}
		})
	}
}

// With the live files (skipped elsewhere): how the chosen rosters do against made-up players who bring a pool roster or a strong set.
func TestB155RealFiles(t *testing.T) {
	c := ffcmatch.Config{BattleBot: true, BattleBotRememberDays: 30, BattleBotStrongTeams: "/opt/ffc-replay/repo/replay/bot_sets5.json"}
	if _, err := os.Stat(c.BattleBotStrongTeams); err != nil {
		t.Skip("no team files on this host")
	}
	ffcmatch.SetConfigForTest(c)
	ResetPoolForTest()
	ResetMemoryForTest()
	defer func() { ffcmatch.SetConfigForTest(ffcmatch.Default); ResetPoolForTest(); ResetMemoryForTest() }()
	teams, err := Pool()
	if err != nil {
		t.Skip(err)
	}
	m, err := LoadTrioModel(c.BattleBotCounterPickPath())
	if err != nil {
		t.Skip(err)
	}
	five := func(x Team) [5]int { return [5]int{x.Rows[0], x.Rows[1], x.Rows[2], x.Bench[0].Row, x.Bench[1].Row} }
	rng := rand.New(rand.NewSource(1))
	for _, k := range []struct {
		name string
		from []Team
	}{{"tournament", teams}, {"strong", strongPool()}} {
		var all, best float64
		var took time.Duration
		const n = 10
		for i := 0; i < n; i++ {
			opp := five(k.from[rng.Intn(len(k.from))])
			start := time.Now()
			b := rostersAgainst(opp, "")
			took += time.Since(start)
			for _, x := range teams {
				_, v := m.Best(five(x), opp)
				all += v / float64(len(teams)) / n
			}
			for _, x := range b {
				_, v := m.Best(five(x), opp)
				best += v / float64(len(b)) / n
			}
		}
		t.Logf("%s players: worst case of any roster %.0f%%, of the chosen %.0f%%; %v each", k.name, 100*all, 100*best, took/n)
	}
}

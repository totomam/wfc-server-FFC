package battlebot

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

// tierSetup is memorySetup with teams for the tiers C, B, A and S+.
func tierSetup(t *testing.T) {
	t.Helper()
	memorySetup(t, 30, false)
	c := ffcmatch.GetConfig()
	p := filepath.Join(t.TempDir(), "tiers.json")
	if err := os.WriteFile(p, []byte(`{"boss":[{"rows":[93,128,137,162,117],"kaseki":[904,904,904,904,904],"base_trio":[128,93,137]}],
		"limit_C":[{"rows":[9,12,15,17,18],"kaseki":[904,904,904,904,900]}],
		"limit_B":[{"rows":[2,6,10,33,9],"kaseki":[904,904,904,904,904]},{"rows":[45,46,49,50,53],"kaseki":[904,904,904,904,904]},{"rows":[55,61,67,68,12],"kaseki":[904,904,904,904,904]},
			{"rows":[1,2,6,10,33],"kaseki":[904,904,904,904,904]},{"rows":[2,6,10],"kaseki":[904,904,904]},{"rows":[2,2,6,10,33],"kaseki":[904,904,904,904,904]}],
		"limit_A":[{"rows":[1,22,25,36,2],"kaseki":[904,904,904,904,904]}],
		"limit_S+":[{"rows":[23,93,114,117,119],"kaseki":[904,904,904,904,904]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c.BattleBotTierTeams = p
	ffcmatch.SetConfigForTest(c)
}

func TestTierOf(t *testing.T) {
	for _, c := range []struct {
		want string
		rows []int
	}{{"", nil}, {"", []int{0, 0, 999}}, {"F", []int{40, 42, 43}}, {"B", []int{40, 2, 0}}, {"A", []int{1, 2, 40}}, {"S+", []int{8, 23, 40}}} {
		if got := TierOf(c.rows...); got != c.want {
			t.Errorf("%v: %q, want %q", c.rows, got, c.want)
		}
	}
	if len(tierIndex) != 210 {
		t.Errorf("%d vivosaurs have a tier", len(tierIndex))
	}
	n := 0
	for _, tr := range tierRows {
		n += len(tr.rows)
	}
	if n != len(tierIndex) {
		t.Error("a vivosaur is in two tiers")
	}
}

func from(t *testing.T, host uint32, anyone bool, n int) map[string]int {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	got := map[string]int{}
	for i := 0; i < n; i++ {
		tm := pickFor(t, host, rng, anyone)
		got[tm.ID[:strings.Index(tm.ID, "/")]]++
	}
	return got
}

func only(t *testing.T, what string, got map[string]int, want string) {
	t.Helper()
	if len(got) != 1 || got[want] == 0 {
		t.Errorf("%s: %v, want only %s", what, got, want)
	}
}

func TestTierTeams(t *testing.T) {
	tierSetup(t)
	if n := len(teamsOfTier("B")); n != 3 { // the broken ones and the one with an A tier vivosaur don't count
		t.Errorf("%d B teams", n)
	}
	only(t, "Anyone, not seen", from(t, 7, true, 6), "limit_B")
	only(t, "friend, not seen", from(t, 7, false, 6), "pool")

	Saw(7, 1, 2, 40)
	only(t, "Anyone, after an A team", from(t, 7, true, 4), "limit_A")
	only(t, "friend, after an A team in Anyone", from(t, 7, false, 4), "limit_A")
	only(t, "Anyone, somebody else", from(t, 8, true, 4), "limit_B")
	Saw(7, 9, 12, 40)
	only(t, "Anyone, after a C team", from(t, 7, true, 4), "limit_C")
	Saw(7, 0, 0, 0) // not readable: nothing changes
	only(t, "Anyone, after an unreadable team", from(t, 7, true, 2), "limit_C")

	Remember(7, [5]int{23, 2, 6, 10, 33})
	only(t, "friend, after an S+ five", from(t, 7, false, 4), "limit_S+")
	only(t, "Anyone, after an S+ five", from(t, 7, true, 4), "limit_S+")
	Saw(7, 2, 6, 10) // back to B: the friend battle rosters change too
	only(t, "friend, after a B team in Anyone", from(t, 7, false, 6), "limit_B")

	Remember(9, [5]int{8, 2, 6, 10, 33}) // S: the file has no list for it
	only(t, "friend, no teams for the tier", from(t, 9, false, 4), "pool")
	only(t, "Anyone, no teams for the tier", from(t, 9, true, 4), "pool")

	// what was kept before batch 184 has no tier
	memMu.Lock()
	memories[10] = &memory{Five: [5]int{1, 2, 6, 10, 33}, At: Now().Unix()}
	memMu.Unlock()
	only(t, "an old memory", from(t, 10, true, 3), "limit_A")
}

func TestTierTeamsOff(t *testing.T) {
	tierSetup(t)
	c := ffcmatch.GetConfig()
	c.BattleBotTierTeams = ""
	ffcmatch.SetConfigForTest(c)
	Saw(7, 1, 2, 40)
	if len(memories) != 0 {
		t.Error("remembered while off")
	}
	Remember(7, [5]int{1, 2, 6, 10, 33})
	only(t, "Anyone, off", from(t, 7, true, 4), "pool")
	only(t, "friend, off", from(t, 7, false, 4), "pool")
	c.BattleBotTierTeams = filepath.Join(t.TempDir(), "missing.json")
	ffcmatch.SetConfigForTest(c)
	only(t, "Anyone, no file", from(t, 7, true, 4), "pool")
	only(t, "friend, no file", from(t, 7, false, 4), "pool")
}

func TestTierTeamsForgotten(t *testing.T) {
	memorySetup(t, 30, false)
	now := Now()
	tierSetup(t)
	Saw(7, 1, 2, 40)
	only(t, "fresh", from(t, 7, true, 2), "limit_A")
	Now = func() time.Time { return now.AddDate(0, 0, 31) }
	only(t, "after 31 days", from(t, 7, true, 2), "limit_B")
}

// A battle that only moves the level doesn't make the five of an old friend battle last longer, also not five kept before batch 184. (With the
// tier teams on no five is kept at all, batch 207.)
func TestTierFiveHasItsOwnAge(t *testing.T) {
	for _, old := range []bool{false, true} {
		memorySetup(t, 30, false)
		start := Now()
		c := ffcmatch.GetConfig()
		c.BattleBotLadder = true
		ffcmatch.SetConfigForTest(c)
		Remember(7, [5]int{23, 2, 6, 10, 33})
		if old {
			memories[7].FiveAt, memories[7].Tier = 0, ""
		}
		Now = func() time.Time { return start.AddDate(0, 0, 20) }
		LadderResult(7, "", 10, true)
		if forgottenFive(7) || memories[7].Five[0] != 23 {
			t.Error(old, "the five are gone too early")
		}
		Now = func() time.Time { return start.AddDate(0, 0, 31) }
		if !forgetOld() || !forgottenFive(7) {
			t.Error(old, "the five are still there after 31 days:", memories[7])
		}
		if memories[7].Tier != "S+" {
			t.Error(old, "the tier went too:", memories[7])
		}
		if forgetOld() {
			t.Error(old, "something went twice")
		}
		Now = func() time.Time { return start.AddDate(0, 0, 51) }
		if !forgetOld() || memories[7] != nil {
			t.Error(old, "the tier is still there 31 days after the last battle")
		}
	}
}

// What goes while a team is picked leaves the file too, within the hour.
func TestTierForgottenInTheFile(t *testing.T) {
	memorySetup(t, 30, false)
	start := Now()
	tierSetup(t)
	MemoryFile = filepath.Join(t.TempDir(), "memory.json")
	defer func() { memSaves.Wait(); MemoryFile = "" }()
	memRead = true
	Saw(7, 1, 2, 40)
	memSaves.Wait()
	Now = func() time.Time { return start.AddDate(0, 0, 31) }
	only(t, "after 31 days", from(t, 7, true, 2), "limit_B")
	forgetNow()
	if data, err := os.ReadFile(MemoryFile); err != nil || string(data) != "{}" {
		t.Errorf("%s %v", data, err)
	}
}

func forgottenFive(host uint32) bool {
	m := memories[host]
	return m == nil || m.Five == [5]int{} && m.FiveAt == 0 && m.Met == nil
}

// Battle with Anyone has no preview: the three with the best chance against the tier's other teams, in the file's order.
func TestTierBestThree(t *testing.T) {
	tierSetup(t)
	if tm := teamsOfTier("B")[0]; tm.Rows != [3]int{10, 33, 9} || len(tm.Bench) != 2 || tm.ID != "limit_B/1" {
		t.Errorf("%+v", tm) // in the test's model a higher row number is stronger
	}
}

// With FFC_TIER_TEAMS (the real file): every list loads whole.
func TestTierRealFile(t *testing.T) {
	path := os.Getenv("FFC_TIER_TEAMS")
	if path == "" {
		t.Skip("FFC_TIER_TEAMS not set")
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotTierTeams: path, BattleBotCounterPick: os.Getenv("FFC_PICK_MODEL_NPZ")})
	ResetMemoryForTest()
	defer func() { ffcmatch.SetConfigForTest(ffcmatch.Default); ResetMemoryForTest() }()
	start := time.Now()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lists map[string]json.RawMessage
	if err := json.Unmarshal(data, &lists); err != nil {
		t.Fatal(err)
	}
	for _, tier := range []string{"F", "E", "D", "C", "B", "A", "S", "S+"} {
		var list []json.RawMessage
		if err := json.Unmarshal(lists["limit_"+tier], &list); err != nil {
			t.Errorf("%s: %v", tier, err)
			continue
		}
		want, teams := len(list), teamsOfTier(tier)
		if want == 0 {
			t.Errorf("%s: no teams in the file", tier)
			continue
		}
		if len(teams) != want {
			t.Errorf("%s: %d teams, want %d", tier, len(teams), want)
		}
		t.Log(tier, len(teams), teams[0].Rows, teams[0].Bench)
	}
	t.Log("read in", time.Since(start))
}

// Batch 190: the five just shown decide, by their tier alone; a team of that tier that is ready stays.
func TestSameTier(t *testing.T) {
	tierSetup(t)
	rng := rand.New(rand.NewSource(1))
	ready := func(rows ...int) Team { return Team{Rows: [3]int(rows[:3]), Lobby: [5]int(rows)} }
	b := ready(2, 6, 10, 33, 9)
	for name, c := range map[string]struct {
		five  [5]int
		ready Team
		want  string // "" = the one that is ready stays
	}{
		"the same tier":        {[5]int{45, 46, 40, 0, 0}, b, ""},
		"an A team":            {[5]int{1, 2, 40, 6, 10}, b, "limit_A/1"},
		"a C team":             {[5]int{9, 12, 40, 0, 0}, b, "limit_C/1"},
		"one S+ vivosaur":      {[5]int{23, 2, 6, 10, 33}, b, "limit_S+/1"},
		"no team of that tier": {[5]int{8, 2, 6, 10, 33}, b, ""}, // S: not in the test's file
		"nothing readable":     {[5]int{}, b, ""},
		"down again":           {[5]int{9, 12, 15, 17, 18}, ready(23, 93, 114, 117, 119), "limit_C/1"},
	} {
		got, extras, ok := SameTier(7, c.five, c.ready, rng)
		if ok != (c.want != "") || got.ID != c.want {
			t.Errorf("%s: %q, %v", name, got.ID, ok)
		}
		if ok && (got.Lobby != [5]int{got.Rows[0], got.Rows[1], got.Rows[2], extras[0].Row, extras[1].Row} || TierOf(got.Lobby[:]...) != TierOf(c.five[:]...)) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	c := ffcmatch.GetConfig()
	c.BattleBotTierTeams = ""
	ffcmatch.SetConfigForTest(c)
	if _, _, ok := SameTier(7, [5]int{1, 2, 40, 6, 10}, b, rng); ok {
		t.Error("switched although off")
	}
}

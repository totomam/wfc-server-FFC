package battlebot

import (
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

// Batch 204: a level for each tier. One tier never moves another, and the one level for all is as it was once it is switched off.
func TestLadderTiers(t *testing.T) {
	const a, seer, bot = 1900000211, 1900000212, 999000001
	ladderConfig(t, ffcmatch.Config{BattleBotSeerHosts: []uint32{seer}})
	twice(a, false) // 9 before there were tiers
	MemoryFile = filepath.Join(t.TempDir(), "m.json")
	t.Cleanup(func() { memSaves.Wait(); MemoryFile = "" })
	c := ffcmatch.GetConfig()
	c.BattleBotLadderTiers = true
	ffcmatch.SetConfigForTest(c)
	if !TierLadder(a) || TierLadder(seer) {
		t.Fatal("on the wrong player")
	}
	if us, jp := SeatNameFor(a, bot, false), SeatNameFor(a, bot, true); us != SeatName(bot, false) || jp != SeatName(bot, true) {
		t.Error("named before the tier is known", us, jp)
	}
	if LevelIn(a, "D") != "l9" || SeatNameIn(a, bot, "D", false) != "D Lv9" || SeatNameIn(seer, bot, "D", false) != "Seer Bot" || LevelIn(seer, "D") != "seer" {
		t.Error("start", LevelIn(a, "D"), SeatNameIn(a, bot, "D", false))
	}
	for i, r := range []struct {
		tier string
		won  bool
		want int
	}{{"D", true, 9}, {"S+", false, 9}, {"D", true, 10}, {"S+", false, 8}, {"D", true, 10}, {"S+", true, 8}, {"D", true, 11}} {
		if n := LadderResult(a, r.tier, LadderLevel(a, r.tier), r.won); n != r.want || LadderLevel(a, r.tier) != r.want {
			t.Error("battle", i, "level", n, "want", r.want)
		}
	}
	clearMemories() // from the file
	if LadderLevel(a, "D") != 11 || LadderLevel(a, "S+") != 8 || LadderLevel(a, "B") != 9 || LadderLevel(a, "") != 9 {
		t.Error("kept", LadderLevel(a, "D"), LadderLevel(a, "S+"), LadderLevel(a, "B"), LadderLevel(a, ""))
	}
	if us, jp := SeatNameIn(a, bot, "S+", false), SeatNameIn(a, bot, "D", true); us != "S+ Lv8" || jp != "D11" {
		t.Error(us, jp)
	}
	c.BattleBotLadderTiers = false
	ffcmatch.SetConfigForTest(c)
	if LadderLevel(a, "D") != 9 || SeatNameFor(a, bot, false) != "Bot Lv9" || SeatNameIn(a, bot, "D", false) != "Bot Lv9" {
		t.Error("off", LadderLevel(a, "D"), SeatNameFor(a, bot, false))
	}
	if n := LadderResult(a, "D", 9, false); n != 9 || LadderLevel(a, "") != 9 {
		t.Error("off, one loss", n)
	}
}

// Every name fits the game's field: 8 characters, 4 in the Japanese game.
func TestTierLadderNames(t *testing.T) {
	for _, tr := range tierRows {
		for n := 1; n <= LadderLevels; n++ {
			if us, jp := tierLadderName(tr.tier, n, false), tierLadderName(tr.tier, n, true); !plainName(us) || len(jp) > 4 || !plainName(jp) {
				t.Error(us, jp)
			}
		}
	}
}

// Three in a row move the level, unless battle_bot_ladder_row says otherwise; one the other way starts the count again.
func TestLadderRow(t *testing.T) {
	const a = 1900000213
	ladderConfig(t, ffcmatch.Config{})
	c := ffcmatch.GetConfig()
	c.BattleBotLadderRow = 0
	ffcmatch.SetConfigForTest(c)
	for _, tier := range []string{"", "D"} {
		c.BattleBotLadderTiers = tier != ""
		ffcmatch.SetConfigForTest(c)
		clearMemories()
		for i, r := range []struct {
			won  bool
			want int
		}{{true, 10}, {true, 10}, {false, 10}, {true, 10}, {true, 10}, {true, 11}, {true, 11}, {false, 11}, {false, 11}, {false, 10}, {false, 10}, {false, 10}, {false, 9}} {
			if n := LadderResult(a, tier, LadderLevel(a, tier), r.won); n != r.want {
				t.Errorf("tier %q battle %d: level %d, want %d", tier, i, n, r.want)
			}
		}
	}
	for n, want := range map[int]int{-1: 3, 0: 3, 1: 1, 4: 4, 99: 10} {
		c.BattleBotLadderRow = n
		ffcmatch.SetConfigForTest(c)
		if got := ladderRow(); got != want {
			t.Error(n, got, want)
		}
	}
}

// Below the top the teams are the weaker ones of the player's tier and level (the file's "ladder_" lists), in both modes, and the team chosen
// before the tier was known goes if it is for another level.
func TestWeakerTeamsByLevel(t *testing.T) {
	const a, other = 1900000214, 1900000215
	memorySetup(t, 30, false)
	path := filepath.Join(t.TempDir(), "tiers.json")
	k := `"kaseki":[904,904,904,904,904]`
	if err := os.WriteFile(path, []byte(`{"limit_D":[{"rows":[3,4,11,14,19],`+k+`}],"limit_B":[{"rows":[2,6,10,33,45],`+k+`}],
		"ladder_D":[{"rows":[20,21,24,26,31],`+k+`,"levels":[1,9]},{"rows":[34,35,51,54,70],`+k+`,"levels":[10,16]},
			{"rows":[1,4,11,14,19],`+k+`,"levels":[1,16]},{"rows":[3,4,11,14,20],`+k+`,"levels":[9]},{"rows":[3,4,11,14,20],`+k+`}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := ffcmatch.GetConfig()
	c.BattleBotTierTeams, c.BattleBotLadder, c.BattleBotLadderTiers, c.BattleBotLadderRow = path, true, true, 1
	c.BattleBotLadderHosts = []uint32{a}
	ffcmatch.SetConfigForTest(c)
	ResetMemoryForTest()
	t.Cleanup(ResetMemoryForTest)
	if n := len(teamsOfTier(weakList("D"))); n != 2 {
		t.Fatal("weaker D teams", n) // the one with an A tier vivosaur and those without levels are left out
	}
	rng := rand.New(rand.NewSource(1))
	five := [5]int{3, 4, 11, 40, 42}
	first := func(host uint32, anyone bool) string {
		t.Helper()
		tm, extras, err := PickTeamFor(host, rng, anyone)
		if err != nil || len(tm.Bench) != 2 || extras != [2]Extra{tm.Bench[0], tm.Bench[1]} {
			t.Fatal(tm, err)
		}
		return tm.ID
	}
	Remember(a, five)
	Remember(other, five)
	for level, want := range map[int]string{1: "ladder_D/1", 9: "ladder_D/1", 10: "ladder_D/2", 16: "ladder_D/2", 17: "limit_D/1", 20: "limit_D/1"} {
		if level < LadderLevels {
			LadderResult(a, "D", level+1, false)
		} else {
			LadderResult(a, "D", level-1, true)
		}
		if n := LadderLevel(a, "D"); n != level {
			t.Fatal("level", n, level)
		}
		for _, anyone := range []bool{false, true} {
			if got := first(a, anyone); got != want {
				t.Errorf("level %d anyone %v: %s, want %s", level, anyone, got, want)
			}
			if got := first(other, anyone); got != "limit_D/1" {
				t.Errorf("not on the ladder: %s", got)
			}
		}
		for _, l := range []string{"D", "B", weakList("D")} {
			for _, ready := range teamsOfTier(l) {
				ready.Lobby = [5]int{ready.Rows[0], ready.Rows[1], ready.Rows[2], ready.Bench[0].Row, ready.Bench[1].Row}
				got, _, ok := SameTier(a, five, ready, rng)
				if ok == (ready.ID == want) || ok && got.ID != want {
					t.Errorf("level %d, ready %s: %v %s, want %s", level, ready.ID, ok, got.ID, want)
				}
			}
		}
	}
}

// The live files (skipped where they are not): every team loads, every level has enough, and loading doesn't take long.
func TestTierFileReal(t *testing.T) {
	path, model := os.Getenv("FFC_BOT_TEST_TIER_FILE"), os.Getenv("FFC_BOT_TEST_MODEL")
	if path == "" || model == "" {
		t.Skip("FFC_BOT_TEST_TIER_FILE, FFC_BOT_TEST_MODEL not set")
	}
	ladderConfig(t, ffcmatch.Config{BattleBotTierTeams: path, BattleBotCounterPick: model, BattleBotLadderTiers: true})
	ResetMemoryForTest()
	t.Cleanup(ResetMemoryForTest)
	start := time.Now()
	got := readTierTeams(path)
	t.Logf("read in %v", time.Since(start))
	for _, tr := range tierRows {
		if s := tierSteps[tr.tier]; len(s) != LadderLevels || s[0] != "rom" { // batch 208: level 1 is the game's own AI
			t.Errorf("%s: steps %v", tr.tier, s)
		}
		t.Logf("%s: %d teams, %d weaker", tr.tier, len(got[tr.tier]), len(got[weakList(tr.tier)]))
		for n := 1; n <= LadderLevels; n++ {
			LadderResult(1900000216, tr.tier, n, true) // 3 in a row are needed: the level stays
			// Weaker teams on every level up to 9 and none from 17 on; between them a tier may end its weaker teams earlier (F, batch 205).
			weak := slices.ContainsFunc(got[weakList(tr.tier)], func(t Team) bool { return t.Levels[0] <= n && n <= t.Levels[1] })
			if ts := teamsFor(1900000216, tr.tier); len(ts) < 6 || weak != (ts[0].Levels[0] != 0) || n <= 9 && !weak || n > 16 && weak {
				t.Errorf("%s level %d: %d teams", tr.tier, n, len(ts))
			}
			LadderResult(1900000216, tr.tier, n, false)
		}
	}
}

// The team brought for the tier the player has just shown doesn't come back in the rematch.
func TestSameTierTeamIsMet(t *testing.T) {
	memorySetup(t, 30, false)
	path := filepath.Join(t.TempDir(), "tiers.json")
	k := `"kaseki":[904,904,904,904,904]}`
	if err := os.WriteFile(path, []byte(`{"limit_D":[{"rows":[3,4,11,14,19],`+k+`,{"rows":[20,21,24,26,31],`+k+`,{"rows":[34,35,51,54,70],`+k+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := ffcmatch.GetConfig()
	c.BattleBotTierTeams = path
	ffcmatch.SetConfigForTest(c)
	ResetMemoryForTest()
	t.Cleanup(ResetMemoryForTest)
	rng := rand.New(rand.NewSource(1))
	five := [5]int{3, 4, 11, 40, 42}
	for host := uint32(1900000300); host < 1900000360; host++ {
		got, _, ok := SameTier(host, five, Team{}, rng)
		if !ok {
			t.Fatal("no team")
		}
		Remember(host, five)
		next, _, err := PickTeamFor(host, rng, false)
		if err != nil || next.ID == got.ID {
			t.Fatalf("host %d: %s, then %s (%v)", host, got.ID, next.ID, err)
		}
	}
}

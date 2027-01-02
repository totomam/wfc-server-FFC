package battlebot

import (
	"math/rand"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

func ladderConfig(t *testing.T, c ffcmatch.Config) {
	t.Helper()
	c.BattleBot, c.BattleBotProfiles, c.BattleBotName, c.BattleBotLadder = true, []uint32{999000001}, "FFC Bot", true
	if c.BattleBotRememberDays == 0 {
		c.BattleBotRememberDays = 30
	}
	if c.BattleBotLadderRow == 0 {
		c.BattleBotLadderRow = 2
	}
	setConfig(t, c)
	clearMemories()
	t.Cleanup(clearMemories)
}

func clearMemories() {
	memSaves.Wait()
	memMu.Lock()
	clear(memories)
	memRead = false
	memMu.Unlock()
}

// twice is two battles in a row that went the same way.
func twice(host uint32, won bool) int {
	LadderResult(host, "", LadderLevel(host, ""), won)
	return LadderResult(host, "", LadderLevel(host, ""), won)
}

// Batch 203: one up after two wins in a row, one down after two losses in a row, within 1 and 20, each player on their own.
func TestLadderMoves(t *testing.T) {
	const a, b, bot = 1900000201, 1900000202, 999000001
	ladderConfig(t, ffcmatch.Config{})
	if LevelFor(a) != "l10" || SeatNameFor(a, bot, false) != "Bot Lv10" || SeatNameFor(a, bot, true) != "Lv10" {
		t.Fatal("start", LevelFor(a), SeatNameFor(a, bot, false), SeatNameFor(a, bot, true))
	}
	for want := 11; want <= 25; want++ {
		if n := twice(a, true); n != min(want, 20) {
			t.Fatal("up", n, want)
		}
	}
	if LevelFor(a) != "l20" || LevelFor(b) != "l10" || SeatNameFor(a, bot, false) != "Bot Lv20" {
		t.Fatal("top", LevelFor(a), LevelFor(b))
	}
	for want := 19; want >= -3; want-- {
		if n := twice(a, false); n != max(want, 1) {
			t.Fatal("down", n, want)
		}
	}
	// One after the other never moves it; the third in a row is the first of the next two.
	for i, c := range []struct {
		won  bool
		want int
	}{{true, 10}, {false, 10}, {true, 10}, {false, 10}, {false, 9}, {false, 9}, {true, 9}, {true, 10}, {true, 10}, {true, 11}} {
		if n := LadderResult(b, "", LadderLevel(b, ""), c.won); n != c.want || LadderLevel(b, "") != c.want {
			t.Fatal("battle", i, "level", n, "want", c.want)
		}
	}
	if LadderResult(b, "", 0, true) != 0 || LadderResult(b, "", 21, true) != 0 || LadderLevel(b, "") != 11 {
		t.Fatal("a battle at no ladder level counted")
	}
}

func TestLadderNames(t *testing.T) {
	seen := map[string]bool{}
	for n := 1; n <= LadderLevels; n++ {
		us, jp := ladderName(n, false), ladderName(n, true)
		if !plainName(us) || !plainName(jp) || len(jp) > 4 || seen[us] || ladderOf("l"+strconv.Itoa(n)) != n {
			t.Error(n, us, jp)
		}
		seen[us] = true
	}
	for _, l := range []string{"hard", "seer", "l0", "l21", "l", "20", "l05", "l+5", ""} {
		if ladderOf(l) != 0 {
			t.Error(l)
		}
	}
	own := make([]string, LadderLevels)
	for i := range own {
		own[i] = "B" + strconv.Itoa(i+1)
	}
	own[3] = "much too long"
	own[4] = "a|b"
	ladderConfig(t, ffcmatch.Config{BattleBotLadderNames: own})
	if ladderName(3, false) != "B3" || ladderName(4, false) != "Bot Lv4" || ladderName(5, false) != "Bot Lv5" {
		t.Error(ladderName(3, false), ladderName(4, false), ladderName(5, false))
	}
}

// The seer's players, players not on the test list, and everybody while it or the memory is off play as before.
func TestLadderOnlyWhereOn(t *testing.T) {
	const a, seer, other, bot = 1900000203, 1900000204, 1900000205, 999000001
	ladderConfig(t, ffcmatch.Config{BattleBotLadderHosts: []uint32{a, seer}, BattleBotSeerHosts: []uint32{seer}, BattleBotLadderStart: 3})
	if LevelFor(a) != "l3" || LevelFor(seer) != "seer" || LevelFor(other) != "hard" || SeatNameFor(other, bot, false) != "FFC Bot" || SeatNameFor(seer, bot, false) != "Seer Bot" {
		t.Fatal(LevelFor(a), LevelFor(seer), LevelFor(other))
	}
	if LadderResult(other, "", 3, true) != 0 || LadderResult(seer, "", 3, true) != 0 {
		t.Fatal("moved a player who is not on it")
	}
	c := ffcmatch.GetConfig()
	c.BattleBotLadder = false
	ffcmatch.SetConfigForTest(c)
	if LevelFor(a) != "hard" || LadderResult(a, "", 3, true) != 0 {
		t.Fatal("off")
	}
	c.BattleBotLadder, c.BattleBotRememberDays = true, 0
	ffcmatch.SetConfigForTest(c)
	if LevelFor(a) != "hard" {
		t.Fatal("without the memory")
	}
}

// The level is in the file, survives a restart, goes with the rest after battle_bot_remember_days, and a player known by level alone still
// gets a team.
func TestLadderIsKept(t *testing.T) {
	const a = 1900000206
	memorySetup(t, 30, false) // its own team file
	c := ffcmatch.GetConfig()
	c.BattleBotLadder, c.BattleBotLadderRow = true, 2
	ffcmatch.SetConfigForTest(c)
	clearMemories()
	t.Cleanup(clearMemories)
	MemoryFile = filepath.Join(t.TempDir(), "m.json")
	old := Now
	t.Cleanup(func() { memSaves.Wait(); MemoryFile, Now = "", old })
	LadderResult(a, "", 10, true)
	clearMemories() // the first of two is kept too
	LadderResult(a, "", 10, true)
	clearMemories()
	if LadderLevel(a, "") != 11 {
		t.Fatal("lost", LadderLevel(a, ""))
	}
	if _, _, err := PickTeamFor(a, rand.New(rand.NewSource(1)), false); err != nil {
		t.Fatal(err)
	}
	Now = func() time.Time { return old().AddDate(0, 0, 31) }
	if LadderLevel(a, "") != 10 {
		t.Fatal("not forgotten")
	}
}

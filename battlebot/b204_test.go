package battlebot

import (
	"path/filepath"
	"testing"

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

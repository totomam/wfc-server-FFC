package battlebot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wwfc/ffcmatch"
)

// Batch 207: with battle_bot_tier_teams no five is kept, those already in the file go, and the tier and the level stay.
func TestB207NoFiveKept(t *testing.T) {
	memorySetup(t, 30, false)
	file := filepath.Join(t.TempDir(), "m.json")
	MemoryFile = file
	t.Cleanup(func() { memSaves.Wait(); MemoryFile = "" })
	read := func() string {
		t.Helper()
		memSaves.Wait()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	five := [5]int{2, 6, 40, 42, 43}
	Remember(7, five)
	if s := read(); !strings.Contains(s, `"five":[2,6,40,42,43]`) {
		t.Fatal("without the tier teams the five are kept as before:", s)
	}
	memMu.Lock()
	memories[7].Met, memories[7].Tiers, memories[7].Tier = []string{"limit_B/1"}, map[string]tierLevel{"B": {Level: 12, Row: 2}}, ""
	memMu.Unlock()
	saveMemories()

	c := ffcmatch.GetConfig()
	c.BattleBotTierTeams = "x"
	ffcmatch.SetConfigForTest(c)
	ResetMemoryForTest() // as after a start: from the file
	forgetNow()
	s := read()
	if strings.Contains(s, "42,43") || strings.Contains(s, `"met"`) || !strings.Contains(s, `"tier":"B"`) || !strings.Contains(s, `"level":12,"row":2`) {
		t.Fatal("after the start:", s)
	}
	Remember(8, five)
	if s := read(); strings.Contains(s, "42,43") || strings.Count(s, `"tier":"B"`) != 2 {
		t.Fatal("after another battle:", s)
	}
	if seenTier(8) != "B" {
		t.Error("the tier is not known")
	}
}

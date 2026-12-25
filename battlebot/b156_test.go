package battlebot

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"wwfc/ffcmatch"
)

// Another five brings other rosters, but not the last one again at once.
func TestB156NotTheLastTeamAgain(t *testing.T) {
	memorySetup(t, 30, false)
	rng := rand.New(rand.NewSource(1))
	five := weakFive
	last := ""
	for i := 0; i < 40; i++ {
		five[0] = 7 + i%3 // one vivosaur changes every time
		Remember(7, five)
		tm := pickFor(t, 7, rng, false)
		if tm.ID == last {
			t.Fatalf("round %d: %s twice in a row", i, last)
		}
		last = tm.ID
	}
}

// Switched off: nobody is remembered and the file goes.
func TestB156OffDeletesTheFile(t *testing.T) {
	memorySetup(t, 30, false)
	MemoryFile = filepath.Join(t.TempDir(), "fives.json")
	Remember(7, weakFive)
	saveMemories()
	if _, err := os.Stat(MemoryFile); err != nil {
		t.Fatal(err)
	}
	c := ffcmatch.GetConfig()
	c.BattleBotRememberDays = 0
	ffcmatch.SetConfigForTest(c)
	if _, ok := rememberedTeam(7, rand.New(rand.NewSource(1))); ok {
		t.Fatal("still remembered")
	}
	saveMemories() // a save still under way
	memSaves.Wait()
	if _, err := os.Stat(MemoryFile); !os.IsNotExist(err) {
		t.Fatal("the file is still there", err)
	}
	c.BattleBotRememberDays = 30
	ffcmatch.SetConfigForTest(c)
	if _, ok := rememberedTeam(7, rand.New(rand.NewSource(1))); ok {
		t.Fatal("remembered again after switching it on")
	}
}

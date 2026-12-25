package battlebot

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wwfc/ffcmatch"
)

// One old entry, no battles, only the clock moves: it goes from memory and from the file.
func TestB157OldEntriesGoWithoutBattles(t *testing.T) {
	clock := memorySetup(t, 30, false)
	MemoryFile = filepath.Join(t.TempDir(), "fives.json")
	Remember(7, weakFive)
	*clock = clock.AddDate(0, 0, 20)
	Remember(8, weakFive)
	memSaves.Wait()
	ResetMemoryForTest() // a restart
	inFile := func(host string) bool {
		data, err := os.ReadFile(MemoryFile)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(data), `"`+host+`":`)
	}
	forgetNow()
	if !inFile("7") || !inFile("8") {
		t.Fatal("dropped too early")
	}
	*clock = clock.AddDate(0, 0, 11)
	forgetNow()
	if inFile("7") || !inFile("8") {
		t.Fatal("after 31 and 11 days only the second entry should be left")
	}
	memMu.Lock()
	n := len(memories)
	memMu.Unlock()
	if n != 1 {
		t.Fatalf("%d entries in memory, want 1", n)
	}
	c := ffcmatch.GetConfig()
	c.BattleBotRememberDays = 0
	ffcmatch.SetConfigForTest(c)
	forgetNow()
	if _, err := os.Stat(MemoryFile); !os.IsNotExist(err) {
		t.Fatal("switched off, and the file is still there", err)
	}
}

// Settings that can't be read (the defaults are in use) delete nothing.
func TestB157UnreadableSettingsKeepTheFile(t *testing.T) {
	memorySetup(t, 30, false)
	MemoryFile = filepath.Join(t.TempDir(), "fives.json")
	Remember(7, weakFive)
	memSaves.Wait()
	ffcmatch.SetUnreadableForTest()
	forgetNow()
	if _, ok := rememberedTeam(7, rand.New(rand.NewSource(1))); ok {
		t.Error("used although the setting is unknown")
	}
	if _, err := os.Stat(MemoryFile); err != nil {
		t.Fatal(err)
	}
}

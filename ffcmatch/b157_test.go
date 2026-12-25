package ffcmatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ConfigKnown: false while the file is missing or broken from the start, true once it was read, also when it vanishes later.
func TestB157ConfigKnown(t *testing.T) {
	savedPath, savedNow := ConfigPath, Now
	defer func() { ConfigPath, Now = savedPath, savedNow; SetConfigForTest(Default) }()
	clock := time.Now()
	Now = func() time.Time { return clock }
	ConfigPath = filepath.Join(t.TempDir(), "ffc_match.json")
	mu.Lock()
	cfg, cfgCheck, cfgMtime, cfgKnown = Default, time.Time{}, time.Time{}, false
	mu.Unlock()
	step := func(data string, want bool) {
		t.Helper()
		clock = clock.Add(6 * time.Second)
		if data == "" {
			os.Remove(ConfigPath)
		} else if err := os.WriteFile(ConfigPath, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		} else if err := os.Chtimes(ConfigPath, clock, clock); err != nil {
			t.Fatal(err)
		}
		if got := ConfigKnown(); got != want {
			t.Errorf("%q: known %v, want %v", data, got, want)
		}
	}
	step("", false)
	step("{broken", false)
	step(`{"battle_bot":true}`, true)
	step("", true)
}

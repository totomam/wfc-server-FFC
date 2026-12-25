package ffcmatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The settings file is missing for a moment (an editor or a script replaces it): the settings already read stay.
func TestB154SettingsFileGoneForAMoment(t *testing.T) {
	saved, savedNow := ConfigPath, Now
	defer func() { ConfigPath, Now = saved, savedNow; SetConfigForTest(Default) }()
	ConfigPath = filepath.Join(t.TempDir(), "ffc_match.json")
	if err := os.WriteFile(ConfigPath, []byte(`{"battle_bot":true,"relay_cross_region":true,"battle_bot_batles":5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	Now = func() time.Time { return clock }
	mu.Lock()
	cfgCheck, cfgMtime = time.Time{}, time.Time{}
	mu.Unlock()
	c := GetConfig()
	t.Logf("with the file: bot %v, relay %v; a misspelt key (battle_bot_batles) gives battles per session %d and no log line", c.BattleBot, c.RelayCrossRegion, c.BattleBotBattlesPerSession())
	os.Remove(ConfigPath)
	clock = clock.Add(6 * time.Second)
	c = GetConfig()
	t.Logf("file gone: bot %v, relay %v", c.BattleBot, c.RelayCrossRegion)
	if !c.BattleBot || !c.RelayCrossRegion {
		t.Error("the settings that worked are thrown away")
	}
}

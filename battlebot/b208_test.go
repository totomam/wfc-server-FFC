package battlebot

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wwfc/ffcmatch"
)

// Batch 208: a player with practice teams meets those and no others, in both modes and in whatever tier they play, each before one comes
// again; the level follows the tier the player shows. Everybody else plays as before.
func TestB208PracticeTeams(t *testing.T) {
	const host, other, seer, bad = 1900000801, 1900000802, 1900000803, 1900000804
	tierSetup(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "rival.json")
	k := `"kaseki":[904,903,904,904,904]}`
	if err := os.WriteFile(path, []byte(`{"teams":[{"rows":[140,112,109,139,147],`+k+`,{"rows":[138,130,75,97,159],`+k+`,{"rows":[144,33,148,108,53],`+k+`,
		{"rows":[1,2,3],"kaseki":[904,904,904]},{"rows":[1,1,2,3,4],`+k+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var c ffcmatch.Config
	if err := json.Unmarshal([]byte(`{"battle_bot_practice_teams":{"1900000801":"`+path+`"}}`), &c); err != nil || c.BattleBotPractice[host] != path {
		t.Fatal("the setting is not read", err, c.BattleBotPractice)
	}
	c = ffcmatch.GetConfig()
	c.BattleBotLadder, c.BattleBotLadderTiers, c.BattleBotSeerHosts = true, true, []uint32{seer}
	c.BattleBotPractice = map[uint32]string{host: path, seer: path, bad: filepath.Join(dir, "none.json")}
	ffcmatch.SetConfigForTest(c)
	rng := rand.New(rand.NewSource(1))
	for _, anyone := range []bool{false, true} {
		for round := range 3 {
			seen := map[string]bool{}
			for range 3 {
				tm, extras, err := PickTeamFor(host, rng, anyone)
				if err != nil || !strings.HasPrefix(tm.ID, "rival/") || len(tm.Bench) != 2 || tm.Lobby[3] != extras[0].Row || [3]int(tm.Lobby[:3]) != tm.Rows {
					t.Fatal(tm, extras, err)
				}
				seen[tm.ID] = true
				for _, five := range [][5]int{{40, 42, 43, 185, 186}, {23, 2, 6, 10, 33}} { // F and S+: another tier doesn't change the team
					if got, _, ok := SameTier(host, five, tm, rng); ok {
						t.Error("swapped for", got.ID)
					}
				}
			}
			if len(seen) != 3 {
				t.Errorf("anyone %v, round %d: %v", anyone, round, seen)
			}
		}
		for _, h := range []uint32{other, seer, bad} {
			if tm, _, err := PickTeamFor(h, rng, anyone); err != nil || strings.HasPrefix(tm.ID, "rival/") {
				t.Errorf("player %d: %s %v", h, tm.ID, err)
			}
		}
	}
	for range 3 {
		LadderResult(host, "B", LadderLevel(host, "B"), true)
	}
	if LevelIn(host, "B") != "l11" || LevelIn(host, "A") != "l10" {
		t.Error("the levels", LevelIn(host, "B"), LevelIn(host, "A"))
	}
	// A new file is read again, and an empty setting is off.
	if err := os.WriteFile(path, []byte(`{"teams":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	practiceMu.Lock()
	clear(practiceFiles)
	practiceMu.Unlock()
	if tm, _, err := PickTeamFor(host, rng, true); err != nil || strings.HasPrefix(tm.ID, "rival/") {
		t.Error("an empty file", tm.ID, err)
	}
}

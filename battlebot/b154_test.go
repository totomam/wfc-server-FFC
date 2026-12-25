package battlebot

import (
	"fmt"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

// Batch 154: no team twice before all were used, also over restarts; a broken file only starts the round over.
func TestUsedTeamsOutliveARestart(t *testing.T) {
	var teams []Team
	for i := 0; i < 12; i++ {
		teams = append(teams, Team{ID: fmt.Sprint("t", i)})
	}
	UsedTeamsFile = filepath.Join(t.TempDir(), "used.json")
	ResetPoolForTest()
	defer func() { usedFileMu.Lock(); UsedTeamsFile = ""; usedFileMu.Unlock(); ResetPoolForTest() }()
	rng, seen := rand.New(rand.NewSource(1)), map[string]bool{}
	for i := 0; i < 12; i++ {
		id := nextTeam(teams, rng).ID
		if seen[id] {
			t.Fatalf("draw %d: %s again", i, id)
		}
		seen[id] = true
		if i%4 == 3 { // a restart
			saveUsedTeams()
			ResetPoolForTest()
		}
	}
	saveUsedTeams()
	if err := os.WriteFile(UsedTeamsFile, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetPoolForTest()
	if nextTeam(teams, rng).ID == "" {
		t.Fatal("no team with a broken file")
	}
	time.Sleep(20 * time.Millisecond)
	saveUsedTeams() // after the one nextTeam started
}

func TestPlayingHosts(t *testing.T) {
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}, BattleBotMax: 3})
	m, err := begin(600000154, bot, false)
	if err != nil || PlayingHosts() != 0 {
		t.Fatal(err, PlayingHosts())
	}
	m.Negotiate(7, net.IPv4(192, 0, 2, 1))
	m.Connected()
	if PlayingHosts() != 1 || !m.Played() {
		t.Fatal("not counted while playing")
	}
	m.End("test")
	if PlayingHosts() != 0 {
		t.Fatal("still counted")
	}
}

package gpcm

import (
	"strings"
	"testing"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// Batch 203: the friend list shows the name of the player's level, and the next one's after two wins.
func TestBotNameFollowsTheLadder(t *testing.T) {
	botOn(t, true)
	c := ffcmatch.GetConfig()
	c.BattleBotLadder, c.BattleBotLadderRow, c.BattleBotRememberDays, c.BattleBotLadderStart = true, 2, 30, 4
	ffcmatch.SetConfigForTest(c)
	g := botPlayer(t, 800861, 600000861)
	addBot(g)
	if !strings.Contains(g.WriteBuffer, "NAME=Bot Lv4|") {
		t.Fatalf("at the start: %q", g.WriteBuffer)
	}
	takeSent(800861)
	battlebot.LadderResult(600000861, "", 4, true)
	battlebot.LadderResult(600000861, "", 4, true)
	botNameChanged(600000861)
	if sent := strings.Join(takeSent(800861), ""); !strings.Contains(sent, "NAME=Bot Lv5|") {
		t.Fatalf("after two wins: %q", sent)
	}
	botNameChanged(600000862) // not online: nothing
}

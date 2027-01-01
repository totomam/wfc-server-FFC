package relay

import (
	"slices"
	"testing"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/relay/gt2"
)

// Batch 204: as TestBattleBotLadder with a level for each tier: five battles in one connection, the host gives up each time: the bot goes down a level after every second one, with the name of
// the new level, on the console and in the record.
func TestBattleBotTierLadder(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 5)
	c := ffcmatch.GetConfig()
	c.BattleBotLadder, c.BattleBotLadderTiers, c.BattleBotLadderRow, c.BattleBotRememberDays = true, true, 2, 30
	ffcmatch.SetConfigForTest(c)
	const host = 600000204
	r, m, ds := startBotMatch(t, host)
	defer r.Close()
	defer ds.conn.Close()
	var names []string
	ds.named = func(s string) bool { names = append(names, s); return true }
	ds.dwcHandshake()
	five, ok := battlebot.LobbyRows(mustHex(dsTeamHex)[4:])
	tier := battlebot.TierOf(five[:]...)
	if !ok || tier == "" {
		t.Fatal("the test console's team", five, tier)
	}
	want := []string{"l10", "l10", "l9", "l9", "l8"}
	for n := 1; n <= 5; n++ {
		ds.lobby(n == 1)
		r.mu.Lock()
		b := onlyBot(r)
		level, rec := b.level, slices.Clone(b.p.rec.botLevels)
		r.mu.Unlock()
		if level != want[n-1] || !slices.Equal(rec, want[:n]) {
			t.Fatalf("battle %d at %q, record %v", n, level, rec)
		}
		if n%2 == 1 { // the host has the first command
			ds.sendApp(dsf("turnReady"))
			ds.expect(idTurnReady)
			ds.sendApp(dsf("menuOpen"))
		} else {
			ds.botTurn()
			ds.hostCommand("attack")
		}
		ds.sendApp(dsf("giveUp"))
		ds.sendApp(dsf("rematch"))
		ds.expect(idPost)
		if n < 5 {
			ds.expect(idPost)
			ds.sendApp(dsf("rematch"))
		}
	}
	if !slices.Equal(names, []string{tier + " Lv10", tier + " Lv10", tier + " Lv9", tier + " Lv9", tier + " Lv8"}) {
		t.Error("names", names)
	}
	ds.sendReliable(gt2.TypeClose, nil)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
	if n := battlebot.LadderLevel(host, tier); n != 8 { // the fifth is the first of the next two
		t.Error("in the end level", n)
	}
	if n := battlebot.LadderLevel(host, map[bool]string{true: "F", false: "E"}[tier != "F"]); n != 10 {
		t.Error("another tier moved to", n)
	}
}

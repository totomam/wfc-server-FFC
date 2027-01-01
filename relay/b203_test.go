package relay

import (
	"slices"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/relay/gt2"
)

// Batch 203: five battles in one connection, the host gives up each time: the bot goes down a level after every second one, with the name of
// the new level, on the console and in the record.
func TestBattleBotLadder(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 5)
	c := ffcmatch.GetConfig()
	c.BattleBotLadder, c.BattleBotLadderRow, c.BattleBotRememberDays = true, 2, 30
	ffcmatch.SetConfigForTest(c)
	const host = 600000201
	r, m, ds := startBotMatch(t, host)
	defer r.Close()
	defer ds.conn.Close()
	var names []string
	ds.named = func(s string) bool { names = append(names, s); return true }
	ds.dwcHandshake()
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
	if !slices.Equal(names, []string{"Bot Lv10", "Bot Lv10", "Bot Lv9", "Bot Lv9", "Bot Lv8"}) {
		t.Error("names", names)
	}
	ds.sendReliable(gt2.TypeClose, nil)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
	if n := battlebot.LadderLevel(host, ""); n != 8 { // the fifth is the first of the next two
		t.Error("in the end level", n)
	}
}

// hostWon: who won, from the last message or the AI.
func TestHostWon(t *testing.T) {
	end := func(side byte) []byte { return []byte{0xe5, 0, 1, 0, side, 0, 0, 0} }
	for i, c := range []struct {
		b          botSession
		body       []byte
		won, known bool
	}{
		{botSession{}, end(1), false, true},                              // the host gave up
		{botSession{}, end(0), true, true},                               // somebody says the host won
		{botSession{gaveUp: true}, end(0), false, false},                 // the bot gave up for a fault
		{botSession{simOver: true, simWinner: 1}, nil, false, true},      // knockout by the bot
		{botSession{simOver: true, simWinner: 0}, nil, true, true},       // knockout by the host
		{botSession{simOver: true, simWinner: -1}, nil, false, false},    // draw
		{botSession{actorKnown: true}, nil, false, false},                // the AI is asked
		{botSession{actorKnown: true, botActs: true}, nil, false, false}, // not known
	} {
		if won, known := c.b.hostWon(c.body); won != c.won || known != c.known {
			t.Error(i, won, known)
		}
	}
}

// A knockout on the host's turn, then the player leaves without a rematch: the AI says who won. Leaving in mid-battle is a loss.
func TestLadderAfterLeaving(t *testing.T) {
	for i, c := range []struct {
		env  []string
		want int
	}{{[]string{"FAKE_KO_EASY=0"}, 11}, {[]string{"FAKE_KO_EASY=1"}, 9}, {nil, 10}, {nil, 9}} {
		setBotTimingForTest(t)
		botConfigForTest(t, 2, c.env...)
		cfg := ffcmatch.GetConfig()
		cfg.BattleBotLadder, cfg.BattleBotLadderRow, cfg.BattleBotRememberDays = true, 2, 30
		ffcmatch.SetConfigForTest(cfg)
		host := uint32(600000210 + i)
		battlebot.LadderResult(host, "", 10, true) // one of each does not move it; a second in a row does
		if c.want == 9 {
			battlebot.LadderResult(host, "", 10, false)
		}
		shown := make(chan int, 1)
		battlebot.SetLevelHook(func(h uint32) { shown <- battlebot.LadderLevel(h, "") })
		t.Cleanup(func() { battlebot.SetLevelHook(nil) })
		r, m, ds := startBotMatch(t, host)
		ds.named = func(string) bool { return true }
		ds.dwcHandshake()
		ds.lobby(true)
		ds.sendApp(dsf("turnReady"))
		ds.expect(idTurnReady)
		ds.sendApp(dsf("menuOpen"))
		ds.sendReliable(gt2.TypeClose, nil)
		waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 && battlebot.SimsRunning() == 0 })
		if n := battlebot.LadderLevel(host, ""); n != c.want {
			t.Errorf("%v: level %d, want %d", c.env, n, c.want)
		}
		select { // the friend list gets the name of the new level, not of the old one
		case n := <-shown:
			if n != c.want {
				t.Errorf("%v: the friend list was told at level %d", c.env, n)
			}
		case <-time.After(5 * time.Second):
			t.Error("the friend list was not told")
		}
		ds.conn.Close()
		r.Close()
	}
}

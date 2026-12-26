package relay

import (
	"path/filepath"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// The AI process ends, hangs or answers nonsense once: a new one takes over and the battle goes on.
func TestB158NewProcessGoesOn(t *testing.T) {
	for i, mode := range []string{"die_on_choose", "hang_on_choose", "garbage_on_choose"} {
		t.Run(mode, func(t *testing.T) {
			setBotTimingForTest(t)
			botConfigForTest(t, 3, "FAKE_MODE="+mode, "FAKE_FIRST=1", "FAKE_ONCE="+filepath.Join(t.TempDir(), "once"))
			c := ffcmatch.GetConfig()
			c.BattleBotDecisionMs, c.BattleBotMax = 600, 1 // one seat: the new process waits for the old one's
			ffcmatch.SetConfigForTest(c)
			r, m, ds := startBotMatch(t, 600000140+uint32(i))
			defer r.Close()
			defer ds.conn.Close()
			ds.dwcHandshake()
			ds.lobby(false)
			ds.botTurn() // move, attack, end turn as if nothing had happened
			ds.hostCommand("attack")
			r.mu.Lock()
			s := onlyBot(r).ai.summary()
			r.mu.Unlock()
			if s.Restarted == "" || s.Decisions < 2 {
				t.Errorf("%+v", s)
			}
			ds.sendApp(dsf("giveUp"))
			ds.sendApp(dsf("rematch"))
			if f := ds.expectEventually(idPost); f.body[8] != 1 {
				t.Errorf("the bot does not go on to a rematch: %x", f.body)
			}
			if m.Ended() || battlebot.SimsRunning() != 1 {
				t.Errorf("ended %v, %d processes", m.Ended(), battlebot.SimsRunning())
			}
		})
	}
}

// Only matches in a battle share the thinking time.
func TestB158FightCount(t *testing.T) {
	before := aiFighting.Load()
	a, b := &aiDriver{}, &aiDriver{quit: make(chan struct{})}
	a.fight(true)
	a.fight(true)
	b.fight(true)
	if n := aiFighting.Load() - before; n != 2 {
		t.Fatalf("%d, want 2", n)
	}
	a.fight(false)
	a.fight(false)
	b.close()
	b.fight(false)
	if n := aiFighting.Load() - before; n != 0 {
		t.Fatalf("%d, want 0", n)
	}
	if one, two := thinkTime(8*time.Second, 1), thinkTime(8*time.Second, 2); one <= two {
		t.Fatalf("%v alone, %v with another battle", one, two)
	}
}

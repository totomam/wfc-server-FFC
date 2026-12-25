package gpcm

import (
	"net"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/qr2"
)

// A player's console was switched off in a bot battle and hosts again before the relay has noticed (30 s of silence): the bot waits
// for the old match to end and joins then.
func TestB154HostsAgainWhileOldMatchLives(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800901, 600000901)
	addBot(g)
	mutex.Lock()
	g.Status = "|s|6|"
	mutex.Unlock()
	old, err := battlebot.Begin(600000901, testBotPID)
	if err != nil {
		t.Fatal(err)
	}
	old.Negotiate(0x1234, net.IPv4(10, 0, 0, 1))
	old.Connected() // the old battle: still "playing" for the server

	reserved := 0
	var slept time.Duration
	h := botLoopHooks{reserveSearch: func() uint64 { reserved++; return 4243 },
		hostState: func(uint32) (qr2.BotHostState, bool) { return qr2.BotHostState{Alone: true, SelfLookup: true}, true }}
	h.sleep = func(d time.Duration) {
		slept += d
		if slept >= 10*time.Second && !old.Ended() {
			old.End("the host went silent") // the relay notices
			saved := battlebot.Now
			battlebot.Now = func() time.Time { return time.Now().Add(time.Minute) } // and the cooldown is over
			t.Cleanup(func() { battlebot.Now = saved })
		}
	}
	savedTries := botResvTries
	botResvTries = 1
	defer func() { botResvTries = savedTries }()
	startBattleBot(600000901, testBotPID, h) // the DS says "hosting" (status 6) once
	t.Logf("the loop looked for a seat for %v; reservations sent: %d", slept, reserved)
	if reserved == 0 {
		t.Errorf("the bot never joins this room, although the player keeps hosting (old match ended: %v)", old.Ended())
	}
}

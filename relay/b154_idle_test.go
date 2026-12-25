package relay

import (
	"testing"
	"time"
)

// driveIdle runs the bot's timers over a stretch of (made-up) time in which the console only sends keepalives. Returns after how long the
// session was closing or finished (0 = never within max).
func driveIdle(b *botSession, max time.Duration) time.Duration {
	base := time.Now()
	for d := time.Duration(0); d <= max; d += 30 * time.Second {
		now := base.Add(d)
		b.lastFromDS, b.nextKA = now, now.Add(time.Hour)
		var out []outPacket
		b.tick(&out, now)
		if b.phase == bpClosing || b.finished {
			return d
		}
	}
	return 0
}

// A console left alone in the lobby, or on the result screen after a give-up, frees its seat after botHostIdle too.
func TestB154IdleOutsideBattle(t *testing.T) {
	t.Run("lobby", func(t *testing.T) {
		setBotTimingForTest(t)
		botConfigForTest(t, 5)
		r, _, ds := startBotMatch(t, 600000901)
		defer r.Close()
		defer ds.conn.Close()
		ds.dwcHandshake()
		ds.sendApp(dsf("ready"))
		ds.expect(idReady)
		r.mu.Lock()
		defer r.mu.Unlock()
		d := driveIdle(onlyBot(r), 3*time.Hour)
		t.Logf("idle in the lobby: the seat is freed after %v", d)
		if d > botHostIdle+time.Minute {
			t.Errorf("want about %v", botHostIdle)
		}
	})
	t.Run("result screen after a give-up", func(t *testing.T) {
		setBotTimingForTest(t)
		botConfigForTest(t, 5)
		r, _, ds := startBotMatch(t, 600000902)
		defer r.Close()
		defer ds.conn.Close()
		ds.dwcHandshake()
		ds.lobby(true)
		ds.hostCommand("attack")
		ds.sendApp(dsf("giveUp"))
		time.Sleep(200 * time.Millisecond)
		r.mu.Lock()
		defer r.mu.Unlock()
		b := onlyBot(r)
		if b.phase != bpPost {
			t.Fatalf("phase %d", b.phase)
		}
		d := driveIdle(b, 3*time.Hour)
		t.Logf("idle on the result screen: the seat is freed after %v", d)
		if d > botHostIdle+time.Minute {
			t.Errorf("want about %v", botHostIdle)
		}
	})
}

// A host whose setup never gets complete (fewer than three vivosaurs) does not wait for ever: the bot closes after botSetupWait.
func TestB154FewerThanThreeVivosaurs(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 5)
	r, _, ds := startBotMatch(t, 600000903)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.sendApp(dsf("ready"))
	ds.expect(idReady)
	ds.sendApp(mustHex(dsTeamHex))
	ds.expect(idTeam)
	ds.sendApp(dsf("go"))
	ds.expect(idGo)
	bundle := mustHex(dsBundleHex) // 0x100ba (56 bytes with its header) + three 0x100d1 (124 each)
	ds.sendApp(append(dsf("scene"), bundle[:56+2*124]...))
	ds.expectQuiet(700 * time.Millisecond) // nothing comes back
	r.mu.Lock()
	b := onlyBot(r)
	got := b.hostSetup
	d := driveIdle(b, 3*time.Hour)
	r.mu.Unlock()
	t.Logf("host sent %d vivosaurs: no setup from the bot; the console waits for %v", got, d)
	if d == 0 || d > time.Minute {
		t.Errorf("the console hangs until its player switches it off")
	}
}

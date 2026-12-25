package gpcm

import (
	"net"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/qr2"
)

// The console said RESV_OK, then its connection setup failed (NATNEG result 0) and it goes on hosting: the bot tries again.
func TestB154SecondTryAfterFailedNatneg(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800902, 600000902)
	addBot(g)
	mutex.Lock()
	g.Status = "|s|6|"
	mutex.Unlock()
	saved := battlebot.Cooldown
	battlebot.Cooldown = 0
	defer func() { battlebot.Cooldown = saved }()
	sent := 0
	h := botLoopHooks{reserveSearch: func() uint64 { sent++; return 4243 },
		hostState: func(uint32) (qr2.BotHostState, bool) { return qr2.BotHostState{Alone: true, SelfLookup: true}, true }}
	h.sleep = func(d time.Duration) {
		if m := battlebot.ByHost(600000902); d == botResvResend && m != nil && m.State() == battlebot.Reserving && sent == 1 {
			m.Negotiate(0x4321, net.IPv4(10, 0, 0, 1)) // RESV_OK
			m.End("NATNEG failed, result 0")           // natneg/battlebot.go botReport
		}
	}
	savedTries := botResvTries
	botResvTries = 2
	defer func() { botResvTries = savedTries }()
	startBattleBot(600000902, testBotPID, h)
	t.Logf("reservation rounds: %d", sent)
	if sent < 2 {
		t.Error("one failed connection and the bot never comes back to this room")
	}
}

// A console whose connection fails every time is not tried for ever.
func TestB154StopsAfterFailedConnections(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800903, 600000903)
	addBot(g)
	mutex.Lock()
	g.Status = "|s|6|"
	mutex.Unlock()
	saved := battlebot.Cooldown
	battlebot.Cooldown = 0
	defer func() { battlebot.Cooldown = saved }()
	sent := 0
	h := botLoopHooks{reserveSearch: func() uint64 { sent++; return 4243 },
		hostState: func(uint32) (qr2.BotHostState, bool) { return qr2.BotHostState{Alone: true, SelfLookup: true}, true }}
	h.sleep = func(d time.Duration) {
		if sent > 2*botConnectTries {
			t.Fatal("it never stops")
		}
		if m := battlebot.ByHost(600000903); d == botResvResend && m != nil && m.State() == battlebot.Reserving {
			m.Negotiate(0x5000+uint32(sent), net.IPv4(10, 0, 0, 1)) // RESV_OK
			m.End("NATNEG failed, result 0")
		}
	}
	startBattleBot(600000903, testBotPID, h)
	if sent != botConnectTries {
		t.Errorf("%d connections tried, want %d", sent, botConnectTries)
	}
}

// botRounds runs the loop against a console that hosts all the time; answer plays its reaction to a RESERVATION. Only the clock moves.
func botRounds(t *testing.T, host uint32, answer func(m *battlebot.Match, round int)) (rounds int, took time.Duration) {
	t.Helper()
	botOn(t, true)
	g := botPlayer(t, uint64(host)+200000000, host)
	addBot(g)
	mutex.Lock()
	g.Status = "|s|6|"
	mutex.Unlock()
	start := time.Now()
	saved := battlebot.Now
	battlebot.Now = func() time.Time { return start.Add(took) }
	defer func() { battlebot.Now = saved }()
	h := botLoopHooks{reserveSearch: func() uint64 { rounds++; return 4243 },
		hostState: func(uint32) (qr2.BotHostState, bool) { return qr2.BotHostState{Alone: true, SelfLookup: true}, true }}
	var cur *battlebot.Match
	h.sleep = func(d time.Duration) {
		if took += d; took > 2*time.Hour {
			t.Fatalf("still trying after %v, %d rounds", took, rounds)
		}
		if d == botResvResend {
			if m := battlebot.ByHost(host); m != nil && m != cur && m.State() == battlebot.Reserving {
				cur = m
				answer(m, rounds)
			}
		}
	}
	startBattleBot(host, testBotPID, h)
	return rounds, took
}

func TestB154RoundsWithoutConnection(t *testing.T) {
	for _, c := range []struct {
		name   string
		host   uint32
		answer func(m *battlebot.Match, round int)
	}{
		{"silent after RESV_OK", 600000904, func(m *battlebot.Match, round int) { m.Negotiate(0x6000+uint32(round), net.IPv4(10, 0, 0, 1)) }},
		{"refused every time", 600000905, func(m *battlebot.Match, _ int) { m.End("RESV_DENY") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			rounds, took := botRounds(t, c.host, c.answer)
			t.Logf("%d rounds in %v", rounds, took)
			if rounds != botConnectTries {
				t.Errorf("%d rounds, want %d", rounds, botConnectTries)
			}
		})
	}
}

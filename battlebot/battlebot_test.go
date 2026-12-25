package battlebot

import (
	"net"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

func setConfig(t *testing.T, c ffcmatch.Config) {
	t.Helper()
	ffcmatch.SetConfigForTest(c)
	ResetForTest()
	t.Cleanup(func() { ffcmatch.SetConfigForTest(ffcmatch.Default); ResetForTest() })
}

const bot = uint32(999000001)

// The switch is off by default: no id is a bot and no match can start, even for a listed id.
func TestGateOffByDefault(t *testing.T) {
	setConfig(t, ffcmatch.Default)
	if On() || IsBot(bot) {
		t.Fatal("bot on with the default config")
	}
	setConfig(t, ffcmatch.Config{BattleBotProfiles: []uint32{bot}}) // listed but switched off
	if On() || IsBot(bot) || !Listed(bot) {
		t.Fatalf("off but listed: On %v IsBot %v Listed %v", On(), IsBot(bot), Listed(bot))
	}
	if _, err := Begin(600000001, bot); err != ErrOff {
		t.Fatalf("Begin while off: %v", err)
	}
	setConfig(t, ffcmatch.Config{BattleBot: true}) // on, no ids
	if On() {
		t.Fatal("on with no bot ids")
	}
}

// Only ids from the reserved range count: a player's id (or a /link challenge id) can never be made a bot.
func TestOnlyReservedIDs(t *testing.T) {
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{600000001, 999100005, bot}})
	if IsBot(600000001) || IsBot(999100005) || !IsBot(bot) || !On() {
		t.Fatal("wrong ids accepted as bots")
	}
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{600000001}})
	if On() {
		t.Fatal("on with only invalid ids")
	}
}

// At most battle_bot_max matches at once (default 3); one per host; a freed seat can be taken again.
func TestConcurrencyCap(t *testing.T) {
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}})
	var ms []*Match
	for h := uint32(1); h <= 3; h++ {
		m, err := Begin(600000000+h, bot)
		if err != nil {
			t.Fatalf("host %d: %v", h, err)
		}
		ms = append(ms, m)
	}
	if _, err := Begin(600000004, bot); err != ErrFull {
		t.Fatalf("4th match: %v, want ErrFull", err)
	}
	if _, err := Begin(600000001, bot); err != ErrBusy {
		t.Fatalf("same host twice: %v, want ErrBusy", err)
	}
	ms[1].End("test")
	ms[1].End("again") // idempotent
	if Active() != 2 {
		t.Fatalf("active %d after one ended", Active())
	}
	if _, err := Begin(600000004, bot); err != nil {
		t.Fatalf("seat freed but: %v", err)
	}
	if _, err := Begin(600000002, bot); err != ErrCooldown {
		t.Fatalf("host right after its match: %v, want ErrCooldown", err)
	}
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}, BattleBotMax: 1})
	if _, err := Begin(600000005, bot); err != nil {
		t.Fatal(err)
	}
	if _, err := Begin(600000006, bot); err != ErrFull {
		t.Fatalf("battle_bot_max 1: %v", err)
	}
}

// Stages before the console connects time out and free the seat; the cookie maps to the match only while negotiating.
func TestStagesAndTimeouts(t *testing.T) {
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}})
	now := time.Unix(1000, 0)
	savedNow := Now
	Now = func() time.Time { return now }
	defer func() { Now = savedNow }()
	m, err := Begin(600000001, bot)
	if err != nil {
		t.Fatal(err)
	}
	if ByCookie(7) != nil || !m.Negotiate(7, net.IPv4(10, 0, 0, 1)) || ByCookie(7) != m {
		t.Fatal("negotiate")
	}
	m2, _ := Begin(600000002, bot)
	if m2.Negotiate(7, nil) {
		t.Fatal("a cookie in use was given to a second match")
	}
	m.Connected()
	if m.State() != Playing || ByCookie(7) != nil {
		t.Fatal("connected match still answers its cookie")
	}
	now = now.Add(ReserveTTL + time.Second)
	if Active() != 1 || !m2.Ended() || m.Ended() {
		t.Fatalf("after the reserve TTL: active %d, m2 ended %v, playing match ended %v", Active(), m2.Ended(), m.Ended())
	}
}

// Batch 84 v2: battle_bot_hosts limits the bot to the listed hosts (a scoped live test).
func TestHostAllowList(t *testing.T) {
	const bot = 999000001
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}, BattleBotHosts: []uint32{1900000001}})
	if _, err := Begin(1900000002, bot); err != ErrNotHost {
		t.Fatalf("unlisted host: %v", err)
	}
	m, err := Begin(1900000001, bot)
	if err != nil {
		t.Fatalf("listed host refused: %v", err)
	}
	m.End("test")
}

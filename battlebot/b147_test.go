package battlebot

import (
	"net"
	"testing"
	"wwfc/ffcmatch"
)

// Batch 147: the hook hears about Anyone matches that were really played, once at the start and once at the end.
func TestAnyoneHook(t *testing.T) {
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}, BattleBotMax: 5})
	var got []bool
	SetAnyoneHook(func(host, b uint32, playing bool) { got = append(got, playing) })
	defer SetAnyoneHook(nil)
	play := func(host uint32, anyone, connect bool) {
		t.Helper()
		m, err := begin(host, bot, anyone)
		if err != nil {
			t.Fatal(err)
		}
		m.Negotiate(host, net.IPv4(192, 0, 2, 1))
		if connect {
			m.Connected()
			m.Connected()
		}
		m.End("test")
		m.End("again")
	}
	play(1, false, true) // a friend battle
	play(2, true, false) // never connected
	if len(got) != 0 {
		t.Fatalf("hook called: %v", got)
	}
	play(3, true, true)
	if len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("hook: %v", got)
	}
}

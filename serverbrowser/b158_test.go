package serverbrowser

import (
	"net"
	"testing"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// A player in a battle with the bot is not offered to other searchers; before and after it they are.
func TestB158BotPlayerIsNotOffered(t *testing.T) {
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{999000001}})
	battlebot.ResetForTest()
	defer func() { battlebot.ResetForTest(); ffcmatch.SetConfigForTest(ffcmatch.Default) }()
	host := map[string]string{"gamename": "dental2ds", "+deviceauth": "1", "dwc_mver": "3", "dwc_pid": "600000950", "dwc_mtype": "0", "dwc_hoststate": "2"}
	found := func() int {
		return len(filterServers("test", []map[string]string{host}, "dental2ds", "dwc_mver = 3 and dwc_mtype = 0"))
	}
	if found() != 1 {
		t.Fatal("not found before the battle")
	}
	m, err := battlebot.Begin(600000950, 999000001)
	if err != nil {
		t.Fatal(err)
	}
	m.Negotiate(0x7777, net.IPv4(10, 0, 0, 1))
	if found() != 1 {
		t.Fatal("hidden before the console connected")
	}
	m.Connected()
	if found() != 0 {
		t.Fatal("offered during the battle")
	}
	m.End("test")
	if found() != 1 {
		t.Fatal("still hidden after the battle")
	}
}

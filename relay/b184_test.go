package relay

import (
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/relay/xplay"
)

// Batch 184: what a console fields in Battle with Anyone decides the tier of the bot's next team against it.
func TestB184AnyoneTeamIsSeen(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 1)
	path := filepath.Join(t.TempDir(), "tiers.json")
	five := `"kaseki":[904,904,904,904,904]}`
	if err := os.WriteFile(path, []byte(`{"limit_F":[{"rows":[40,42,43,185,186],`+five+`],"limit_E":[{"rows":[5,7,29,30,32],`+five+`],
		"limit_D":[{"rows":[3,4,11,13,14],`+five+`],"limit_C":[{"rows":[9,12,15,17,18],`+five+`],"limit_B":[{"rows":[2,6,10,33,45],`+five+`],
		"limit_A":[{"rows":[1,22,25,36,47],`+five+`],"limit_S":[{"rows":[8,16,57,58,65],`+five+`],"limit_S+":[{"rows":[23,93,114,117,119],`+five+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := ffcmatch.GetConfig()
	c.BattleBotAnyone, c.BattleBotRememberDays, c.BattleBotTierTeams = true, 30, path
	ffcmatch.SetConfigForTest(c)
	battlebot.ResetMemoryForTest()
	defer battlebot.ResetMemoryForTest()

	const host = 600000920
	next := func() string {
		tm, _, err := battlebot.PickTeamFor(host, rand.New(rand.NewSource(1)), true)
		if err != nil {
			t.Fatal(err)
		}
		return tm.ID
	}
	if id := next(); id != "limit_B/1" {
		t.Fatal("before the first battle:", id)
	}
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m, err := battlebot.BeginAnyone(host, testBot)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Negotiate(0xc0ffee, net.IPv4(127, 0, 0, 1)) {
		t.Fatal("negotiate")
	}
	if err := r.ExpectBot(0xc0ffee, host, net.IPv4(127, 0, 0, 1), xplay.US, testBot, m); err != nil {
		t.Fatal(err)
	}
	ds := &simDS{simConsole: dialConsole(t, r.LocalAddr(), host, 7)}
	defer ds.conn.Close()
	ds.handshake()
	ds.dwcHandshake()
	ds.sendApp(dsf("ready"))
	ds.expect(idReady)
	ds.sendApp(mustHex(dsTeamHex))
	ds.expect(idTeam)
	ds.sendApp(dsf("go"))
	ds.expect(idGo)
	bundle := mustHex(dsBundleHex)
	var rows []int
	for i := 1; i <= 3; i++ { // three 0x100d1 of 124 bytes at the end
		rows = append(rows, setupRow(bundle[len(bundle)-124*i+4:len(bundle)-124*(i-1)]))
	}
	preview, ok := battlebot.LobbyRows(mustHex(dsTeamHex)[4:])
	for _, x := range rows {
		if !ok || !slices.Contains(preview[:], x) {
			t.Errorf("%d is not in the preview %v", x, preview)
		}
	}
	bundle[len(bundle)-16] = 1 // the last vivosaur is a T-Rex (A tier); the battle starts all the same
	ds.sendApp(bundle)
	ds.expect(idSetup, idVivosaur, idVivosaur, idVivosaur)
	rows[0] = 1
	if want, id := "limit_"+battlebot.TierOf(rows...)+"/1", next(); id != want || want == "limit_B/1" {
		t.Errorf("after %v: %s, want %s", rows, id, want)
	}
}

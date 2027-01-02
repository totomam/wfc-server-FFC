package relay

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/relay/xplay"
)

// Batch 207: in Battle with Anyone both sides field the first three they show. The bot's are those of its five that do best against the
// host's first three, and its battle setup has the same three in the same order.
func TestB207FrontInAnyone(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 3)
	path := filepath.Join(t.TempDir(), "tiers.json")
	if err := os.WriteFile(path, []byte(`{"limit_B":[{"rows":[2,6,10,33,45],"kaseki":[904,904,904,904,904]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := ffcmatch.GetConfig()
	c.BattleBotAnyone, c.BattleBotRememberDays, c.BattleBotTierTeams = true, 30, path
	c.BattleBotCounterPick = writeTrioModelForTest(t, map[int]float32{45: 5, 33: 4, 10: 3}) // not the team's first ones
	ffcmatch.SetConfigForTest(c)
	battlebot.ResetMemoryForTest()
	defer battlebot.ResetMemoryForTest()
	const host = 600000931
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
	team := mustHex(dsTeamHex)
	for i, row := range []byte{2, 6, 40, 42, 43} { // B tier
		team[4+0xf8+0x60*i+0x58] = row
	}
	ds.sendApp(team)
	f := ds.expect(idTeam)
	var shown []int
	for i := 0; i < 5; i++ {
		shown = append(shown, int(f[0].body[0xd6+4*i])) // the rows; the fake AI's records are always the same
	}
	first := slices.Sorted(slices.Values(shown[:3]))
	if !slices.Equal(first, []int{10, 33, 45}) {
		t.Errorf("shows %v: the best three are not in front", shown)
	}
	r.mu.Lock()
	b := onlyBot(r)
	rows, rec := b.team.Rows, append([]int(nil), b.p.rec.botRows...)
	r.mu.Unlock()
	if !slices.Equal(rows[:], shown[:3]) || !slices.Equal(rec, shown[:3]) {
		t.Errorf("fields %v, the record says %v, but it showed %v first", rows, rec, shown[:3])
	}
	if three, _ := b.ai.lastPick(); !slices.Equal(three[:], shown[:3]) {
		t.Errorf("the battle setup has %v, not %v", three, shown[:3])
	}
}

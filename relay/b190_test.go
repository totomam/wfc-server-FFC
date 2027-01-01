package relay

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/relay/xplay"
)

// Batch 190: the bot's five are of the tier the player has just shown, from the first battle on, in both modes, and again when the player
// changes for the rematch. The team that was ready before is never shown.
func TestB190SameTierInTheSameBattle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tiers.json")
	five := `"kaseki":[904,904,904,904,904]}`
	if err := os.WriteFile(path, []byte(`{"limit_C":[{"rows":[9,12,15,17,18],`+five+`],"limit_B":[{"rows":[2,6,10,33,45],`+five+`],
		"limit_A":[{"rows":[1,22,25,36,47],`+five+`],"limit_S+":[{"rows":[23,93,114,117,119],`+five+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	shows := func(rows [5]byte) []byte { // the host's 0x100b4 with these five
		b := mustHex(dsTeamHex)
		for i, r := range rows {
			b[4+0xf8+0x60*i+0x58] = r
		}
		return b
	}
	for _, anyone := range []bool{false, true} {
		for name, c := range map[string]struct {
			five [5]byte
			tier string
		}{"C": {[5]byte{9, 12, 40, 42, 43}, "C"}, "A": {[5]byte{1, 2, 40, 6, 10}, "A"}, "S+": {[5]byte{23, 2, 6, 10, 33}, "S+"}, "B": {[5]byte{2, 6, 40, 42, 43}, "B"}} {
			mode := map[bool]string{false: "friend ", true: "anyone "}[anyone]
			t.Run(mode+name, func(t *testing.T) {
				setBotTimingForTest(t)
				botConfigForTest(t, 3)
				conf := ffcmatch.GetConfig()
				conf.BattleBotAnyone, conf.BattleBotRememberDays, conf.BattleBotTierTeams = true, 30, path
				conf.BattleBotLadder, conf.BattleBotLadderTiers = true, true
				ffcmatch.SetConfigForTest(conf)
				battlebot.ResetMemoryForTest()
				defer battlebot.ResetMemoryForTest()
				const host = 600000930
				begin := battlebot.Begin
				if anyone {
					begin = battlebot.BeginAnyone
				}
				r := NewRelay("")
				if err := r.Listen("127.0.0.1:0"); err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				m, err := begin(host, testBot)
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
				ds.named = func(string) bool { return true }
				ds.handshake()
				ds.dwcHandshake()
				ds.sendApp(dsf("ready"))
				ds.expect(idReady)
				ds.sendApp(shows(c.five))
				shown := func() (rows []int) {
					f := ds.expect(idTeam)
					if name := string(bytes.ReplaceAll(f[0].body[8:0x1a], []byte{0}, nil)); name != c.tier+" Lv10" { // batch 204
						t.Errorf("name %q in tier %s", name, c.tier)
					}
					for i := 0; i < 5; i++ {
						rows = append(rows, int(f[0].body[0xf8+0x60*i+0x58]))
						if list := int(f[0].body[0xd6+4*i]); list != 0 && battlebot.TierOf(list) == "" {
							t.Errorf("list %d", list)
						}
					}
					return rows
				}
				_ = shown()
				r.mu.Lock()
				b := onlyBot(r)
				lobby, id, teams := b.team.Lobby, b.p.rec.botTeam, append([]string(nil), b.p.rec.botTeams...)
				r.mu.Unlock()
				if got := battlebot.TierOf(lobby[:]...); got != c.tier {
					t.Errorf("the bot brings %v, tier %s", lobby, got)
				}
				if len(teams) != 1 || teams[0] != id || teams[0] != b.team.ID {
					t.Errorf("the record says %q, %v; the team is %s", id, teams, b.team.ID)
				}
			})
		}
	}
}

// What is ready before a team that was asked for is built does not count: the console would see the old one.
func TestB190OldTeamIsNotReady(t *testing.T) {
	d := &aiDriver{ops: make(chan aiOp, 4), quit: make(chan struct{})}
	d.newTeam(battlebot.Team{}, [2]battlebot.Extra{})
	d.ready, d.lobby = true, []byte{1} // the first team's building ends only now
	if _, _, ok, setupOK := d.teamReady(); ok || setupOK {
		t.Error("the old team is ready")
	}
	d.due--
	if _, _, ok, _ := d.teamReady(); !ok {
		t.Error("the new team is not ready")
	}
}

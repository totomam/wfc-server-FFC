package relay

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/logging"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

// Batch 84 integration test with the real simulator (skipped when /opt/ffc-replay is not on this host, or -short): a
// simulated host DS plays a whole battle against the bot through the relay on loopback. The DS side's commands come
// from a second serve process (side 0, level easy); the bot plays at its configured level (hard) with the default
// memory limit and niceness. The battle must end in a knockout (or a draw) with both sides agreeing, then the host
// quits and the bot closes; nothing may hang.
func TestBattleBotRealAI(t *testing.T) {
	reg := xplay.US
	if os.Getenv("FFC_BOT_TEST_JP") != "" { // batch 111: the host is a Japanese console
		reg = xplay.JP
	}
	sim, pack := ffcmatch.DefaultBattleBotSim, ffcmatch.DefaultBattleBotPack
	if v := os.Getenv("FFC_BOT_TEST_SIM"); v != "" { // batch 86: e.g. ffc_replay 1.2 and its sparse pack
		sim, pack = v, os.Getenv("FFC_BOT_TEST_PACK")
	}
	if testing.Short() {
		t.Skip("-short")
	}
	for _, f := range []string{sim, pack} {
		if _, err := os.Stat(f); err != nil {
			t.Skipf("%s not on this host", f)
		}
	}
	pool := ffcmatch.DefaultBattleBotTeams
	if _, err := os.Stat(pool); err != nil {
		pool = "/opt/ffc-replay/repo/replay/bot_teams.json"
		if _, err := os.Stat(pool); err != nil {
			t.Skip("no team pool on this host")
		}
	}
	if os.Getenv("FFC_BOT_TEST_LOG") != "" { // the server log on stderr, to debug a failure
		logging.SetLevel(4)
		log.SetOutput(os.Stderr)
		defer log.SetOutput(io.Discard)
	}
	var seerHosts []uint32
	practice := map[uint32]string{}
	if f := os.Getenv("FFC_BOT_TEST_PRACTICE"); f != "" { // batch 208: the host of this test meets the teams of this file
		practice[600000140] = f
	}
	if os.Getenv("FFC_BOT_TEST_SEER") != "" { // batch 200: the host of this test meets the seer (ffc_replay 1.22)
		seerHosts = []uint32{600000140}
	}
	ladder, _ := strconv.Atoi(os.Getenv("FFC_BOT_TEST_LADDER")) // batch 203: start at this level (ffc_replay 1.23)
	setBotTimingForTest(t)
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotLadder: ladder > 0, BattleBotLadderStart: ladder, BattleBotLadderTiers: os.Getenv("FFC_BOT_TEST_TIERS") != "", BattleBotTierTeams: os.Getenv("FFC_BOT_TEST_TIERS"), // batch 204: a team file
		BattleBotCounterPick: os.Getenv("FFC_BOT_TEST_MODEL"), // batch 205: the pick model
		BattleBotAnyone:      os.Getenv("FFC_BOT_TEST_ANYONE") != "", BattleBotRememberDays: 30, BattleBotProfiles: []uint32{testBot}, BattleBotBattles: 2,
		BattleBotAISocket: os.Getenv("FFC_BOT_TEST_SOCKET"), // batch 159: through the AI's own service
		BattleBotTeams:    []string{pool}, BattleBotDecisionMs: 8000,
		BattleBotSim: sim, BattleBotPack: pack, BattleBotSeerHosts: seerHosts, BattleBotPractice: practice})
	battlebot.ResetForTest()
	battlebot.ResetPoolForTest()
	t.Cleanup(func() {
		ffcmatch.SetConfigForTest(ffcmatch.Default)
		battlebot.ResetForTest()
		battlebot.ResetPoolForTest()
		waitSims(t)
	})
	if why := battlebot.Ready(); why != "" {
		t.Fatal(why)
	}

	// The DS side's own AI process.
	dsSim, err := battlebot.StartSim()
	if err != nil {
		t.Fatal(err)
	}
	defer dsSim.Close()
	do := func(req map[string]any) []Line {
		t.Helper()
		lines, err := dsSim.Do(req, 20*time.Second)
		if err != nil {
			t.Fatalf("DS AI: %v", err)
		}
		return lines
	}
	// FFC_BOT_TEST_LOGDIR (batch 91, decomp request): keep the battle log as the AI saw it, one "side hex" line per
	// msg, so any battle can be replayed exactly.
	var battleLog []string
	if dir := os.Getenv("FFC_BOT_TEST_LOGDIR"); dir != "" {
		t.Cleanup(func() {
			if t.Failed() || os.Getenv("FFC_BOT_TEST_KEEPALL") != "" {
				p := filepath.Join(dir, fmt.Sprintf("battle-%d.txt", time.Now().UnixNano()))
				_ = os.WriteFile(p, []byte(strings.Join(battleLog, "\n")+"\n"), 0o644)
				t.Logf("battle log: %s", p)
			}
		})
	}
	feed := func(side int, body []byte) {
		t.Helper()
		battleLog = append(battleLog, fmt.Sprintf("%d %s", side, hex.EncodeToString(body)))
		if l := do(map[string]any{"op": "msg", "from": side, "hex": hex.EncodeToString(body)}); l[0].Type() != "ok" {
			t.Fatalf("DS AI msg: %v", l)
		}
	}
	var dsSetup [][]byte
	for _, l := range do(map[string]any{"op": "team", "side": 0, "rows": []int{33, 140, 144}, "rank": 20, "formation": 0,
		"name": "TestDS", "seed": 12345}) {
		if l.Type() == "team" {
			for _, m := range l["messages"].([]any) {
				b, _ := hex.DecodeString(m.(map[string]any)["hex"].(string))
				if len(b) >= 4 && binary.LittleEndian.Uint32(b) == idTeam {
					continue // 1.2 also makes the lobby preview; the battle setup is the other four
				}
				dsSetup = append(dsSetup, b)
			}
		}
	}
	if len(dsSetup) != 4 {
		t.Fatalf("DS team: %d messages", len(dsSetup))
	}

	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	const host = 600000140
	begin, anyone := battlebot.Begin, os.Getenv("FFC_BOT_TEST_ANYONE") != "" // batch 207
	if anyone {
		begin = battlebot.BeginAnyone
	}
	m, err := begin(host, testBot)
	if err != nil {
		t.Fatal(err)
	}
	m.Negotiate(0xabcdef, net.IPv4(127, 0, 0, 1))
	if err := r.ExpectBot(0xabcdef, host, net.IPv4(127, 0, 0, 1), reg, testBot, m); err != nil {
		t.Fatal(err)
	}
	ds := &simDS{simConsole: dialConsole(t, r.LocalAddr(), host, 9), jp: reg == xplay.JP}
	ds.named = func(string) bool { return ladder > 0 }
	ds.wait = 20 * time.Second // the host runs two simulators and the live server: allow for a stall under load
	defer ds.conn.Close()
	ds.handshake()
	ds.dwcHandshake()

	deadline := time.Now().Add(8 * time.Minute)
	expect := func(ids ...uint32) []gameFrame {
		t.Helper()
		if time.Now().After(deadline) {
			t.Fatal("battle took too long")
		}
		return ds.expect(ids...)
	}

	// Two battles: batch 105, the rematch brings another team.
	var shown [][]int
	for battle := 1; battle <= 2; battle++ {
		// Lobby: the bot's team is its pool team, five legal records.
		if battle == 1 {
			ds.sendApp(dsf("ready"))
			expect(idReady)
		}
		asked := time.Now()
		ds.sendApp(mustHex(dsTeamHex))
		f := expect(idTeam)
		waited := time.Since(asked).Round(time.Millisecond)
		if _, ok := xplay.TranscodeMessage(f[0].body, xplay.US, xplay.US); !ok {
			t.Fatal("the bot's lobby team fails the relay's message check")
		}
		var lobbyRows []int
		for i := 0; i < 5; i++ {
			lobbyRows = append(lobbyRows, int(binary.LittleEndian.Uint16(f[0].body[0xd6+4*i:])))
		}
		t.Logf("battle %d: bot lobby rows %v, sent after %v", battle, lobbyRows, waited)
		shown = append(shown, lobbyRows)
		if os.Getenv("FFC_BOT_TEST_SIM") != "" { // batch 86: built on the sim's 0x100b4, so no recorded player's header data
			for i, c := range f[0].body[0x20:0xd4] {
				if c != 0 {
					t.Fatalf("lobby header byte %#x is %#x, want 0 (template data)", 0x20+i, c)
				}
			}
		}
		ds.sendApp(dsf("go"))
		expect(idGo)
		start := dsf("scene")
		for _, b := range dsSetup {
			start = append(start, frameBody(b)...)
			feed(0, b)
		}
		ds.sendApp(start)
		f = expect(idSetup, idVivosaur, idVivosaur, idVivosaur)
		for _, fr := range f {
			feed(1, fr.body)
		}
		var fields []int
		for i := 0; i < 3; i++ {
			fields = append(fields, setupRow(f[1+i].body))
		}
		t.Logf("battle %d: the bot fields %v", battle, fields)
		if anyone && !slices.Equal(fields, lobbyRows[:3]) { // no pick screen: the first three it showed
			t.Fatalf("showed %v, fields %v", lobbyRows, fields)
		}
		ds.sendApp(dsf("sideReady"))
		expect(idSideReady)

		// The battle. The DS side asks its own AI only on its own turn: asked during the bot's turn, the AI would end that
		// turn by itself (BOT.md: the game ends a side's turn when nothing is left), which the DS learns from the bot's
		// 0x100e4 instead.
		dsCmds, botCmds, botTurn, endTurns := 0, 0, false, 0
		var over *aiAnswer
		// ended asks whether the battle is over on the bot's turn. Not with "state": that plays on by itself when the side to
		// move can do nothing, so it can report an end that comes only after an end turn nobody sent yet.
		ended := func() *aiAnswer {
			for _, l := range do(map[string]any{"op": "choose", "side": 1, "level": "easy"}) {
				if l.Type() == "end" && (l.Str("reason") == "ko" || l.Str("reason") == "draw") {
					return &aiAnswer{end: l.Str("reason"), winner: l.Int("winner")}
				}
			}
			return nil
		}
		for step := 0; over == nil; step++ {
			if step > 1000 || time.Now().After(deadline) {
				// Batch 87: say why (seen once: 1000 steps with no knockout), with the battle's state from the DS side's AI.
				var st []string
				for _, l := range do(map[string]any{"op": "state"}) {
					st = append(st, fmt.Sprint(map[string]any(l)))
				}
				t.Fatalf("no end after %d steps (%d DS / %d bot commands); state: %v", step, dsCmds, botCmds, st)
			}
			if botTurn {
				ds.sendApp(dsf("turnReady"))
				expect(idTurnReady)
				if f := expect(idMenu); f[0].body[4] != 1 {
					t.Fatalf("bot menu %x", f[0].body)
				}
				kind, data := ds.next()
				fs := gameFrames(data)
				if kind != 1 || len(fs) == 0 {
					t.Fatalf("bot command: kind %d %x", kind, data)
				}
				switch fs[0].id {
				case idEnd:
					if endTurns >= 2*ffcmatch.GetConfig().BattleBotRoundLimit() {
						// Batch 90: the round-limit backstop (battle_bot_max_rounds), not a failure.
						t.Logf("the bot gave up at the round limit after %d end turns", endTurns)
						return
					}
					t.Fatalf("the bot gave up mid-battle after %d DS / %d bot commands", dsCmds, botCmds)
				case idAction, idAction2:
					if len(fs) != 1 {
						t.Fatalf("bot command %x", data)
					}
				case idEndTurn:
					if len(fs) != 2 || fs[1].id != idMenu {
						t.Fatalf("bot end turn %x", data)
					}
					endTurns++
					ds.sendApp(dsf("menuClose"))
					botTurn = false
				default:
					t.Fatalf("bot sent %#x as a command", fs[0].id)
				}
				feed(1, fs[0].body)
				botCmds++
				if botTurn {
					over = ended()
				}
				continue
			}
			lines := do(map[string]any{"op": "choose", "side": 0, "level": "easy"})
			a, err := parseChoose(lines, 0)
			if err != nil {
				t.Fatalf("DS AI choose: %v (%v)", err, lines)
			}
			switch {
			case len(a.wires) > 0:
				for _, w := range a.wires {
					ds.sendApp(dsf("turnReady"))
					expect(idTurnReady)
					ds.sendApp(dsf("menuOpen"))
					ds.sendApp(frameBody(w))
					feed(0, w)
					dsCmds++
					if binary.LittleEndian.Uint32(w) == idEndTurn {
						endTurns++
						if f := expect(idMenu); f[0].body[4] != 0 {
							t.Fatalf("after the DS's end turn: %x", f[0].body)
						}
						botTurn = true
						over = ended() // the damage at the end of a turn can knock out the last vivosaur
					}
				}
			case a.end == "turn":
				botTurn = true // the bot moves first
			default:
				over = a
			}
		}

		// Knockout / draw, as in the relay records (batch 96): one more 0x100b9, silence, then the player picks rematch (the
		// bot, set to two battles here, then quits and closes).
		t.Logf("battle over: %s, winner side %d, after %d DS and %d bot commands", over.end, over.winner, dsCmds, botCmds)
		ds.sendApp(dsf("turnReady"))
		expect(idTurnReady)
		ds.expectQuiet(2500 * time.Millisecond)
		ds.sendApp(dsf("rematch"))
		if f := expect(idPost); (f[0].body[8] == 1) != (battle == 1) {
			t.Fatalf("battle %d: bot post %x", battle, f[0].body)
		}
		if botCmds == 0 || dsCmds == 0 {
			t.Fatalf("a side never acted: DS %d bot %d", dsCmds, botCmds)
		}
		if battle == 1 {
			expect(idPost)
			ds.sendApp(dsf("rematch"))
			do(map[string]any{"op": "reset"})
			battleLog = nil
		}
	}
	if slices.Equal(shown[0], shown[1]) != (seerHosts != nil) { // the seer always brings the same one
		t.Fatalf("teams %v", shown)
	}
	for {
		fr, ok := ds.readFrame()
		if !ok {
			t.Fatal("no GT2 Close from the bot")
		}
		if fr.Type == gt2.TypeClose {
			break
		}
	}
	_, _ = ds.conn.Write(gt2.BuildUnreliableControl(0, gt2.TypeClosed, nil))
	waitFor(t, func() bool { return m.Ended() })
}

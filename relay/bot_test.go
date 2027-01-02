package relay

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/battlebot/fakesim"
	"wwfc/ffcmatch"
	"wwfc/relay/gt2"
	"wwfc/relay/xplay"
)

// Batch 83: a simulated host DS drives a full battle bot session through the live relay on loopback, using the
// message bytes of a real US friend battle (relay record of 2026-12-20; names replaced): DWC handshake, lobby, one
// battle the DS gives up, rematch, a second battle where the bot has the first command, then the bot quits.

// Host (side 0) frames, exact bytes from the record.
var dsFrames = map[string]string{
	"ready":     "01001000b30001000000000014000000",
	"go":        "01000c00b100010000000000",
	"scene":     "01000800e6000100",
	"sideReady": "01000c00b600010000000000",
	"turnReady": "01000c00b900010000000000",
	"menuOpen":  "01000c00e300010001000000",
	"menuClose": "01000c00e300010000000000",
	"move":      "01002000c9000100000000000000000001000000fbffffff0100000001000000",
	"attack":    "01001c00d70001000000000000000000020000000100010004000000",
	"endTurn":   "01000800e4000100",
	"giveUp":    "01001000e50001000100000001000000", // winner side 1 (the bot), gave up
	"rematch":   "01001000b20001000000000001090002",
	"aidUsage":  "bb49cc4d5a000000830c3412cb0071073796c3233796c32303000000148977cf", // unreliable 0x83
}

func dsf(names ...string) []byte {
	var out []byte
	for _, n := range names {
		b, err := hex.DecodeString(dsFrames[n])
		if err != nil {
			panic(n)
		}
		out = append(out, b...)
	}
	return out
}

// dsTeamHex is a host's (side 0) 0x100b4 from the same record, its player name replaced by "TestDS".
const dsTeamHex = "" +
	"0100dc02b4000100000000005400650073007400440053000000000000000000b9000500ffe0f505c808000000000000" +
	"0000000000000000640000009f86010000000000fa019929d11f00000000000000000000000000000000000000000000" +
	"00000000000000006e390400e8eb0c00b84b301100084c0478050000a4060000fa2d0000c4090000e803130102022288" +
	"4c0000004a0000000200000076b85e000000000064e60a02320000000000000000000000000000000000000000000000" +
	"0000000000000000000000000000000000000000000000000100320001005b0001009000010094000100830000000000" +
	"000000000000000000000000810c193244e60a027d7f000044e60a027d5f2f0244e60a027d09260244e60a027d01fe02" +
	"54e60a02640000008703000041006d006100720067006f00000000000000000000000000000000000000000000002202" +
	"0000000032e823430e620302860c193244e60a027d01000044e60a027d01000044e60a027d01000044e60a027d010000" +
	"54e60a026400000088030000420072006f006e0074006f00740068000000000000000000000000000000000000000000" +
	"000000005be8b30585020000860c193244e60a027d01000044e60a020000000044e60a020000000044e60a0200000000" +
	"54e60a02640000008803000041006e006f006d0061006c006f0000000000000000000000000000000000000000000010" +
	"0000000090e803090b020000860c193244e60a027d01000044e60a020000000044e60a020000000044e60a0200000000" +
	"54e60a02640000008803000047006100750064007200790000000000000000000000000000000000000000000000fe02" +
	"0000000094e843094c020000860c193244e60a027d01000044e60a027d01000044e60a027d01000044e60a027d010000" +
	"54e60a02640000008803000047006f006d0070000000000000000000000000000000000000000000000000000000ffff" +
	"0000000083e833089a020000"

// dsBundleHex is the host's 0x100ba + three 0x100d1 (side 0) from the same record, name replaced by "TestDS".
const dsBundleHex = "" +
	"01003800ba000100000000006b487a105465737444530000000000a00100008801000001000000a014000000b9000000" +
	"010101000000000001007c00d10001000401fe020000000003000000810c193244e60a027d7f000044e60a027d5f2f02" +
	"44e60a027d09260244e60a027d01fe0254e60a02640000008703000041006d006100720067006f000000000000000000" +
	"00000000000000000000000000006f700000000032e823430e620302000000000000000001007c00d10001006402fe02" +
	"0000000004000000860c193244e60a027d01000044e60a027d01000044e60a027d01000044e60a027d01000054e60a02" +
	"6400000088030000420072006f006e0074006f0074006800000000000000000000000000000000000000000000000000" +
	"5be8b30585020000000000000000000001007c00d10001006402fe020000000005000000860c193244e60a027d010000" +
	"44e60a020000000044e60a020000000044e60a020000000054e60a02640000008803000041006e006f006d0061006c00" +
	"6f000000000000000000000000000000000000000000616c0000000090e803090b0200000000000000000000"

// simDS is the host console: a GT2 connector plus the DWC/game layer, reading the bot's messages in order.
type simDS struct {
	named func(string) bool // batch 203: other names the bot may have
	shown [][]int           // the five vivosaurs of each 0x100b4 the bot sent
	*simConsole
	keepalives int
	jp         bool // batch 111: a Japanese console; the test itself reads and writes US layout
}

// sendApp sends game data in this console's own layout.
func (d *simDS) sendApp(b []byte) {
	d.t.Helper()
	if d.jp {
		var bad bool
		if b, bad = transcodeAppPayload(b, true, xplay.US, xplay.JP); bad {
			d.t.Fatal("test message does not convert to JP")
		}
	}
	d.simConsole.sendApp(b)
}

// usLayout checks a message from the bot is in this console's layout and returns it in US layout.
func (d *simDS) usLayout(b []byte) []byte {
	d.t.Helper()
	if !d.jp {
		return b
	}
	for _, f := range gameFrames(b) {
		if n, ok := xplay.MessageSize(f.id, xplay.JP); ok && len(f.body) != n {
			d.t.Fatalf("message %#x to a Japanese console has %d bytes, want %d", f.id, len(f.body), n)
		}
	}
	us, bad := transcodeAppPayload(b, true, xplay.JP, xplay.US)
	if bad {
		d.t.Fatalf("message from the bot is not JP layout: %x", b)
	}
	return us
}

// next returns the bot's next DWC message (kind, data), skipping and counting game keepalives.
func (d *simDS) next() (uint16, []byte) {
	for {
		kind, data := d.recvApp()
		if kind == 1 && bytes.Equal(data, keepaliveMsg) {
			d.keepalives++
			continue
		}
		if kind == 1 {
			data = d.usLayout(data)
		}
		return kind, data
	}
}

// expect reads the bot's next game message and checks its frames' ids, returning the frames.
func (d *simDS) expect(ids ...uint32) []gameFrame {
	d.t.Helper()
	kind, data := d.next()
	if kind != 1 {
		d.t.Fatalf("got DWC kind %d, want game data %x", kind, ids)
	}
	fs := gameFrames(data)
	if len(fs) != len(ids) {
		d.t.Fatalf("got %d frames %x, want ids %x", len(fs), data, ids)
	}
	for i, f := range fs {
		if f.id != ids[i] {
			d.t.Fatalf("frame %d: got id %#x, want %#x (message %x)", i, f.id, ids[i], data)
		}
	}
	return fs
}

func u32at(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }

// expectQuiet checks the bot sends nothing but keepalives for a while.
func (d *simDS) expectQuiet(dur time.Duration) {
	d.t.Helper()
	end := time.Now().Add(dur)
	for {
		f, ok := d.readFrameBy(end)
		if !ok {
			return
		}
		if f.Type != gt2.TypeAppReliable {
			continue
		}
		if len(f.Payload) == 8 && f.Payload[6] == 'D' && f.Payload[7] == 'T' && u32at(f.Payload, 0) == 4 {
			if p, ok := d.readFrame(); ok && bytes.Equal(p.Payload, keepaliveMsg) {
				d.keepalives++
				continue
			}
		}
		d.t.Fatalf("bot sent %x while it should be waiting", f.Payload)
	}
}

// readFrameBy is readFrame with a deadline.
func (d *simDS) readFrameBy(deadline time.Time) (gt2.Frame, bool) {
	buf := make([]byte, 2048)
	for {
		_ = d.conn.SetReadDeadline(deadline)
		n, err := d.conn.Read(buf)
		if err != nil {
			return gt2.Frame{}, false
		}
		f, ok := gt2.ParseControl(buf[:n], 0)
		if !ok || !f.Reliable {
			continue
		}
		if f.Seq != d.recvExpected {
			d.sendAck(d.recvExpected)
			continue
		}
		d.recvExpected++
		d.sendAck(d.recvExpected)
		f.Payload = append([]byte(nil), f.Payload...)
		return f, true
	}
}

func setBotTimingForTest(t *testing.T) {
	t.Helper()
	saved := []time.Duration{botKeepaliveEvery, botMenuDelay, botActDelay, botCloseDelay, botCloseWait}
	botKeepaliveEvery, botMenuDelay, botActDelay = 150*time.Millisecond, 30*time.Millisecond, 80*time.Millisecond
	botCloseDelay, botCloseWait = 50*time.Millisecond, time.Second
	t.Cleanup(func() {
		botKeepaliveEvery, botMenuDelay, botActDelay, botCloseDelay, botCloseWait = saved[0], saved[1], saved[2], saved[3], saved[4]
	})
}

const testBot = uint32(999000001)

// TestMain lets the test binary run as the fake serve process (battlebot/fakesim).
func TestMain(m *testing.M) {
	fakesim.Main()
	os.Exit(m.Run())
}

// testPool is a small team pool in the bot_teams.json format (two lists).
const testPool = `{"boss":[{"rank_in_list":1,"rows":[93,128,137],"kaseki":[904,904,904]}],
 "daily":[{"rank_in_list":1,"rows":[98,128,137],"kaseki":[904,904,904]},{"rank_in_list":2,"rows":[33,140,144]}]}`

// botConfigForTest switches the bot on with a temporary team pool and the fake serve process (fakeEnv: its FAKE_*
// settings).
func botConfigForTest(t *testing.T, battles int, fakeEnv ...string) {
	t.Helper()
	pool := filepath.Join(t.TempDir(), "teams.json")
	if err := os.WriteFile(pool, []byte(testPool), 0o644); err != nil {
		t.Fatal(err)
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{testBot}, BattleBotBattles: battles,
		BattleBotTeams: []string{pool}, BattleBotDecisionMs: 2000, BattleBotMemMB: -1}) // a Go fake cannot run under RLIMIT_AS
	battlebot.ResetForTest()
	battlebot.ResetPoolForTest()
	restoreCmd := battlebot.SetSimCommandForTest(func(ffcmatch.Config) (string, []string, []string) {
		return fakesim.Command("TestFakeServeNoop", fakeEnv...)
	})
	t.Cleanup(func() {
		restoreCmd()
		ffcmatch.SetConfigForTest(ffcmatch.Default)
		battlebot.ResetForTest()
		battlebot.ResetPoolForTest()
		waitSims(t)
	})
}

// waitSims waits until every AI process of the test has gone.
func waitSims(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for battlebot.SimsRunning() != 0 {
		if time.Now().After(deadline) {
			t.Errorf("%d AI processes still running", battlebot.SimsRunning())
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFakeServeNoop is the test the fake serve process runs as (fakesim.Main has already taken over then).
func TestFakeServeNoop(t *testing.T) {}

// startBotMatch brings up a relay with one registered bot match for host and connects the simulated host DS.
func startBotMatch(t *testing.T, host uint32) (*Relay, *battlebot.Match, *simDS) {
	t.Helper()
	return startBotMatchIn(t, host, xplay.US)
}

func startBotMatchIn(t *testing.T, host uint32, reg xplay.Region) (*Relay, *battlebot.Match, *simDS) {
	t.Helper()
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	m, err := battlebot.Begin(host, testBot)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Negotiate(0xc0ffee, net.IPv4(127, 0, 0, 1)) {
		t.Fatal("negotiate")
	}
	if err := r.ExpectBot(0xc0ffee, host, net.IPv4(127, 0, 0, 1), reg, testBot, m); err != nil {
		t.Fatal(err)
	}
	ds := &simDS{simConsole: dialConsole(t, r.LocalAddr(), host, 7), jp: reg == xplay.JP}
	ds.handshake()
	return r, m, ds
}

// dwcHandshake: host kind 2 -> bot kind 3 (a small half round trip) -> host kind 4.
func (d *simDS) dwcHandshake() {
	d.t.Helper()
	d.sendAppKind(2, []byte{1, 0, 0, 0})
	kind, data := d.next()
	if kind != 3 || len(data) != 4 || u32at(data, 0) > 100 {
		d.t.Fatalf("kind 3: got kind %d %x", kind, data)
	}
	d.sendAppKind(4, []byte{0, 0, 0, 0, 0x14, 0x89, 0x77, 0xcf})
}

// lobby runs one team exchange and the battle start, checking the bot's answers.
func (d *simDS) lobby(first bool) {
	d.t.Helper()
	d.lobbySetup(first)
	d.sendApp(dsf("sideReady"))
	d.expect(idSideReady)
}

// lobbySetup is lobby up to both battle setups. The bot's AI is asked for its first command from then on.
func (d *simDS) lobbySetup(first bool) {
	d.t.Helper()
	if first {
		d.sendApp(dsf("ready"))
		f := d.expect(idReady)
		if u32at(f[0].body, 4) != 1 || f[0].body[8] != 0x14 {
			d.t.Fatalf("bot 0x100b3 %x: want side 1 rank 20", f[0].body)
		}
	}
	d.sendApp(mustHex(dsTeamHex))
	f := d.expect(idTeam)
	if u32at(f[0].body, 4) != 1 || len(f[0].body) != 0x2d8 {
		d.t.Fatalf("bot team: side %d len %#x", u32at(f[0].body, 4), len(f[0].body))
	}
	if name := string(bytes.ReplaceAll(f[0].body[8:0x1a], []byte{0}, nil)); name != battlebot.BotNameFor(d.jp) && (d.named == nil || !d.named(name)) {
		d.t.Fatalf("bot team name %q", name)
	}
	if _, ok := xplay.TranscodeMessage(f[0].body, xplay.US, xplay.US); !ok {
		d.t.Fatal("bot team fails the relay's own message check")
	}
	for i := 0; i < 5; i++ {
		if binary.LittleEndian.Uint16(f[0].body[0xd4+4*i:]) != 1 || binary.LittleEndian.Uint16(f[0].body[0xd6+4*i:]) == 0 {
			d.t.Fatalf("bot team vivosaur list %x", f[0].body[0xd4:0xe8])
		}
	}
	var five []int
	for i := 0; i < 5; i++ {
		five = append(five, int(binary.LittleEndian.Uint16(f[0].body[0xd6+4*i:])))
	}
	d.shown = append(d.shown, five)
	d.sendApp(dsf("go"))
	d.expect(idGo)
	d.sendApp(append(dsf("scene"), mustHex(dsBundleHex)...))
	f = d.expect(idSetup, idVivosaur, idVivosaur, idVivosaur)
	if u32at(f[0].body, 4) != 1 || u32at(f[0].body, 8) == 0 || d.named == nil && !strings.HasPrefix(string(f[0].body[0x0c:0x17]), battlebot.BotNameFor(d.jp)) {
		d.t.Fatalf("bot setup %x", f[0].body[:0x20])
	}
	for i, v := range f[1:] {
		if u32at(v.body, 8) != 1 {
			d.t.Fatalf("bot vivosaur %d: side %d", i, u32at(v.body, 8))
		}
	}
}

// botCommand: the host's 0x100b9 opens a bot command: the bot answers 0x100b9, opens its menu, then sends what its AI
// chose (ids). After an end turn the host closes its menu.
func (d *simDS) botCommand(ids ...uint32) []gameFrame {
	d.t.Helper()
	d.sendApp(dsf("turnReady"))
	d.expect(idTurnReady)
	f := d.expect(idMenu)
	if f[0].body[4] != 1 {
		d.t.Fatalf("bot menu flag %x", f[0].body)
	}
	f = d.expect(ids...)
	if ids[0] == idEndTurn {
		if f[1].body[4] != 0 {
			d.t.Fatalf("bot menu flag after its end turn %x", f[1].body)
		}
		d.sendApp(dsf("menuClose"))
	}
	return f
}

// botTurn: the fake AI's turn: move, attack, end turn (three commands).
func (d *simDS) botTurn() {
	d.t.Helper()
	d.botCommand(idAction2)
	d.botCommand(idAction)
	d.botCommand(idEndTurn, idMenu)
}

// expectEventually reads the bot's messages until one holds a frame with id (other game messages are skipped).
func (d *simDS) expectEventually(id uint32) gameFrame {
	d.t.Helper()
	for i := 0; i < 50; i++ {
		kind, data := d.next()
		if kind != 1 {
			continue
		}
		for _, f := range gameFrames(data) {
			if f.id == id {
				return f
			}
		}
	}
	d.t.Fatalf("no %#x from the bot", id)
	return gameFrame{}
}

// hostCommand: one command of the host's own turn (menu, action).
func (d *simDS) hostCommand(action string) {
	d.t.Helper()
	d.sendApp(dsf("turnReady"))
	d.expect(idTurnReady)
	d.sendApp(dsf("menuOpen"))
	d.sendApp(dsf(action))
}

func TestBattleBotFullSession(t *testing.T) { testBotFullSession(t, xplay.US) }

// Batch 111 (owner: "make the battle bot accessible to Japanese players"): the same two battles with a Japanese console.
func TestBattleBotFullSessionJapan(t *testing.T) { testBotFullSession(t, xplay.JP) }

func testBotFullSession(t *testing.T, reg xplay.Region) {
	setBotTimingForTest(t)
	botConfigForTest(t, 2) // fake AI: the host moves first in battle 1, the bot in battle 2
	if reg == xplay.JP {   // batch 155: every battle has the attack rules; none has them without the setting
		c := ffcmatch.GetConfig()
		c.BattleBotAttackRules = 100
		ffcmatch.SetConfigForTest(c)
	}
	dir := t.TempDir()
	savedDir := RecordDir
	RecordDir = dir
	defer func() { RecordDir = savedDir }()

	r, m, ds := startBotMatchIn(t, 600000100, reg)
	defer ds.conn.Close()
	if m.State() != battlebot.Playing {
		t.Fatalf("match state %v after the host connected", m.State())
	}
	ds.dwcHandshake()
	ds.lobby(true)

	// Battle 1. The host has the first command (the AI says so): it opens its menu, so the bot just answers 0x100b9.
	ds.hostCommand("move")
	ds.hostCommand("attack")
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	ds.sendApp(dsf("menuOpen"))
	ds.sendApp(dsf("endTurn")) // host ends its turn: the bot answers 0x100e3(00), then it is the bot's command
	if f := ds.expect(idMenu); f[0].body[4] != 0 {
		t.Fatalf("after the host's end turn: %x", f[0].body)
	}
	ds.botTurn()
	ds.sendUnreliableRaw(dsf("aidUsage")) // the host's periodic 0x83 needs no answer
	ds.hostCommand("attack")
	ds.sendApp(dsf("giveUp")) // the host gives up: only the side that gives up sends 0x100e5
	ds.expectQuiet(300 * time.Millisecond)
	ds.sendApp(dsf("rematch"))
	f := ds.expect(idPost)
	if u32at(f[0].body, 4) != 1 || f[0].body[8] != 1 {
		t.Fatalf("bot 0x100b2 %x: want side 1 rematch", f[0].body)
	}
	ds.expect(idPost) // both chose rematch: the second 0x100b2
	ds.sendApp(dsf("rematch"))

	// Battle 2. The AI has the first command: move, attack (two commands), end turn.
	ds.lobby(false)
	ds.botTurn()
	ds.hostCommand("attack")
	ds.sendApp(dsf("giveUp"))
	ds.sendApp(dsf("rematch"))
	f = ds.expect(idPost) // battle_bot_battles = 2: the bot quits
	if f[0].body[8] != 0 {
		t.Fatalf("bot 0x100b2 %x: want quit", f[0].body)
	}
	// Then it closes the connection.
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
	if ds.keepalives == 0 {
		t.Fatal("the bot sent no keepalives")
	}
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
	r.Close()

	// The record marks the bot and holds both sides' messages.
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl.gz"))
	if len(files) != 1 {
		t.Fatalf("records: %v", files)
	}
	fh, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	zr, err := gzip.NewReader(fh)
	if err != nil {
		t.Fatal(err)
	}
	var head struct {
		Summary Summary `json:"summary"`
	}
	if err := json.NewDecoder(zr).Decode(&head); err != nil {
		t.Fatal(err)
	}
	s := head.Summary
	if s.BattleBot != testBot || s.Ranked == nil || *s.Ranked || s.Legs[1].Role != "bot" || s.Legs[1].MessagesIn == 0 {
		t.Fatalf("record summary: bot %d ranked %v role %q bot msgs %d", s.BattleBot, s.Ranked, s.Legs[1].Role, s.Legs[1].MessagesIn)
	}
	// Batch 105: the rematch had another team, on the console and in the record.
	if len(ds.shown) != 2 || slices.Equal(ds.shown[0], ds.shown[1]) || len(s.BotTeams) != 2 || s.BotTeams[0] != s.BotTeam || s.BotTeams[1] == s.BotTeam {
		t.Fatalf("teams shown %v, in the record %v", ds.shown, s.BotTeams)
	}
	if s.BotAI == nil || s.BotAI.Decisions < 4 || s.BotAI.MaxMs < s.BotAI.MedianMs || s.BotAI.Restarted != "" || s.BotEnd != "quit after 2 battles" {
		t.Fatalf("AI in the record %+v, end %q", s.BotAI, s.BotEnd)
	}
	if on := reg == xplay.JP; !slices.Equal(s.BotAttack, []bool{on, on}) {
		t.Fatalf("attack rules in the record %v, want %v twice", s.BotAttack, on)
	}
	if s.BotLevel != "hard" || s.BotMode != "friend" || !strings.HasPrefix(s.BotTeam, "teams/") {
		t.Fatalf("record summary: level %q mode %q team %q", s.BotLevel, s.BotMode, s.BotTeam)
	}
}

// The host quits after the battle (it sends nothing, it closes): the bot's seat is freed.
func TestBattleBotHostQuits(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 3)
	r, m, ds := startBotMatch(t, 600000101)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	ds.sendApp(dsf("menuOpen"))
	ds.sendApp(dsf("giveUp"))
	ds.sendReliable(gt2.TypeClose, nil)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
}

// Something the bot does not expect mid-battle: it gives up (0x100e5, host wins), quits after the host's 0x100b2.
func TestBattleBotUnexpectedGivesUp(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 3)
	c := ffcmatch.GetConfig()
	c.RelayValueRulesOff = true // with the rules on, the relay itself ends this match (TestValueRuleEndsMatch)
	ffcmatch.SetConfigForTest(c)
	r, m, ds := startBotMatch(t, 600000102)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	ds.sendApp(frameBody([]byte{0x99, 0x01, 0x01, 0x00, 0, 0, 0, 0})) // id 0x10199: not a battle message
	f := ds.expect(idEnd)
	if u32at(f[0].body, 4) != 0 || f[0].body[8] != 1 {
		t.Fatalf("bot give-up %x: want host wins, gave up", f[0].body)
	}
	ds.sendApp(dsf("rematch"))
	if f = ds.expect(idPost); f[0].body[8] != 0 {
		t.Fatalf("after giving up the bot must quit: %x", f[0].body)
	}
	waitFor(t, func() bool {
		return m.Ended()
	})
}

// A registered bot match whose host never connects frees its seat after botConnectWait.
func TestBattleBotHostNeverConnects(t *testing.T) {
	botConfigForTest(t, 3)
	saved := botConnectWait
	botConnectWait = 100 * time.Millisecond
	defer func() { botConnectWait = saved }()
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m, err := battlebot.Begin(600000103, testBot)
	if err != nil {
		t.Fatal(err)
	}
	m.Negotiate(0xbeef, net.IPv4(127, 0, 0, 1))
	if err := r.ExpectBot(0xbeef, 600000103, net.IPv4(127, 0, 0, 1), xplay.US, testBot, m); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
	r.mu.Lock()
	left := len(r.active) + len(r.pairs)
	r.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d entries left in the relay", left)
	}
}

// A console from another address cannot take the bot's host slot, even naming the host's profile.
func TestBattleBotHostPinned(t *testing.T) {
	botConfigForTest(t, 3)
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m, _ := battlebot.Begin(600000104, testBot)
	m.Negotiate(0xfeed, net.IPv4(127, 0, 0, 1))
	if err := r.ExpectBot(0xfeed, 600000104, net.IPv4(10, 9, 8, 7), xplay.US, testBot, m); err != nil { // host is elsewhere
		t.Fatal(err)
	}
	ds := &simDS{simConsole: dialConsole(t, r.LocalAddr(), 600000104, 8)}
	defer ds.conn.Close()
	// Batch 95: it is not even answered.
	_, _ = ds.conn.Write(gt2.BuildReliable(0, gt2.TypeClientChallenge, 0, 0, make([]byte, gt2.ChallengeLen)))
	_ = ds.conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := ds.conn.Read(make([]byte, 64)); err == nil {
		t.Fatalf("answered with %d bytes", n)
	}
	if m.State() == battlebot.Playing {
		t.Fatal("a console at another address took the bot match")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// sendUnreliableRaw sends raw unreliable app data (no GT2 header), as the DS sends its 0x83.
func (c *simConsole) sendUnreliableRaw(b []byte) { _, _ = c.conn.Write(b) }

// The AI process fails mid-battle (dies, hangs past battle_bot_decision_ms, answers garbage or a message it may not
// send): the bot gives up cleanly (0x100e5, the host wins), quits after the host's 0x100b2, and the process is gone.
func TestBattleBotAIFailureGivesUp(t *testing.T) {
	for i, mode := range []string{"die_on_choose", "hang_on_choose", "garbage_on_choose", "bad_wire", "die_on_choose late",
		"hang_on_choose late", "garbage_on_choose late", "bad_wire late"} {
		t.Run(mode, func(t *testing.T) {
			// late (batch 98): the console's messages were on their way when the bot gave up.
			mode, late := strings.CutSuffix(mode, " late")
			setBotTimingForTest(t)
			botConfigForTest(t, 3, "FAKE_MODE="+mode, "FAKE_FIRST=1")
			c := ffcmatch.GetConfig()
			c.BattleBotDecisionMs = 400
			ffcmatch.SetConfigForTest(c)
			r, m, ds := startBotMatch(t, 600000110+uint32(i))
			defer r.Close()
			defer ds.conn.Close()
			ds.dwcHandshake()
			ds.lobbySetup(true) // the AI may fail before the bot answers 0x100b6
			if late {
				time.Sleep(700 * time.Millisecond)
			}
			ds.sendApp(dsf("sideReady"))
			ds.sendApp(dsf("turnReady"))
			f := ds.expectEventually(idEnd)
			if u32at(f.body, 4) != 0 || f.body[8] != 1 {
				t.Fatalf("bot give-up %x: want host wins, gave up", f.body)
			}
			ds.sendApp(dsf("rematch"))
			if f = ds.expectEventually(idPost); f.body[8] != 0 {
				t.Fatalf("after giving up the bot must quit: %x", f.body)
			}
			waitFor(t, func() bool { return m.Ended() && battlebot.SimsRunning() == 0 })
		})
	}
}

// The AI process will not even start: the bot never sends a lobby team; it closes the session instead of hanging.
func TestBattleBotAIStartFailureCloses(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 3, "FAKE_MODE=die_on_start")
	r, m, ds := startBotMatch(t, 600000120)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.sendApp(dsf("ready"))
	ds.expect(idReady)
	ds.sendApp(mustHex(dsTeamHex))
	for {
		fr, ok := ds.readFrame()
		if !ok {
			t.Fatal("no GT2 Close from the bot")
		}
		if fr.Type == gt2.TypeClose {
			break
		}
		if fr.Type == gt2.TypeAppReliable && len(fr.Payload) > 8 && bytes.Contains(fr.Payload, []byte{0xb4, 0, 1, 0}) {
			t.Fatal("the bot sent a lobby team without an AI")
		}
	}
	_, _ = ds.conn.Write(gt2.BuildUnreliableControl(0, gt2.TypeClosed, nil))
	waitFor(t, func() bool { return m.Ended() && battlebot.SimsRunning() == 0 })
}

// Knockouts as the relay records have them: after the last attack both consoles send one more 0x100b9, then nothing until
// a player picks rematch (0x100b2) or leaves. Nobody announces one with 0x100e5 (batch 96).
func TestBattleBotKnockouts(t *testing.T) {
	rematch := func(t *testing.T, ds *simDS) {
		t.Helper()
		ds.sendApp(dsf("rematch"))
		if f := ds.expect(idPost); f[0].body[8] != 1 {
			t.Fatalf("bot 0x100b2 %x: want rematch", f[0].body)
		}
		ds.expect(idPost)
		ds.sendApp(dsf("rematch"))
		ds.lobby(false) // and the next battle starts
	}
	t.Run("by the host", func(t *testing.T) {
		setBotTimingForTest(t)
		botConfigForTest(t, 3)
		r, _, ds := startBotMatch(t, 600000121)
		defer r.Close()
		defer ds.conn.Close()
		ds.dwcHandshake()
		ds.lobby(true)
		ds.hostCommand("attack")
		ds.sendApp(dsf("turnReady"))
		ds.expect(idTurnReady)
		ds.expectQuiet(300 * time.Millisecond)
		rematch(t, ds)
	})
	t.Run("by the bot", func(t *testing.T) {
		setBotTimingForTest(t)
		botConfigForTest(t, 3, "FAKE_FIRST=1", "FAKE_KO_ATTACK=1")
		r, _, ds := startBotMatch(t, 600000122)
		defer r.Close()
		defer ds.conn.Close()
		ds.dwcHandshake()
		ds.lobby(true)
		ds.botCommand(idAction2)
		ds.botCommand(idAction)
		ds.sendApp(dsf("turnReady"))
		ds.expect(idTurnReady)
		ds.expectQuiet(600 * time.Millisecond) // no menu, end turn or give-up on the result screen
		rematch(t, ds)
	})
	t.Run("the console waits on", func(t *testing.T) { // it asked for a command and does not agree the battle is over
		setBotTimingForTest(t)
		saved := botOverNudge
		botOverNudge = 200 * time.Millisecond
		defer func() { botOverNudge = saved }()
		botConfigForTest(t, 3, "FAKE_FIRST=1", "FAKE_KO_ATTACK=1")
		r, _, ds := startBotMatch(t, 600000123)
		defer r.Close()
		defer ds.conn.Close()
		ds.dwcHandshake()
		ds.lobby(true)
		ds.botCommand(idAction2)
		ds.botCommand(idAction)
		ds.sendApp(dsf("turnReady"))
		ds.expect(idTurnReady)
		ds.expect(idEndTurn, idMenu)
		rematch(t, ds)
	})
	t.Run("nobody goes on", func(t *testing.T) {
		setBotTimingForTest(t)
		saved := botOverWait
		botOverWait = 300 * time.Millisecond
		defer func() { botOverWait = saved }()
		botConfigForTest(t, 3, "FAKE_FIRST=1", "FAKE_KO_ATTACK=1")
		r, m, ds := startBotMatch(t, 600000124)
		defer r.Close()
		defer ds.conn.Close()
		ds.dwcHandshake()
		ds.lobby(true)
		ds.botCommand(idAction2)
		ds.botCommand(idAction)
		waitFor(t, m.Ended)
	})
}

// Some consoles repeat 0x100b3 all through a battle: the bot plays on. And a long animation is not a stall while the
// time allowed for it runs.
func TestBattleBotReadyDuringBattle(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 3, "FAKE_FIRST=1")
	r, _, ds := startBotMatch(t, 600000125)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	for i := 0; i < 3; i++ {
		ds.sendApp(dsf("ready"))
	}
	ds.botCommand(idAction2)
	ds.sendApp(dsf("ready"))
	ds.expectQuiet(200 * time.Millisecond)
	ds.botCommand(idAction)
	ds.botCommand(idEndTurn, idMenu)
	ds.hostCommand("attack")
}

// Batch 87 (builder review of 86): with an AI that answers like ffc_replay 1.2 (five team messages), the bot's lobby
// team is built on the AI's own 0x100b4 body, never on the recorded-console template.
func TestBattleBotLobbyFromSimV12(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 1, "FAKE_V12=1")
	r, m, ds := startBotMatch(t, 600000102)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.sendApp(dsf("ready"))
	ds.expect(idReady)
	ds.sendApp(mustHex(dsTeamHex))
	f := ds.expect(idTeam)
	body := f[0].body
	if len(body) != 0x2d8 || body[0xf0] != 0xab {
		t.Fatalf("lobby team not built on the AI's 0x100b4 (len %#x)", len(body))
	}
	for i, c := range body[0x20:0xd4] {
		if c != 0 {
			t.Fatalf("lobby header byte %#x is %#x: template data", 0x20+i, c)
		}
	}
	for i := 0; i < 5; i++ {
		if binary.LittleEndian.Uint16(body[0xd4+4*i:]) != 1 || binary.LittleEndian.Uint16(body[0xd6+4*i:]) == 0 {
			t.Fatalf("lobby vivosaur list %x", body[0xd4:0xe8])
		}
	}
	// The battle setup is still the four messages.
	ds.sendApp(dsf("go"))
	ds.expect(idGo)
	ds.sendApp(append(dsf("scene"), mustHex(dsBundleHex)...))
	ds.expect(idSetup, idVivosaur, idVivosaur, idVivosaur)
	ds.sendReliable(gt2.TypeClose, nil)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
}

// writeTrioModelForTest writes a .npz trio model (predict_trio layout: NV, idx, val) with vivosaur weights only.
func writeTrioModelForTest(t *testing.T, weights map[int]float32) string {
	t.Helper()
	npy := func(descr, shape string, data []byte) []byte {
		h := fmt.Sprintf("{'descr': '%s', 'fortran_order': False, 'shape': %s, }", descr, shape)
		for (10+len(h)+1)%64 != 0 {
			h += " "
		}
		h += "\n"
		b := append([]byte("\x93NUMPY\x01\x00"), byte(len(h)), byte(len(h)>>8))
		return append(append(b, h...), data...)
	}
	var idx, val []byte
	for k, w := range weights {
		idx = binary.LittleEndian.AppendUint32(idx, uint32(k))
		val = binary.LittleEndian.AppendUint32(val, math.Float32bits(w))
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, b := range map[string][]byte{
		"NV.npy":  npy("<i8", "()", binary.LittleEndian.AppendUint64(nil, 220)),
		"idx.npy": npy("<i4", fmt.Sprintf("(%d,)", len(weights)), idx),
		"val.npy": npy("<f4", fmt.Sprintf("(%d,)", len(weights)), val),
	} {
		w, _ := zw.Create(name)
		w.Write(b)
	}
	zw.Close()
	p := filepath.Join(t.TempDir(), "trio_model.npz")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Batch 87: in a friend battle the bot counter-picks its three of five from the host's lobby preview before it sends
// its setup. With a model in which two bench vivosaurs dominate, the fielded three change to include them.
func TestBattleBotCounterPicks(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 1)
	pool := filepath.Join(t.TempDir(), "teams.json")
	if err := os.WriteFile(pool, []byte(`{"teams":[{"rows":[93,128,137],"kaseki":[904,904,904],"roster_rows":[93,128,137,33,140],"roster_kaseki":[904,904,904,904,904],"best_threes":[{"rows":[33,128,93]},{"rows":[140,33,128]}]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	model := writeTrioModelForTest(t, map[int]float32{33: 5, 140: 5, 128: 1, 93: -5})
	c := ffcmatch.GetConfig()
	c.BattleBotTeams, c.BattleBotCounterPick, c.BattleBotRememberDays = []string{pool}, model, 30
	ffcmatch.SetConfigForTest(c)
	battlebot.MemoryFile = filepath.Join(t.TempDir(), "fives.json")
	defer func() { battlebot.MemoryFile = ""; battlebot.ResetMemoryForTest() }()
	battlebot.ResetPoolForTest()
	r, m, ds := startBotMatch(t, 600000103)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	r.mu.Lock()
	var b *botSession
	for _, p := range r.pairs {
		if p.bot != nil {
			b = p.bot
		}
	}
	r.mu.Unlock()
	if b == nil {
		t.Fatal("no bot session")
	}
	trio, note := b.ai.lastPick()
	if trio != [3]int{140, 33, 128} { // batch 114: the best starter first, as the pool says
		t.Fatalf("picked %v (%s), want [140 33 128]", trio, note)
	}
	waitFor(t, func() bool { // batch 155: the five is kept for the next battle with this player
		data, _ := os.ReadFile(battlebot.MemoryFile)
		return bytes.Contains(data, []byte(`"600000103":{"five":[`))
	})
	ds.sendReliable(gt2.TypeClose, nil)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
}

// Batch 87: the bot gives up once a battle has run battle_bot_max_rounds full rounds (here 1: the host's turn, then
// the bot's), sending 0x100e5 instead of opening another command.
func TestBattleBotRoundLimit(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 1)
	c := ffcmatch.GetConfig()
	c.BattleBotMaxRounds = 1
	ffcmatch.SetConfigForTest(c)
	r, m, ds := startBotMatch(t, 600000104)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	ds.hostCommand("move")
	ds.hostCommand("attack")
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	ds.sendApp(dsf("menuOpen"))
	ds.sendApp(dsf("endTurn"))
	ds.expect(idMenu)
	ds.botTurn() // the bot's end turn completes round 1
	f := ds.expectEventually(idEnd)
	if u32at(f.body, 4) != 0 { // the winner: the host
		t.Fatalf("bot give-up %x", f.body)
	}
	ds.sendReliable(gt2.TypeClose, nil)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
}

// Batch 91: when the AI reports the bot as stalled, the bot gives up (the host wins) instead of playing on.
func TestBattleBotStalledGivesUp(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 1, "FAKE_MODE=stalled")
	r, m, ds := startBotMatch(t, 600000105)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.lobby(true)
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	ds.sendApp(dsf("menuOpen"))
	ds.sendApp(dsf("endTurn"))
	if f := ds.expectEventually(idEnd); u32at(f.body, 4) != 0 {
		t.Fatalf("bot give-up %x: want the host as the winner", f.body)
	}
	ds.sendReliable(gt2.TypeClose, nil)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
}

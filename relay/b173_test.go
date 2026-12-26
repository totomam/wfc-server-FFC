package relay

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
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

// PlayHandlerForTest is the page and its API (set by b173_api_test.go).
var PlayHandlerForTest http.Handler

const (
	browserPid = uint32(999000002)
	browserKey = "0123456789abcdef-test"
)

const browserPool = `{"teams":[{"rows":[93,128,137],"kaseki":[904,904,904],"roster_rows":[93,128,137,33,140],"roster_kaseki":[904,904,904,904,904],"credit_name":"Somebody"},
 {"rows":[98,144,137],"kaseki":[904,904,904],"roster_rows":[98,144,137,33,140],"roster_kaseki":[904,904,904,904,904]}]}`

// webPlayer is the page: it talks to the API only.
type webPlayer struct {
	t     *testing.T
	token string
	addr  string
	view  battlebot.PageView
	have  int
	left  int
}

func (p *webPlayer) call(q map[string]any) (int, map[string]json.RawMessage) {
	p.t.Helper()
	if _, ok := q["key"]; !ok {
		q["key"] = browserKey
	}
	if _, ok := q["token"]; !ok {
		q["token"] = p.token
	}
	b, _ := json.Marshal(q)
	r := httptest.NewRequest("POST", "/api/ffc/play", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = p.addr
	w := httptest.NewRecorder()
	PlayHandlerForTest.ServeHTTP(w, r)
	var out map[string]json.RawMessage
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if v := out["view"]; v != nil {
		p.view = battlebot.PageView{}
		if err := json.Unmarshal(v, &p.view); err != nil {
			p.t.Fatal(err)
		}
		_ = json.Unmarshal(out["v"], &p.have)
	}
	if v := out["left"]; v != nil {
		_ = json.Unmarshal(v, &p.left)
	}
	return w.Code, out
}

func (p *webPlayer) poll() {
	p.t.Helper()
	webAddr++ // the tests ask far more often than a page: every time as somebody else
	p.addr = fmt.Sprintf("192.0.%d.%d:5000", webAddr>>8, webAddr&255)
	if code, out := p.call(map[string]any{"op": "poll", "have": p.have}); code != 200 {
		p.t.Fatalf("poll: %d %v", code, out)
	}
}

func (p *webPlayer) until(what string, ok func(v battlebot.PageView) bool) {
	p.t.Helper()
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		p.poll()
		if ok(p.view) {
			return
		}
		if time.Now().After(end) {
			p.t.Fatalf("the page never showed %s: %+v", what, p.view)
		}
	}
}

func (p *webPlayer) asked(what string) {
	p.t.Helper()
	p.until("the question "+what, func(v battlebot.PageView) bool { return v.Ask == what })
}

func (p *webPlayer) answer(want int, q map[string]any) {
	p.t.Helper()
	q["op"] = "answer"
	if _, ok := q["ask"]; !ok {
		q["ask"] = p.view.AskID
	}
	q["have"] = p.have
	if code, out := p.call(q); code != want {
		p.t.Fatalf("answer %v: %d %s, want %d", q, code, out["error"], want)
	}
}

func browserConfig(t *testing.T, env ...string) string {
	t.Helper()
	setBotTimingForTest(t)
	botConfigForTest(t, 2)
	pool := filepath.Join(t.TempDir(), "teams.json")
	if err := os.WriteFile(pool, []byte(browserPool), 0o644); err != nil {
		t.Fatal(err)
	}
	c := ffcmatch.GetConfig()
	c.BattleBotTeams, c.BrowserPlay, c.BrowserPlayProfiles, c.BrowserPlayKey = []string{pool}, true, []uint32{browserPid}, browserKey
	c.BattleBotRememberDays = 30
	ffcmatch.SetConfigForTest(c)
	battlebot.ResetPoolForTest()
	restore := battlebot.SetSimCommandForTest(func(ffcmatch.Config) (string, []string, []string) {
		return fakesim.Command("TestFakeServeNoop", append([]string{"FAKE_LEGAL=1"}, env...)...)
	})
	mem := battlebot.SetBrowserMemoryForTest(func() int64 { return 1 << 30 })
	dir, times := t.TempDir(), battlebot.SetBrowserTimesForTest(0, 0)
	saved := RecordDir
	RecordDir = filepath.Join(dir, "relay")
	t.Cleanup(func() {
		restore()
		mem()
		times()
		RecordDir = saved
	})
	return dir
}

var webAddr = 0

func newWebPlayer(t *testing.T) *webPlayer {
	webAddr++
	return &webPlayer{t: t, addr: fmt.Sprintf("198.51.100.%d:5000", webAddr&255)}
}

func joinRoom(t *testing.T, name string) *webPlayer {
	t.Helper()
	p := newWebPlayer(t)
	code, out := p.call(map[string]any{"op": "join", "room": 1, "name": name, "team": 0})
	if code != 200 {
		t.Fatalf("join: %d %s", code, out["error"])
	}
	_ = json.Unmarshal(out["token"], &p.token)
	p.poll()
	return p
}

func startBrowserMatch(t *testing.T, host uint32) (*Relay, *battlebot.Match, *simDS) {
	t.Helper()
	r := NewRelay("")
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	m, err := battlebot.Begin(host, browserPid)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Negotiate(0xc0ffee, net.IPv4(127, 0, 0, 1)) {
		t.Fatal("negotiate")
	}
	if err := r.ExpectBot(0xc0ffee, host, net.IPv4(127, 0, 0, 1), xplay.US, browserPid, m); err != nil {
		t.Fatal(err)
	}
	ds := &simDS{simConsole: dialConsole(t, r.LocalAddr(), host, 7)}
	ds.handshake()
	ds.dwcHandshake()
	return r, m, ds
}

// browserLobby: the console shows its five, the person picks, both setups cross.
func browserLobby(t *testing.T, p *webPlayer, ds *simDS, first bool, pick []int) []gameFrame {
	t.Helper()
	if first {
		ds.sendApp(dsf("ready"))
		ds.expect(idReady)
	}
	ds.sendApp(mustHex(dsTeamHex))
	f := ds.expect(idTeam)
	if name := string(bytes.ReplaceAll(f[0].body[8:0x1a], []byte{0}, nil)); name != p.view.Me {
		t.Fatalf("name on the console %q, want %q", name, p.view.Me)
	}
	p.asked(battlebot.AskPick)
	if p.view.Them != "TestDS" || len(p.view.Preview) != 5 || p.view.Theirs != nil {
		t.Fatalf("pick view %+v", p.view)
	}
	ds.sendApp(dsf("go"))
	ds.expect(idGo)
	ds.sendApp(append(dsf("scene"), mustHex(dsBundleHex)...))
	ds.expectQuiet(200 * time.Millisecond) // the person has not chosen: no setup yet
	p.poll()
	if p.view.Theirs != nil || p.view.Phase != "pick" {
		t.Fatal("the page shows the console's three before the person chose")
	}
	if pick != nil {
		p.answer(200, map[string]any{"kind": "pick", "three": pick})
	}
	f = ds.expect(idSetup, idVivosaur, idVivosaur, idVivosaur)
	ds.sendApp(dsf("sideReady"))
	ds.expect(idSideReady)
	return f
}

func attackOf(p *webPlayer, by, slot int) int {
	for i, m := range p.view.Moves {
		if m.Actor == by && m.Slot == slot {
			return i
		}
	}
	p.t.Fatalf("no attack %d of %d in %+v", slot, by, p.view.Moves)
	return -1
}

func TestBrowserFullSession(t *testing.T) {
	dir := browserConfig(t) // the console moves first in battle 1, the person in battle 2
	p := joinRoom(t, "Ann")
	p.poll()
	if p.view.Phase != "waiting" || p.view.Me != "Ann" {
		t.Fatalf("view %+v", p.view)
	}
	r, m, ds := startBrowserMatch(t, 600000900)
	defer ds.conn.Close()
	browserLobby(t, p, ds, true, []int{3, 0, 4})

	// The console's turn: the page follows it and lists nothing.
	p.until("the battle", func(v battlebot.PageView) bool { return v.Phase == "battle" && len(v.Theirs) == 3 })
	if p.view.MyTurn || p.view.Moves != nil || p.view.Ask != "" {
		t.Fatalf("moves on the console's turn: %+v", p.view)
	}
	p.answer(409, map[string]any{"kind": "end"})
	ds.hostCommand("attack")
	p.until("the console's attack", func(v battlebot.PageView) bool { return len(v.Log) > 0 && v.Mine[0].LP == 499 })
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	ds.sendApp(dsf("menuOpen"))
	ds.sendApp(dsf("endTurn"))
	ds.expect(idMenu)

	// The person's turn: a rotation, an attack, the end.
	p.asked(battlebot.AskMove)
	if len(p.view.Moves) != 4 || len(p.view.Turns) != 2 || p.view.Moves[0].FP != 50 || p.view.Turns[0] != (battlebot.PageTurn{Shift: -1, FP: -5}) {
		t.Fatalf("moves %+v turns %+v", p.view.Moves, p.view.Turns)
	}
	if p.left < 50 || p.left > 60 {
		t.Fatalf("%d s left", p.left)
	}
	for _, bad := range []map[string]any{{"kind": "attack", "move": 4}, {"kind": "attack", "move": -1}, {"kind": "rotate", "shift": 3}, {"kind": "rotate"},
		{"kind": "pick", "three": []int{0, 1, 2}}, {"kind": "rematch", "yes": true}, {"kind": "0x100d7"}} {
		p.answer(400, bad)
	}
	p.answer(409, map[string]any{"kind": "end", "ask": p.view.AskID - 1})
	p.answer(200, map[string]any{"kind": "rotate", "shift": -1})
	p.answer(409, map[string]any{"kind": "end"}) // one answer to a question
	if f := ds.botCommand(idAction2); hex.EncodeToString(f[0].body) != "c9000100000000000100000001000000fbffffff0100000001000000" {
		t.Fatalf("rotation %x", f[0].body)
	}
	p.asked(battlebot.AskMove)
	p.answer(200, map[string]any{"kind": "attack", "move": attackOf(p, 2, 1)})
	if f := ds.botCommand(idAction); hex.EncodeToString(f[0].body) != "d70001000000000001000000020001000200000001000000" {
		t.Fatalf("attack %x", f[0].body)
	}
	p.asked(battlebot.AskMove)
	p.answer(200, map[string]any{"kind": "end"})
	ds.botCommand(idEndTurn, idMenu)
	p.until("the other's turn", func(v battlebot.PageView) bool { return !v.MyTurn && v.Phase == "battle" })
	ds.hostCommand("attack")
	ds.sendApp(dsf("giveUp"))
	p.asked(battlebot.AskRematch)
	if p.view.Result != "won" {
		t.Fatalf("result %q", p.view.Result)
	}
	if code, _ := p.call(map[string]any{"op": "team", "team": 1, "have": p.have}); code != 200 {
		t.Fatal("no other team for the rematch")
	}
	ds.sendApp(dsf("rematch"))
	ds.expectQuiet(200 * time.Millisecond) // the person decides
	p.answer(200, map[string]any{"kind": "rematch", "yes": true})
	if f := ds.expect(idPost); f[0].body[8] != 1 {
		t.Fatalf("rematch answer %x", f[0].body)
	}
	ds.expect(idPost)
	ds.sendApp(dsf("rematch"))

	// Battle 2: the person has the first command and gives up; no rematch.
	browserLobby(t, p, ds, false, []int{0, 1, 2})
	p.asked(battlebot.AskMove)
	if len(p.view.Log) != 0 || p.view.Team != 1 {
		t.Fatalf("battle 2 view %+v", p.view)
	}
	p.answer(200, map[string]any{"kind": "give_up"})
	if f := ds.botCommand(idEnd); hex.EncodeToString(f[0].body) != "e50001000000000001000000" {
		t.Fatalf("give-up %x", f[0].body)
	}
	p.asked(battlebot.AskRematch)
	if p.view.Result != "lost" {
		t.Fatalf("result %q", p.view.Result)
	}
	p.answer(200, map[string]any{"kind": "rematch", "yes": false})
	ds.sendApp(dsf("rematch"))
	if f := ds.expect(idPost); f[0].body[8] != 0 {
		t.Fatalf("answer %x: want quit", f[0].body)
	}
	closeFromBot(t, ds)
	waitFor(t, func() bool { return m.Ended() && battlebot.Active() == 0 })
	p.until("waiting again", func(v battlebot.PageView) bool { return v.Phase == "waiting" && v.Ask == "" })
	r.Close()

	// The record is in its own folder, marked, with both teams and nobody's name but the players' in the messages.
	if files, _ := filepath.Glob(filepath.Join(dir, "relay", "*")); len(files) != 0 {
		t.Fatalf("in the match records: %v", files)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "relay-browser", "*.jsonl.gz"))
	if len(files) != 1 {
		t.Fatalf("browser records: %v", files)
	}
	fh, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	zr, _ := gzip.NewReader(fh)
	var head struct {
		Summary Summary `json:"summary"`
	}
	if err := json.NewDecoder(zr).Decode(&head); err != nil {
		t.Fatal(err)
	}
	s := head.Summary
	if !s.Browser || s.BattleBot != browserPid || s.Ranked == nil || *s.Ranked || s.BotMode != "browser" || len(s.BotTeams) != 2 || s.BotAttack != nil {
		t.Fatalf("summary %+v", s)
	}
}

func closeFromBot(t *testing.T, ds *simDS) {
	t.Helper()
	for {
		fr, ok := ds.readFrame()
		if !ok {
			t.Fatal("no GT2 Close")
		}
		if fr.Type == gt2.TypeClose {
			break
		}
	}
	_, _ = ds.conn.Write(gt2.BuildUnreliableControl(0, gt2.TypeClosed, nil))
}

// No answer: the AI plays that move and the page says so; the third time in a row the seat gives up.
func TestBrowserTimeouts(t *testing.T) {
	browserConfig(t, "FAKE_FIRST=1")
	p := joinRoom(t, "Bo")
	r, m, ds := startBrowserMatch(t, 600000901)
	defer r.Close()
	defer ds.conn.Close()
	browserLobby(t, p, ds, true, []int{0, 1, 2})
	p.asked(battlebot.AskMove)
	p.answer(200, map[string]any{"kind": "attack", "move": 0})
	battlebot.SetBrowserTimesForTest(300*time.Millisecond, 0)
	ds.botCommand(idAction)
	ds.botCommand(idEndTurn, idMenu) // the fake AI ends its turn after an attack
	p.until("the note", func(v battlebot.PageView) bool { return strings.Contains(v.Note, "computer made this move") })
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	ds.sendApp(dsf("menuOpen"))
	ds.sendApp(dsf("endTurn"))
	ds.expect(idMenu)
	ds.botCommand(idAction2) // rotation and attack are one choice of the AI
	ds.botCommand(idAction)
	if f := ds.expectEventually(idEnd); u32at(f.body, 4) != 0 || u32at(f.body, 8) != 1 {
		t.Fatalf("give-up %x", f.body)
	}
	p.until("the result", func(v battlebot.PageView) bool {
		return v.Result == "lost" && strings.Contains(v.Note, "three times") && v.Ask == ""
	})
	ds.sendApp(dsf("rematch"))
	if f := ds.expect(idPost); f[0].body[8] != 0 {
		t.Fatal("a rematch after the seat gave up")
	}
	closeFromBot(t, ds)
	waitFor(t, m.Ended)
}

// Nobody picks: the AI does; then the page goes away and the seat gives up. The room is free again.
func TestBrowserPageGone(t *testing.T) {
	browserConfig(t)
	p := joinRoom(t, "Cy")
	battlebot.SetBrowserTimesForTest(500*time.Millisecond, 0)
	r, m, ds := startBrowserMatch(t, 600000902)
	defer r.Close()
	defer ds.conn.Close()
	browserLobby(t, p, ds, true, nil)
	p.until("the battle", func(v battlebot.PageView) bool { return v.Phase == "battle" })
	battlebot.SetBrowserTimesForTest(0, 300*time.Millisecond)
	ds.expectEventually(idEnd)
	if code, _ := p.call(map[string]any{"op": "poll"}); code != http.StatusGone {
		t.Fatalf("poll of a page that was gone: %d", code)
	}
	ds.sendApp(dsf("rematch"))
	ds.expect(idPost)
	closeFromBot(t, ds)
	waitFor(t, m.Ended)
	if battlebot.PersonOf(browserPid) != nil {
		t.Fatal("the room is still held")
	}
}

// A knockout on the person's turn, and a console that leaves in a battle.
func TestBrowserKnockoutAndHostLeaves(t *testing.T) {
	browserConfig(t, "FAKE_FIRST=1", "FAKE_KO_ATTACK=1")
	p := joinRoom(t, "Di")
	r, m, ds := startBrowserMatch(t, 600000903)
	defer r.Close()
	defer ds.conn.Close()
	browserLobby(t, p, ds, true, []int{0, 1, 2})
	p.asked(battlebot.AskMove)
	p.answer(200, map[string]any{"kind": "attack", "move": 0})
	ds.botCommand(idAction)
	p.asked(battlebot.AskRematch)
	if p.view.Result != "won" {
		t.Fatalf("result %q", p.view.Result)
	}
	p.answer(200, map[string]any{"kind": "rematch", "yes": true}) // before the console asks
	time.Sleep(500 * time.Millisecond)                            // the relay has taken the answer by then
	ds.sendApp(dsf("rematch"))
	ds.expect(idPost)
	ds.expect(idPost)
	ds.sendApp(dsf("rematch"))
	browserLobby(t, p, ds, false, []int{0, 1, 2})
	p.until("battle 2", func(v battlebot.PageView) bool { return v.Phase == "battle" && v.Result == "" })
	_, _ = ds.conn.Write(gt2.BuildUnreliableControl(0, gt2.TypeClosed, nil))
	waitFor(t, m.Ended)
	p.until("that the other left", func(v battlebot.PageView) bool { return v.Phase == "waiting" && v.Result == "over" && v.Note != "" })
}

// Who gets in: only with the key, one person in a room, a proper name, and while there is a seat and memory. Nothing works without the
// switch.
func TestBrowserAccess(t *testing.T) {
	browserConfig(t)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		PlayHandlerForTest.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	if w := get("/ffc/play?key=" + browserKey); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("page %d %v", w.Code, w.Header())
	}
	for _, path := range []string{"/ffc/play", "/ffc/play?key=", "/ffc/play?key=" + browserKey[1:], "/api/ffc/play"} {
		if w := get(path); w.Code != 404 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	p := newWebPlayer(t)
	if code, _ := p.call(map[string]any{"op": "info", "key": "wrong"}); code != 404 {
		t.Fatalf("wrong key: %d", code)
	}
	if code, _ := p.call(map[string]any{"op": "info", "name": strings.Repeat("x", 2000)}); code != 404 {
		t.Fatalf("long request: %d", code)
	}
	r := httptest.NewRequest("POST", "/api/ffc/play", strings.NewReader(`{"op":"info","key":"`+browserKey+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://other.example")
	w := httptest.NewRecorder()
	if PlayHandlerForTest.ServeHTTP(w, r); w.Code != 404 {
		t.Fatalf("another site's page: %d", w.Code)
	}
	code, out := p.call(map[string]any{"op": "info"})
	if code != 200 || strings.Contains(string(out["teams"]), "Somebody") || !strings.Contains(string(out["teams"]), "id") {
		t.Fatalf("info %d %s", code, out["teams"])
	}
	for name, want := range map[string]int{"": 400, "Ann$": 400, "123456789": 400, "badword": 400, "a|b": 400, " a": 400, "\u00e4": 400} {
		if code, _ := p.call(map[string]any{"op": "join", "room": 1, "name": name}); code != want {
			t.Fatalf("name %q: %d", name, code)
		}
	}
	for _, q := range []map[string]any{{"room": 2, "name": "Ann"}, {"room": 0, "name": "Ann"}} {
		q["op"] = "join"
		if code, _ := newWebPlayer(t).call(q); code != 409 {
			t.Fatalf("room %v: %d", q["room"], code)
		}
	}
	if code, _ := newWebPlayer(t).call(map[string]any{"op": "join", "room": 1, "name": "Ann", "team": 7}); code != 400 {
		t.Fatalf("team 7: %d", code)
	}
	mem := battlebot.SetBrowserMemoryForTest(func() int64 { return 50 << 20 })
	if code, _ := newWebPlayer(t).call(map[string]any{"op": "join", "room": 1, "name": "Ann"}); code != 503 {
		t.Fatalf("little memory: %d", code)
	}
	mem()
	if _, err := battlebot.Begin(600000904, browserPid); err != battlebot.ErrNoPerson {
		t.Fatalf("a seat without a person: %v", err)
	}
	a := joinRoom(t, "Ann")
	if code, _ := newWebPlayer(t).call(map[string]any{"op": "join", "room": 1, "name": "Bob"}); code != 409 {
		t.Fatalf("a second person: %d", code)
	}
	b := newWebPlayer(t)
	b.token = strings.Repeat("0", 48)
	if code, _ := b.call(map[string]any{"op": "poll"}); code != 410 {
		t.Fatalf("a wrong token: %d", code)
	}
	m, err := battlebot.Begin(600000904, browserPid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := battlebot.Begin(600000905, browserPid); err != battlebot.ErrNoPerson {
		t.Fatalf("a second console: %v", err)
	}
	if _, err := battlebot.BeginAnyone(600000905, browserPid); err != battlebot.ErrOff {
		t.Fatalf("Battle with Anyone: %v", err)
	}
	m.End("test")
	a.poll()
	if a.view.Phase != "waiting" || a.view.Note == "" {
		t.Fatalf("view %+v", a.view)
	}
	// The battle bot's seats count too.
	for i := uint32(0); i < 3; i++ {
		if _, err := battlebot.Begin(600000910+i, testBot); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := battlebot.Begin(600000920, browserPid); err != battlebot.ErrFull {
		t.Fatalf("no seat left: %v", err)
	}
	a.poll()
	if !strings.Contains(a.view.Note, "busy") {
		t.Fatalf("note %q", a.view.Note)
	}
	if code, _ := a.call(map[string]any{"op": "leave"}); code != 200 || battlebot.PersonOf(browserPid) != nil {
		t.Fatal("still there after leaving")
	}
	if code, _ := newWebPlayer(t).call(map[string]any{"op": "join", "room": 1, "name": "Ann"}); code != 503 {
		t.Fatalf("no seat: %d", code)
	}
	// Too many requests from one address.
	flood := newWebPlayer(t)
	limited := false
	for i := 0; i < 100 && !limited; i++ {
		code, _ := flood.call(map[string]any{"op": "info"})
		limited = code == 429
	}
	if !limited {
		t.Fatal("no limit")
	}
	c := ffcmatch.GetConfig()
	for _, change := range []func(*ffcmatch.Config){func(c *ffcmatch.Config) { c.BrowserPlay = false }, func(c *ffcmatch.Config) { c.BrowserPlayKey = "short" },
		func(c *ffcmatch.Config) { c.BrowserPlayProfiles = nil }, func(c *ffcmatch.Config) { c.BrowserPlayProfiles = []uint32{testBot, 5} }} {
		off := c
		change(&off)
		ffcmatch.SetConfigForTest(off)
		if w := get("/ffc/play?key=" + off.BrowserPlayKey); w.Code != 404 || battlebot.IsBrowser(browserPid) || battlebot.IsBrowser(testBot) {
			t.Fatalf("off: page %d", w.Code)
		}
	}
}

// With the real AI (as TestBattleBotRealAI): a scripted person against a console that the AI plays, to the end. The console's own AI
// process gets every message the person's choices became, so a wrong one shows.
func TestBrowserRealAI(t *testing.T) {
	sim, pack := os.Getenv("FFC_BOT_TEST_SIM"), os.Getenv("FFC_BOT_TEST_PACK")
	if sim == "" {
		t.Skip("FFC_BOT_TEST_SIM not set")
	}
	setBotTimingForTest(t)
	saved := RecordDir
	RecordDir = ""
	mem := battlebot.SetBrowserMemoryForTest(func() int64 { return 1 << 30 })
	ffcmatch.SetConfigForTest(ffcmatch.Config{BrowserPlay: true, BrowserPlayProfiles: []uint32{browserPid}, BrowserPlayKey: browserKey,
		BattleBotAISocket: os.Getenv("FFC_BOT_TEST_SOCKET"), BattleBotTeams: []string{ffcmatch.DefaultBattleBotTeams}, BattleBotSim: sim, BattleBotPack: pack})
	battlebot.ResetForTest()
	battlebot.ResetPoolForTest()
	t.Cleanup(func() {
		mem()
		RecordDir = saved
		ffcmatch.SetConfigForTest(ffcmatch.Default)
		battlebot.ResetForTest()
		battlebot.ResetPoolForTest()
		waitSims(t)
	})
	dsSim, err := battlebot.StartSim()
	if err != nil {
		t.Fatal(err)
	}
	defer dsSim.Close()
	do := func(req map[string]any) []Line {
		t.Helper()
		lines, err := dsSim.Do(req, 20*time.Second)
		if err != nil {
			t.Fatalf("console AI: %v", err)
		}
		return lines
	}
	feed := func(side int, body []byte) {
		t.Helper()
		if l := do(map[string]any{"op": "msg", "from": side, "hex": hex.EncodeToString(body)}); l[0].Type() != "ok" {
			t.Fatalf("console AI msg: %v", l)
		}
	}
	p := joinRoom(t, "Eve")
	r, m, ds := startBrowserMatch(t, 600000930)
	ds.wait = 20 * time.Second
	defer r.Close()
	defer ds.conn.Close()
	start := dsf("scene")
	for _, l := range do(map[string]any{"op": "team", "side": 0, "rows": []int{33, 140, 144}, "rank": 20, "formation": 0, "name": "TestDS", "seed": 12345}) {
		if l.Type() == "team" {
			for _, x := range l["messages"].([]any)[:4] {
				b, _ := hex.DecodeString(x.(map[string]any)["hex"].(string))
				start = append(start, frameBody(b)...)
				feed(0, b)
			}
		}
	}
	ds.sendApp(dsf("ready"))
	ds.expect(idReady)
	ds.sendApp(mustHex(dsTeamHex))
	ds.expect(idTeam)
	p.asked(battlebot.AskPick)
	p.answer(200, map[string]any{"kind": "pick", "three": []int{2, 0, 1}})
	ds.sendApp(dsf("go"))
	ds.expect(idGo)
	ds.sendApp(start)
	for _, f := range ds.expect(idSetup, idVivosaur, idVivosaur, idVivosaur) {
		feed(1, f.body)
	}
	ds.sendApp(dsf("sideReady"))
	ds.expect(idSideReady)

	rng := rand.New(rand.NewSource(3))
	kinds := map[string]int{}
	var slowest time.Duration
	rotated := false
	over := ""
	for step := 0; over == ""; step++ {
		if step > 400 {
			t.Fatal("no end")
		}
		lines := do(map[string]any{"op": "choose", "side": 0, "level": "easy"})
		a, err := parseChoose(lines, 0)
		if err != nil {
			t.Fatalf("console AI: %v", err)
		}
		if a.end == "ko" || a.end == "draw" {
			over = a.end
			break
		}
		if len(a.wires) > 0 {
			for _, w := range a.wires {
				ds.sendApp(dsf("turnReady"))
				ds.expect(idTurnReady)
				ds.sendApp(dsf("menuOpen"))
				ds.sendApp(frameBody(w))
				feed(0, w)
				if u32at(w, 0) == idEndTurn {
					ds.expect(idMenu)
				}
			}
			continue
		}
		// The person's turn: the console asks, the page answers.
		asked := time.Now()
		if len(battlebot.LegalMoves(lines, 1)) > 0 {
			p.until("a question", func(v battlebot.PageView) bool { return v.Ask != "" })
		} else {
			p.poll()
		}
		slowest = max(slowest, time.Since(asked))
		if p.view.Phase == "result" {
			over = "ko"
			break
		}
		// The page and the console's AI agree about the battle.
		for _, l := range lines {
			if l.Type() == "state" && p.view.Ask != "" {
				st := l["state"].(map[string]any)
				if fp := st["fp"].([]any); int(fp[0].(float64)) != p.view.FP[1] || int(fp[1].(float64)) != p.view.FP[0] {
					t.Fatalf("FP on the page %v, for the console %v; step %d kinds %v view %+v\nlines %.3000v", p.view.FP, fp, step, kinds, p.view, lines)
				}
			}
		}
		q := map[string]any{"kind": "end"}
		switch {
		case p.view.Ask == "":
		case !rotated && len(p.view.Turns) > 0 && rng.Intn(3) == 0:
			q, rotated = map[string]any{"kind": "rotate", "shift": p.view.Turns[rng.Intn(len(p.view.Turns))].Shift}, true
		case len(p.view.Moves) > 0:
			i := rng.Intn(len(p.view.Moves))
			for j, mv := range p.view.Moves { // rather an attack at the console's team
				if p.view.Moves[i].Side != 0 && mv.Side == 0 {
					i = j
				}
			}
			q = map[string]any{"kind": "attack", "move": i}
		}
		kinds[q["kind"].(string)]++
		if p.view.Ask != "" {
			p.answer(200, q)
		}
		ds.sendApp(dsf("turnReady"))
		ds.expect(idTurnReady)
		ds.expect(idMenu)
		kind, data := ds.next()
		fs := gameFrames(data)
		want := map[string]uint32{"end": idEndTurn, "attack": idAction, "rotate": idAction2}[q["kind"].(string)]
		if kind != 1 || len(fs) == 0 || fs[0].id != want {
			t.Fatalf("%v became %x", q, data)
		}
		feed(1, fs[0].body)
		if want == idEndTurn {
			rotated = false
			ds.sendApp(dsf("menuClose"))
		}
	}
	t.Logf("over: %s; the person's choices %v; the page had a question after at most %v; result %q, log %q", over, kinds, slowest.Round(time.Millisecond), p.view.Result, p.view.Log)
	if kinds["rotate"] == 0 || kinds["attack"] == 0 {
		t.Fatal("not every kind of choice was tried")
	}
	ds.sendApp(dsf("turnReady"))
	ds.expect(idTurnReady)
	p.asked(battlebot.AskRematch)
	if !slices.Contains([]string{"won", "lost", "draw"}, p.view.Result) {
		t.Fatalf("result %q", p.view.Result)
	}
	p.answer(200, map[string]any{"kind": "rematch", "yes": false})
	ds.sendApp(dsf("rematch"))
	if f := ds.expect(idPost); f[0].body[8] != 0 {
		t.Fatal("a rematch nobody wanted")
	}
	closeFromBot(t, ds)
	waitFor(t, m.Ended)
}

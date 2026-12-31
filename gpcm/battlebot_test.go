package gpcm

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcmatch"
	"wwfc/qr2"
)

const testBotPID = uint32(999000001)

func botOn(t *testing.T, on bool) {
	t.Helper()
	c := ffcmatch.Config{BattleBotProfiles: []uint32{testBotPID}, BattleBot: on}
	ffcmatch.SetConfigForTest(c)
	battlebot.ResetForTest()
	savedReady := botReady
	botReady = func() string { return "" } // the AI files are checked by battlebot's own tests
	t.Cleanup(func() { botReady = savedReady; ffcmatch.SetConfigForTest(ffcmatch.Default); battlebot.ResetForTest() })
}

func botPlayer(t *testing.T, idx uint64, pid uint32) *GameSpySession {
	t.Helper()
	startFakeFrontend(t)
	saved := ffcFriendSeen
	ffcFriendSeen = func(uint32, uint64, uint32) {}
	g := &GameSpySession{ConnIndex: idx, ModuleName: "test", LoggedIn: true, LoginInfoSet: true, DeviceAuthenticated: true,
		GameName: "dental2ds", GameCode: "VDEE", UnitCode: UnitCodeDS, User: database.User{ProfileId: pid, GsbrCode: "VDEEJ"}}
	mutex.Lock()
	sessions[pid] = g
	mutex.Unlock()
	takeSent(idx)
	t.Cleanup(func() {
		ffcFriendSeen = saved
		mutex.Lock()
		delete(sessions, pid)
		mutex.Unlock()
		takeSent(idx)
	})
	return g
}

func addBot(g *GameSpySession) {
	g.addFriend(common.GameSpyCommand{Command: "addbuddy", OtherValues: map[string]string{"newprofileid": "999000001", "reason": ""}})
}

// Switched off, a bot id is an ordinary friend that never comes online (the stock path); on, the bot accepts at once
// and shows as online with its name.
func TestBattleBotFriendGate(t *testing.T) {
	botOn(t, false)
	g := botPlayer(t, 800831, 600000831)
	addBot(g)
	if g.isFriendAuthorized(testBotPID) || g.WriteBuffer != "" || !g.isFriendAdded(testBotPID) {
		t.Fatalf("off: authorized %v, queued %q", g.isFriendAuthorized(testBotPID), g.WriteBuffer)
	}

	botOn(t, true)
	g = botPlayer(t, 800832, 600000832)
	addBot(g)
	if !g.isFriendAuthorized(testBotPID) || !strings.Contains(g.WriteBuffer, `\bm\4\`) ||
		!strings.Contains(g.WriteBuffer, `\bm\100\`) || !strings.Contains(g.WriteBuffer, "NAME=FFC Bot") {
		t.Fatalf("on: authorized %v, queued %q", g.isFriendAuthorized(testBotPID), g.WriteBuffer)
	}
	// authadd from the DS: the bot's status again, no error.
	g.WriteBuffer = ""
	g.authAddFriend(common.GameSpyCommand{Command: "authadd", OtherValues: map[string]string{"fromprofileid": "999000001"}})
	if !strings.Contains(g.WriteBuffer, `\bm\100\`) {
		t.Fatalf("authadd: %q", g.WriteBuffer)
	}
	// getprofile for the bot: a profile in the asker's game code, not the "no profile" cancel.
	g.WriteBuffer = ""
	g.getProfile(common.GameSpyCommand{Command: "getprofile", OtherValues: map[string]string{"profileid": "999000001", "id": "5"}})
	if !strings.Contains(g.WriteBuffer, `\pi\`) || !strings.Contains(g.WriteBuffer, "VDEE") {
		t.Fatalf("getprofile: %q", g.WriteBuffer)
	}
	noErrorSent(t, 800832, "bot friend")
}

// Hosting a friend battle (status 6) with the bot as a friend: the bot sends RESERVATION over GP after the join
// delay; the host's RESV_OK moves the match on and the NATNEG cookie is pushed to the host's QR2 session.
func TestBattleBotReservesAndTakesResvOK(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800833, 600000833)
	addBot(g)
	g.WriteBuffer = ""

	savedSleep, savedState, savedPush, savedSearch := botSleep, botHostState, botPushCookie, botReserveSearch
	var slept sync.WaitGroup
	slept.Add(1)
	once := sync.Once{}
	botSleep = func(time.Duration) { once.Do(slept.Done); time.Sleep(5 * time.Millisecond) }
	botHostState = func(uint32) (qr2.BotHostState, bool) {
		return qr2.BotHostState{SearchID: 4242, IP: net.IPv4(10, 1, 2, 3), MatchType: "2", Alone: true, SelfLookup: true, GameName: "dental2ds"}, true
	}
	pushed := make(chan uint32, 1)
	botPushCookie = func(sid uint64, cookie uint32, bot uint32) {
		if sid == 4242 && bot == testBotPID {
			pushed <- cookie
		}
	}
	botReserveSearch = func() uint64 { return 777 }
	defer func() {
		botSleep, botHostState, botPushCookie, botReserveSearch = savedSleep, savedState, savedPush, savedSearch
	}()

	g.setStatus(common.GameSpyCommand{Command: "status", CommandValue: "6",
		OtherValues: map[string]string{"statstring": "/SCM/2/SCN/1", "locstring": "MO=1:NAME=Host"}})
	slept.Wait()
	var resv string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && resv == ""; time.Sleep(5 * time.Millisecond) {
		for _, p := range takeSent(800833) {
			if i := strings.Index(p, "GPCM90vMAT\x01"); i >= 0 {
				resv = p[i:]
			}
		}
	}
	if resv == "" {
		t.Fatal("no RESERVATION from the bot")
	}
	end := strings.Index(resv, `\`)
	raw, err := common.Base64DwcEncoding.DecodeString(resv[len("GPCM90vMAT\x01"):end])
	if err != nil {
		t.Fatal(err)
	}
	d, ok := common.DecodeMatchCommand(common.MatchReservation, raw, 90)
	if !ok || d.Reservation.MatchType != 3 || d.Reservation.PublicIP != 777 || !d.Reservation.IsFriend || d.Reservation.LocalIP != 0 {
		t.Fatalf("RESERVATION %+v", d.Reservation)
	}
	m := battlebot.ByHost(600000833)
	if m == nil || m.State() != battlebot.Reserving {
		t.Fatal("no reserving match")
	}

	// The host answers RESV_OK to the bot.
	ok2, okEnc := common.EncodeMatchCommand(common.MatchResvOK, common.MatchCommandData{Version: 90, Command: common.MatchResvOK,
		ResvOK: &common.MatchCommandDataResvOK{MaxPlayers: 1, ProfileID: 600000833, PublicIP: 0x0a010203, PublicPort: 1234,
			LocalPort: 1234, ReceiverNewAID: 1, ResvCheckValue: d.Reservation.ResvCheckValue}})
	if !okEnc {
		t.Fatal("encode RESV_OK")
	}
	g.bestieMessage(common.GameSpyCommand{Command: "bm", CommandValue: "1", OtherValues: map[string]string{"t": "999000001",
		"msg": "GPCM90vMAT\x02" + common.Base64DwcEncoding.EncodeToString(ok2)}})
	select {
	case c := <-pushed:
		if battlebot.ByCookie(c) != m || m.State() != battlebot.Negotiating || !m.HostIP().Equal(net.IPv4(10, 1, 2, 3)) {
			t.Fatalf("after RESV_OK: state %v", m.State())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no NATNEG cookie pushed")
	}
	noErrorSent(t, 800833, "bot reservation")
}

// A RESERVATION the DS sends to the bot (as if the bot hosted) is refused like one to an offline friend.
func TestBattleBotRefusesReservationToIt(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800834, 600000834)
	addBot(g)
	g.WriteBuffer = ""
	g.bestieMessage(common.GameSpyCommand{Command: "bm", CommandValue: "1", OtherValues: map[string]string{"t": "999000001", "msg": reservationMsg(t)}})
	if !strings.Contains(g.WriteBuffer, "GPCM90vMAT\x03") {
		t.Fatalf("no RESV_DENY: %q", g.WriteBuffer)
	}
	noErrorSent(t, 800834, "reservation to the bot")
}

// Batch 84: the bot never takes a room while another (human) mutual friend of the host is online; it logs the skip
// and frees the seat. A friend who has not added the host back, or a bot id, does not count.
func TestBattleBotSkipsWhenFriendOnline(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800840, 600000840)
	addBot(g)
	f := botPlayer(t, 800841, 600000841)
	mutex.Lock()
	g.FriendList = append(g.FriendList, f.User.ProfileId)
	g.AuthFriendList = append(g.AuthFriendList, f.User.ProfileId)
	mutex.Unlock()

	run := func() (*battlebot.Match, int) {
		t.Helper()
		battlebot.ResetForTest()
		reserved := 0
		h := botLoopHooks{sleep: func(time.Duration) {}, reserveSearch: func() uint64 { reserved++; return 4243 },
			hostState: func(uint32) (qr2.BotHostState, bool) { return qr2.BotHostState{}, false }}
		m, err := battlebot.Begin(g.User.ProfileId, testBotPID)
		if err != nil {
			t.Fatal(err)
		}
		savedTries := botResvTries
		botResvTries = 1
		botReserve(m, h, false)
		botResvTries = savedTries
		return m, reserved
	}

	// f has not authorized g: not a mutual friend, the bot goes ahead (and reserves).
	if m, n := run(); n != 1 || strings.Contains(m.Why(), "friend") {
		t.Fatalf("one-way friend: reserved %d, ended %q", n, m.Why())
	}
	// Mutual and online: skipped before any RESERVATION.
	mutex.Lock()
	f.AuthFriendList = append(f.AuthFriendList, g.User.ProfileId)
	mutex.Unlock()
	if m, n := run(); n != 0 || !m.Ended() || !strings.Contains(m.Why(), "mutual friend") {
		t.Fatalf("mutual friend online: reserved %d, ended %v %q", n, m.Ended(), m.Why())
	}
	if battlebot.Active() != 0 {
		t.Fatal("seat not freed")
	}
	// The friend logs out: the bot joins again.
	mutex.Lock()
	f.LoggedIn = false
	mutex.Unlock()
	if m, n := run(); n != 1 || strings.Contains(m.Why(), "friend") {
		t.Fatalf("friend offline: reserved %d, ended %q", n, m.Why())
	}
}

// A Japanese host gets the bot too (batch 111), unless battle_bot_us_only; and the bot needs its AI files.
func TestBattleBotUSOnlyAndReady(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800842, 600000842)
	addBot(g)
	g.GameCode = "VDEJ"
	if !g.isActiveBotFor(testBotPID) || !strings.Contains(botStatus(1, testBotPID, "VDEJ"), "NAME=FFC|") || !strings.Contains(botStatus(1, testBotPID, "VDEE"), "NAME="+battlebot.BotName()+"|") {
		t.Fatalf("Japanese host: %q", botStatus(1, testBotPID, "VDEJ"))
	}
	c := ffcmatch.GetConfig()
	c.BattleBotUSOnly = true
	ffcmatch.SetConfigForTest(c)
	mutex.Lock()
	g.maybeStartBattleBot()
	mutex.Unlock()
	time.Sleep(20 * time.Millisecond)
	if battlebot.ByHost(g.User.ProfileId) != nil || g.isActiveBotFor(testBotPID) {
		t.Fatal("battle_bot_us_only: bot joined a Japanese host")
	}
	c.BattleBotUSOnly = false
	ffcmatch.SetConfigForTest(c)
	g.GameCode = "VDEE"
	botReady = func() string { return "the AI binary is missing" }
	mutex.Lock()
	g.maybeStartBattleBot()
	mutex.Unlock()
	time.Sleep(20 * time.Millisecond)
	if battlebot.ByHost(g.User.ProfileId) != nil {
		t.Fatal("bot joined without its AI")
	}
}

// Batch 101 (owner): with a friend online the bot waits 30 s for them, then joins; it never joins a room with somebody in
// it, and it goes when the host stops.
func TestBattleBotFriendGetsThirtySeconds(t *testing.T) {
	botOn(t, true)
	g := botPlayer(t, 800861, 600000861)
	f := botPlayer(t, 800862, 600000862)
	addBot(g)
	mutex.Lock()
	g.AuthFriendList = append(g.AuthFriendList, f.User.ProfileId)
	f.AuthFriendList = append(f.AuthFriendList, g.User.ProfileId)
	g.Status = "|s|6|"
	mutex.Unlock()
	run := func(alone, stopsHosting bool) (slept time.Duration, reserved int, m *battlebot.Match) {
		t.Helper()
		battlebot.ResetForTest()
		savedTries := botResvTries
		botResvTries = 1
		defer func() { botResvTries = savedTries }()
		h := botLoopHooks{reserveSearch: func() uint64 { reserved++; return 4243 },
			hostState: func(uint32) (qr2.BotHostState, bool) { return qr2.BotHostState{Alone: alone, SelfLookup: true}, true }}
		h.sleep = func(d time.Duration) {
			if d == botWaitEvery {
				slept += d
				if stopsHosting && slept == 10*time.Second {
					mutex.Lock()
					g.Status = "|s|1|"
					mutex.Unlock()
				}
			}
		}
		startBattleBot(g.User.ProfileId, testBotPID, h)
		return slept, reserved, battlebot.ByHost(g.User.ProfileId)
	}
	if slept, n, _ := run(true, false); slept != 30*time.Second || n != 1 {
		t.Fatalf("friend online: joined after %v (%d reservations), want 30s", slept, n)
	}
	if !strings.Contains(g.WriteBuffer, "GPCM90vMAT") && len(takeSent(800861)) == 0 {
		t.Fatal("no RESERVATION sent")
	}
	if _, _, m := run(false, false); m != nil && !m.Ended() {
		t.Fatal("joined a room with somebody in it")
	}
	if slept, n, _ := run(true, true); slept != 10*time.Second || n != 0 {
		t.Fatalf("host stopped: %v, %d reservations", slept, n)
	}
	// Batch 105 (owner): a friend who is in a match can't join: at once.
	saved := botFriendBusy
	botFriendBusy = func(pid uint32) bool { return pid == f.User.ProfileId }
	if slept, n, _ := run(true, false); slept != 0 || n != 1 {
		t.Fatalf("friend in a match: joined after %v (%d reservations)", slept, n)
	}
	botFriendBusy = saved
	// No friend online: at once.
	mutex.Lock()
	g.Status, f.LoggedIn = "|s|6|", false
	mutex.Unlock()
	if slept, n, _ := run(true, false); slept != 0 || n != 1 {
		t.Fatalf("alone: joined after %v (%d reservations)", slept, n)
	}
}

// Batch 173: a browser profile is a friend that is online only while a person holds its room, and only then does it join.
func TestBrowserSeatFriend(t *testing.T) {
	botOn(t, true)
	const seat = uint32(999000002)
	c := ffcmatch.GetConfig()
	pool := filepath.Join(t.TempDir(), "teams.json")
	if err := os.WriteFile(pool, []byte(`{"t":[{"rows":[93,128,137],"kaseki":[904,904,904],"roster_rows":[93,128,137,33,140],"roster_kaseki":[904,904,904,904,904]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.BattleBotTeams, c.BrowserPlay, c.BrowserPlayProfiles, c.BrowserPlayKey = []string{pool}, true, []uint32{seat}, "0123456789abcdef"
	ffcmatch.SetConfigForTest(c)
	battlebot.ResetPoolForTest()
	defer battlebot.ResetPoolForTest()
	defer battlebot.SetBrowserMemoryForTest(func() int64 { return 1 << 30 })()
	battlebot.SetBrowserHook(browserRoomChanged)

	g := botPlayer(t, 800850, 600000850)
	g.addFriend(common.GameSpyCommand{Command: "addbuddy", OtherValues: map[string]string{"newprofileid": "999000002", "reason": ""}})
	if !g.isFriendAuthorized(seat) || !strings.Contains(g.WriteBuffer, "Offline") || strings.Contains(g.WriteBuffer, "|s|1|") {
		t.Fatalf("empty room: %q", g.WriteBuffer)
	}
	addBot(g)
	if s := g.seats(); len(s) != 2 || s[0] != testBotPID {
		t.Fatalf("seats with an empty room: %v", s)
	}
	if _, err := battlebot.Begin(600000850, seat); err != battlebot.ErrNoPerson {
		t.Fatalf("joins without a person: %v", err)
	}
	token, err := battlebot.TakeRoom(seat, "Ann", 0)
	if err != nil {
		t.Fatal(err)
	}
	sent := ""
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && !strings.Contains(sent, "NAME=Ann|"); time.Sleep(5 * time.Millisecond) {
		sent += strings.Join(takeSent(800850), "")
	}
	if !strings.Contains(sent, "|s|1|") || !strings.Contains(sent, "NAME=Ann|") {
		t.Fatalf("somebody came: %q", sent)
	}
	mutex.Lock()
	s := g.seats()
	mutex.Unlock()
	if len(s) != 2 || s[0] != seat {
		t.Fatalf("seats with a person: %v", s)
	}
	battlebot.PersonByToken(token).Leave()
	sent = ""
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && !strings.Contains(sent, "Offline"); time.Sleep(5 * time.Millisecond) {
		sent += strings.Join(takeSent(800850), "")
	}
	if !strings.Contains(sent, "Offline") {
		t.Fatalf("they left: %q", sent)
	}
	// Switched off, the profile is a friend who never comes.
	c.BrowserPlay = false
	ffcmatch.SetConfigForTest(c)
	if g.isActiveBotFor(seat) || !g.isActiveBotFor(testBotPID) {
		t.Fatal("still a seat after the switch-off")
	}
}

package gpcm

import (
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"wwfc/battlebot"
	"wwfc/common"
	"wwfc/ffcmatch"
	"wwfc/ffcplay"
	"wwfc/logging"
	"wwfc/qr2"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 83: the battle bot's GP side (package battlebot has the flow). A bot is a profile id with no session and no
// users row: to a player who added its friend code it is a mutual friend that is online, and when that player hosts a
// friend battle the bot reserves a seat as a guest's DS would. Everything here runs only while battle_bot is on and
// only for ids in battle_bot_profiles; otherwise those ids take the stock path (a friend who is never online).

// botStatus is the bot's GP status: online (1), its name in the locstring the way the game writes one.
func botStatus(host, bot uint32, gameCode string) string {
	return "|s|1|ss||ls|MO=1:NAME=" + battlebot.SeatNameFor(host, bot, gameCode == ffcmatch.GameCodeJP) + "|ip|0|p|0|qm|0"
}

// Bot reservation timing (vars so tests can shrink them). A guest's DS resends RESERVATION every 3 s.
var (
	botResvResend = 3 * time.Second
	botResvTries  = 10
	botSleep      = time.Sleep
)

// qr2 calls (tests replace them).
var (
	botHostState     = qr2.BattleBotHost
	botPushCookie    = qr2.PushBotNatnegCookie
	botReserveSearch = qr2.ReserveBotSearchID
	botReady         = battlebot.Ready // batch 84: the AI binary, its pack and the team pool are there
)

// sendBotStatusLocked queues the bot's status to g (and notes it, so the DS accepts the bot's messages). Under mutex.
func (g *GameSpySession) sendBotStatusLocked(bot uint32) {
	if battlebot.IsBrowser(bot) && battlebot.PersonOf(bot) == nil {
		sendMessageToSessionBuffer("100", bot, g, logOutMessage)
		return
	}
	g.recordStatusSent(bot)
	sendMessageToSessionBuffer("100", bot, g, botStatus(g.User.ProfileId, bot, g.GameCode))
}

// browserRoomChanged (batch 173): somebody took or left the room of pid. The players who have it as a friend see it come
// online or go offline.
func browserRoomChanged(pid uint32, here bool) {
	mutex.Lock()
	defer mutex.Unlock()
	for _, s := range sessions {
		if !s.LoggedIn || !s.isFriendAuthorized(pid) || !s.isActiveBotFor(pid) {
			continue
		}
		if here {
			s.recordStatusSent(pid)
			sendMessageToSession("100", pid, s, botStatus(s.User.ProfileId, pid, s.GameCode))
		} else {
			sendMessageToSession("100", pid, s, logOutMessage)
		}
	}
}

// botNameChanged (batch 201): the bot has another level, so another name, for host: its friend list gets it.
func botNameChanged(host uint32) {
	mutex.Lock()
	defer mutex.Unlock()
	s, ok := sessions[host]
	if !ok || !s.LoggedIn || s.GameName != ffcGameName {
		return
	}
	for _, pid := range s.AuthFriendList {
		if battlebot.IsBot(pid) && s.isActiveBotFor(pid) {
			s.recordStatusSent(pid)
			sendMessageToSession("100", pid, s, botStatus(host, pid, s.GameCode))
		}
	}
}

// botAddFriend is addFriend for a bot id: the bot accepts at once (a real friend's console would on its next login)
// and is online. Under mutex.
func (g *GameSpySession) botAddFriend(bot uint32) {
	if !g.isFriendAdded(bot) {
		g.FriendList = append(g.FriendList, bot)
	}
	if !g.isFriendAuthorized(bot) {
		g.AuthFriendList = append(g.AuthFriendList, bot)
		sendMessageToSessionBuffer("4", bot, g, "")
		if g.isBm1AuthMessageNeeded() {
			sendMessageToSessionBuffer("1", bot, g, bm1AuthMessage)
		}
		logging.Notice(g.ModuleName, battlebot.SeatLabel(bot), aurora.Cyan(bot), "is now a mutual friend")
	}
	g.sendBotStatusLocked(bot)
}

// isActiveBotFor reports whether pid is a live bot this session may see (switch on, listed id, FFC).
func (g *GameSpySession) isActiveBotFor(pid uint32) bool {
	// Batch 96 (owner): not to a console the bot does not play, or its player waits in a room nobody joins.
	return g.GameName == ffcGameName && ffcmatch.BattleBotPlays(g.GameCode) && battlebot.IsSeat(pid)
}

// maybeStartBattleBot is called when g's GP status becomes 6 (hosting a friend battle): if one of its mutual friends is
// a bot, the bot reserves a seat after the join delay. Under mutex.
func (g *GameSpySession) maybeStartBattleBot() {
	if g.GameName != ffcGameName || !battlebot.On() && !battlebot.BrowserOn() || !ffcmatch.BattleBotPlays(g.GameCode) {
		return
	}
	for _, pid := range g.seats() {
		if battlebot.IsSeat(pid) {
			if why := botReady(); why != "" {
				logging.Warn(g.ModuleName, battlebot.SeatLabel(pid), aurora.Cyan(pid), "not joining:", why)
				return
			}
			h := botLoopHooks{sleep: botSleep, hostState: botHostState, reserveSearch: botReserveSearch}
			go startBattleBot(g.User.ProfileId, pid, h)
			return
		}
	}
}

// seats are the host's friends that the server plays, the one to join first: a person waiting at the page, the battle bot, then a room
// where somebody may still come (batch 173).
func (g *GameSpySession) seats() (out []uint32) {
	var bots, empty []uint32
	for _, pid := range g.AuthFriendList {
		switch {
		case battlebot.IsBot(pid):
			bots = append(bots, pid)
		case !battlebot.IsBrowser(pid):
		case battlebot.PersonOf(pid) != nil:
			out = append(out, pid)
		default:
			empty = append(empty, pid)
		}
	}
	return append(append(out, bots...), empty...)
}

// botLoopHooks are the swappable functions the reservation loop uses, copied when the loop starts so the loop never
// reads the package variables while another goroutine (a test) changes them.
type botLoopHooks struct {
	sleep         func(time.Duration)
	hostState     func(uint32) (qr2.BotHostState, bool)
	reserveSearch func() uint64
}

// botFriendOnline is why a match ends for a friend of the host who logged in just now.
const botFriendOnline = "a mutual friend of the host is online"

// Batch 96: hosts the bot is waiting to join (one loop each). The DS reports that it is hosting only at the start, so a
// bot turned away then (just played this host, every seat taken, AI not tested yet, a friend online) looks again.
var (
	botWaitEvery = time.Second
	botWaitTries = 600 // 10 minutes
	// Batch 101 (owner): a friend who is online gets this long to join first (tries of botWaitEvery: 30 s), then the bot
	// joins, unless somebody is in the room.
	botFriendTries = 30
	// Rounds that may end without a connection (refused, silent or failed) before the bot gives this room up.
	botConnectTries = 5
	botWaiting      = map[uint32]bool{}
	botWaitMu       sync.Mutex
)

func botWaitClaim(host uint32) bool {
	botWaitMu.Lock()
	defer botWaitMu.Unlock()
	if botWaiting[host] {
		return false
	}
	botWaiting[host] = true
	return true
}

func botWaitRelease(host uint32) {
	botWaitMu.Lock()
	delete(botWaiting, host)
	botWaitMu.Unlock()
}

// startBattleBot claims a bot seat for host, as soon as nothing temporary is in the way and while it keeps hosting, and
// runs the reservation (in its own goroutine).
func startBattleBot(host, bot uint32, h botLoopHooks) {
	for failed := 0; failed < botConnectTries; {
		m, friendsHadTime := waitBotSeat(host, bot, h)
		if m == nil || !botReserve(m, h, friendsHadTime) {
			return
		}
		if m.Why() != botFriendOnline { // refused, silent or failed: all count
			failed++
		}
	}
	logging.Notice("GPCM:"+uintStr(host), battlebot.SeatLabel(bot), aurora.Cyan(bot), "stops trying:", botConnectTries, "rounds without a connection")
}

// friendsHadTime: a friend online no longer keeps the bot out.
func waitBotSeat(host, bot uint32, h botLoopHooks) (m *battlebot.Match, friendsHadTime bool) {
	if !botWaitClaim(host) {
		return nil, false
	}
	defer botWaitRelease(host)
	last := ""
	for try := 0; try < botWaitTries; try++ {
		if try > 0 {
			h.sleep(botWaitEvery)
			if botHostGone(host, bot) != "" {
				return nil, false
			}
		}
		why := ""
		friendsHadTime = try >= botFriendTries
		if friend := otherFriendOnline(host); friend != 0 && !friendsHadTime {
			why = "mutual friend " + uintStr(friend) + " is online and may join first"
		} else {
			m, err := battlebot.Begin(host, bot)
			switch err {
			case nil:
				return m, friendsHadTime
			case battlebot.ErrNotHost:
				return nil, false
			case battlebot.ErrBusy, battlebot.ErrCooldown, battlebot.ErrFull, battlebot.ErrAINotReady, battlebot.ErrSimFull, battlebot.ErrNoPerson:
				why = err.Error()
			default:
				logging.Notice("GPCM:"+uintStr(host), battlebot.SeatLabel(bot), aurora.Cyan(bot), "not joining:", err.Error())
				return nil, false
			}
		}
		if why != last {
			logging.Notice("GPCM:"+uintStr(host), battlebot.SeatLabel(bot), aurora.Cyan(bot), "waiting to join:", why)
			last = why
		}
	}
	return nil, false
}

// botHostGone says why host is no longer hosting a friend battle for bot ("" while it is).
func botHostGone(host, bot uint32) string {
	mutex.Lock()
	defer mutex.Unlock()
	s, ok := sessions[host]
	switch {
	case !ok || !s.LoggedIn:
		return "the host logged out"
	case !strings.HasPrefix(s.Status, "|s|6|"):
		return "the host stopped hosting"
	case !s.isFriendAuthorized(bot):
		return "the bot is no longer the host's friend"
	}
	return ""
}

// again: look for a seat again.
//
// botReserve waits the join delay, then sends the bot's RESERVATION to the host until it answers (RESV_OK moves the
// match on in botMatchMessage) or the host is no longer hosting for it.
func botReserve(m *battlebot.Match, h botLoopHooks, friendsHadTime bool) (again bool) {
	h.sleep(ffcmatch.GetConfig().BattleBotJoinDelay())
	if friend := otherFriendOnline(m.Host); friend != 0 && !friendsHadTime {
		// Batch 84 (owner): not a room a human friend could join. The host may be waiting for that friend (batch 101: for
		// botFriendTries; botHostReady below ends it when somebody has joined).
		logging.Notice("GPCM:"+uintStr(m.Host), battlebot.SeatLabel(m.Bot), aurora.Cyan(m.Bot), "not joining: mutual friend",
			aurora.Cyan(friend), "is online")
		m.End(botFriendOnline)
		return true // batch 100: they logged in just now; they get their 30 s too
	}
	check := rand.Uint32() | 1
	m.SetResvCheck(check)
	searchID := h.reserveSearch()
	for try := 0; ; try++ {
		if m.State() != battlebot.Reserving {
			return botConnectFailed(m, h)
		}
		if p := m.Person(); p != nil && p.Gone() {
			m.End("the person left the page")
			return true
		}
		if try >= botResvTries {
			m.End("no RESV_OK")
			return false
		}
		ready, stop := botHostReady(m.Host, m.Bot, try, h.hostState)
		if stop != "" {
			m.End(stop)
			return false
		}
		if ready {
			sendBotReservation(m, searchID, check)
		}
		h.sleep(botResvResend)
	}
}

// botConnectFailed waits until the console is connected or its connection failed after RESV_OK; true = it failed: look again (the
// host is asked first whether it still hosts).
func botConnectFailed(m *battlebot.Match, h botLoopHooks) bool {
	for m.State() == battlebot.Negotiating {
		h.sleep(time.Second)
		battlebot.ByHost(m.Host) // ends a match whose console went silent (NegotiateTTL); State alone does not
	}
	return m.State() == battlebot.Ended && !m.Played() && botHostGone(m.Host, m.Bot) == ""
}

// botHostReady checks the host is still hosting a friend battle for the bot. stop != "" ends the match; ready=false
// waits (its QR2 session is not there yet, or it has not had its own lookup answered: its DS would say RESV_WAIT).
func botHostReady(host, bot uint32, try int, hostState func(uint32) (qr2.BotHostState, bool)) (ready bool, stop string) {
	if stop = botHostGone(host, bot); stop != "" {
		return false, stop
	}
	st, ok := hostState(host)
	switch {
	case !ok:
		return false, ""
	case st.GameName != "" && st.GameName != ffcGameName:
		return false, "the host is not playing FFC"
	case st.MatchType != "" && st.MatchType != "2":
		return false, "the host's room is not a friend battle"
	case !st.Alone:
		return false, "another player joined the host"
	}
	return st.SelfLookup || try >= 2, ""
}

// sendBotReservation sends RESERVATION in the bot's name to the host's DS, the way a guest's DS does over GP (bm 1,
// "GPCM90vMAT" + command + DWC base64 of the v90 data). The public address is the bot's reserved search ID (the server
// puts every guest's search ID there); no local address.
func sendBotReservation(m *battlebot.Match, searchID uint64, check uint32) {
	data, ok := common.EncodeMatchCommand(common.MatchReservation, common.MatchCommandData{Version: 90, Command: common.MatchReservation,
		Reservation: &common.MatchCommandDataReservation{
			MatchType:   3, // as every real FFC friend-battle guest (live logs: "Match type: 0x03")
			HasPublicIP: true, PublicIP: uint32(searchID & 0xffffffff), PublicPort: uint16(searchID >> 32),
			IsFriend:         true,
			LocalPlayerCount: 2, // as every real FFC friend-battle guest (live logs: "Local player count: 2")
			ResvCheckValue:   check,
		}})
	if !ok {
		m.End("could not encode RESERVATION")
		return
	}
	msg := "GPCM90vMAT" + string(rune(common.MatchReservation)) + common.Base64DwcEncoding.EncodeToString(data)
	mutex.Lock()
	defer mutex.Unlock()
	s, ok := sessions[m.Host]
	if !ok || !s.LoggedIn {
		return
	}
	if !containsPID(s.RecvStatusFromList, m.Bot) {
		s.recordStatusSent(m.Bot)
		sendMessageToSession("100", m.Bot, s, botStatus(m.Host, m.Bot, s.GameCode))
	}
	logging.Notice("GPCM:"+uintStr(m.Bot), "Match", aurora.Yellow("RESERVATION"), "to", aurora.BrightCyan(m.Host), "("+strings.ToLower(battlebot.SeatLabel(m.Bot))+")")
	sendMessageToSession("1", m.Bot, s, msg)
}

// botMatchMessage handles a match command the host's DS sent to a bot (in place of relaying it to a console).
// Called without the mutex.
func (g *GameSpySession) botMatchMessage(cmd byte, data common.MatchCommandData, bot uint32, resvDenyMsg string) {
	host := g.User.ProfileId
	m := battlebot.ByHost(host)
	switch cmd {
	case common.MatchResvOK:
		if m == nil || m.Bot != bot || m.State() != battlebot.Reserving {
			logging.Warn(g.ModuleName, "RESV_OK to battle bot", aurora.Cyan(bot), "with no reservation pending; ignored")
			return
		}
		if data.ResvOK != nil {
			logging.Info(g.ModuleName, "RESV_OK to battle bot: check", aurora.Cyan(data.ResvOK.ResvCheckValue), "sent",
				aurora.Cyan(m.ResvCheck()), "max", aurora.Cyan(data.ResvOK.MaxPlayers), "new slot", aurora.Cyan(data.ResvOK.ReceiverNewAID))
		}
		st, ok := botHostState(host)
		if !ok {
			m.End("the host has no QR2 session at RESV_OK")
			return
		}
		var cookie uint32
		for i := 0; i < 8; i++ {
			if c := rand.Uint32(); c != 0 && m.Negotiate(c, st.IP) {
				cookie = c
				break
			}
		}
		if cookie == 0 {
			m.End("no NATNEG cookie")
			return
		}
		go botPushCookie(st.SearchID, cookie, bot)
	case common.MatchResvDeny:
		reason := ""
		if data.ResvDeny != nil {
			reason = data.ResvDeny.ReasonString
		}
		if m != nil && m.Bot == bot && m.State() != battlebot.Playing { // a denial answers a reservation, not a running match
			m.End("RESV_DENY " + reason)
		}
	case common.MatchResvWait:
		logging.Info(g.ModuleName, "RESV_WAIT to battle bot", aurora.Cyan(bot), "- it reserves again")
	case common.MatchReservation:
		// The DS asked to join the bot as if the bot hosted: it never does. Refuse as for a friend who is offline.
		mutex.Lock()
		sendMessageToSessionBuffer("1", bot, g, resvDenyMsg)
		mutex.Unlock()
	}
}

// botFriendBusy: pid is in a match now, against a player or a bot (a test replaces it).
var botFriendBusy = func(pid uint32) bool { return battlebot.ByHost(pid) != nil || ffcplay.InMatch(pid) }

// otherFriendOnline returns a mutual friend of host who could join: online in FFC now, not a bot and not in a match
// (0 if none).
func otherFriendOnline(host uint32) uint32 {
	for _, pid := range friendsOnline(host) {
		if !botFriendBusy(pid) { // outside the session lock
			return pid
		}
	}
	return 0
}

func friendsOnline(host uint32) (out []uint32) {
	mutex.Lock()
	defer mutex.Unlock()
	s, ok := sessions[host]
	if !ok {
		return nil
	}
	for _, pid := range s.AuthFriendList {
		if pid == host || battlebot.Listed(pid) || battlebot.ValidBotPID(pid) {
			continue
		}
		f, ok := sessions[pid]
		if ok && f.LoggedIn && f.GameName == ffcGameName && f.isFriendAuthorized(host) {
			out = append(out, pid)
		}
	}
	return out
}

func containsPID(xs []uint32, v uint32) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

func uintStr(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

// logResvFields logs the v90 RESERVATION fields a real FFC guest sends that the server does not otherwise show (no
// addresses), while the battle bot is on, so a live test can compare them with the bot's (batch 83 open question).
func logResvFields(g *GameSpySession, d common.MatchCommandData) {
	if d.Version != 90 || d.Reservation == nil || g.GameName != ffcGameName || !battlebot.On() {
		return
	}
	r := d.Reservation
	logging.Info(g.ModuleName, "RESERVATION fields: type", aurora.Cyan(r.MatchType), "unknown", aurora.Cyan(r.Unknown), "friend",
		aurora.Cyan(r.IsFriend), "players", aurora.Cyan(r.LocalPlayerCount), "check", aurora.Cyan(r.ResvCheckValue), "user data bytes",
		aurora.Cyan(len(r.UserData)))
}

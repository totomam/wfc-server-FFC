package qr2

import (
	"encoding/binary"
	"math/rand"
	"net"
	"strconv"
	"sync"
	"time"

	"wwfc/battlebot"
	"wwfc/common"
	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 84: the battle bot in Battle with Anyone. Every Battle with Anyone searcher also hosts a QR2 session
// (dwc_mtype 0) and keeps asking the server browser for other searchers ("dwc_mtype = 0 and dwc_pid != me"); the DS
// that finds one reserves it with a RESERVATION sent through the server browser (SendMessage), which the server
// relays as a QR2 client message to the host's session; the host answers RESV_OK the same way, to the guest's search
// ID. The bot plays the guest exactly so: when a searcher's own query finds nobody (serverbrowser calls
// MaybeBotAnyone), no other searcher exists at all, it has searched battle_bot_anyone_wait_ms (default 0) and
// battle_bot_anyone is on, the server sends that searcher a RESERVATION in the bot's name as a QR2 client message
// (match type = the host's dwc_mtype, 0; from the bot's reserved search ID, as the server writes every relayed
// guest's), resent every 3 s like a DS. The host's RESV_OK to the bot's search ID comes back through
// SendClientMessage (botClientMessage); then the flow is the friend battle's: NATNEG cookie, CONNECT to the relay,
// the relay plays the guest. No QR2 group is made, so nothing is ranked; a result naming the bot is refused anyway.

// Anyone reservation timing (vars so tests can shrink them).
var (
	anyoneResvResend = 3 * time.Second
	anyoneResvTries  = 10
	anyonePushCookie func(hostSearchID uint64, cookie uint32, bot uint32) // PushBotNatnegCookie (set in init: no init cycle)
	anyoneDeliver    = deliverBotClientMessage
)

func init() { anyonePushCookie = PushBotNatnegCookie }

// anyoneMatch is a bot reservation in flight to a searcher.
type anyoneMatch struct {
	m        *battlebot.Match
	searchID uint64 // the bot's reserved search ID (the RESV_OK comes back to it)
	check    uint32
	mtype    byte
	// copied from the package hooks when the loop starts, so it never reads them while a test changes them
	resend  time.Duration
	tries   int
	deliver func(*Session, []byte)
}

var (
	anyoneMu       sync.Mutex
	anyoneBySearch = map[uint64]*anyoneMatch{}
	anyoneSkipLog  = map[string]time.Time{} // searcher pid -> last "not joining" log (one per minute)
)

func anyoneLogSkip(pid, why string) {
	now := time.Now()
	anyoneMu.Lock()
	last, seen := anyoneSkipLog[pid]
	if seen && now.Sub(last) < time.Minute {
		anyoneMu.Unlock()
		return
	}
	anyoneSkipLog[pid] = now
	if len(anyoneSkipLog) > 4096 {
		for k, t := range anyoneSkipLog {
			if now.Sub(t) > time.Minute {
				delete(anyoneSkipLog, k)
			}
		}
	}
	anyoneMu.Unlock()
	logging.Info("QR2/BATTLEBOT", "Battle bot not joining searcher", aurora.Cyan(pid).String()+":", why)
}

// anyoneSearchElapsed is ffcmatch.SearchElapsed (tests replace it).
var anyoneSearchElapsed = ffcmatch.SearchElapsed

// anyoneReady is battlebot.Ready (tests replace it).
var anyoneReady = battlebot.Ready

// MaybeBotAnyone is called by the server browser for a Battle with Anyone query of searcher pid that found no host.
// Cheap when the bot is off; safe to call on every poll of a held query.
func MaybeBotAnyone(pid string) {
	c := ffcmatch.GetConfig()
	if !c.BattleBot || !c.BattleBotAnyone || !battlebot.On() {
		return
	}
	host, ok := ParseProfileID(pid)
	bot := battlebot.AnyoneBot()
	if !ok || bot == 0 || battlebot.ByHost(host) != nil {
		return
	}
	elapsed, searching := anyoneSearchElapsed(pid)
	if !searching || elapsed < c.BattleBotAnyoneWait() {
		return
	}
	mtype, why := anyoneHostState(host, pid)
	if why != "" {
		anyoneLogSkip(pid, why)
		return
	}
	if why := anyoneReady(); why != "" {
		anyoneLogSkip(pid, why)
		return
	}
	m, err := battlebot.BeginAnyone(host, bot)
	if err != nil {
		if err != battlebot.ErrBusy && err != battlebot.ErrCooldown && err != battlebot.ErrNotHost {
			anyoneLogSkip(pid, err.Error())
		}
		return
	}
	logging.Notice("QR2/BATTLEBOT", "Battle bot", aurora.Cyan(bot), "joins Battle with Anyone searcher", aurora.Cyan(pid),
		"after", aurora.Cyan(elapsed.Round(time.Second).String()))
	am := &anyoneMatch{m: m, searchID: ReserveBotSearchID(), check: rand.Uint32() | 1, mtype: mtype,
		resend: anyoneResvResend, tries: anyoneResvTries, deliver: anyoneDeliver}
	anyoneMu.Lock()
	anyoneBySearch[am.searchID] = am
	anyoneMu.Unlock()
	go anyoneReserve(am)
}

// anyoneHostState checks searcher host may get the bot now: a game version the bot plays, device authenticated, not restricted, its
// QR2 session a lone Battle with Anyone searcher; and no other searcher is there for it. Returns the host's match type.
func anyoneHostState(host uint32, pid string) (mtype byte, why string) {
	// mtype: only dwc_mtype 0 searchers are joined (the Battle with Anyone query asks for "dwc_mtype = 0"), so the
	// bot's RESERVATION says match type 0, as the host's own type.
	playing := battlebot.PlayingWithBot() // batch 158: they may still look like searchers, but they are busy
	mutex.Lock()
	defer mutex.Unlock()
	login := logins[host]
	switch {
	case login == nil || login.session == nil || !login.session.Authenticated:
		return 0, "no QR2 session"
	case !login.DeviceAuthenticated:
		return 0, "not device authenticated"
	case login.Restricted:
		return 0, "restricted"
	case !ffcmatch.BattleBotPlays(login.GameCode):
		return 0, "a game version the bot does not play"
	}
	s := login.session
	if why := anyoneSearching(s); why != "" {
		return 0, why
	}
	for _, o := range sessions {
		if o == s || !o.Authenticated || o.Data["dwc_pid"] == pid || o.Data["gamename"] != ffcmatch.GameName {
			continue
		}
		if id, ok := ParseProfileID(o.Data["dwc_pid"]); ok && playing[id] {
			continue
		}
		if anyoneSearching(o) == "" {
			return 0, "another searcher is online"
		}
	}
	return 0, ""
}

// anyoneSearching returns "" when s is a lone Battle with Anyone searcher (dwc_mtype 0, host state 0 or 2, room for a
// guest, no group). Under mutex.
func anyoneSearching(s *Session) string {
	if s.Data["gamename"] != ffcmatch.GameName || s.Data["dwc_mtype"] != "0" {
		return "not searching in Battle with Anyone"
	}
	if st := s.Data["dwc_hoststate"]; st != "" && st != "0" && st != "2" {
		return "not waiting for an opponent"
	}
	if s.groupPointer != nil && len(s.groupPointer.players) > 1 {
		return "already matched"
	}
	np, err1 := strconv.Atoi(s.Data["numplayers"])
	mp, err2 := strconv.Atoi(s.Data["maxplayers"])
	if err1 == nil && err2 == nil && mp > 0 && np >= mp {
		return "room full"
	}
	return ""
}

func (am *anyoneMatch) forget() {
	anyoneMu.Lock()
	if anyoneBySearch[am.searchID] == am {
		delete(anyoneBySearch, am.searchID)
	}
	anyoneMu.Unlock()
}

// anyoneReserve sends the bot's RESERVATION until the host answers (botClientMessage) or stops searching.
func anyoneReserve(am *anyoneMatch) {
	m := am.m
	defer func() {
		// The search ID stays reserved (botSearchIDHold); the RESV_OK lookup only matters while reserving.
		for m.State() == battlebot.Reserving {
			time.Sleep(am.resend)
		}
		am.forget()
	}()
	pid := strconv.FormatUint(uint64(m.Host), 10)
	for try := 0; ; try++ {
		if m.State() != battlebot.Reserving {
			return
		}
		if try >= am.tries {
			m.End("no RESV_OK")
			return
		}
		mutex.Lock()
		login := logins[m.Host]
		var s *Session
		why := "the searcher left"
		if login != nil && login.session != nil {
			s = login.session
			why = anyoneSearching(s)
		}
		mutex.Unlock()
		if why != "" {
			m.End("searcher: " + why)
			return
		}
		msg, ok := anyoneReservation(am)
		if !ok {
			m.End("could not encode RESERVATION")
			return
		}
		logging.Notice("QR2/BATTLEBOT", "Match", aurora.Yellow("RESERVATION"), "to", aurora.BrightCyan(pid), "(battle bot, anyone)")
		if hook := matchCommandHook.Load(); hook != nil {
			(*hook)(pid, common.MatchReservation) // the searcher's held server-browser answer is released, as for a DS guest
		}
		am.deliver(s, msg)
		time.Sleep(am.resend)
	}
}

// anyoneReservation builds the bot's RESERVATION client message: the DWC match-command header (magic, version 90,
// command, data length, the sender's "address" = its search ID, its profile id) and the v90 data, as the server
// relays a DS guest's (public address = search ID, no local address).
func anyoneReservation(am *anyoneMatch) ([]byte, bool) {
	sid := am.searchID
	data, ok := common.EncodeMatchCommand(common.MatchReservation, common.MatchCommandData{Version: 90, Command: common.MatchReservation,
		Reservation: &common.MatchCommandDataReservation{
			MatchType:   am.mtype,
			HasPublicIP: true, PublicIP: uint32(sid & 0xffffffff), PublicPort: uint16(sid >> 32),
			LocalPlayerCount: 2, // as the FFC friend-battle guests (live logs); an Anyone guest's value is logged while the bot is on
			ResvCheckValue:   am.check,
		}})
	if !ok || len(data) > 0x80 {
		return nil, false
	}
	msg := []byte{0xbb, 0x49, 0xcc, 0x4d}
	msg = binary.LittleEndian.AppendUint32(msg, 90)
	msg = append(msg, common.MatchReservation, byte(len(data)))
	msg = binary.LittleEndian.AppendUint16(msg, uint16(sid>>32))
	msg = binary.BigEndian.AppendUint32(msg, uint32(sid&0xffffffff))
	msg = binary.LittleEndian.AppendUint32(msg, am.m.Bot)
	return append(msg, data...), true
}

// deliverBotClientMessage sends a client message to s from the server (a bot), resent until acked. Unlike a relayed
// message, a missing ack does not drop the player: the reservation loop just tries again.
func deliverBotClientMessage(s *Session, message []byte) {
	mutex.Lock()
	if s.login == nil || !s.Authenticated {
		mutex.Unlock()
		return
	}
	s.PacketCount++
	destSessionID, packetCount, destAddr := s.SessionID, s.PacketCount, s.Addr
	mutex.Unlock()
	sendClientMessageTo("QR2/BATTLEBOT", s, destSessionID, packetCount, destAddr, message, false)
}

// botClientMessage handles a client message a console sent to a battle bot's search ID (SendClientMessage). Only a
// match command from the console the bot reserved counts; everything else is dropped.
func botClientMessage(moduleName string, destSearchID uint64, message []byte) {
	if len(message) < 0x14 || len(message) > 0x94 || !(message[0] == 0xbb && message[1] == 0x49 && message[2] == 0xcc && message[3] == 0x4d) {
		logging.Info(moduleName, "Message for a battle bot's search ID dropped")
		return
	}
	version := int(binary.LittleEndian.Uint32(message[4:8]))
	if version != 90 || int(message[9])+0x14 != len(message) {
		logging.Info(moduleName, "Match command for a battle bot's search ID dropped: bad header")
		return
	}
	senderPid := binary.LittleEndian.Uint32(message[0x10:0x14])
	qr2IP := binary.BigEndian.Uint32(message[0x0C:0x10])
	qr2Port := binary.LittleEndian.Uint16(message[0x0A:0x0C])

	mutex.Lock()
	sender := sessions[(uint64(qr2Port)<<32)|uint64(qr2IP)]
	ok := sender != nil && sender.Authenticated && sender.login != nil && sender.login.DeviceAuthenticated &&
		sender.login.ProfileID == senderPid && sender.Data["dwc_pid"] == strconv.FormatUint(uint64(senderPid), 10)
	var senderSearchID uint64
	var senderAddrIP net.IP
	if ok {
		senderSearchID, senderAddrIP = sender.SearchID, append(net.IP(nil), sender.Addr.IP...)
	}
	mutex.Unlock()
	if !ok {
		logging.Warn(moduleName, "Match command for a battle bot from a console that is not its session; dropped")
		return
	}
	cmd := message[8]
	data, decoded := common.DecodeMatchCommand(cmd, message[0x14:], version)
	if !decoded {
		logging.Warn(moduleName, "Invalid match command for a battle bot; dropped")
		return
	}
	anyoneMu.Lock()
	am := anyoneBySearch[destSearchID]
	anyoneMu.Unlock()
	if am == nil || am.m.Host != senderPid {
		logging.Warn(moduleName, "Match command", aurora.Cyan(cmd), "to a battle bot that has not reserved this console; dropped")
		return
	}
	m := am.m
	pid := strconv.FormatUint(uint64(senderPid), 10)
	switch cmd {
	case common.MatchResvOK:
		if m.State() != battlebot.Reserving {
			return // a repeat
		}
		if data.ResvOK != nil {
			logging.Info(moduleName, "RESV_OK to battle bot (anyone): check", aurora.Cyan(data.ResvOK.ResvCheckValue), "sent",
				aurora.Cyan(am.check), "max", aurora.Cyan(data.ResvOK.MaxPlayers), "new slot", aurora.Cyan(data.ResvOK.ReceiverNewAID))
		}
		if hook := matchCommandHook.Load(); hook != nil {
			(*hook)(pid, cmd)
		}
		var cookie uint32
		for i := 0; i < 8; i++ {
			if c := rand.Uint32(); c != 0 && m.Negotiate(c, senderAddrIP) {
				cookie = c
				break
			}
		}
		if cookie == 0 {
			m.End("no NATNEG cookie")
			return
		}
		go anyonePushCookie(senderSearchID, cookie, m.Bot)
	case common.MatchResvDeny:
		reason := ""
		if data.ResvDeny != nil {
			reason = data.ResvDeny.ReasonString
		}
		m.End("RESV_DENY " + reason)
	case common.MatchResvWait:
		logging.Info(moduleName, "RESV_WAIT to battle bot (anyone) - it reserves again")
	default:
		logging.Info(moduleName, "Match command", aurora.Cyan(cmd), "to a battle bot ignored")
	}
}

// logAnyoneResvFields logs the v90 RESERVATION fields of a real Battle with Anyone guest (no addresses) while the bot
// plays Anyone, so a live test can compare them with the bot's.
func logAnyoneResvFields(moduleName string, d common.MatchCommandData) {
	c := ffcmatch.GetConfig()
	if d.Version != 90 || d.Reservation == nil || !c.BattleBot || !c.BattleBotAnyone {
		return
	}
	r := d.Reservation
	logging.Info(moduleName, "RESERVATION fields (QR2): type", aurora.Cyan(r.MatchType), "unknown", aurora.Cyan(r.Unknown), "friend",
		aurora.Cyan(r.IsFriend), "players", aurora.Cyan(r.LocalPlayerCount), "check", aurora.Cyan(r.ResvCheckValue), "user data bytes",
		aurora.Cyan(len(r.UserData)))
}

// resetAnyoneForTest clears the Anyone state (tests only).
func resetAnyoneForTest() {
	anyoneMu.Lock()
	anyoneBySearch = map[uint64]*anyoneMatch{}
	anyoneSkipLog = map[string]time.Time{}
	anyoneMu.Unlock()
}

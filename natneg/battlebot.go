package natneg

import (
	"strconv"
	"time"

	"wwfc/battlebot"
	"wwfc/logging"
	"wwfc/qr2"
	"wwfc/relay"
	"wwfc/relay/xplay"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 83: NATNEG for a battle bot match (package battlebot). Only the host's console negotiates: the server pushed
// it this cookie in the bot's name after its RESV_OK. When the host's INIT has mapped it, natneg stands in for the
// guest: it adds a guest client that never sends anything, registers the match with the relay (which plays the
// guest), and sends the host CONNECT with the relay's address, resent until the host acks it, exactly as for a
// relayed match between two consoles. The host then pings the relay (answered by relay/natping.go), reports, and
// connects to the relay with GT2.

// qr2 lookups (tests replace them).
var (
	botProfileByAddr = qr2.ProfileIDByAddr
	botGameCodeOf    = qr2.GameCodeOf
)

// botConnect handles a mapped host client of a bot cookie. Expects session.mutex held (handleConnection).
func (session *NATNEGSession) botConnect(moduleName string, host *NATNEGClient, m *battlebot.Match) {
	if session.RelayEndpoint != "" {
		return // already answered (another INIT of the same console)
	}
	r := relay.Default()
	if r == nil {
		logging.Warn(moduleName, "Battle bot match but the relay is not running")
		m.End("relay not running")
		return
	}
	// Only the host's own console may use the cookie: its game socket is its QR2 session's address.
	pid, ok := botProfileByAddr(host.ServerIP)
	if !ok || pid != strconv.FormatUint(uint64(m.Host), 10) {
		logging.Warn(moduleName, "Battle bot cookie used by a console that is not the host; ignored")
		return
	}
	reg := xplay.US
	if botGameCodeOf(pid) == "VDEJ" {
		reg = xplay.JP
	}
	ip := hostIP(host.ServerIP)
	if ip == nil {
		m.End("bad host address")
		return
	}
	if err := r.ExpectBot(session.Cookie, m.Host, ip, reg, m.Bot, m); err != nil {
		logging.Warn(moduleName, "Battle bot cannot play:", err.Error())
		m.End("cannot play: " + err.Error())
		return
	}
	session.RelayEndpoint = r.Endpoint()

	botIndex := byte(1)
	if host.Index == 1 {
		botIndex = 0
	}
	// Never mapped (sendConnectRequests leaves it alone), and its ConnectingIndex is its own so closeSession sends it
	// nothing: it has no address.
	bot := &NATNEGClient{Cookie: session.Cookie, Index: botIndex, ConnectingIndex: botIndex, Result: map[byte]byte{}, GameName: host.GameName}
	session.Clients[botIndex] = bot
	host.ConnectingIndex = botIndex
	host.ConnectAck = false
	logging.Notice(moduleName, battlebot.SeatLabel(m.Bot), aurora.Cyan(m.Bot), "CONNECT to host", aurora.BrightCyan(m.Host), "via the relay")

	endpoint, version := session.RelayEndpoint, session.Version
	fast, slow, fastTries, maxTries := connectResend, connectSlowResend, connectFastTries, connectMaxTries
	go func() {
		for try := 1; try <= maxTries; try++ {
			mutex.RLock()
			open := session.Open
			mutex.RUnlock()
			if !open {
				return
			}
			session.mutex.RLock()
			done := host.ConnectAck || host.ConnectingIndex != botIndex
			if !done {
				bot.sendConnectRequestPacket(natnegConn, host, version, false, endpoint)
			}
			session.mutex.RUnlock()
			if done {
				return
			}
			if try < fastTries {
				time.Sleep(fast)
			} else {
				time.Sleep(slow)
			}
		}
	}()
}

// botReport ends a bot match whose host reported a failed negotiation (it will not connect).
func botReport(cookie uint32, result byte) {
	if result == 1 {
		return
	}
	if m := battlebot.ByCookie(cookie); m != nil {
		m.End("NATNEG failed, result " + strconv.Itoa(int(result)))
	}
}

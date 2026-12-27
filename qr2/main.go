package qr2

import (
	"encoding/binary"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

const (
	QueryRequest            = 0x00
	ChallengeRequest        = 0x01
	EchoRequest             = 0x02
	HeartbeatRequest        = 0x03
	AddErrorRequest         = 0x04
	EchoResponseRequest     = 0x05
	ClientMessageRequest    = 0x06
	ClientMessageAckRequest = 0x07
	KeepAliveRequest        = 0x08
	AvailableRequest        = 0x09
	ClientRegisteredReply   = 0x0A

	// Added by WiiLink
	ClientExploitReply = 0x10
)

var (
	masterConn net.PacketConn
	inShutdown atomic.Bool
	waitGroup  = sync.WaitGroup{}

	// strictIP (code audit of release 2dcfbc3, tier 1 item 2): config.QR2StrictIP, read once at startup like the
	// rest of this package's settings. false (the default) makes setProfileID's UDP-vs-GP IP mismatch check
	// log-only; true makes it reject the claim.
	strictIP bool
)

func StartServer(reload bool) {
	// Get config
	config := common.GetConfig()

	strictIP = config.QR2StrictIP != nil && *config.QR2StrictIP
	if mode, ok := ParseIPCheckMode(config.QR2IPCheck); ok {
		ipCheckMode = mode
	} else {
		logging.Warn("QR2", "Unknown <qr2IPCheck>", aurora.Cyan(config.QR2IPCheck), "- using watch")
		ipCheckMode = IPCheckWatch
	}
	challengeEnforced = !strings.EqualFold(strings.TrimSpace(config.QR2ChallengeCheck), "log")
	logging.Notice("QR2", "IP check:", aurora.Cyan(ipCheckMode), "challenge check enforced:", aurora.Cyan(challengeEnforced))

	address := *config.GameSpyAddress + ":27900"
	// Code audit of release 2dcfbc3, tier 1 item 3: "udp4", not "udp" - DS/Wii WFC clients are IPv4-only, and
	// common.IPFormatToInt (allowPacket/makeLookupAddr/heartbeat/sendChallenge all call it, directly or via
	// addr.String()) panics on an IPv6 address. A dual-stack "udp" socket would accept one and crash the whole
	// backend process; udp4 means one can never reach this code at all.
	conn, err := net.ListenPacket("udp4", address)
	if err != nil {
		panic(err)
	}

	// Connect to database for event logging
	if config.EventReporting.LogToDatabase {
		db := database.Start(config)
		db.RegisterEvents(config, []string{
			"group_created",
			"group_deleted",
			"group_joined",
			"group_left",
			"group_host_changed",
			"natneg_succeeded",
			"natneg_failed",
			"qr2_ip_check", // batch 37: claims from another /24 (watch: would refuse; enforce: refused)
		})
	}

	if config.ResultPairWindowMinutes != nil && *config.ResultPairWindowMinutes > 0 {
		PairWindow = time.Duration(*config.ResultPairWindowMinutes) * time.Minute
	}

	masterConn = conn
	inShutdown.Store(false)

	if reload {
		err := loadSessions()
		if err != nil {
			panic(err)
		}

		logging.Notice("QR2", "Loaded", aurora.Cyan(len(sessions)), "sessions")

		err = loadLogins()
		if err != nil {
			panic(err)
		}

		logging.Notice("QR2", "Loaded", aurora.Cyan(len(logins)), "logins")

		err = loadGroups()
		if err != nil {
			panic(err)
		}

		logging.Notice("QR2", "Loaded", aurora.Cyan(len(groups)), "groups")

		if err := loadPairs(); err != nil {
			logging.Error("QR2", "Failed to load recent pairs:", err)
		}
	}

	waitGroup.Add(1)

	go func() {
		defer waitGroup.Done()

		// Close the listener when the application closes.
		defer func() {
			_ = conn.Close()
		}()
		logging.Notice("QR2", "Listening on", aurora.BrightCyan(address))

		for {
			if inShutdown.Load() {
				return
			}

			buf := make([]byte, 1024)
			n, addr, err := conn.ReadFrom(buf)
			if err != nil || n < 5 {
				continue
			}
			if !allowPacket(*addr.(*net.UDPAddr), buf[:n]) {
				continue
			}

			waitGroup.Add(1)

			go handleConnection(conn, *addr.(*net.UDPAddr), buf, n)
		}
	}()
}

func Shutdown() {
	inShutdown.Store(true)
	common.ShouldNotError(masterConn.Close())
	waitGroup.Wait()

	mutex.Lock()
	defer mutex.Unlock()

	err := saveSessions()
	if err != nil {
		logging.Error("QR2", "Failed to save sessions:", err)
	}

	logging.Notice("QR2", "Saved", aurora.Cyan(len(sessions)), "sessions")

	err = saveLogins()
	if err != nil {
		logging.Error("QR2", "Failed to save logins:", err)
	}

	logging.Notice("QR2", "Saved", aurora.Cyan(len(logins)), "logins")

	err = saveGroups()
	if err != nil {
		logging.Error("QR2", "Failed to save groups:", err)
	}

	logging.Notice("QR2", "Saved", aurora.Cyan(len(groups)), "groups")

	if err := savePairs(); err != nil {
		logging.Error("QR2", "Failed to save recent pairs:", err)
	}
}

func handleConnection(conn net.PacketConn, addr net.UDPAddr, buffer []byte, n int) {
	defer waitGroup.Done()

	moduleName := "QR2:" + addr.String()

	// Audit fix: spawned with `go` per UDP packet - one bad datagram must never take the whole backend down
	// (same pattern as natneg.handleConnection). Registered before touching buffer at all, so it also covers
	// an unexpectedly empty buffer, not just panics further down.
	defer func() {
		if r := recover(); r != nil {
			logging.Error(moduleName, "Recovered from panic:", r)
		}
	}()

	packetType := buffer[0]

	var session *Session
	if packetType != HeartbeatRequest && packetType != AvailableRequest {
		mutex.Lock()

		var ok bool
		session, ok = sessions[makeLookupAddr(addr.String())]
		if !ok {
			mutex.Unlock()
			logging.Error(moduleName, "Cannot find session for this IP address")
			return
		}

		if id := binary.BigEndian.Uint32(buffer[1:5]); id != session.SessionID {
			mutex.Unlock()
			if packetType == ChallengeRequest && startNextSession(moduleName, conn, addr, session, id, buffer[:n]) {
				return
			}
			logging.Info(moduleName, "Another session ID with packet type", aurora.Cyan(packetType), "- ignored") // batch 167
			return
		}

		mutex.Unlock()
	}

	switch packetType {
	case QueryRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("QUERY"))

	case ChallengeRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("CHALLENGE"))

		mutex.Lock()
		challenge, gameName := session.Challenge, session.Data["gamename"]
		mutex.Unlock()
		// Batch 37 (red team S1): only the correct gsmsalg reply authenticates the session (challenge_verify.go;
		// <qr2ChallengeCheck>log</qr2ChallengeCheck> = any reply, as before). The packet must also have arrived from
		// the exact (IP, port) the session is keyed on (makeLookupAddr includes the port). A refused reply changes
		// nothing: the challenge is resent for ~15 s, then the session is dropped.
		if challenge != "" && challengeAccepted(moduleName, gameName, challenge, buffer[:n]) {
			mutex.Lock()
			session.Authenticated = true
			session.claimProfile(moduleName)
			markAuthenticatedSource(addr, session.SessionID)
			sessionID := session.SessionID
			mutex.Unlock()

			_, _ = conn.WriteTo(createResponseHeader(ClientRegisteredReply, sessionID), &addr)
		}

	case EchoRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("ECHO"))

	case HeartbeatRequest:
		// logging.Info(moduleName, "Command:", aurora.Yellow("HEARTBEAT"))
		heartbeat(moduleName, conn, addr, buffer)

	case AddErrorRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("ADDERROR"))

	case EchoResponseRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("ECHO_RESPONSE"))

	case ClientMessageRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("CLIENT_MESSAGE"))
		return

	case ClientMessageAckRequest:
		// logging.Info(moduleName, "Command:", aurora.Yellow("CLIENT_MESSAGE_ACK"))

		// In case ClientExploitReply is lost, this can be checked as well
		// This would be sent either after the payload is downloaded, or the client is already patched
		session.noteExploitReceived()

		// Wake the resend loop only for the message it is waiting on. The DS ack is 07 | instance key (4) | the 4
		// message-key bytes of the client message (ov001 qr2_parse_queryA). A late duplicate ack of an earlier
		// message must not end the resend of the next one.
		if n >= 9 && session.messageAckKey != nil &&
			session.messageAckKey.Load() == 1<<32|uint64(binary.BigEndian.Uint32(buffer[5:9])) {
			session.messageAckWaker.Assert()
		}
		return

	case KeepAliveRequest:
		// logging.Info(moduleName, "Command:", aurora.Yellow("KEEPALIVE"))
		_, _ = conn.WriteTo(createResponseHeader(KeepAliveRequest, 0), &addr)

		mutex.Lock()
		session.LastKeepAlive = time.Now().UTC().Unix()
		mutex.Unlock()
		return

	case AvailableRequest:
		// Expect a null terminated string
		if n-1 < 5 || buffer[n-1] != 0 {
			return
		}

		// Only respond if the game name provided in the packet is valid
		gameName := string(buffer[5 : n-1])
		gameInfo := common.GetGameInfoByName(gameName)

		if gameInfo == nil {
			return
		}

		logging.Info("QR2", "Command:", aurora.Yellow("AVAILABLE"))
		// Sent twice, availableRepeat apart: the AVAILABLE check is the first packet of every login, and a lost
		// reply costs the DS a full resend timeout. The DS acts on the first reply; the copy arrives after that. 7 bytes
		// each, so a spoofed request (>= 7 bytes) gets back at most twice its size.
		reply := createResponseHeader(AvailableRequest, 0)
		_, _ = conn.WriteTo(reply, &addr)
		// A timer, not a sleep: the packet goroutine (and its waitGroup slot) ends now.
		time.AfterFunc(availableRepeat, func() { _, _ = conn.WriteTo(reply, &addr) })
		return

	case ClientRegisteredReply:
		logging.Info(moduleName, "Command:", aurora.Yellow("CLIENT_REGISTERED"))

	case ClientExploitReply:
		logging.Info(moduleName, "Command:", aurora.Yellow("CLIENT_EXPLOIT_ACK"))

		session.noteExploitReceived()

	default:
		logging.Error(moduleName, "Unknown command:", aurora.Yellow(buffer[0]))
		return
	}
}

// availableRepeat is the gap between the two AVAILABLE replies.
var availableRepeat = 100 * time.Millisecond

func createResponseHeader(command byte, sessionId uint32) []byte {
	return binary.BigEndian.AppendUint32([]byte{0xfe, 0xfd, command}, sessionId)
}

// authSources maps the lookup address (ip:port) of every authenticated session to the session ID it
// authenticated with (NET-09). The per-IP bucket is keyed on the UDP source address, which an off-path attacker
// can forge; a datagram from an authenticated session's exact ip:port that carries its session ID skips that bucket,
// so a forged flood cannot drain it for the real client.
var (
	authSourcesMu sync.RWMutex
	authSources   = map[uint64]uint32{}
)

func markAuthenticatedSource(addr net.UDPAddr, sessionID uint32) {
	authSourcesMu.Lock()
	authSources[makeLookupAddr(addr.String())] = sessionID
	authSourcesMu.Unlock()
}

func forgetAuthenticatedSource(addr net.UDPAddr) {
	forgetAuthenticatedLookup(makeLookupAddr(addr.String()))
}

func forgetAuthenticatedLookup(lookupAddr uint64) {
	authSourcesMu.Lock()
	delete(authSources, lookupAddr)
	authSourcesMu.Unlock()
}

// allowPacket applies the per-IP QR2 limit to one datagram (len(buf) >= 5).
func allowPacket(addr net.UDPAddr, buf []byte) bool {
	if len(buf) >= 5 {
		authSourcesMu.RLock()
		sid, ok := authSources[makeLookupAddr(addr.String())]
		authSourcesMu.RUnlock()
		if ok && sid == binary.BigEndian.Uint32(buf[1:5]) {
			return true
		}
	}
	return ffclimit.Allow(ffclimit.QR2Packet, addr.IP.String())
}

package qr2

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"wwfc/common"
	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
	"gvisor.dev/gvisor/pkg/sleep"
)

func printHex(data []byte) string {
	logMsg := ""
	for i := 0; i < len(data); i++ {
		if (i % 32) == 0 {
			logMsg += "\n"
		}
		logMsg += fmt.Sprintf("%02x ", data[i])
	}

	return logMsg
}

// matchCommandHook is told about every RESERVATION / RESV_OK relayed between two QR2 sessions (both profile ids),
// so the server browser can release a held query of a player who is no longer searching.
var matchCommandHook atomic.Pointer[func(pid string, cmd byte)]

// SetMatchCommandHook installs the hook (see matchCommandHook).
func SetMatchCommandHook(f func(pid string, cmd byte)) {
	matchCommandHook.Store(&f)
}

// CallMatchCommandHookForTest calls the installed hook (tests only).
func CallMatchCommandHookForTest(pid string, cmd byte) {
	if hook := matchCommandHook.Load(); hook != nil {
		(*hook)(pid, cmd)
	}
}

// senderApart: the server browser connection a match command came in on has neither the address of the sender's QR2 session nor, in
// the same network, that of its login. false for the server's own messages. Under mutex.
func senderApart(senderIP string, sender *Session) bool {
	if senderIP == "" {
		return false
	}
	ip := senderIP
	if host, _, err := net.SplitHostPort(senderIP); err == nil {
		ip = host
	}
	if ip == sender.Addr.IP.String() {
		return false
	}
	return sender.login == nil || ip != strings.Split(sender.login.GPPublicIP, ":")[0] || !sameNetwork(ip, sender.Addr.IP.String())
}

func SendClientMessage(senderIP string, destSearchID uint64, message []byte) {
	moduleName := "QR2/MSG"

	// Audit fix: called via `go` from both serverbrowser (relaying a client's SendMessage) and the NATNEG
	// cookie-push fallback - one malformed/unexpected message must never take the whole backend down. Note:
	// a panic strictly inside one of this function's own short, non-deferred mutex.Lock()/Unlock() windows
	// below would still leave the global qr2 session mutex held (go-deadlock will log a loud warning after its
	// default 30s timeout rather than hang silently) - recovering here stops the process crash either way, the
	// pre-existing non-deferred locking in this specific function is a separate, narrower residual risk.
	defer func() {
		if r := recover(); r != nil {
			logging.Error(moduleName, "Recovered from panic:", r)
		}
	}()

	var matchData common.MatchCommandData
	var sender *Session
	var receiver *Session

	useSearchID := destSearchID < (1 << 24)
	mutex.Lock()
	if useSearchID && botSearchIDTaken(destSearchID) {
		// Batch 83: a battle bot's seat has no QR2 session (the server plays it); nothing is ever sent there.
		// Batch 84: a Battle with Anyone host's answer to the bot's RESERVATION is handled here.
		mutex.Unlock()
		botClientMessage(moduleName, destSearchID, message)
		return
	}
	if useSearchID {
		receiver = sessionBySearchID[destSearchID]
	} else {
		// It's an IP address, used in some circumstances
		receiver = sessions[destSearchID]
	}

	if receiver == nil || !receiver.Authenticated {
		mutex.Unlock()
		logging.Error(moduleName, "Destination", aurora.Cyan(destSearchID), "does not exist")
		return
	}

	if destPid, ok := receiver.Data["dwc_pid"]; !ok || destPid == "" {
		mutex.Unlock()
		logging.Error(moduleName, "Destination", aurora.Cyan(destSearchID), "has no profile ID")
		return
	}
	deviceAuthenticated := receiver.login != nil && receiver.login.DeviceAuthenticated
	mutex.Unlock()

	if !deviceAuthenticated {
		logging.Error(moduleName, "Destination", aurora.Cyan(destSearchID), "is not device authenticated")
		return
	}

	// Decode and validate the message
	isNatnegPacket := false
	if len(message) >= 2 && bytes.Equal(message[:2], []byte{0xfd, 0xfc}) {
		// Sending natneg cookie
		isNatnegPacket = true
		if len(message) != 0xA {
			logging.Error(moduleName, "Received invalid length NATNEG packet")
			return
		}

		natnegID := binary.LittleEndian.Uint32(message[0x6:0xA])
		moduleName = "QR2/MSG:s" + strconv.FormatUint(uint64(natnegID), 10)
		if senderIP != "" { // "" = the server's own
			link := cookieLink(senderIP, receiver)
			logging.Info(moduleName, "NN cookie link:", link)
			if link != "group" && ffcmatch.GetConfig().NNCookieGroupOnly {
				logging.Notice(moduleName, "NN cookie not passed on")
				return
			}
		}
	} else if len(message) >= 4 && (bytes.Equal(message[:4], []byte{0xbb, 0x49, 0xcc, 0x4d}) || bytes.Equal(message[:4], []byte("SBCM"))) {
		// DWC match command
		if len(message) < 0x14 || len(message) > 0x94 {
			logging.Error(moduleName, "Received invalid length match command packet")
			return
		}

		version := int(binary.LittleEndian.Uint32(message[0x04:0x08]))
		if version != 3 && version != 11 && version != 90 {
			logging.Error(moduleName, "Received invalid match version")
			return
		}

		senderProfileID := binary.LittleEndian.Uint32(message[0x10:0x14])
		moduleName = "QR2/MSG:p" + strconv.FormatUint(uint64(senderProfileID), 10)

		if (int(message[9]) + 0x14) != len(message) {
			logging.Error(moduleName, "Received invalid match command packet header")
			return
		}

		qr2IP := binary.BigEndian.Uint32(message[0x0C:0x10])
		qr2Port := binary.LittleEndian.Uint16(message[0x0A:0x0C])

		// setProfileID expects the global mutex to be held (its invalid-rating
		// branch unlocks and re-locks it around the GP error callback)
		mutex.Lock()
		sender = sessions[(uint64(qr2Port)<<32)|uint64(qr2IP)]
		if sender == nil || !sender.Authenticated {
			mutex.Unlock()
			logging.Error(moduleName, "Session does not exist with QR2 IP and port")
			return
		}

		if !sender.setProfileID(moduleName, strconv.FormatUint(uint64(senderProfileID), 10), strings.Split(senderIP, ":")[0]) {
			mutex.Unlock()
			// Error already logged
			return
		}

		login := sender.login
		apart := senderApart(senderIP, sender)
		mutex.Unlock()
		if apart {
			logging.Warn(moduleName, "Match command: server browser and QR2 addresses differ; refused") // batch 150, 167
			return
		}
		if login == nil || !login.DeviceAuthenticated {
			logging.Error(moduleName, "Sender is not device authenticated")
			return
		}

		mutex.Lock()
		if sender.Data["gamename"] != receiver.Data["gamename"] {
			mutex.Unlock()
			logging.Error(moduleName, "Sender and receiver are not playing the same game")
			return
		}
		mutex.Unlock()

		var ok bool
		matchData, ok = common.DecodeMatchCommand(message[8], message[0x14:], version)
		if !ok {
			logging.Error(moduleName, "Received invalid match command:", aurora.Cyan(printHex(message)))
			return
		}

		if message[8] == common.MatchReservation {
			if matchData.Reservation.HasPublicIP {
				if qr2IP != matchData.Reservation.PublicIP {
					logging.Error(moduleName, "RESERVATION: Public IP mismatch in header and command")
					return
				}

				if qr2Port != matchData.Reservation.PublicPort {
					logging.Error(moduleName, "RESERVATION: Public port mismatch in header and command")
					return
				}
			}

			if version == 90 {
				if matchData.Reservation.LocalPort < 1024 {
					logging.Error(moduleName, "RESERVATION: Local port is reserved")
					return
				}
			}

			if useSearchID {
				matchData.Reservation.PublicIP = uint32(sender.SearchID & 0xffffffff)
				matchData.Reservation.PublicPort = uint16((sender.SearchID >> 32) & 0xffff)
				matchData.Reservation.LocalIP = 0
				matchData.Reservation.LocalPort = 0
			}
		}

		if message[8] == common.MatchResvOK {
			if qr2IP != matchData.ResvOK.PublicIP {
				logging.Error(moduleName, "RESERVATION: Public IP mismatch in header and command")
				return
			}

			if qr2Port != matchData.ResvOK.PublicPort {
				logging.Error(moduleName, "RESERVATION: Public port mismatch in header and command")
				return
			}

			if version == 90 {
				if matchData.ResvOK.LocalPort < 1024 {
					logging.Error(moduleName, "RESV_OK: Local port is reserved")
					return
				}

				if matchData.ResvOK.ProfileID != senderProfileID {
					logging.Error(moduleName, "RESV_OK: Profile ID mismatch in header")
					return
				}
			}

			if useSearchID {
				matchData.ResvOK.PublicIP = uint32(sender.SearchID & 0xffffffff)
				matchData.ResvOK.PublicPort = uint16((sender.SearchID >> 32) & 0xffff)
				matchData.ResvOK.LocalIP = 0
				matchData.ResvOK.LocalPort = 0
			}
		}

		if message[8] == common.MatchTellAddr {
			mutex.Lock()
			if sender.Data["publicip"] != receiver.Data["publicip"] {
				mutex.Unlock()
				logging.Error(moduleName, "TELL_ADDR: Public IP does not match receiver")
				return
			}
			mutex.Unlock()

			if matchData.TellAddr.LocalPort < 1024 {
				logging.Error(moduleName, "TELL_ADDR: Local port is reserved")
				return
			}
		}

		if useSearchID {
			// Convert public IP to search ID
			qr2SearchID := binary.LittleEndian.AppendUint16([]byte{}, uint16((sender.SearchID>>32)&0xffff))
			qr2SearchID = binary.BigEndian.AppendUint32(qr2SearchID, uint32(sender.SearchID&0xffffffff))
			message = append(message[:0x0A], append(qr2SearchID, message[0x10:0x14]...)...)
		} else {
			message = message[:0x14]
		}

		var matchMessage []byte
		matchMessage, ok = common.EncodeMatchCommand(message[8], matchData)
		if !ok || len(matchMessage) > 0x80 {
			logging.Error(moduleName, "Failed to reencode match command:", aurora.Cyan(printHex(message)))
			return
		}

		if len(matchMessage) != 0 {
			message = append(message, matchMessage...)
		}

		if cmd := message[8]; cmd == common.MatchReservation || cmd == common.MatchResvOK {
			if hook := matchCommandHook.Load(); hook != nil {
				mutex.Lock()
				destPid := receiver.Data["dwc_pid"]
				mutex.Unlock()
				(*hook)(destPid, cmd)
				(*hook)(strconv.FormatUint(uint64(senderProfileID), 10), cmd)
			}
		}
	} else {
		logging.Error(moduleName, "Invalid message:", aurora.Cyan(printHex(message)))
		return
	}

	destSessionID, packetCount, destAddr, refused := processClientMessage(moduleName, sender, receiver, message, isNatnegPacket, matchData)
	if refused {
		return
	}
	sendClientMessageTo(moduleName, receiver, destSessionID, packetCount, destAddr, message, true)
}

// cookieLink says how the sender of a NATNEG cookie and its receiver are connected, for the log and nn_cookie_group_only:
// "group" (also when there is a reservation too), "reservation", "session" (a console at the sender's address, neither of
// the two) or "none".
func cookieLink(senderAddr string, receiver *Session) string {
	host, _, err := net.SplitHostPort(senderAddr)
	if err != nil {
		host = senderAddr
	}
	ip := net.ParseIP(host)
	link := "none"
	mutex.Lock()
	defer mutex.Unlock()
	for _, s := range sessions {
		if s == receiver || !s.Authenticated || !s.Addr.IP.Equal(ip) {
			continue
		}
		if s.groupPointer != nil && s.groupPointer == receiver.groupPointer {
			return "group"
		}
		if s.ReservationID != 0 && s.ReservationID == receiver.SearchID || receiver.ReservationID != 0 && receiver.ReservationID == s.SearchID {
			link = "reservation"
		} else if link == "none" {
			link = "session"
		}
	}
	return link
}

// sendClientMessageTo sends one client message to receiver and resends it until acked or clientMessageTimeout; then,
// with kick, the receiver is dropped (a console that stops acking is gone).
func sendClientMessageTo(moduleName string, receiver *Session, destSessionID, packetCount uint32, destAddr net.UDPAddr, message []byte, kick bool) {
	payload := createResponseHeader(ClientMessageRequest, destSessionID)
	payload = append(payload, []byte{0, 0, 0, 0}...)
	binary.BigEndian.PutUint32(payload[len(payload)-4:], packetCount)
	payload = append(payload, message...)

	receiver.messageMutex.Lock()
	defer receiver.messageMutex.Unlock()

	if receiver.login == nil {
		return
	}

	s := sleep.Sleeper{}
	defer s.Done()

	receiver.messageAckWaker.Clear()
	s.AddWaker(receiver.messageAckWaker)
	if ackKey := receiver.messageAckKey; ackKey != nil {
		ackKey.Store(1<<32 | uint64(packetCount))
		defer ackKey.Store(0)
	}

	timeWaker := sleep.Waker{}
	s.AddWaker(&timeWaker)

	// Code audit of release 2dcfbc3, tier 3 ("smaller/cheap" item): the AfterFunc below was never stopped, so
	// every ack received before its 1-second timer fired left that timer (and the goroutine it runs on) alive
	// for up to another second after this function had already returned. One retry-pending timer is tracked
	// here and stopped on every exit path, including the ack-received "default" case below.
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	start := time.Now()
	for {
		timer = time.AfterFunc(clientMessageRetry, func() {
			timeWaker.Assert()
		})

		_, err := masterConn.WriteTo(payload, &destAddr)
		if err != nil {
			logging.Error(moduleName, "Error sending message:", err.Error())
		}

		// Wait for an ack or timeout
		switch s.Fetch(true) {
		case &timeWaker:
			// Give up at the first tick at or past clientMessageTimeout (~10.2 s, up to 34 sends)
			if time.Since(start) < clientMessageTimeout {
				break
			}

			logging.Error(moduleName, "Timed out waiting for ack")
			if !kick {
				return
			}
			// Kick the player
			mutex.Lock()
			login := receiver.login
			receiver.login = nil
			mutex.Unlock()
			if login != nil {
				gpErrorCallback(login.ProfileID, "network_error")
			}
			return

		default:
			return
		}
	}
}

// Client-message resend interval and give-up time. A lost first packet used to cost a full second (live logs:
// 9 of 84 matches lost 1.1-2.8 s between the NATNEG cookie and the exchange). Now resent every 300 ms; the player
// is dropped at the first resend tick at or past clientMessageTimeout: about 10.2 s and up to 34 sends (the old
// 1 s loop: 11 s, 11 sends). A resend is the same packet (same packet count); the DS acks it again and drops the
// repeat (ov001 qr_got_recent_message).
var (
	clientMessageRetry   = 300 * time.Millisecond
	clientMessageTimeout = 10 * time.Second
)

func processClientMessage(moduleName string, sender, receiver *Session, message []byte, isNatnegPacket bool, matchData common.MatchCommandData) (destSessionID uint32, packetCount uint32, destAddr net.UDPAddr, refused bool) {
	mutex.Lock()

	destPid, ok := receiver.Data["dwc_pid"]
	if !ok || destPid == "" {
		destPid = "<UNKNOWN>"
	}

	destSessionID = receiver.SessionID
	packetCount = receiver.PacketCount + 1
	receiver.PacketCount = packetCount
	destAddr = receiver.Addr

	if isNatnegPacket {
		mutex.Unlock()
		cookie := binary.BigEndian.Uint32(message[0x6:0xA])
		markNatnegCookieSent(cookie)
		logging.Notice(moduleName, "Send NN cookie", aurora.Cyan(strconv.FormatUint(uint64(cookie), 16)), "to", aurora.BrightCyan(destPid))
		return
	}
	defer mutex.Unlock()

	cmd := message[8]
	common.LogMatchCommand(moduleName, destPid, cmd, matchData)

	// Batch 176: a RESV_OK the server does not take does not reach the other player either (Fossil Fighters: Champions).
	stop := cmd == common.MatchResvOK && sender.Data["gamename"] == ffcmatch.GameName

	switch cmd {
	case common.MatchReservation:
		logAnyoneResvFields(moduleName, matchData)
		resvError := checkReservationAllowed(moduleName, sender, receiver, matchData.Reservation.MatchType)
		if resvError != "ok" {
			if resvError == "restricted" || resvError == "restricted_join" {
				logging.Error(moduleName, "RESERVATION: Restricted player attempted to join a public match")

				if sender.login != nil && sender.login.Restricted {
					profileId := sender.login.ProfileID

					mutex.Unlock()
					gpErrorCallback(profileId, resvError)
					mutex.Lock()
				}
				if receiver.login != nil && receiver.login.Restricted {
					profileId := receiver.login.ProfileID

					mutex.Unlock()
					gpErrorCallback(profileId, resvError)
					mutex.Lock()
				}
				refused = true // batch 169: it does not reach the other player
			}
			return
		}

		sender.Reservation = matchData
		sender.ReservationID = receiver.SearchID

	case common.MatchResvOK, common.MatchResvDeny, common.MatchResvWait:
		if receiver.ReservationID != sender.SearchID || receiver.Reservation.Reservation == nil {
			logging.Warn(moduleName, "Destination has no reservation with the sender")
			if receiver.groupPointer == nil || receiver.groupPointer != sender.groupPointer {
				refused = stop
				return
			}
			// Allow the message through anyway to avoid a room deadlock
		}

		if receiver.Reservation.Version != matchData.Version {
			logging.Error(moduleName, "Reservation version mismatch")
			refused = stop
			return
		}

		if cmd == common.MatchResvOK {
			// Audit fix: the room-deadlock-avoidance fallthrough above lets a RESV_OK through even when
			// receiver.Reservation.Reservation is nil (no reservation recorded at all, as opposed to one that
			// just doesn't match sender.SearchID) - processResvOK's *receiver.Reservation.Reservation would
			// otherwise be a guaranteed nil pointer dereference. There is nothing to resolve a RESV_OK against
			// in that case, so drop it instead; ResvDeny/ResvWait below never dereference this pointer.
			if receiver.Reservation.Reservation == nil {
				logging.Warn(moduleName, "Dropping RESV_OK: destination has no reservation data")
				refused = stop
				return
			}
			if !processResvOK(moduleName, matchData.Version, *receiver.Reservation.Reservation, *matchData.ResvOK, sender, receiver) {
				refused = stop
				return
			}
			noteAnyoneResvOK(sender, receiver, receiver.Reservation.Reservation.MatchType) // batch 89: ffc_battles row
		} else if receiver.ReservationID == sender.SearchID {
			receiver.ReservationID = 0
		}

	case common.MatchTellAddr:
		processTellAddr(moduleName, sender, receiver)
	}

	return
}

func sendClientExploit(moduleName string, sessionCopy Session) {
	if len(sessionCopy.login.GameCode) != 4 || !common.IsUppercaseAlphanumeric(sessionCopy.login.GameCode) {
		logging.Error(moduleName, "Invalid game code:", aurora.Cyan(sessionCopy.login.GameCode))
		return
	}

	exploit, err := os.ReadFile("payload/sbcm/" + "payload." + sessionCopy.login.GameCode + ".bin")
	if err != nil {
		logging.Error(moduleName, "Error reading exploit file", aurora.Cyan(sessionCopy.login.GameCode), "-", err.Error())
		return
	}

	mutex.Lock()
	session, sessionExists := sessions[makeLookupAddr(sessionCopy.Addr.String())]
	if !sessionExists {
		mutex.Unlock()
		logging.Error(moduleName, "Session not found")
		return
	}

	packetCount := session.PacketCount + 1
	session.PacketCount = packetCount
	mutex.Unlock()

	// Now send the exploit
	payload := createResponseHeader(ClientMessageRequest, sessionCopy.SessionID)
	payload = append(payload, []byte{0, 0, 0, 0}...)
	binary.BigEndian.PutUint32(payload[len(payload)-4:], packetCount)
	payload = append(payload, exploit[0xB:]...)

	go func() {
		// Bounded (upstream WiiLink 5e7014a): a client that never acks would otherwise be resent to forever.
		for i := 0; i < 10; i++ {
			if _, err := masterConn.WriteTo(payload, &sessionCopy.Addr); err != nil {
				logging.Error(moduleName, "Error sending message:", err.Error())
			}

			// Resend the message if no ack after 2 seconds
			time.Sleep(2 * time.Second)

			mutex.Lock()
			session, sessionExists := sessions[makeLookupAddr(sessionCopy.Addr.String())]
			if !sessionExists || session.ExploitReceived || session.login == nil || !session.login.NeedsExploit {
				mutex.Unlock()
				return
			}

			mutex.Unlock()
			logging.Notice(moduleName, "Resending SBCM exploit to DNS patcher client")
		}

		logging.Error(moduleName, "Failed to send SBCM exploit after 10 attempts")
	}()
}

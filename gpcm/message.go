package gpcm

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"wwfc/common"
	"wwfc/ffcmatch"
	"wwfc/ffcplay"
	"wwfc/logging"
	"wwfc/qr2"

	"github.com/logrusorgru/aurora/v3"
)

const (
	resvDenyVer3  = "GPCM3vMAT\x0316"
	resvDenyVer11 = "GPCM11vMAT\x0300000010"
	resvDenyVer90 = "GPCM90vMAT\x03EAAAAA**"

	resvWaitVer3  = "GPCM3vMAT\x04"
	resvWaitVer11 = "GPCM11vMAT\x04"
	resvWaitVer90 = "GPCM90vMAT\x04"
)

func (g *GameSpySession) bestieMessage(command common.GameSpyCommand) {
	// TODO: There are other command values that mean the same thing
	if command.CommandValue != "1" {
		logging.Error(g.ModuleName, "Received unknown bestie message type:", aurora.Cyan(logging.SafeValue(command.CommandValue)))
		return
	}

	strToProfileId := command.OtherValues["t"]
	toProfileId, err := strconv.ParseUint(strToProfileId, 10, 32)
	if err != nil {
		logging.Error(g.ModuleName, "Invalid profile ID string:", aurora.Cyan(logging.SafeValue(strToProfileId)))
		g.replyError(ErrMessage)
		return
	}

	mutex.Lock()
	friends := g.isFriendAuthorized(uint32(toProfileId))
	mutex.Unlock()
	if !friends {
		logging.Error(g.ModuleName, "Destination", aurora.Cyan(toProfileId), "is not even on sender's friend list")
		g.replyError(ErrMessageNotFriends)
		return
	}

	msg, ok := command.OtherValues["msg"]
	if !ok || msg == "" {
		logging.Error(g.ModuleName, "Missing message value")
		g.replyError(ErrMessage)
		return
	}

	// Parse message for security and room tracking purposes
	var version int
	var msgDataIndex int
	var resvDenyMsg string
	var resvWaitMsg string

	if strings.HasPrefix(msg, "GPCM3vMAT") {
		version = 3
		resvDenyMsg = resvDenyVer3
		resvWaitMsg = resvWaitVer3
		msgDataIndex = 9
	} else if strings.HasPrefix(msg, "GPCM11vMAT") {
		// Only used for Brawl
		version = 11
		resvDenyMsg = resvDenyVer11
		resvWaitMsg = resvWaitVer11
		msgDataIndex = 10
	} else if strings.HasPrefix(msg, "GPCM90vMAT") {
		version = 90
		resvDenyMsg = resvDenyVer90
		resvWaitMsg = resvWaitVer90
		msgDataIndex = 10
	} else {
		logging.Error(g.ModuleName, "Invalid message prefix; message:", msg)
		g.replyError(ErrMessage)
		return
	}

	if !g.DeviceAuthenticated {
		logging.Notice(g.ModuleName, "Sender is not device authenticated yet")
		// g.replyError(ErrMessage)
		sendMessageToSessionBuffer("1", uint32(toProfileId), g, resvWaitMsg)
		return
	}

	if len(msg) < msgDataIndex+1 {
		logging.Error(g.ModuleName, "Invalid message length; message:", msg)
		g.replyError(ErrMessage)
		return
	}

	cmd := msg[msgDataIndex]
	msgDataIndex++

	var msgData []byte

	switch version {
	case 3:
		if len(msg) == msgDataIndex {
			break
		}

		for _, stringValue := range strings.Split(msg[msgDataIndex:], "/") {
			intValue, err := strconv.ParseUint(stringValue, 10, 32)
			if err != nil {
				logging.Error(g.ModuleName, "Invalid message value; message:", msg)
				g.replyError(ErrMessage)
				return
			}

			msgData = binary.LittleEndian.AppendUint32(msgData, uint32(intValue))
		}

	case 11:
		if len(msg) == msgDataIndex {
			break
		}

		for _, stringValue := range strings.Split(msg[msgDataIndex:], "/") {
			byteValue, err := hex.DecodeString(stringValue)
			if err != nil || len(byteValue) != 4 {
				logging.Error(g.ModuleName, "Invalid message value; message:", msg)
				g.replyError(ErrMessage)
				return
			}

			msgData = append(msgData, byteValue...)
		}

	case 90:
		if len(msg) == msgDataIndex {
			break
		}

		msgData, err = common.Base64DwcEncoding.DecodeString(msg[msgDataIndex:])
		if err != nil {
			logging.Error(g.ModuleName, "Invalid message base64 data; message:", msg)
			g.replyError(ErrMessage)
			return
		}

	default:
		logging.Error(g.ModuleName, "Invalid message version; message:", msg)
		g.replyError(ErrMessage)
		return
	}

	if len(msgData) > 0x200 || (len(msgData)&3) != 0 {
		logging.Error(g.ModuleName, "Invalid length message data; message:", msg)
		g.replyError(ErrMessage)
		return
	}

	msgMatchData, ok := common.DecodeMatchCommand(cmd, msgData, version)
	common.LogMatchCommand(g.ModuleName, strconv.FormatInt(int64(toProfileId), 10), cmd, msgMatchData)
	if !ok {
		logging.Error(g.ModuleName, "Invalid match command data; message:", msg)
		g.replyError(ErrMessage)
		return
	}

	switch cmd {
	case common.MatchReservation:
		g.QR2IP = uint64(msgMatchData.Reservation.PublicIP) | (uint64(msgMatchData.Reservation.PublicPort) << 32)
		logResvFields(g, msgMatchData)
	case common.MatchResvOK:
		g.QR2IP = uint64(msgMatchData.ResvOK.PublicIP) | (uint64(msgMatchData.ResvOK.PublicPort) << 32)
	}

	if g.isActiveBotFor(uint32(toProfileId)) {
		g.botMatchMessage(cmd, msgMatchData, uint32(toProfileId), resvDenyMsg) // batch 83: the server plays this friend
		return
	}

	if cmd == common.MatchReservation {
		g.holdReservationForHost(uint32(toProfileId))
	}

	mutex.Lock()
	defer mutex.Unlock()

	var toSession *GameSpySession
	if toSession, ok = sessions[uint32(toProfileId)]; !ok || !toSession.LoggedIn {
		logging.Error(g.ModuleName, "Destination", aurora.Cyan(toProfileId), "is not online")
		// g.replyError(ErrMessageFriendOffline)
		sendMessageToSessionBuffer("1", uint32(toProfileId), g, resvDenyMsg)
		return
	}

	if toSession.GameName != g.GameName {
		logging.Error(g.ModuleName, "Destination", aurora.Cyan(toProfileId), "is not playing the same game")
		g.replyError(ErrMessage)
		return
	}

	if !toSession.DeviceAuthenticated {
		logging.Error(g.ModuleName, "Destination", aurora.Cyan(toProfileId), "is not device authenticated")
		sendMessageToSessionBuffer("1", uint32(toProfileId), g, resvDenyMsg)
		return
	}

	ok = true
	switch cmd {
	case common.MatchReservation:
		ok = g.mungeMatchReservation(toSession, &msgMatchData, uint32(toProfileId))

	case common.MatchResvOK, common.MatchResvDeny, common.MatchResvWait:
		ok = g.mungeMatchReservationResult(cmd, toSession, &msgMatchData, uint32(toProfileId))

	case common.MatchTellAddr:
		if g.QR2IP == 0 || toSession.QR2IP == 0 {
			g.dropMatchMessage("TELL_ADDR: missing QR2 IP")
			ok = false
			break
		}

		qr2.ProcessGPTellAddr(g.User.ProfileId, g.QR2IP, toSession.User.ProfileId, toSession.QR2IP)
	}

	if !ok {
		return
	}

	newMsg, ok := common.EncodeMatchCommand(cmd, msgMatchData)
	if !ok || len(newMsg) > 0x200 || (len(newMsg)%4) != 0 {
		logging.Error(g.ModuleName, "Failed to encode match command; message:", msg)
		g.replyError(ErrMessage)
		return
	}

	if cmd == common.MatchReservation {
		g.Reservation = msgMatchData
		g.ReservationPID = uint32(toProfileId)
	}

	var newMsgStr string

	// Re-encode the new message
	switch version {
	case 3:
		newMsgStr = "GPCM3vMAT" + string(cmd)

		for i := 0; i < len(newMsg); i += 4 {
			if i > 0 {
				newMsgStr += "/"
			}

			newMsgStr += strconv.FormatUint(uint64(binary.LittleEndian.Uint32(newMsg[i:])), 10)
		}

	case 11:
		newMsgStr = "GPCM11vMAT" + string(cmd)

		for i := 0; i < len(newMsg); i += 4 {
			if i > 0 {
				newMsgStr += "/"
			}

			newMsgStr += hex.EncodeToString(newMsg[i : i+4])
		}

	case 90:
		newMsgStr = "GPCM90vMAT" + string(cmd) + common.Base64DwcEncoding.EncodeToString(newMsg)
	}

	// Check if this session is on the destination's RecvStatusFromList
	for _, friend := range toSession.RecvStatusFromList {
		if friend == g.User.ProfileId {
			// The destination has already received a status message from the sender, so we can just send the message
			sendMessageToSession("1", g.User.ProfileId, toSession, newMsgStr)
			return
		}
	}

	// Send a dummy status message so the destination will accept a message from the sender
	message := common.CreateGameSpyMessage(common.GameSpyCommand{
		Command:      "bm",
		CommandValue: "100",
		OtherValues: map[string]string{
			"f":   strconv.FormatUint(uint64(g.User.ProfileId), 10),
			"msg": "|s|0|ss||ls||ip|0|p|0|qm|0",
		},
	})

	message += common.CreateGameSpyMessage(common.GameSpyCommand{
		Command:      "bm",
		CommandValue: "1",
		OtherValues: map[string]string{
			"f":   strconv.FormatUint(uint64(g.User.ProfileId), 10),
			"msg": newMsgStr,
		},
	})

	if err := common.SendPacket(ServerName, toSession.ConnIndex, []byte(message)); err != nil {
		logging.Error(g.ModuleName, "Failed to send packet:", err)
	}

	// Append sender's profile ID to dest's RecvStatusFromList
	toSession.RecvStatusFromList = append(toSession.RecvStatusFromList, g.User.ProfileId)

}

func (g *GameSpySession) mungeMatchReservation(toSession *GameSpySession, msgMatchData *common.MatchCommandData, toProfileId uint32) bool {
	if g.QR2IP == 0 {
		g.dropMatchMessage("RESERVATION: missing QR2 IP")
		return false
	}

	// The host's own local address for this pairing isn't known yet at
	// RESERVATION time - it's only reported when it replies with RESV_OK -
	// so there's no way to confirm the two consoles are genuinely on the
	// same LAN here. Always mask to the QR2 search ID and drop the local
	// address; mungeMatchReservationResult is where the real same-LAN check
	// happens, once both sides' self-reported local addresses are known.
	searchId := qr2.GetSearchID(g.QR2IP)
	msgMatchData.Reservation.PublicIP = uint32(searchId & 0xffffffff)
	msgMatchData.Reservation.PublicPort = uint16(searchId >> 32)
	msgMatchData.Reservation.LocalIP = 0
	msgMatchData.Reservation.LocalPort = 0

	if !g.User.Restricted && !toSession.User.Restricted {
		return true
	}

	// Check with QR2 if the room is public or private
	resvError := qr2.CheckGPReservationAllowed(g.QR2IP, g.User.ProfileId, uint32(toProfileId), msgMatchData.Reservation.MatchType)
	if resvError == "ok" {
		return true
	}

	// Figure out which error to return
	if resvError == "restricted" || resvError == "restricted_join" {
		logging.Error(g.ModuleName, "RESERVATION: Restricted user tried to connect to public room")

		// Kick the player(s)
		if g.User.Restricted {
			kickPlayer(g.User.ProfileId, resvError)
		}
		if toSession.User.Restricted {
			kickPlayer(toSession.User.ProfileId, resvError)
		}
	}

	logging.Warn(g.ModuleName, "RESERVATION: Not allowed:", resvError)
	// Otherwise generic error?
	return false
}

func (g *GameSpySession) mungeMatchReservationResult(cmd byte, toSession *GameSpySession, msgMatchData *common.MatchCommandData, toProfileId uint32) bool {
	if toSession.ReservationPID != g.User.ProfileId || toSession.Reservation.Reservation == nil {
		logging.Error(g.ModuleName, "Destination", aurora.Cyan(toProfileId), "has no reservation with the sender")
		if cmd == common.MatchResvOK && g.GameName == ffcGameName { // batch 175: it answers a reservation
			g.dropMatchMessage("RESV_OK without a reservation")
			return false
		}
		// Allow the message through anyway to avoid a room deadlock
	}

	if toSession.Reservation.Version != msgMatchData.Version {
		g.dropMatchMessage("reservation version mismatch")
		return false
	}

	if cmd != common.MatchResvOK {
		if toSession.ReservationPID == g.User.ProfileId {
			toSession.ReservationPID = 0
		}
		return true
	}

	if g.QR2IP == 0 || toSession.QR2IP == 0 {
		g.dropMatchMessage("RESV_OK: missing QR2 IP")
		return false
	}

	if !processGPResvOK(msgMatchData.Version, *toSession.Reservation.Reservation, *msgMatchData.ResvOK, g.QR2IP, g.User.ProfileId, toSession.QR2IP, uint32(toProfileId)) {
		g.dropMatchMessage("RESV_OK: the QR2 sessions do not allow it")
		return false
	}

	// Always run NATNEG for now. There used to be a same-LAN check here that skipped it when both sides' local
	// addresses looked like they shared a /24 - but mungeMatchReservation (the RESERVATION leg, above) already
	// zeroes the sender's own LocalIP before g.Reservation = msgMatchData stores it (the MatchReservation case
	// earlier in this file), so toSession.Reservation.Reservation.LocalIP was always 0 by the time this ran: the
	// check could never see a real address on either side, and so could never trigger. Every pair always used
	// NATNEG regardless - this was unreachable dead code, not a working shortcut, the whole time it existed.
	// Re-enabling a real same-LAN/hairpin-NAT shortcut needs testing against two real consoles on one home
	// network first (human decision, audit 2026-11-30); until then, mask to the search ID unconditionally, the
	// same way mungeMatchReservation already does for the RESERVATION leg.
	searchId := qr2.GetSearchID(g.QR2IP)
	if searchId == 0 {
		g.dropMatchMessage("RESV_OK: no QR2 search ID for " + fmt.Sprintf("%016x", g.QR2IP))
		return false
	}

	msgMatchData.ResvOK.PublicIP = uint32(searchId & 0xffffffff)
	msgMatchData.ResvOK.PublicPort = uint16(searchId >> 32)

	// FFC battle record (ffcplay): this profile accepted toProfileId's RESERVATION.
	if toSession.Reservation.Reservation != nil && toSession.ReservationPID == g.User.ProfileId {
		// Batch 42: same console / same network flags (booleans only; ffc_same_origin.go).
		ffcplay.ReservedWith(g.User.ProfileId, toProfileId, toSession.Reservation.Reservation.MatchType, battleOrigin(g, toSession))
	}
	return true
}

// dropMatchMessage (batch 37): a match message from an honest client that the server cannot relay because of QR2
// state it does not control (the sender's or the other side's QR2 session is gone or has no public address yet, a
// stale reservation). It is dropped with a log line and NO reply: any GP error other than 0x0603/0x0901/0x0B01 makes
// the DS drop its connection (81010 in matchmaking, decomp), while a dropped RESERVATION / RESV_OK is simply resent
// by the game (every 3 s) and the search ends with the normal "no match" if it never gets through. Malformed messages,
// which only a modified client sends, still get the ErrMessage reply.
func (g *GameSpySession) dropMatchMessage(reason string) {
	logging.Warn(g.ModuleName, "Match message dropped (no reply):", reason)
}

// processGPResvOK is qr2.ProcessGPResvOK (a test replaces it).
var processGPResvOK = qr2.ProcessGPResvOK

// reservationHoldGames: games whose guest RESERVATION is held until the host's self-lookup is answered. FFC only
// for now (the live-log evidence is FFC's); other games keep the stock relay.
var reservationHoldGames = map[string]bool{"dental2ds": true}

// reservationHoldMax clamps friend_resv_hold_ms (ffc_match.json; default 0 = no hold, stock). 2 s leaves 1 s of the guest's own 3 s RESERVATION resend timer
// (DWCi_MatchProcess.c:68) for the relay and the network round trip, so a held message never overlaps a resend
// of itself.
var reservationHoldMax = 2000 * time.Millisecond

// qr2 accessors (replaced in tests)
var (
	hostSelfLookupState = qr2.HostSelfLookupState
	waitHostSelfLookup  = qr2.WaitHostSelfLookup
	sharePublicIP       = qr2.SharePublicIP
)

// holdReservationForHost delays relaying a guest's RESERVATION until the host (toProfileId) has had its own
// "dwc_pid = <host>" server-browser lookup answered. Before that the host's DWC replies RESV_WAIT and the guest
// only tries again ~12 s later (live logs, s213 ops item 1: 8/92 friend groups). Bounded by reservationHoldMax;
// on timeout the message is relayed as before. Not held: hosts without a QR2 session (offline or not hosting;
// the hold also ends as soon as the host loses it), and guests sharing the host's public IP (their lookups look
// like the host's own, so the self-lookup cannot be told apart; stock relay). Must be called without the gpcm
// mutex held.
func (g *GameSpySession) holdReservationForHost(toProfileId uint32) {
	if !reservationHoldGames[g.GameName] {
		return
	}
	maxHold := min(time.Duration(ffcmatch.GetConfig().FriendResvHoldMs)*time.Millisecond, reservationHoldMax)
	if maxHold <= 0 {
		return // friend_resv_hold_ms off: stock relay
	}
	if hasSession, done := hostSelfLookupState(toProfileId); !hasSession || done {
		return // offline hosts get their RESV_DENY at once below
	}
	if g.User.ProfileId != 0 && sharePublicIP(g.User.ProfileId, toProfileId) {
		return
	}
	done, waited := waitHostSelfLookup(toProfileId, maxHold)
	if done {
		logging.Notice(g.ModuleName, "RESERVATION to", aurora.Cyan(toProfileId), "held", aurora.Cyan(waited.Round(time.Millisecond).String()), "until the host's self-lookup")
	} else if hasSession, _ := hostSelfLookupState(toProfileId); !hasSession {
		logging.Info(g.ModuleName, "RESERVATION to", aurora.Cyan(toProfileId), "held", aurora.Cyan(waited.Round(time.Millisecond).String()), "- host left its QR2 session, relaying")
	} else {
		logging.Warn(g.ModuleName, "RESERVATION to", aurora.Cyan(toProfileId), "held", aurora.Cyan(waited.Round(time.Millisecond).String()), "- host self-lookup still not answered, relaying anyway")
	}
}

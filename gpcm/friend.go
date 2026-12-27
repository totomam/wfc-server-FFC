package gpcm

import (
	"strconv"
	"strings"
	"wwfc/common"
	"wwfc/ffcplay"
	"wwfc/logging"
	"wwfc/qr2"

	"github.com/logrusorgru/aurora/v3"
)

// maxFriendsPerSession bounds the per-session friend lists (FFC decomp SEC-174). The game sends one addbuddy per saved
// friend at every login; 512 is above any DS game's friend roster.
const maxFriendsPerSession = 512

func removeFromUint32Array(arrayPointer *[]uint32, index int) {
	array := *arrayPointer
	arrayLength := len(array)

	if index < 0 || index >= arrayLength {
		return // Ignore?
	}

	lastIndex := arrayLength - 1

	array[index] = array[lastIndex]
	*arrayPointer = array[:lastIndex]
}

func (g *GameSpySession) isFriendAdded(profileId uint32) bool {
	for _, storedPid := range g.FriendList {
		if storedPid == profileId {
			return true
		}
	}
	return false
}

func (g *GameSpySession) getFriendIndex(profileId uint32) int {
	for i, storedPid := range g.FriendList {
		if storedPid == profileId {
			return i
		}
	}
	return -1
}

func (g *GameSpySession) isFriendAuthorized(profileId uint32) bool {
	for _, storedPid := range g.AuthFriendList {
		if storedPid == profileId {
			return true
		}
	}
	return false
}

func (g *GameSpySession) getAuthorizedFriendIndex(profileId uint32) int {
	for i, storedPid := range g.AuthFriendList {
		if storedPid == profileId {
			return i
		}
	}
	return -1
}

const (
	// addFriendMessage = "\r\n\r\n|signed|00000000000000000000000000000000"

	// Message used by DS games and some Wii games
	bm1AuthMessage = "I have authorized your request to add me to your list"

	logOutMessage = "|s|0|ss|Offline|ls||ip|0|p|0|qm|0"
)

func (g *GameSpySession) isBm1AuthMessageNeeded() bool {
	return g.UnitCode == UnitCodeDS || g.UnitCode == UnitCodeDSAndWii || g.GameName == "jissenpachwii" || g.GameName == "drmariowii" || g.GameName == "pokebattlewii"
}

// Test seams (batch 14): what addFriend and login hand to ffcplay.
var (
	ffcFriendSeen = ffcplay.Friend
	ffcLoginSeen  = ffcplay.Login
	// Batch 37: what HandlePacket hands to ffcplay for every logged-in packet (keepAliveOnly: nothing but "ka").
	ffcCommandSeen = ffcplay.Command
)

func (g *GameSpySession) addFriend(command common.GameSpyCommand) {
	strNewProfileId := command.OtherValues["newprofileid"]
	newProfileId, err := strconv.ParseUint(strNewProfileId, 10, 32)
	if err != nil {
		g.replyError(ErrAddFriend)
		return
	}

	if newProfileId == uint64(g.User.ProfileId) {
		// The player's own friend code is in their save's friend roster, so the DS sends it at every login. Answering
		// with an error (ErrAddFriendBadNew, even non-fatal) made the game drop its GP connection a few seconds later
		// with error 91010, before matchmaking, on every login until the entry is deleted (player report
		// 2026-12-15, melonDS). Ignore it instead, like an add of a friend who is already authorized.
		logging.Warn(g.ModuleName, "Ignored an add of self as friend (own friend code in the roster)")
		return
	}

	fc := common.CalcFriendCodeString(uint32(newProfileId), g.User.GsbrCode[:4])
	logging.Info(g.ModuleName, "Add friend:", aurora.Cyan(strNewProfileId), aurora.Cyan(fc))
	// A Discord link challenge or ownership check (ffcplay): the profile proves it is theirs by adding the one-time
	// friend code. The DS sends this for every roster entry the server doesn't list as a buddy at each login (one-sided:
	// the challenge id is never online, so it stays a friend that never comes online; see FFC.md "Ownership checks").
	ffcFriendSeen(g.User.ProfileId, g.User.UserId, uint32(newProfileId))

	mutex.Lock()
	defer mutex.Unlock()

	if g.isActiveBotFor(uint32(newProfileId)) {
		g.botAddFriend(uint32(newProfileId)) // batch 83: the battle bot accepts at once and is online
		return
	}

	authorized := g.isFriendAuthorized(uint32(newProfileId))
	if !g.User.OpenHost && authorized {
		logging.Info(g.ModuleName, "Attempt to add a friend who is already authorized")
		// This seems to always happen, do we need to return an error?
		// DWC vocally ignores the error anyway, so let's not bother
		// g.replyError(ErrAddFriendAlreadyFriends)
		return
	}

	if !g.isFriendAdded(uint32(newProfileId)) {
		if len(g.FriendList) >= maxFriendsPerSession {
			logging.Error(g.ModuleName, "Friend list full")
			return
		}
		g.FriendList = append(g.FriendList, uint32(newProfileId))
	}

	// Check if destination has added the sender
	newSession, ok := sessions[uint32(newProfileId)]
	if !ok || newSession == nil || !newSession.LoggedIn {
		logging.Info(g.ModuleName, "Destination is not online")
		return
	}

	if newSession.GameName != g.GameName {
		logging.Error(g.ModuleName, "Destination is not playing the same game")
		// g.replyError(ErrAddFriendBadNew)
		return
	}

	if !newSession.User.OpenHost && !newSession.isFriendAdded(g.User.ProfileId) {
		// Not an error, just ignore for now
		logging.Info(g.ModuleName, "Destination has not added sender")
		return
	}

	// Friends are now mutual!
	if !authorized && (len(g.AuthFriendList) >= maxFriendsPerSession || len(newSession.AuthFriendList) >= maxFriendsPerSession) {
		logging.Error(g.ModuleName, "Authorized friend list full")
		return
	}
	if !authorized {
		g.AuthFriendList = append(g.AuthFriendList, uint32(newProfileId))
		newSession.AuthFriendList = append(newSession.AuthFriendList, g.User.ProfileId)
	}

	// Send friend auth message
	sendMessageToSessionBuffer("4", newSession.User.ProfileId, g, "")

	if g.isBm1AuthMessageNeeded() {
		sendMessageToSessionBuffer("1", newSession.User.ProfileId, g, bm1AuthMessage)
	}

	if newSession.isFriendAdded(g.User.ProfileId) && !g.User.OpenHost {
		// If we're open host then this would've been sent already
		sendMessageToSession("4", g.User.ProfileId, newSession, "")

		if newSession.isBm1AuthMessageNeeded() {
			sendMessageToSession("1", g.User.ProfileId, newSession, bm1AuthMessage)
		}

		g.sendFriendStatus(newSession.User.ProfileId)
	}

	newSession.sendFriendStatus(g.User.ProfileId)
}

func (g *GameSpySession) removeFriend(command common.GameSpyCommand) {
	strDelProfileID := command.OtherValues["delprofileid"]
	delProfileID64, err := strconv.ParseUint(strDelProfileID, 10, 32)
	if err != nil {
		logging.Error(g.ModuleName, aurora.Cyan(strDelProfileID), "is not a valid profile id")
		g.replyError(ErrDeleteFriend)
		return
	}
	delProfileID32 := uint32(delProfileID64)

	fc := common.CalcFriendCodeString(delProfileID32, g.User.GsbrCode[:4])
	logging.Info(g.ModuleName, "Remove friend:", aurora.Cyan(strDelProfileID), aurora.Cyan(fc))

	mutex.Lock()
	defer mutex.Unlock()

	if g.isFriendAdded(delProfileID32) {
		delProfileIDIndex := g.getFriendIndex(delProfileID32)
		removeFromUint32Array(&g.FriendList, delProfileIDIndex)
	}

	if !g.User.OpenHost {
		if g.isFriendAuthorized(delProfileID32) {
			delProfileIDIndex := g.getAuthorizedFriendIndex(delProfileID32)
			removeFromUint32Array(&g.AuthFriendList, delProfileIDIndex)
		}

		if session, ok := sessions[delProfileID32]; ok && session.LoggedIn && session.isFriendAuthorized(g.User.ProfileId) {
			// Batch 175: a friendship ends on both sides; adding each other again starts it again.
			removeFromUint32Array(&session.AuthFriendList, session.getAuthorizedFriendIndex(g.User.ProfileId))
			sendMessageToSession("100", g.User.ProfileId, session, logOutMessage)
		}
	}
}

func (g *GameSpySession) authAddFriend(command common.GameSpyCommand) {
	strFromProfileId := command.OtherValues["fromprofileid"]
	fromProfileId, err := strconv.ParseUint(strFromProfileId, 10, 32)
	if err != nil {
		logging.Error(g.ModuleName, "Invalid profile ID string:", aurora.Cyan(logging.SafeValue(strFromProfileId)))
		g.replyError(ErrAuthAddBadFrom)
		return
	}

	mutex.Lock()
	defer mutex.Unlock()

	if !g.isFriendAuthorized(uint32(fromProfileId)) {
		// Batch 37: no reply. ErrAuthAddBadFrom (0x0701) made the DS drop its connection (any GP error but
		// 0x0603/0x0901/0x0B01 does, decomp); an honest console can send this for a friend whose mutual state the
		// server no longer holds (the friend deleted it, reconnected, or the server restarted). An authadd needs no
		// answer, so there is nothing to tell the console.
		logging.Warn(g.ModuleName, "Ignored authadd from", aurora.Cyan(fromProfileId), "(not an authorized friend)")
		return
	}

	g.exchangeFriendStatus(uint32(fromProfileId))
}

func (g *GameSpySession) setStatus(command common.GameSpyCommand) {
	status := command.CommandValue
	logging.Notice(g.ModuleName, "New status:", aurora.BrightMagenta(status))

	statstring, ok := command.OtherValues["statstring"]
	if !ok {
		logging.Warn(g.ModuleName, "Missing statstring")
		statstring = ""
	}

	locstring, ok := command.OtherValues["locstring"]
	if !ok {
		logging.Warn(g.ModuleName, "Missing locstring")
		locstring = ""
	}

	// Fossil Fighters: Champions overflows small stack buffers on long status values (FFC NET-39)
	if g.GameName == ffcGameName {
		statstring, locstring = ffcWireBytes(statstring), ffcWireBytes(locstring) // the game's own bytes (UTF-8 names)
	}
	if g.GameName == ffcGameName && (!ffcDecimal(status, 2) || !ffcStatusValid(statstring, locstring)) {
		logging.Warn(g.ModuleName, "Rejected status with a bad number or statstring/locstring:", aurora.Cyan(statstring), aurora.Cyan(locstring))
		return
	}

	qr2.ProcessGPStatusUpdate(g.User.ProfileId, g.QR2IP, status)
	ffcplay.Status(g.User.ProfileId, status)

	statusMsg := "|s|" + status + "|ss|" + statstring + "|ls|" + locstring + "|ip|0|p|0|qm|0"

	mutex.Lock()
	defer mutex.Unlock()

	if status == "3" && g.User.Restricted {
		logging.Warn(g.ModuleName, "Restricted user searching for public rooms")
		kickPlayer(g.User.ProfileId, "restricted_join")
	}

	g.StatString = statstring
	g.LocString = locstring
	g.Status = statusMsg

	if !g.StatusSet && g.User.OpenHost {
		g.openHostEnabled(false, false)
	}

	g.StatusSet = true

	for _, storedPid := range g.AuthFriendList {
		g.sendFriendStatus(storedPid)
	}

	if status == "6" {
		g.maybeStartBattleBot() // batch 83: hosting a friend battle with a bot as a friend
	}
}

func sendMessageToSession(msgType string, from uint32, session *GameSpySession, msg string) {
	message := common.CreateGameSpyMessage(common.GameSpyCommand{
		Command:      "bm",
		CommandValue: msgType,
		OtherValues: map[string]string{
			"f":   strconv.FormatUint(uint64(from), 10),
			"msg": msg,
		},
	})
	if err := common.SendPacket(ServerName, session.ConnIndex, []byte(message)); err != nil {
		logging.Error("GPCM", "Failed to send packet:", err)
		_ = common.CloseConnection(ServerName, session.ConnIndex)
	}
}

func sendMessageToSessionBuffer(msgType string, from uint32, session *GameSpySession, msg string) {
	session.WriteBuffer += common.CreateGameSpyMessage(common.GameSpyCommand{
		Command:      "bm",
		CommandValue: msgType,
		OtherValues: map[string]string{
			"f":   strconv.FormatUint(uint64(from), 10),
			"msg": msg,
		},
	})
}

func sendMessageToProfileId(msgType string, from uint32, to uint32, msg string) bool {
	if session, ok := sessions[to]; ok && session.LoggedIn {
		sendMessageToSession(msgType, from, session, msg)
		return true
	}

	logging.Info("GPCM", "Destination", aurora.Cyan(to), "from", aurora.Cyan(from), "is not online")
	return false
}

func (g *GameSpySession) sendFriendStatus(profileId uint32) {
	common.MaybeUnused(sendMessageToProfileId)

	if !g.isFriendAuthorized(profileId) {
		return
	}

	if session, ok := sessions[profileId]; ok && session.LoggedIn && session.isFriendAdded(g.User.ProfileId) {
		// Prevent players abusing a stack overflow exploit with the locstring in Mario Kart Wii
		if session.NeedsExploit && strings.HasPrefix(session.GameCode, "RMC") && len(g.LocString) > 0x14 {
			logging.Warn("GPCM", "Blocked message from", aurora.Cyan(g.User.ProfileId), "to", aurora.Cyan(session.User.ProfileId), "due to a stack overflow exploit")
			return
		}

		if !ffcRelayAllowed(session, g) {
			logging.Warn("GPCM", "Blocked status from", aurora.Cyan(g.User.ProfileId), "to", aurora.Cyan(session.User.ProfileId), "(over-long dental2ds status)")
			return
		}

		session.recordStatusSent(g.User.ProfileId)
		sendMessageToSession("100", g.User.ProfileId, session, ffcNameFor(session.GameCode, g.Status))
	}
}

func (g *GameSpySession) exchangeFriendStatus(profileId uint32) {
	if g.isActiveBotFor(profileId) {
		g.sendBotStatusLocked(profileId) // batch 83: the battle bot has no session; its status is fixed
		return
	}
	if session, ok := sessions[profileId]; ok && session.LoggedIn {
		if session.isFriendAdded(g.User.ProfileId) && session.isFriendAuthorized(g.User.ProfileId) {
			if session.NeedsExploit && strings.HasPrefix(session.GameCode, "RMC") && len(g.LocString) > 0x14 {
				logging.Warn("GPCM", "Blocked message from", aurora.Cyan(g.User.ProfileId), "to", aurora.Cyan(session.User.ProfileId), "due to a stack overflow exploit")
				return
			}

			if ffcRelayAllowed(session, g) {
				session.recordStatusSent(g.User.ProfileId)
				sendMessageToSession("100", g.User.ProfileId, session, ffcNameFor(session.GameCode, g.Status))
			}
		}

		if g.isFriendAdded(profileId) && g.isFriendAuthorized(profileId) {
			if g.NeedsExploit && strings.HasPrefix(g.GameCode, "RMC") && len(session.LocString) > 0x14 {
				logging.Warn("GPCM", "Blocked message from", aurora.Cyan(session.User.ProfileId), "to", aurora.Cyan(g.User.ProfileId), "due to a stack overflow exploit")
				return
			}

			if !ffcRelayAllowed(g, session) {
				return
			}

			g.recordStatusSent(profileId)
			sendMessageToSessionBuffer("100", profileId, g, ffcNameFor(g.GameCode, session.Status))
		}
	}
}

func (g *GameSpySession) recordStatusSent(sender uint32) {
	for _, friend := range g.RecvStatusFromList {
		if friend == sender {
			return
		}
	}

	g.RecvStatusFromList = append(g.RecvStatusFromList, sender)
}

func (g *GameSpySession) sendLogoutStatus() {
	mutex.Lock()
	defer mutex.Unlock()

	for _, storedPid := range g.AuthFriendList {
		if session, ok := sessions[storedPid]; ok && session.LoggedIn && session.isFriendAuthorized(g.User.ProfileId) {
			delProfileIDIndex := session.getAuthorizedFriendIndex(g.User.ProfileId)
			removeFromUint32Array(&session.AuthFriendList, delProfileIDIndex)
			sendMessageToSession("100", g.User.ProfileId, session, logOutMessage)
		}
	}
}

func (g *GameSpySession) openHostEnabled(sendStatus bool, lock bool) {
	if lock {
		mutex.Lock()
		defer mutex.Unlock()
	}

	for _, session := range sessions {
		if session.LoggedIn && session.isFriendAdded(g.User.ProfileId) && !session.isFriendAuthorized(g.User.ProfileId) {
			session.AuthFriendList = append(session.AuthFriendList, g.User.ProfileId)
			g.AuthFriendList = append(g.AuthFriendList, session.User.ProfileId)
			sendMessageToSession("4", g.User.ProfileId, session, "")

			if session.isBm1AuthMessageNeeded() {
				sendMessageToSession("1", g.User.ProfileId, session, bm1AuthMessage)
			}

			if sendStatus {
				session.sendFriendStatus(g.User.ProfileId)
			}
		}
	}
}

func (g *GameSpySession) openHostDisabled() {
	mutex.Lock()
	defer mutex.Unlock()

	for _, id := range g.AuthFriendList {
		if g.isFriendAdded(id) {
			return
		}

		delProfileIDIndex := g.getAuthorizedFriendIndex(id)
		removeFromUint32Array(&g.AuthFriendList, delProfileIDIndex)

		if session, ok := sessions[id]; ok && session.LoggedIn && session.isFriendAuthorized(g.User.ProfileId) {
			delProfileIDIndex := session.getAuthorizedFriendIndex(g.User.ProfileId)
			removeFromUint32Array(&session.AuthFriendList, delProfileIDIndex)
			sendMessageToSession("100", g.User.ProfileId, session, logOutMessage)
		}
	}
}

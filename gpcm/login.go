package gpcm

import (
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffccollect"
	"wwfc/ffclimit"
	"wwfc/logging"
	"wwfc/qr2"

	"github.com/logrusorgru/aurora/v3"
)

const (
	UnitCodeDS       = 0
	UnitCodeWii      = 1
	UnitCodeDSAndWii = 0xff
)

type MinimumPayloadVersion struct {
	major byte
	minor int
}

var MinimumPayloadVersions = []MinimumPayloadVersion{
	{
		major: 0,
		minor: 1,
	},
}

func generateResponse(gpcmChallenge, nasChallenge, authToken, clientChallenge string) string {
	hasher := md5.New()
	hasher.Write([]byte(nasChallenge))
	str := hex.EncodeToString(hasher.Sum(nil))
	str += strings.Repeat(" ", 48)
	str += authToken
	str += clientChallenge
	str += gpcmChallenge
	str += hex.EncodeToString(hasher.Sum(nil))

	_hasher := md5.New()
	_hasher.Write([]byte(str))
	return hex.EncodeToString(_hasher.Sum(nil))
}

func generateProof(gpcmChallenge, nasChallenge, authToken, clientChallenge string) string {
	return generateResponse(clientChallenge, nasChallenge, authToken, gpcmChallenge)
}

var msPublicKey = []byte{
	0x00, 0xFD, 0x56, 0x04, 0x18, 0x2C, 0xF1, 0x75, 0x09, 0x21, 0x00, 0xC3, 0x08, 0xAE, 0x48, 0x39,
	0x91, 0x1B, 0x6F, 0x9F, 0xA1, 0xD5, 0x3A, 0x95, 0xAF, 0x08, 0x33, 0x49, 0x47, 0x2B, 0x00, 0x01,
	0x71, 0x31, 0x69, 0xB5, 0x91, 0xFF, 0xD3, 0x0C, 0xBF, 0x73, 0xDA, 0x76, 0x64, 0xBA, 0x8D, 0x0D,
	0xF9, 0x5B, 0x4D, 0x11, 0x04, 0x44, 0x64, 0x35, 0xC0, 0xED, 0xA4, 0x2F,
}

var commonDeviceIds = []uint32{
	0x02000001, // Internal use
	0x0403ac68, // Dolphin default

	// Publicly shared key dumps
	0x02023f0a,
	0x0204cef9, // From RR
	0x038c864b,
	0x040e3f97,
	0x0411bbe5,
	0x04cb7515,
	0x066deb49,
	0x06bcc32d,
	0x06d0437a,
	0x0812f46b,
	0x089120c8,
	0x0a305428, // From RR
	0x0a447b97, // From RR
	0x0a1e97cf, // From RR
	0x0e19d5ed,
	0x0e31482b,
	0x2428a8cb,
	0x247dd10b,
}

func verifySignature(moduleName string, authToken string, signature string) (defaultKey bool, result uint32) {
	result = 0
	defaultKey = false

	sigBytes, err := common.Base64DwcEncoding.DecodeString(signature)
	if err != nil || (len(sigBytes) != 0x144 && len(sigBytes) != 0x148) {
		return
	}

	ngId := sigBytes[0x000:0x004]

	if !allowDefaultDolphinKeys {
		// Skip authentication signature verification for common device IDs (the caller should handle this)
		for _, defaultDeviceId := range commonDeviceIds {
			if binary.BigEndian.Uint32(ngId) == defaultDeviceId {
				if !allowDefaultDolphinKeys {
					logging.Warn(moduleName, "Using default NG device ID")
				}
				result = defaultDeviceId
				defaultKey = true
				return
			}
		}
	}

	ngTimestamp := sigBytes[0x004:0x008]
	caId := sigBytes[0x008:0x00C]
	msId := sigBytes[0x00C:0x010]
	apId := sigBytes[0x010:0x018]
	msSignature := sigBytes[0x018:0x054]
	ngPublicKey := sigBytes[0x054:0x090]
	ngSignature := sigBytes[0x090:0x0CC]
	apPublicKey := sigBytes[0x0CC:0x108]
	apSignature := sigBytes[0x108:0x144]
	apTimestamp := []byte{0, 0, 0, 0}
	if len(sigBytes) == 0x148 {
		apTimestamp = sigBytes[0x144:0x148]
	}

	ngIssuer := fmt.Sprintf("Root-CA%02x%02x%02x%02x-MS%02x%02x%02x%02x", caId[0], caId[1], caId[2], caId[3], msId[0], msId[1], msId[2], msId[3])
	ngName := fmt.Sprintf("NG%02x%02x%02x%02x", ngId[0], ngId[1], ngId[2], ngId[3])

	ngCertBlob := []byte(ngIssuer)
	ngCertBlob = append(ngCertBlob, make([]byte, 0x40-len(ngIssuer))...)
	ngCertBlob = append(ngCertBlob, 0x00, 0x00, 0x00, 0x02)
	ngCertBlob = append(ngCertBlob, []byte(ngName)...)
	ngCertBlob = append(ngCertBlob, make([]byte, 0x40-len(ngName))...)
	ngCertBlob = append(ngCertBlob, ngTimestamp...)
	ngCertBlob = append(ngCertBlob, ngPublicKey...)
	ngCertBlob = append(ngCertBlob, make([]byte, 0x3C)...)
	ngCertBlobHash := sha1.Sum(ngCertBlob)

	if !verifyECDSA(msPublicKey, msSignature, ngCertBlobHash[:]) {
		logging.Error(moduleName, "NG cert verify failed")
		return
	}
	logging.Info(moduleName, "NG cert verified")

	apIssuer := ngIssuer + "-" + ngName
	apName := fmt.Sprintf("AP%02x%02x%02x%02x%02x%02x%02x%02x", apId[0], apId[1], apId[2], apId[3], apId[4], apId[5], apId[6], apId[7])

	apCertBlob := []byte(apIssuer)
	apCertBlob = append(apCertBlob, make([]byte, 0x40-len(apIssuer))...)
	apCertBlob = append(apCertBlob, 0x00, 0x00, 0x00, 0x02)
	apCertBlob = append(apCertBlob, []byte(apName)...)
	apCertBlob = append(apCertBlob, make([]byte, 0x40-len(apName))...)
	apCertBlob = append(apCertBlob, apTimestamp...)
	apCertBlob = append(apCertBlob, apPublicKey...)
	apCertBlob = append(apCertBlob, make([]byte, 0x3C)...)
	apCertBlobHash := sha1.Sum(apCertBlob)

	if !verifyECDSA(ngPublicKey, ngSignature, apCertBlobHash[:]) {
		logging.Error(moduleName, "AP cert verify failed")
		return
	}
	logging.Info(moduleName, "AP cert verified")

	authTokenHash := sha1.Sum([]byte(authToken))
	if !verifyECDSA(apPublicKey, apSignature, authTokenHash[:]) {
		logging.Error(moduleName, "Auth token signature failed")
		return
	}
	logging.Notice(moduleName, "Auth token signature verified; NG ID:", aurora.Cyan(fmt.Sprintf("%08x", ngId)))

	result = binary.BigEndian.Uint32(ngId)
	return
}

func (g *GameSpySession) login(command common.GameSpyCommand) {
	if g.LoggedIn {
		logging.Error(g.ModuleName, "Attempt to login twice")
		g.replyError(ErrLogin)
		return
	}

	if !ffclimit.Allow(ffclimit.GPCMLogin, ffclimit.IPOf(g.RemoteAddr)) {
		g.replyError(ErrLoginConnectionFailed)
		return
	}

	authToken := command.OtherValues["authtoken"]
	if authToken == "" {
		g.replyError(ErrLogin)
		return
	}

	authTokenObj := common.NASAuthToken{}
	err := authTokenObj.Unmarshal(authToken)
	if err != nil {
		logging.Error(g.ModuleName, "Failed to unmarshal auth token:", err)
		if err == common.ErrTokenExpired {
			g.replyError(ErrLoginLoginTicketExpired)
			return
		}
		g.replyError(ErrLogin)
		return
	}

	g.GameName = command.OtherValues["gamename"]
	logging.Info(g.ModuleName, "Game name:", aurora.Cyan(logging.OneLine(g.GameName)))
	g.GameCode = common.NullTerminatedString(authTokenObj.GameCode[:])
	g.Region = authTokenObj.Region
	g.Language = authTokenObj.Lang
	g.ConsoleFriendCode = authTokenObj.ConsoleFriendCode
	g.UnitCode = authTokenObj.UnitCode

	var endianness binary.ByteOrder = binary.LittleEndian
	if g.UnitCode == UnitCodeWii {
		endianness = binary.BigEndian
	}

	g.InGameName = common.UTF16Decode(authTokenObj.InGameScreenName[:], endianness)

	_, payloadVerExists := command.OtherValues["wl:ver"]
	_, signatureExists := command.OtherValues["wl:sig"]
	deviceId := uint32(0)

	if hostPlatform, exists := command.OtherValues["wl:host"]; exists {
		g.HostPlatform = hostPlatform
	} else {
		if g.UnitCode == UnitCodeDS {
			g.HostPlatform = "DS"
		} else {
			g.HostPlatform = "Wii"
		}
	}

	g.LoginInfoSet = true

	logging.Event(
		"received_login_info",
		map[string]any{
			"user_id":      authTokenObj.UserID,
			"game_name":    logging.OneLine(g.GameName),
			"wii_number":   g.ConsoleFriendCode,
			"in_game_name": g.InGameName,
			"unit_code":    g.UnitCode,
			"ip_address":   g.RemoteAddr,
		},
	)

	// Batch 134: the token has the game code and the save of the NAS login; the game name comes with this message.
	saveCode := common.NullTerminatedString(authTokenObj.GsbrCode[:])
	ffc := common.IsFFC(saveCode) || common.IsFFC(g.GameCode)
	if ffc && (g.GameName != ffcGameName || g.UnitCode != UnitCodeDS) {
		logging.Error(g.ModuleName, "Login with game code", aurora.Cyan(g.GameCode), "names another game or unit code:", aurora.Cyan(g.UnitCode))
		g.replyError(ErrLogin)
		return
	}

	expectedUnitCode := common.GetExpectedUnitCode(g.GameName)
	if (g.UnitCode != UnitCodeDS && g.UnitCode != UnitCodeWii) || (g.UnitCode != expectedUnitCode && expectedUnitCode != UnitCodeDSAndWii) {
		logging.Error(g.ModuleName, "Incorrect unit code specified:", aurora.Cyan(g.UnitCode))
		g.replyError(ErrLogin)
		return
	}

	deviceAuth := false
	defaultKey := false
	switch g.UnitCode {
	case UnitCodeDS:
		g.NeedsExploit = common.DoesGameNeedExploit(g.GameName)
		deviceAuth = true

	case UnitCodeWii:
		if !payloadVerExists && !signatureExists {
			// Players using the DNS, need patching using a QR2 exploit
			if !common.DoesGameNeedExploit(g.GameName) {
				logging.Error(g.ModuleName, "Using DNS for incompatible game:", aurora.Cyan(logging.OneLine(g.GameName)))
				g.replyError(GPError{
					ErrorCode:   ErrLogin.ErrorCode,
					ErrorString: "The client is not patched to use WiiLink WFC.",
					Fatal:       true,
				})
				return
			}

			g.NeedsExploit = true
			deviceAuth = false
		} else {
			defaultKey, deviceId = g.verifyExLoginInfo(command, authToken)
			if deviceId == 0 {
				return
			}
			deviceAuth = true
		}

	default:
		logging.Error(g.ModuleName, "Invalid unit code specified:", aurora.Cyan(g.UnitCode))
		g.replyError(ErrLogin)
		return
	}

	nasChallenge := common.NullTerminatedString(authTokenObj.Challenge[:])

	response := generateResponse(g.Challenge, nasChallenge, authToken, command.OtherValues["challenge"])
	if response != command.OtherValues["response"] {
		g.replyError(ErrLogin)
		return
	}

	proof := generateProof(g.Challenge, nasChallenge, command.OtherValues["authtoken"], command.OtherValues["challenge"])

	cmdProfileId := uint32(0)
	if cmdProfileIdStr, exists := command.OtherValues["profileid"]; exists {
		cmdProfileId2, err := strconv.ParseUint(cmdProfileIdStr, 10, 32)
		if err != nil {
			g.replyError(GPError{
				ErrorCode:   ErrLogin.ErrorCode,
				ErrorString: "The provided profile ID is invalid.",
				Fatal:       true,
				WWFCMessage: WWFCMsgUnknownLoginError,
			})
			return
		}

		cmdProfileId = uint32(cmdProfileId2)
	}

	cmdProfileId = g.allowedLoginProfileID(cmdProfileId, ffc)

	if !g.performLoginWithDatabase(authTokenObj.UserID, saveCode, cmdProfileId, defaultKey, deviceId, deviceAuth) {
		return
	}

	if reason, ok := stuckLoginReason(g.User, nil); ok {
		logStuckLogin("GPCM", reason, cmdProfileId, g.User.ProfileId, g.User.PriorProfileId, g.User.UserId, g.GameCode)
	}
	logProfileReturnedMismatch(g.User.UserId, g.User.GsbrCode, cmdProfileId, g.User.ProfileId)
	ffccollect.LoginDone(nasChallenge, g.User.UserId, g.User.ProfileId)

	if g.User.Created {
		logging.Event(
			"profile_created",
			map[string]any{
				"user_id":    g.User.UserId,
				"profile_id": g.User.ProfileId,
				"game_name":  g.GameName,
				"ip_address": g.RemoteAddr,
			},
		)

	}

	g.ModuleName = "GPCM:" + strconv.FormatInt(int64(g.User.ProfileId), 10) + "*"

	// Check to see if a session is already open with this profile ID
	mutex.Lock()
	otherSession, exists := sessions[g.User.ProfileId]
	if exists {
		otherSession.replyError(ErrForcedDisconnect)

		for i := 0; ; i++ {
			mutex.Unlock()
			time.Sleep(300 * time.Millisecond)
			mutex.Lock()

			if _, exists = sessions[g.User.ProfileId]; !exists {
				break
			}

			// Give up after 6 seconds
			if i >= 20 {
				mutex.Unlock()
				logging.Error(g.ModuleName, "Failed to disconnect other session")
				g.replyError(ErrForcedDisconnect)
				return
			}
		}
	}
	// Batch 136: other players' connections read this session once it is in the map, so it is complete before that.
	g.AuthToken = authToken
	g.LoginTicket = common.GPCMLoginTicket{ProfileID: g.User.ProfileId}.Marshal()
	g.SessionKey = rand.Int31n(290000000) + 10000000
	g.DeviceAuthenticated = deviceAuth
	g.LoggedIn = true
	g.ModuleName = "GPCM:" + strconv.FormatInt(int64(g.User.ProfileId), 10)
	sessions[g.User.ProfileId] = g
	mutex.Unlock()

	// Full friend codes are not put in every log tag any more (ops audit 2026-12-02); log it once here.
	logging.Info(g.ModuleName, "Friend code:", common.CalcFriendCodeString(g.User.ProfileId, g.User.GsbrCode[:4]))

	// Batch 47: record this login's network (a keyed hash only) and load the profile's 30-day network history.
	history := recordNetHistory(g.User.ProfileId, g.RemoteAddr)
	mutex.Lock()
	g.NetHistory = history
	mutex.Unlock()

	// Notify QR2 of the login
	qr2.Login(g.User.ProfileId, g.GameCode, g.InGameName, g.ConsoleFriendCode, g.User.GsbrCode[:4], g.RemoteAddr, g.NeedsExploit, g.DeviceAuthenticated, g.User.Restricted)

	replyUserId := g.User.UserId
	if g.UnitCode == UnitCodeDS {
		// Workaround for SDK bug
		replyUserId = 0
	}

	otherValues := map[string]string{
		"sesskey":    strconv.FormatInt(int64(g.SessionKey), 10),
		"proof":      proof,
		"userid":     strconv.FormatUint(replyUserId, 10),
		"profileid":  strconv.FormatUint(uint64(g.User.ProfileId), 10),
		"uniquenick": g.User.UniqueNick,
		"lt":         g.LoginTicket,
		"id":         command.OtherValues["id"],
	}

	if g.GameName == "mariokartwii" {
		if motd, err := GetMessageOfTheDay(); err != nil {
			logging.Info(g.ModuleName, err)
		} else {
			motdUTF16 := utf16.Encode([]rune(motd))
			motdByteArray := common.UTF16ToByteArray(motdUTF16)
			otherValues["wl:motd"] = common.Base64DwcEncoding.EncodeToString(motdByteArray)
		}
	}

	payload := common.CreateGameSpyMessage(common.GameSpyCommand{
		Command:      "lc",
		CommandValue: "2",
		OtherValues:  otherValues,
	})

	if err := common.SendPacket(ServerName, g.ConnIndex, []byte(payload)); err != nil {
		logging.Error("GPCM", "Failed to send login response packet")
		panic(err)
	}

	logging.Event("logged_in", g.loggedInEventData())
	ffccollect.Login(g.RemoteAddr) // daily login count; country total only with <ffcStats><countryDB>
	// Batch 14: an open restore-review ownership check of this profile counts the login (profile ids only, no IP).
	ffcLoginSeen(g.User.ProfileId, cmdProfileId)
	g.presenceOnline()
}

// loggedInEventData is the logged_in event (upstream fields) plus, batch 37, rtt_bucket: the login's TCP round-trip
// time bucket from the frontend (NoteLoginRTT), when known.
func (g *GameSpySession) loggedInEventData() map[string]any {
	data := map[string]any{
		"profile_id":   g.User.ProfileId,
		"game_name":    g.GameName,
		"in_game_name": g.InGameName,
		"ip_address":   g.RemoteAddr,
	}
	if g.LoginRTTBucket != "" {
		data["rtt_bucket"] = g.LoginRTTBucket
	}
	return data
}

// NoteLoginRTT (batch 37): the frontend measured the TCP round-trip time of connection index at its \login\ packet;
// bucket is one of "<50", "50-100", "100-200", "200+" (ms). Anything else is ignored.
func NoteLoginRTT(index uint64, bucket string) {
	switch bucket {
	case "<50", "50-100", "100-200", "200+":
	default:
		return
	}
	mutex.Lock()
	defer mutex.Unlock()
	if session := sessionsByConnIndex[index]; session != nil {
		session.LoginRTTBucket = bucket
	}
}

func (g *GameSpySession) exLogin(command common.GameSpyCommand) {
	if !g.LoggedIn {
		logging.Warn(g.ModuleName, "Ignoring exlogin before login")
		return
	}
	if g.UnitCode == UnitCodeDS {
		logging.Warn(g.ModuleName, "Ignoring exlogin of a DS game") // batch 135: it is for the Wii only
		return
	}

	defaultKey, deviceId := g.verifyExLoginInfo(command, g.AuthToken)
	if deviceId == 0 {
		return
	}

	user := g.User
	if !g.performLoginWithDatabase(user.UserId, user.GsbrCode, 0, defaultKey, deviceId, true) {
		mutex.Lock()
		g.User = user // batch 135: closing the connection takes this profile's session away
		mutex.Unlock()
		return
	}

	g.DeviceAuthenticated = true
	qr2.SetDeviceAuthenticated(g.User.ProfileId)
}

func checkPayloadVersion(payloadVer string) bool {
	verInt, err := strconv.ParseInt(payloadVer, 0, 32)
	if err != nil {
		return false
	}

	major := byte(verInt>>24) & 255
	minor := int(verInt>>12) & 4095
	// beta := verInt & 4095

	for _, v := range MinimumPayloadVersions {
		if v.major == major && minor >= v.minor {
			return true
		}
	}
	return false
}

func (g *GameSpySession) verifyExLoginInfo(command common.GameSpyCommand, authToken string) (defaultKey bool, deviceId uint32) {
	payloadVer, payloadVerExists := command.OtherValues["wl:ver"]
	signature, signatureExists := command.OtherValues["wl:sig"]
	defaultKey = false
	deviceId = 0

	if !payloadVerExists || !checkPayloadVersion(payloadVer) {
		g.replyError(GPError{
			ErrorCode:   ErrLogin.ErrorCode,
			ErrorString: "The payload version is invalid.",
			Fatal:       true,
			WWFCMessage: WWFCMsgPayloadInvalid,
		})
		return
	}

	if !signatureExists {
		g.replyError(GPError{
			ErrorCode:   ErrLogin.ErrorCode,
			ErrorString: "Missing authentication signature.",
			Fatal:       true,
			WWFCMessage: WWFCMsgUnknownLoginError,
		})
		return
	}

	defaultKey, deviceId = verifySignature(g.ModuleName, authToken, signature)
	if deviceId == 0 {
		g.replyError(GPError{
			ErrorCode:   ErrLogin.ErrorCode,
			ErrorString: "The authentication signature is invalid.",
			Fatal:       true,
			WWFCMessage: WWFCMsgUnknownLoginError,
		})
		return
	}

	g.DeviceId = deviceId
	logging.Event(
		"device_authenticated",
		map[string]any{
			"profile_id":      g.User.ProfileId,
			"ng_device_id":    g.DeviceId,
			"payload_version": payloadVer,
		},
	)
	return
}

// ffcProfileIDMismatchReason maps a LoginUserToGPCM error to the "reason" tag on the ffc_profile_id_mismatch
// event (audit 2026-11-30 tier 3 item 8). false means err isn't one of these two causes, so no event is logged.
func ffcProfileIDMismatchReason(err error) (reason string, ok bool) {
	switch err {
	case database.ErrProfileIDInUse:
		return "in_use", true
	case database.ErrReservedProfileIDRange:
		return "reserved_range", true
	default:
		return "", false
	}
}

// logProfileReturnedMismatch (batch 37, data review "error 60000 events"): the login succeeded, but with another
// profile id than the save asked for (the console already has a profile and the requested id is in use or in the
// reserved range, so it could not be moved there). The DS then shows error 60000. One ffc_profile_id_mismatch event
// per such login, reason "returned_other"; the refused logins (in_use, reserved_range) log theirs in
// performLoginWithDatabase, so each 60000 login is counted once. Profile ids, user id and game code only (no IP).
func logProfileReturnedMismatch(userID uint64, gsbrcd string, requested, got uint32) bool {
	if requested == 0 || got == requested {
		return false
	}
	logging.Event("ffc_profile_id_mismatch", map[string]any{
		"user_id": userID, "gsbrcd": common.LogSaveCode(gsbrcd), "requested_profile_id": requested, "returned_profile_id": got, "reason": "returned_other",
	})
	return true
}

func (g *GameSpySession) performLoginWithDatabase(userId uint64, gsbrCode string, profileId uint32, defaultKey bool, deviceId uint32, deviceAuth bool) bool {
	// Get IP address without port
	ipAddress := g.RemoteAddr
	if strings.Contains(ipAddress, ":") {
		ipAddress = ipAddress[:strings.Index(ipAddress, ":")]
	}

	user, err := db.LoginUserToGPCM(userId, gsbrCode, profileId, defaultKey, deviceId, ipAddress, g.InGameName, deviceAuth)
	mutex.Lock()
	g.User = user
	mutex.Unlock()

	if err != nil {
		logging.Error(g.ModuleName, "DB error:", err)

		// Code audit of release 2dcfbc3, tier 3 item 8: the client asked to log in as a specific profile ID
		// (typically a save that remembers an ID from elsewhere) and that ID belongs to someone else, or is out
		// of range - a real-world "error 60000" cause, previously only visible as a generic "DB error" log line
		// above. The err->reason mapping is its own function so it can be unit-tested without a real login
		// attempt against a database.
		if reason, ok := ffcProfileIDMismatchReason(err); ok {
			logging.Event("ffc_profile_id_mismatch", map[string]any{
				"user_id": userId, "gsbrcd": common.LogSaveCode(gsbrCode), "requested_profile_id": profileId, "reason": reason,
			})
		}
		if reason, ok := stuckLoginReason(user, err); ok {
			logStuckLogin("GPCM", reason, profileId, 0, 0, userId, g.GameCode)
		}

		switch err {
		case database.ErrProfileIDInUse:
			g.replyError(GPError{
				ErrorCode:   ErrLogin.ErrorCode,
				ErrorString: "The profile ID is already in use.",
				Fatal:       true,
				WWFCMessage: WWFCMsgProfileIDInUse,
			})
		case database.ErrReservedProfileIDRange:
			g.replyError(GPError{
				ErrorCode:   ErrLogin.ErrorCode,
				ErrorString: "The profile ID is in a reserved range.",
				Fatal:       true,
				WWFCMessage: WWFCMsgProfileIDInvalid,
			})
		case database.ErrDeviceIDMismatch:
			if strings.HasPrefix(g.HostPlatform, "Dolphin") {
				g.replyError(GPError{
					ErrorCode:   ErrLogin.ErrorCode,
					ErrorString: "The device ID does not match the one on record.",
					Fatal:       true,
					WWFCMessage: WWFCMsgConsoleMismatchDolphin,
				})
			} else {
				g.replyError(GPError{
					ErrorCode:   ErrLogin.ErrorCode,
					ErrorString: "The device ID does not match the one on record.",
					Fatal:       true,
					WWFCMessage: WWFCMsgConsoleMismatch,
				})
			}
		case database.ErrProhibitedDeviceID:
			if strings.HasPrefix(g.HostPlatform, "Dolphin") {
				g.replyError(GPError{
					ErrorCode:   ErrLogin.ErrorCode,
					ErrorString: "Prohibited device ID used in signature.",
					Fatal:       true,
					WWFCMessage: WWFCMsgDolphinSetupRequired,
				})
			} else {
				g.replyError(GPError{
					ErrorCode:   ErrLogin.ErrorCode,
					ErrorString: "Prohibited device ID used in signature.",
					Fatal:       true,
					WWFCMessage: WWFCMsgUnknownLoginError,
				})
			}
		case database.ErrProfileBannedTOS:
			g.replyError(GPError{
				ErrorCode:   ErrLogin.ErrorCode,
				ErrorString: "The profile is banned from the service. Reason: " + user.BanReason,
				Fatal:       true,
				WWFCMessage: WWFCMsgProfileBannedTOS,
				Reason:      user.BanReason,
			})
		default:
			g.replyError(GPError{
				ErrorCode:   ErrLogin.ErrorCode,
				ErrorString: "There was an error logging in to the GP backend.",
				Fatal:       true,
				WWFCMessage: WWFCMsgUnknownLoginError,
			})
		}

		return false
	}

	return true
}

func IsLoggedIn(profileID uint32) bool {
	mutex.Lock()
	defer mutex.Unlock()

	session, exists := sessions[profileID]
	return exists && session.LoggedIn
}

// allowedLoginProfileID (batch 99): a DS game never names a profile id at login (none has since 2026-11-05). The server
// would move the save to any free id it names, past every check of the restore page, so it is only logged. ffc: the save is one of this game, whatever the login says.
func (g *GameSpySession) allowedLoginProfileID(requested uint32, ffc bool) uint32 {
	if requested == 0 || g.UnitCode != UnitCodeDS && !ffc {
		return requested
	}
	logging.Warn(g.ModuleName, "Login names profile id", aurora.Cyan(requested), "- ignored for a DS game")
	logging.Event("ffc_login_profile_id_ignored", map[string]any{"requested_profile_id": requested})
	return 0
}

// noteLoginWithoutStatus (batch 97): the console logged in and hung up without ever sending a status. That is what a DS
// showing error 60000 looks like from here: it compares the profile id with the one in its save by itself, right after
// the login. All 14 profiles players had to restore since 2026-12-04 look like this. A working new save hangs up once
// after making its profile too, but it asks for a profile first (batch 145: 3 of 3, and none of the 5 stuck ones).
func (g *GameSpySession) noteLoginWithoutStatus() {
	if g.StatusSet || g.lookedUp || g.GameName != ffcGameName || g.UnitCode != UnitCodeDS {
		return
	}
	logging.Warn(g.ModuleName, "LOGIN-NO-STATUS: profile", aurora.Cyan(g.User.ProfileId), "hung up without a status (error 60000?), new profile:", g.User.Created)
	logging.Event("ffc_login_no_status", map[string]any{"profile_id": g.User.ProfileId, "created": g.User.Created})
}

// stuckLoginReason (ops audit 2026-12-02, review 2026-12-03): a login that leaves a returning player stuck (DS error
// 60000 shapes): the client asked for a profile id that belongs to someone else or is out of range (login refused),
// or the login created a new profile on a console that already has an older one (save presented profile id 0 or an
// unseen game code: a throwaway profile). new_profile_on_console_with_profile is a HINT only: a genuine second player
// (new save) on the same DS logs it too; the log line says so.
func stuckLoginReason(u database.User, err error) (string, bool) {
	switch {
	case err == database.ErrProfileIDInUse:
		return "requested_profile_id_in_use", true
	case err == database.ErrReservedProfileIDRange:
		return "requested_profile_id_reserved", true
	case err == nil && u.Created && u.PriorProfileId != 0:
		return "new_profile_on_console_with_profile", true
	}
	return "", false
}

// logStuckLogin: one Warn line, grep "STUCK-LOGIN". Profile ids, user id and game code only (no IP, no friend code).
func logStuckLogin(module, reason string, requested, got, prior uint32, userID uint64, gamecd string) {
	args := []any{"STUCK-LOGIN:", reason, "requested_profile_id=", requested, "profile_id=", got,
		"prior_profile_id=", prior, "user_id=", userID, "gamecd=", gamecd}
	if reason == "new_profile_on_console_with_profile" {
		args = append(args, "(hint only: a genuine new save on a shared DS logs this too)")
	}
	logging.Warn(module, args...)
}

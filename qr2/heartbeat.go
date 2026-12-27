package qr2

import (
	"encoding/binary"
	"net"
	"strconv"
	"strings"
	"wwfc/common"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// parseHeartbeat splits a HEARTBEAT packet into its session ID, key/value payload and "unknown" values. Keys that
// are empty or start with '+' (server-owned) are dropped. The caller guarantees len(buffer) >= 5.
func parseHeartbeat(buffer []byte) (sessionId uint32, payload map[string]string, unknowns []string) {
	sessionId = binary.BigEndian.Uint32(buffer[1:5])
	values := strings.Split(string(buffer[5:]), "\u0000")

	payload = map[string]string{}
	unknowns = []string{}
	for i := 0; i < len(values)-1; i += 2 {
		if len(values[i]) == 0 || values[i][0] == '+' {
			continue
		}

		if values[i] == "unknown" {
			unknowns = append(unknowns, values[i+1])
			continue
		}

		payload[values[i]] = values[i+1]
	}
	return sessionId, payload, unknowns
}

func heartbeat(moduleName string, conn net.PacketConn, addr net.UDPAddr, buffer []byte) {
	sessionId, payload, unknowns := parseHeartbeat(buffer)

	if payload["dwc_mtype"] != "" {
		logging.Debug(moduleName, "Match type:", aurora.Cyan(payload["dwc_mtype"]))
	}

	if payload["dwc_hoststate"] != "" {
		logging.Debug(moduleName, "Host state:", aurora.Cyan(payload["dwc_hoststate"]))
	}

	realIP, realPort := common.IPFormatToString(addr.String())

	noIP := false
	if ip, ok := payload["publicip"]; !ok || ip == "0" {
		noIP = true
	}

	// A mismatch here used to drop the whole heartbeat, which could strand a
	// session that just has a stale/wrong self-reported address (e.g. NAT
	// remapped mid-session) with no way to recover. The real observed
	// address always wins below regardless, so just note the mismatch and
	// keep going instead of discarding the heartbeat.
	clientEndianness := common.GetExpectedUnitCode(payload["gamename"])
	if !noIP && clientEndianness == ClientBigEndian {
		if payload["publicip"] != realIP || payload["publicport"] != realPort {
			logging.Warn(moduleName, "Public IP mismatch - overwriting with the real address")
		}
	} else if !noIP && clientEndianness == ClientLittleEndian {
		realIPLE, realPortLE := common.IPFormatToStringLE(addr.String())
		if payload["publicip"] != realIPLE || payload["publicport"] != realPortLE {
			logging.Warn(moduleName, "Public IP mismatch - overwriting with the real address")
		}
	}
	// Else it's a cross-compatible game and the endianness is ambiguous

	payload["publicip"] = realIP
	payload["publicport"] = realPort

	lookupAddr := makeLookupAddr(addr.String())

	statechanged, ok := payload["statechanged"]
	if ok && statechanged == "2" {
		mutex.Lock()
		defer mutex.Unlock()
		if s := sessions[lookupAddr]; s != nil && s.SessionID != sessionId {
			logging.Warn(moduleName, "Client session shutdown for another session ID; ignored") // batch 167
			return
		}
		logging.Notice(moduleName, "Client session shutdown")
		removeSession(lookupAddr, true)
		return
	}

	if holdNextSession(moduleName, conn, addr, sessionId, buffer) {
		return
	}

	if ratingError := checkValidRating(moduleName, payload); ratingError != "ok" {
		mutex.Lock()
		session, sessionExists := sessions[lookupAddr]
		if sessionExists && session.login != nil && session.Authenticated {
			profileId := session.login.ProfileID

			mutex.Unlock()
			gpErrorCallback(profileId, ratingError)
			return
		} else {
			// Else don't return and move on, so we can return an error once logged in
			mutex.Unlock()
		}
	}

	session, ok := setSessionData(moduleName, &addr, sessionId, payload)
	if !ok {
		return
	}

	if len(unknowns) > 0 {
		// Try to login using the first unknown as a profile ID
		// This makes it possible to execute the exploit on the client sooner

		mutex.Lock()
		sessionPtr, sessionExists := sessions[lookupAddr]
		if !sessionExists {
			// Review of 975a919: the session vanished between setSessionData's lock and this one. Falling
			// through to *sessionPtr below dereferenced nil while holding the global mutex, and the recover in
			// the caller then left the mutex locked for good.
			mutex.Unlock()
			logging.Error(moduleName, "Session not found")
			return
		}
		if sessionPtr.login == nil {
			profileId := unknowns[0]
			logging.Info(moduleName, "Attempting to use unknown as profile ID", aurora.Cyan(profileId))
			// Code audit of release 2dcfbc3, tier 1 item 2: pass the real UDP source IP, not "" (which used to
			// skip setProfileID's GP-address check entirely - any dwc_pid currently logged in could be claimed
			// from any UDP source).
			sessionPtr.setProfileID(moduleName, profileId, strings.Split(addr.String(), ":")[0])
		}
		session = *sessionPtr
		mutex.Unlock()
	}

	if !session.Authenticated || noIP {
		sendChallenge(conn, addr, session, lookupAddr)
	}

	if login := session.login; !session.ExploitReceived && login != nil && session.login.NeedsExploit {
		// The version of DWC in Mario Kart DS doesn't check matching status
		if (!noIP && statechanged == "1") || login.GameCode == "AMCE" || login.GameCode == "AMCP" || login.GameCode == "AMCJ" {
			logging.Notice(moduleName, "Sending SBCM exploit to DNS patcher client")
			sendClientExploit(moduleName, session)
		}
	}

	mutex.Lock()
	if session.groupPointer != nil {
		if session.groupPointer.server == nil {
			session.groupPointer.findNewServer()
		} else {
			// Update the match type if needed
			session.groupPointer.updateMatchType()
		}
	}
	mutex.Unlock()
}

func checkValidRating(moduleName string, payload map[string]string) string {
	if payload["gamename"] != "mariokartwii" {
		return "ok"
	}

	if public, isBattle := isPublicMatchRegion(payload["rk"]); public {
		// ev and eb values must be in range 1 to 9999
		if ev := payload["ev"]; !isBattle && ev != "" {
			evInt, err := strconv.ParseInt(ev, 10, 16)
			if err != nil || evInt < 1 || evInt > 9999 {
				logging.Error(moduleName, "Invalid ev value:", aurora.Cyan(ev))
				return "invalid_elo"
			}
		} else if eb := payload["eb"]; isBattle && eb != "" {
			ebInt, err := strconv.ParseInt(eb, 10, 16)
			if err != nil || ebInt < 1 || ebInt > 9999 {
				logging.Error(moduleName, "Invalid eb value:", aurora.Cyan(eb))
				return "invalid_elo"
			}
		}
	}
	return "ok"
}

func isPublicMatchRegion(rk string) (bool, bool) {
	if rk == "vs" {
		return true, false
	} else if rk == "bt" {
		return true, true
	} else if len(rk) == 4 && rk[3] >= '0' && rk[3] < '6' {
		if strings.HasPrefix(rk, "vs_") {
			return true, false
		} else if strings.HasPrefix(rk, "bt_") {
			return true, true
		}
	}
	return false, false
}

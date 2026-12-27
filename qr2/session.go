package qr2

import (
	"encoding/gob"
	"maps"
	"math/rand"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"wwfc/common"
	"wwfc/logging"

	"github.com/linkdata/deadlock"
	"github.com/logrusorgru/aurora/v3"
	"gvisor.dev/gvisor/pkg/sleep"
)

const (
	ClientLittleEndian = 0
	ClientBigEndian    = 1
	ClientNoEndian     = 2
)

type Session struct {
	SessionID       uint32
	SearchID        uint64
	Addr            net.UDPAddr
	Challenge       string
	Authenticated   bool
	login           *LoginInfo
	ExploitReceived bool
	LastKeepAlive   int64
	Endianness      byte // Some fields depend on the client's endianness
	Data            map[string]string
	PacketCount     uint32
	Reservation     common.MatchCommandData
	ReservationID   uint64
	messageMutex    *deadlock.Mutex
	messageAckWaker *sleep.Waker
	// messageAckKey holds 1<<32 | the message key (packet count) of the client message SendClientMessage is
	// waiting on, 0 when none: only an ack carrying that key wakes the resend loop.
	messageAckKey *atomic.Uint64
	groupPointer  *Group
	GroupName     string
	// SelfLookupDone: the owner's "dwc_pid = <own pid>" server-browser lookup has been answered with its own
	// entry (NoteSelfLookup). A new session (new match setup) starts false again.
	SelfLookupDone bool
	SelfLookupAt   time.Time    // when SelfLookupDone was set
	next           *nextSession // batch 176: a new session ID that has not answered its challenge yet (next.go)
	nextRunning    bool
	challenging    bool // a challenge resend loop is running for this session (challenge.go)
}

var (
	sessions          = map[uint64]*Session{}
	sessionBySearchID = map[uint64]*Session{}
	mutex             = deadlock.Mutex{}

	// sessionsByIP (code audit of release 2dcfbc3, tier 1 item 6): how many sessions currently exist per client
	// IP (not IP:port - sessions is keyed by the full address, so an attacker spamming heartbeats from many
	// source ports on one IP would otherwise create unbounded session objects, one per port). Kept in step
	// with sessions itself, under the same mutex, everywhere a session is created or removed.
	sessionsByIP = map[string]int{}
)

// maxSessionsPerIP caps concurrent QR2 sessions per client IP - generous enough for several consoles sharing
// one IP (carrier-grade NAT, a hotspot) to each have their own session at once.
const maxSessionsPerIP = 20

// maxSessions caps the sessions of all addresses together; far above any number of players this server can hold.
var maxSessions = 4000

func (session *Session) noteExploitReceived() {
	mutex.Lock()
	defer mutex.Unlock()
	session.ExploitReceived = true
	if session.login != nil {
		session.login.NeedsExploit = false
	}
}

// Remove a session. Expects the global mutex to already be locked. abandonEligible is passed through to
// removeFromGroup - see noteFirstLeave for what it means.
func removeSession(addr uint64, abandonEligible bool) {
	session := sessions[addr]
	if session == nil {
		return
	}

	session.messageAckWaker.Assert()

	if session.groupPointer != nil {
		session.removeFromGroup(abandonEligible)
	}

	if session.login != nil {
		if session.login.session == session { // batch 97: not when it only claimed the profile
			session.login.session = nil
		}
		session.login = nil
	}

	// Delete search ID lookup
	delete(sessionBySearchID, sessions[addr].SearchID)

	delete(sessions, addr)
	forgetAuthenticatedLookup(addr)

	ip := strings.Split(session.Addr.String(), ":")[0]
	sessionsByIP[ip]--
	if sessionsByIP[ip] <= 0 {
		delete(sessionsByIP, ip)
	}
}

// Remove session from group. Expects the global mutex to already be locked. abandonEligible is false when this
// removal isn't really the player leaving a match (challenge timeout, session replacement) - see noteFirstLeave.
func (session *Session) removeFromGroup(abandonEligible bool) {
	if session.groupPointer == nil {
		return
	}

	notePairsOf(session, session.groupPointer)                     // NET-10: a disconnect after grouping still counts
	noteFirstLeave(session, session.groupPointer, abandonEligible) // NET-35: the first leaver of a 2-player FFC match (leave.go)
	delete(session.groupPointer.players, session)

	if len(session.groupPointer.players) == 0 {
		logging.Notice("QR2", "Deleting group", aurora.Cyan(session.groupPointer.GroupName))
		delete(groups, session.groupPointer.GroupName)
		logging.Event(
			"group_deleted",
			map[string]any{
				"dwc_group_id": session.groupPointer.GroupID,
				"group_name":   session.groupPointer.GroupName,
			},
		)
	} else if session.groupPointer.server == session {
		logging.Notice("QR2", "Server down in group", aurora.Cyan(session.groupPointer.GroupName))
		session.groupPointer.findNewServer()
	}

	for player := range session.groupPointer.players {
		delete(player.Data, "+conn_"+session.Data["+joinindex"])
	}

	for field := range session.Data {
		if strings.HasPrefix(field, "+conn_") {
			delete(session.Data, field)
		}
	}

	logging.Event(
		"group_left",
		map[string]any{
			"dwc_group_id": session.groupPointer.GroupID,
			"group_name":   session.groupPointer.GroupName,
			"profile_id":   session.Data["dwc_pid"],
		},
	)

	session.groupPointer = nil
	session.GroupName = ""

}

// Update session data, creating the session if it doesn't exist. Returns a copy of the session data.
func setSessionData(moduleName string, addr net.Addr, sessionId uint32, payload map[string]string) (Session, bool) {
	newPID, newPIDValid := payload["dwc_pid"]
	delete(payload, "dwc_pid")

	lookupAddr := makeLookupAddr(addr.String())

	// Moving into performing operations on the session data, so lock the mutex
	mutex.Lock()
	defer mutex.Unlock()
	session, sessionExists := sessions[lookupAddr]

	if sessionExists && session.Addr.String() != addr.String() {
		logging.Error(moduleName, "Session IP mismatch")
		return Session{}, false
	}

	ip := strings.Split(addr.String(), ":")[0]
	if !sessionExists {
		// Code audit of release 2dcfbc3, tier 1 item 6: refuse a brand new session once this IP already has
		// maxSessionsPerIP of them, before spending anything on it (no Session allocated, no search ID drawn).
		if sessionsByIP[ip] >= maxSessionsPerIP {
			logging.Warn(moduleName, "Too many QR2 sessions from", aurora.Cyan(ip), "- refusing")
			return Session{}, false
		}
		if len(sessions) >= maxSessions && !dropUnprovenSession() {
			return Session{}, false
		}

		session = &Session{
			SessionID:       sessionId,
			Addr:            *addr.(*net.UDPAddr),
			Challenge:       "",
			Authenticated:   false,
			LastKeepAlive:   time.Now().UTC().Unix(),
			Endianness:      ClientNoEndian,
			Data:            payload,
			PacketCount:     0,
			Reservation:     common.MatchCommandData{},
			ReservationID:   0,
			messageMutex:    &deadlock.Mutex{},
			messageAckWaker: &sleep.Waker{},
			messageAckKey:   &atomic.Uint64{},
		}
	}

	// Code audit of release 2dcfbc3, tier 1 item 2: pass the real UDP source IP, not "" (which used to skip
	// setProfileID's GP-address check entirely).
	if newPIDValid && !session.setProfileID(moduleName, newPID, strings.Split(addr.String(), ":")[0]) {
		return Session{}, false
	}

	if !sessionExists {
		logging.Info(moduleName, "Creating session", aurora.Cyan(sessionId).String())

		// Set search ID
		for {
			searchID := uint64(rand.Int63n((1<<24)-1) + 1)
			if _, exists := sessionBySearchID[searchID]; !exists && !botSearchIDTaken(searchID) {
				session.SearchID = searchID
				session.Data["+searchid"] = strconv.FormatUint(searchID, 10)
				sessionBySearchID[searchID] = session
				break
			}
		}

		sessions[lookupAddr] = session
		sessionsByIP[ip]++
		return *session, true
	}

	// Another game has to answer a challenge of its own.
	if was := session.Data["gamename"]; session.Authenticated && was != "" && payload["gamename"] != "" && payload["gamename"] != was {
		logging.Warn(moduleName, "Another game name in a running session; ignored")
		return Session{}, false
	}

	// Save certain fields
	for k, v := range session.Data {
		if k[0] == '+' || k == "dwc_pid" {
			payload[k] = v
		}
	}

	session.Data = payload
	session.LastKeepAlive = time.Now().UTC().Unix()
	session.SessionID = sessionId
	return *session, true
}

// dropUnprovenSession removes one session that has not answered its challenge, to make room. Expects the global mutex to be
// locked. false = there is none.
func dropUnprovenSession() bool {
	for addr, s := range sessions {
		if !s.Authenticated {
			removeSession(addr, false)
			return true
		}
	}
	return false
}

// Set the session's profile ID if it doesn't already exists.
// Returns false if the profile ID is invalid.
// Expects the global mutex to already be locked.
func (session *Session) setProfileID(moduleName string, newPID string, gpcmIP string) bool {
	if oldPID, oldPIDValid := session.Data["dwc_pid"]; oldPIDValid && oldPID != "" {
		if newPID != oldPID {
			logging.Error(moduleName, "New dwc_pid mismatch: new:", aurora.Cyan(newPID), "old:", aurora.Cyan(oldPID))
			return false
		}

		return true
	}

	// Setting a new PID so validate it
	profileID, err := strconv.ParseUint(newPID, 10, 32)
	if err != nil || strconv.FormatUint(profileID, 10) != newPID {
		logging.Error(moduleName, "Invalid dwc_pid value:", aurora.Cyan(newPID))
		return false
	}

	// Check if the public IP matches the one used for the GPCM session
	var gpPublicIP string
	var loginInfo *LoginInfo
	var ok bool
	if loginInfo, ok = logins[uint32(profileID)]; ok {
		gpPublicIP = strings.Split(loginInfo.GPPublicIP, ":")[0]
	} else {
		logging.Error(moduleName, "Provided dwc_pid is not logged in:", aurora.Cyan(newPID))
		return false
	}

	// Code audit of release 2dcfbc3, tier 1 item 2: every caller now passes the real UDP source IP here (it
	// used to be "" from heartbeat.go and setSessionData, which skipped this check entirely - a session could
	// claim any dwc_pid currently logged in over GP/TCP from any UDP source at all). qr2StrictIP (default
	// false) controls whether a mismatch is enforced or just logged: players behind carrier-grade NAT or a
	// hotspot can legitimately have different UDP and TCP public addresses, so this runs log-only first to
	// gauge the false-positive rate before anyone turns on enforcement. gpcmIP == "" still skips the check
	// entirely - defensive fallback for a caller that couldn't determine a source IP at all, not something any
	// current caller does.
	if gpcmIP != "" && gpcmIP != gpPublicIP {
		if strictIP {
			logging.Error(moduleName, "UDP/GP public IP mismatch, rejecting (qr2StrictIP): QR2:", aurora.Cyan(gpcmIP), "GP:", aurora.Cyan(gpPublicIP))
			return false
		}
		// Batch 37 (red team S1): the /24 check, config.xml <qr2IPCheck> off | watch (default) | enforce (ip_check.go).
		if !ipCheckAllows(moduleName, newPID, gpcmIP, gpPublicIP) {
			return false
		}
	}

	// Batch 176: a session at the address of the login is not replaced from a neighbouring address.
	if cur := loginInfo.session; gpcmIP != "" && gpcmIP != gpPublicIP && cur != nil && cur != session && cur.Authenticated &&
		cur.Addr.IP.String() == gpPublicIP && cur.LastKeepAlive >= time.Now().UTC().Unix()-60 {
		logging.Warn(moduleName, "Profile", aurora.Cyan(newPID), "has a session at its login address; claim refused")
		return false
	}

	if ratingError := checkValidRating(moduleName, session.Data); ratingError != "ok" {
		if session.Authenticated { // nothing is proven before
			go gpErrorCallback(loginInfo.ProfileID, ratingError)
		}
		return false
	}

	session.login = loginInfo

	// Batch 97: a session that has answered its challenge keeps the profile until the new one has answered its own
	// (claimProfile, from the challenge reply).
	claimOnly := loginInfo.session != nil && loginInfo.session != session && loginInfo.session.Authenticated && !session.Authenticated

	// Constraint: only one session can exist with a given profile ID
	if loginInfo.session != nil && !claimOnly {
		logging.Notice(moduleName, "Removing outdated session", aurora.BrightCyan(loginInfo.session.Addr.String()), "with PID", aurora.Cyan(newPID))
		// A session replacement (the same profile reconnecting), not the player leaving a match.
		removeSession(makeLookupAddr(loginInfo.session.Addr.String()), false)
	}

	if claimOnly {
		loginInfo.claim = session
	} else {
		loginInfo.session, loginInfo.claim = session, nil
	}

	if loginInfo.DeviceAuthenticated {
		session.Data["+deviceauth"] = "1"
	} else {
		session.Data["+deviceauth"] = "0"
	}

	session.Data["+gppublicip"], _ = common.IPFormatToString(gpPublicIP)
	session.Data["+fcgameid"] = loginInfo.FriendKeyGame

	session.Data["dwc_pid"] = newPID
	logging.Notice(moduleName, "Opened session with PID", aurora.Cyan(newPID))

	return true
}

// claimProfile gives a session that has just answered its challenge the profile it claimed (see claimOnly in
// setProfileID), in place of the older session. Expects the global mutex to already be locked.
func (session *Session) claimProfile(moduleName string) {
	login := session.login
	if login == nil || login.session == session || logins[login.ProfileID] != login {
		return
	}
	if old := login.session; old != nil {
		logging.Notice(moduleName, "Removing outdated session", aurora.BrightCyan(old.Addr.String()), "with PID", aurora.Cyan(login.ProfileID))
		removeSession(makeLookupAddr(old.Addr.String()), false)
	}
	login.session, login.claim = session, nil
}

func makeLookupAddr(addr string) uint64 {
	ip, port := common.IPFormatToInt(addr)
	return (uint64(port) << 32) | uint64(uint32(ip))
}

// Get a copy of the list of servers
func GetSessionServers() []map[string]string {
	var servers []map[string]string
	var unreachable []uint64
	currentTime := time.Now().UTC().Unix()

	mutex.Lock()
	defer mutex.Unlock()
	for sessionAddr, session := range sessions {
		// If the last keep alive was over a minute ago then consider the server unreachable
		if session.LastKeepAlive < currentTime-60 {
			// Code audit of release 2dcfbc3, tier 1 item 6: a session that never completed the QR2 challenge
			// has no real player waiting on it - reap it after a couple of minutes of silence rather than the
			// full hour given to an authenticated session, which might just be between matches.
			reapAfter := int64(60 * 60)
			if !session.Authenticated {
				reapAfter = int64(2 * 60)
			}
			if session.LastKeepAlive < currentTime-reapAfter {
				unreachable = append(unreachable, sessionAddr)
			}
			continue
		}

		if !session.Authenticated {
			continue
		}

		// Copy under the mutex: callers iterate the result after it is released
		// while heartbeats and SetDeviceAuthenticated keep writing session.Data
		servers = append(servers, maps.Clone(session.Data))
	}

	// Remove unreachable sessions
	for _, sessionAddr := range unreachable {
		logging.Notice("QR2", "Removing unreachable session", aurora.BrightCyan(sessions[sessionAddr].Addr.String()))
		removeSession(sessionAddr, true)
	}

	return servers
}

func GetSearchID(addr uint64) uint64 {
	mutex.Lock()
	defer mutex.Unlock()

	if session := sessions[addr]; session != nil {
		return session.SearchID
	}

	return 0
}

// Save the sessions to a file. Expects the mutex to be locked.
func saveSessions() error {
	file, err := os.OpenFile("state/qr2_sessions.gob", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600) // batch 47: session state holds addresses; owner-only
	if err != nil {
		return err
	}
	defer func() {
		common.ShouldNotError(file.Close())
	}()

	encoder := gob.NewEncoder(file)
	return encoder.Encode(sessions)
}

// Load the sessions from a file. Expects the mutex to be locked.
func loadSessions() error {
	file, err := os.Open("state/qr2_sessions.gob")
	if err != nil {
		return err
	}
	defer func() {
		common.ShouldNotError(file.Close())
	}()

	decoder := gob.NewDecoder(file)
	err = decoder.Decode(&sessions)
	if err != nil {
		return err
	}

	for _, session := range sessions {
		if session.SearchID != 0 {
			sessionBySearchID[session.SearchID] = session
		}

		session.messageMutex = &deadlock.Mutex{}
		session.messageAckWaker = &sleep.Waker{}
		session.messageAckKey = &atomic.Uint64{}
		session.groupPointer = nil
		session.login = nil
		if session.Authenticated {
			markAuthenticatedSource(session.Addr, session.SessionID)
		}

		// Review of 975a919: rebuild the per-IP count too. Without it every restored session counts as zero,
		// so removeSession drives the count negative (then deletes it) and the cap is off by the number of
		// sessions restored for that IP.
		sessionsByIP[strings.Split(session.Addr.String(), ":")[0]]++
	}

	return nil
}

// ProfileIDByAddr returns the dwc_pid of the QR2 session at the public "a.b.c.d:port" address (the NATNEG
// client's ServerIP; same lookup as ProcessNATNEGReport). Used by natneg's same-home pair memory.
func ProfileIDByAddr(addr string) (string, bool) {
	mutex.Lock()
	defer mutex.Unlock()
	s := sessions[makeLookupAddr(addr)]
	if s == nil || s.Data["dwc_pid"] == "" {
		return "", false
	}
	return s.Data["dwc_pid"], true
}

// MatchTypeByAddr returns the dwc_mtype last heartbeated by the QR2 session at the public "a.b.c.d:port" address
// (same lookup as ProfileIDByAddr). Used by natneg's same-home logic to tell Battle with Anyone (dwc_mtype 0/1,
// nas/dls_result.go's "ranked") from a friend match (dwc_mtype 2/3, "private") before touching a pair's
// addresses. ok is false when the session is gone or has never reported a match type.
func MatchTypeByAddr(addr string) (mtype string, ok bool) {
	mutex.Lock()
	defer mutex.Unlock()
	s := sessions[makeLookupAddr(addr)]
	if s == nil || s.Data["dwc_mtype"] == "" {
		return "", false
	}
	return s.Data["dwc_mtype"], true
}

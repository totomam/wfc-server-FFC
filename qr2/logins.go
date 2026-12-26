package qr2

import (
	"encoding/gob"
	"net"
	"os"
	"strconv"
	"strings"
	"wwfc/common"
)

type LoginInfo struct {
	ProfileID           uint32
	GameCode            string
	InGameName          string
	ConsoleFriendCode   uint64
	FriendKeyGame       string
	GPPublicIP          string
	NeedsExploit        bool
	DeviceAuthenticated bool
	Restricted          bool
	session             *Session
	claim               *Session // batch 151: a newer session that has not answered its challenge yet (claimOnly in setProfileID)
}

var logins = map[uint32]*LoginInfo{}

func Login(profileID uint32, gameCode string, inGameName string, consoleFriendCode uint64, fcGame string, publicIP string, needsExploit bool, deviceAuthenticated bool, restricted bool) {
	mutex.Lock()
	defer mutex.Unlock()

	logins[profileID] = &LoginInfo{
		ProfileID:           profileID,
		GameCode:            gameCode,
		InGameName:          inGameName,
		ConsoleFriendCode:   consoleFriendCode,
		FriendKeyGame:       fcGame,
		GPPublicIP:          publicIP,
		NeedsExploit:        needsExploit,
		DeviceAuthenticated: deviceAuthenticated,
		Restricted:          restricted,
		session:             nil,
	}
}

func SetDeviceAuthenticated(profileID uint32) {
	mutex.Lock()
	defer mutex.Unlock()

	if login, exists := logins[profileID]; exists {
		login.DeviceAuthenticated = true
		if login.session != nil {
			login.session.Data["+deviceauth"] = "1"
		}
	}
}

func Logout(profileID uint32) {
	mutex.Lock()
	defer mutex.Unlock()

	// Delete login's session
	if login, exists := logins[profileID]; exists {
		if login.session != nil {
			removeSession(makeLookupAddr(login.session.Addr.String()), true)
		}
	}

	delete(logins, profileID)
}

// Save logins to a file. Expects the mutex to be locked.
func saveLogins() error {
	file, err := os.OpenFile("state/qr2_logins.gob", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600) // batch 47: session state holds addresses; owner-only
	if err != nil {
		return err
	}
	defer func() {
		common.ShouldNotError(file.Close())
	}()

	encoder := gob.NewEncoder(file)
	return encoder.Encode(logins)
}

// Load logins from a file. Expects the mutex to be locked, and the sessions to already be loaded.
func loadLogins() error {
	file, err := os.Open("state/qr2_logins.gob")
	if err != nil {
		return err
	}
	defer func() {
		common.ShouldNotError(file.Close())
	}()

	decoder := gob.NewDecoder(file)
	err = decoder.Decode(&logins)
	if err != nil {
		return err
	}

	for _, session := range sessions {
		dwcPid := session.Data["dwc_pid"]
		if dwcPid == "" {
			continue
		}

		profileID, err := strconv.ParseUint(dwcPid, 10, 32)
		if err != nil {
			continue
		}

		if login, exists := logins[uint32(profileID)]; exists {
			if login.session == nil || session.Authenticated { // batch 98: a claim not yet proven does not win
				login.session = session
			}
			session.login = login
		}
	}

	return nil
}

// GameCodeOf returns the login game code of a profile ("" if not logged in). Used by ffcmatch region preference.
func GameCodeOf(pid string) string {
	id, err := strconv.ParseUint(pid, 10, 32)
	if err != nil {
		return ""
	}
	mutex.Lock()
	defer mutex.Unlock()
	if login, ok := logins[uint32(id)]; ok {
		return login.GameCode
	}
	return ""
}

// GetSessionDataByProfileID returns a copy of the QR2 session data for a
// logged-in profile, if it has one - regardless of whether that session has
// finished QR2 challenge authentication yet. A profile's login (and its
// session link) exists as soon as its first heartbeat carrying dwc_pid is
// processed; waiting for GetSessionServers' Authenticated filter instead
// meant a dwc_pid= self lookup could sit blocked for the whole challenge
// window before a client could find its own listing.
func GetSessionDataByProfileID(pid uint32) (map[string]string, bool) {
	mutex.Lock()
	defer mutex.Unlock()

	login, ok := logins[pid]
	if !ok || login.session == nil {
		return nil, false
	}

	data := make(map[string]string, len(login.session.Data))
	for k, v := range login.session.Data {
		data[k] = v
	}

	return data, true
}

// FromProfileNetwork: address ("ip:port") is in the network of the profile's login. false when it is not logged in.
func FromProfileNetwork(address, pid string) bool {
	id, ok := ParseProfileID(pid)
	if !ok {
		return false
	}
	mutex.Lock()
	defer mutex.Unlock()
	login := logins[id]
	return login != nil && sameNetwork(strings.Split(address, ":")[0], strings.Split(login.GPPublicIP, ":")[0])
}

// HasConsoleAt: a session that has answered its challenge has this address (any port).
func HasConsoleAt(ip net.IP) bool {
	mutex.Lock()
	defer mutex.Unlock()
	for _, s := range sessions {
		if s.Authenticated && s.Addr.IP.Equal(ip) {
			return true
		}
	}
	return false
}

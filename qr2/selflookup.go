package qr2

import (
	"strconv"
	"time"
	"wwfc/common"
	"wwfc/ffchold"
)

// Host self-lookup tracking (s213, ops item 1).
//
// A DWC host looks itself up on the server browser ("dwc_pid = <own pid>") after it registers its QR2 session.
// Until that lookup has come back with its own entry, the host answers a guest's GPCM RESERVATION with RESV_WAIT,
// and the guest only retries ~12 s later. The server browser records each successful self-lookup here, and GPCM
// can hold a guest's RESERVATION for a moment until the host is ready (WaitHostSelfLookup).

// NoteSelfLookup records that profile pid's self-lookup was answered with its own entry.
func NoteSelfLookup(pid uint32) {
	mutex.Lock()
	defer mutex.Unlock()
	if login, ok := logins[pid]; ok && login.session != nil {
		login.session.SelfLookupDone = true
		login.session.SelfLookupAt = time.Now()
	}
}

// SelfLookupGrace: a RESERVATION is relayed this long after the host's self-lookup answer was sent, not at the
// same instant. The answer travels on the host's server-browser connection, the RESERVATION on its GP connection;
// the margin makes sure the DS has handled the answer (and left state 0x16, where every RESERVATION gets
// RESV_WAIT) before the RESERVATION arrives.
var SelfLookupGrace = 100 * time.Millisecond

// SessionAuthState reports whether pid has a QR2 session and whether that session has answered the QR2 challenge
// (qr2/main.go ChallengeRequest). The challenge carries the DS's public address, so once it is answered the DS's
// public-address callback has run and it can recognise its own server-browser entry.
func SessionAuthState(pid uint32) (hasSession, authenticated bool) {
	mutex.Lock()
	defer mutex.Unlock()
	login, ok := logins[pid]
	if !ok || login.session == nil {
		return false, false
	}
	// Batch 151: the console has opened a new session and the old one is still there (its shutdown got lost). The console doesn't
	// recognise the old entry, so its self-lookup waits for the new one.
	if c := login.claim; c != nil && !c.Authenticated && sessions[makeLookupAddr(c.Addr.String())] == c {
		return true, false
	}
	return true, login.session.Authenticated
}

// NoteSelfLookupFrom records a "dwc_pid = <pid>" lookup answered to a caller at callerIP (decimal string, the
// session "publicip" format) as pid's own self-lookup only when the caller can only be pid itself: callerIP is
// one of pid's own addresses (its QR2 public IP or its GP login IP) and no other logged-in profile uses that
// public IP, and only once pid's QR2 session is authenticated (before that the DS does not know its own public
// address, ignores the answer and asks again 4 s later; MATCH_TEST.md bug A). A guest behind the same public IP as its host (same household / carrier NAT) looks exactly like the
// host on the server browser, so such lookups are not recorded (the RESERVATION hold skips those pairs, see
// SharePublicIP). Returns whether it was recorded.
func NoteSelfLookupFrom(pid uint32, callerIP string) bool {
	if callerIP == "" {
		return false
	}
	mutex.Lock()
	defer mutex.Unlock()
	login, ok := logins[pid]
	if !ok || login.session == nil || !login.session.Authenticated {
		return false
	}
	if login.session.Data["publicip"] != callerIP && gpIPOf(login) != callerIP {
		return false
	}
	if ipUsedByOther(pid, callerIP) {
		return false
	}
	login.session.SelfLookupDone = true
	login.session.SelfLookupAt = time.Now()
	return true
}

// ipUsedByOther reports whether a logged-in profile other than pid uses ip (decimal "publicip" format) as its GP
// login IP or its QR2 public IP. Caller holds mutex.
func ipUsedByOther(pid uint32, ip string) bool {
	if ip == "" {
		return false
	}
	for otherPid, other := range logins {
		if otherPid == pid {
			continue
		}
		if gpIPOf(other) == ip || (other.session != nil && other.session.Data["publicip"] == ip) {
			return true
		}
	}
	return false
}

// HostIPShared reports whether another logged-in profile shares one of pid's public IPs (two DSes at home,
// carrier NAT). Then pid's self-lookup can never be recorded (NoteSelfLookupFrom cannot tell who asked), so a
// RESERVATION to pid is not held for it: holding would only add the full wait to every guest, on any IP.
func HostIPShared(pid uint32) bool {
	mutex.Lock()
	defer mutex.Unlock()
	login, ok := logins[pid]
	if !ok {
		return false
	}
	if ipUsedByOther(pid, gpIPOf(login)) {
		return true
	}
	return login.session != nil && ipUsedByOther(pid, login.session.Data["publicip"])
}

// SharePublicIP reports whether two logged-in profiles' GP logins come from the same public IP.
func SharePublicIP(a, b uint32) bool {
	mutex.Lock()
	defer mutex.Unlock()
	la, okA := logins[a]
	lb, okB := logins[b]
	if !okA || !okB {
		return false
	}
	ipA := gpIPOf(la)
	return ipA != "" && ipA == gpIPOf(lb)
}

// gpIPOf is a login's GP (TCP) public IP in the session "publicip" decimal format, "" if unknown.
func gpIPOf(login *LoginInfo) string {
	if login.GPPublicIP == "" {
		return ""
	}
	ip, _ := common.IPFormatToString(login.GPPublicIP)
	return ip
}

// HostSelfLookupDone reports whether pid has a QR2 session whose self-lookup has been answered.
func HostSelfLookupDone(pid uint32) bool {
	_, done := HostSelfLookupState(pid)
	return done
}

// HostSelfLookupState reports whether pid has a QR2 session (logged in and hosting; a RESERVATION is only worth
// holding then) and whether that session's self-lookup was answered at least SelfLookupGrace ago.
func HostSelfLookupState(pid uint32) (hasSession, done bool) {
	mutex.Lock()
	defer mutex.Unlock()
	login, ok := logins[pid]
	if !ok || login.session == nil {
		return false, false
	}
	return true, login.session.SelfLookupDone && time.Since(login.session.SelfLookupAt) >= SelfLookupGrace
}

// selfLookupPoll is how often WaitHostSelfLookup re-checks.
var selfLookupPoll = 20 * time.Millisecond

// WaitHostSelfLookup waits until pid's self-lookup has been answered, maxWait has passed, pid no longer has
// a QR2 session (logged out or session gone: nothing left to wait for), or pid's public IP is shared with another
// logged-in profile (HostIPShared: the self-lookup can never be recorded). It returns whether the lookup is done
// and how long it waited.
// A backend shutdown / reload (ffchold.Stop) ends the wait at once.
func WaitHostSelfLookup(pid uint32, maxWait time.Duration) (bool, time.Duration) {
	start := time.Now()
	if !ffchold.Begin() {
		return HostSelfLookupDone(pid), 0
	}
	defer ffchold.End()
	stopping := ffchold.Stopping()
	for {
		hasSession, done := HostSelfLookupState(pid)
		if done || !hasSession || HostIPShared(pid) {
			return done, time.Since(start)
		}
		waited := time.Since(start)
		if waited >= maxWait {
			return false, waited
		}
		t := time.NewTimer(min(selfLookupPoll, maxWait-waited))
		select {
		case <-t.C:
		case <-stopping:
			t.Stop()
			return HostSelfLookupDone(pid), time.Since(start)
		}
	}
}

// ParseProfileID parses a decimal dwc_pid value.
func ParseProfileID(s string) (uint32, bool) {
	v, err := strconv.ParseUint(s, 10, 32)
	return uint32(v), err == nil
}

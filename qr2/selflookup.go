package qr2

import (
	"strconv"
	"time"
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
	}
}

// HostSelfLookupDone reports whether pid has a QR2 session whose self-lookup has been answered.
func HostSelfLookupDone(pid uint32) bool {
	_, done := HostSelfLookupState(pid)
	return done
}

// HostSelfLookupState reports whether pid is logged in (GPCM login known to QR2) and whether its QR2 session's
// self-lookup has been answered.
func HostSelfLookupState(pid uint32) (loggedIn, done bool) {
	mutex.Lock()
	defer mutex.Unlock()
	login, ok := logins[pid]
	if !ok {
		return false, false
	}
	return true, login.session != nil && login.session.SelfLookupDone
}

// selfLookupPoll is how often WaitHostSelfLookup re-checks.
var selfLookupPoll = 20 * time.Millisecond

// WaitHostSelfLookup waits until pid's self-lookup has been answered or maxWait has passed. It returns whether
// the lookup is done and how long it waited.
// A backend shutdown / reload (ffchold.Stop) ends the wait at once.
func WaitHostSelfLookup(pid uint32, maxWait time.Duration) (bool, time.Duration) {
	start := time.Now()
	if !ffchold.Begin() {
		return HostSelfLookupDone(pid), 0
	}
	defer ffchold.End()
	stopping := ffchold.Stopping()
	for {
		if HostSelfLookupDone(pid) {
			return true, time.Since(start)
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

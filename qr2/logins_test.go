package qr2

import "testing"

// Regression coverage for the dwc_pid= self-lookup fix: GetSessionDataByProfileID
// must resolve through the login's session link regardless of whether that
// session has finished QR2 challenge authentication - that's the whole
// point, since waiting on Authenticated (as GetSessionServers does) is what
// made a self lookup sit blocked for the whole challenge window.
func TestGetSessionDataByProfileID(t *testing.T) {
	const pid = 0x9000001

	t.Run("not logged in at all", func(t *testing.T) {
		if _, ok := GetSessionDataByProfileID(pid); ok {
			t.Fatalf("expected no data for a profile with no login")
		}
	})

	t.Run("logged in but no QR2 session yet", func(t *testing.T) {
		mutex.Lock()
		logins[pid] = &LoginInfo{ProfileID: pid}
		mutex.Unlock()
		t.Cleanup(func() {
			mutex.Lock()
			delete(logins, pid)
			mutex.Unlock()
		})

		if _, ok := GetSessionDataByProfileID(pid); ok {
			t.Fatalf("expected no data before any QR2 session is linked")
		}
	})

	t.Run("session linked but not yet authenticated", func(t *testing.T) {
		session := &Session{
			Authenticated: false, // deliberately unauthenticated
			Data:          map[string]string{"gamename": "dental2ds", "publicip": "12345"},
		}
		login := &LoginInfo{ProfileID: pid, session: session}

		mutex.Lock()
		logins[pid] = login
		mutex.Unlock()
		t.Cleanup(func() {
			mutex.Lock()
			delete(logins, pid)
			mutex.Unlock()
		})

		data, ok := GetSessionDataByProfileID(pid)
		if !ok {
			t.Fatalf("expected data for a linked, if unauthenticated, session")
		}

		if data["gamename"] != "dental2ds" || data["publicip"] != "12345" {
			t.Fatalf("unexpected data: %v", data)
		}

		// Must be a copy: mutating it must not affect the real session.
		data["publicip"] = "mutated"
		if session.Data["publicip"] != "12345" {
			t.Fatalf("expected the returned map to be a copy, got shared state")
		}
	})
}

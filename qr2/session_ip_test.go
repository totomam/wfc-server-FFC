package qr2

import "testing"

// TestSetProfileIDIPMismatch (code audit of release 2dcfbc3, tier 1 item 2): setProfileID's UDP-vs-GP IP check
// must behave according to the qr2StrictIP config switch (package var strictIP, read once at startup) - log
// only (allow) by default, reject only when explicitly turned on. A matching IP must always succeed either way.
func TestSetProfileIDIPMismatch(t *testing.T) {
	oldStrict := strictIP
	t.Cleanup(func() { strictIP = oldStrict })

	const pid = 9100001
	pidStr := "9100001"

	newLogin := func() {
		mutex.Lock()
		logins[pid] = &LoginInfo{ProfileID: pid, GPPublicIP: "1.2.3.4:29900", DeviceAuthenticated: true}
		mutex.Unlock()
	}
	t.Cleanup(func() {
		mutex.Lock()
		delete(logins, pid)
		mutex.Unlock()
	})

	t.Run("mismatch, strictIP off (default): allowed, not rejected", func(t *testing.T) {
		strictIP = false
		newLogin()
		session := &Session{Data: map[string]string{}}

		mutex.Lock()
		ok := session.setProfileID("TEST", pidStr, "5.6.7.8")
		mutex.Unlock()

		if !ok {
			t.Fatal("expected the mismatched claim to be allowed while qr2StrictIP is off")
		}
		if session.Data["dwc_pid"] != pidStr {
			t.Fatalf("expected dwc_pid to be set, got %q", session.Data["dwc_pid"])
		}
	})

	t.Run("mismatch, strictIP on: rejected", func(t *testing.T) {
		strictIP = true
		newLogin()
		session := &Session{Data: map[string]string{}}

		mutex.Lock()
		ok := session.setProfileID("TEST", pidStr, "5.6.7.8")
		mutex.Unlock()

		if ok {
			t.Fatal("expected the mismatched claim to be rejected while qr2StrictIP is on")
		}
		if session.Data["dwc_pid"] != "" {
			t.Fatalf("expected dwc_pid to remain unset on rejection, got %q", session.Data["dwc_pid"])
		}
	})

	t.Run("matching IP: allowed regardless of strictIP", func(t *testing.T) {
		for _, strict := range []bool{false, true} {
			strictIP = strict
			newLogin()
			session := &Session{Data: map[string]string{}}

			mutex.Lock()
			ok := session.setProfileID("TEST", pidStr, "1.2.3.4")
			mutex.Unlock()

			if !ok {
				t.Fatalf("expected a matching IP to be allowed (strictIP=%v)", strict)
			}
		}
	})

	t.Run("empty gpcmIP (defensive fallback, no current caller does this): allowed regardless of strictIP", func(t *testing.T) {
		for _, strict := range []bool{false, true} {
			strictIP = strict
			newLogin()
			session := &Session{Data: map[string]string{}}

			mutex.Lock()
			ok := session.setProfileID("TEST", pidStr, "")
			mutex.Unlock()

			if !ok {
				t.Fatalf("expected an empty gpcmIP to skip the check entirely (strictIP=%v)", strict)
			}
		}
	})
}

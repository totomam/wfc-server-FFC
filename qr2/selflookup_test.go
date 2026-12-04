package qr2

import (
	"strconv"
	"testing"
	"time"
	"wwfc/common"
	"wwfc/ffchold"
)

func TestSelfLookupStateAndWait(t *testing.T) {
	const pid = 77001
	session := &Session{Data: map[string]string{"dwc_pid": "77001"}}
	mutex.Lock()
	logins[pid] = &LoginInfo{ProfileID: pid, session: session}
	session.login = logins[pid]
	mutex.Unlock()
	t.Cleanup(func() {
		mutex.Lock()
		delete(logins, pid)
		mutex.Unlock()
	})

	if in, done := HostSelfLookupState(pid); !in || done {
		t.Fatalf("state = %v,%v, want logged in, not done", in, done)
	}
	if in, _ := HostSelfLookupState(pid + 1); in {
		t.Fatal("unknown pid reported as logged in")
	}

	// Times out when nothing happens
	if done, waited := WaitHostSelfLookup(pid, 60*time.Millisecond); done || waited < 60*time.Millisecond {
		t.Fatalf("wait = %v after %v, want timeout after >= 60ms", done, waited)
	}

	// Returns soon after the lookup is noted
	go func() {
		time.Sleep(30 * time.Millisecond)
		NoteSelfLookup(pid)
	}()
	done, waited := WaitHostSelfLookup(pid, 2*time.Second)
	if !done || waited > time.Second {
		t.Fatalf("wait = %v after %v, want done promptly", done, waited)
	}

	// A new session (new match setup) starts over
	mutex.Lock()
	logins[pid].session = &Session{Data: map[string]string{}}
	mutex.Unlock()
	if HostSelfLookupDone(pid) {
		t.Fatal("a fresh session must not inherit SelfLookupDone")
	}
}

func addLogin(t *testing.T, pid uint32, gpAddr string, withSession bool) *Session {
	t.Helper()
	ip, _ := common.IPFormatToString(gpAddr)
	var session *Session
	mutex.Lock()
	logins[pid] = &LoginInfo{ProfileID: pid, GPPublicIP: gpAddr}
	if withSession {
		session = &Session{Authenticated: true, Data: map[string]string{"dwc_pid": strconv.FormatUint(uint64(pid), 10), "publicip": ip}}
		session.login = logins[pid]
		logins[pid].session = session
	}
	mutex.Unlock()
	t.Cleanup(func() {
		mutex.Lock()
		delete(logins, pid)
		mutex.Unlock()
	})
	return session
}

// Ops review nit: a lookup counts as the host's self-lookup only when the caller can only be the host.
func TestNoteSelfLookupFromKeyedOnHost(t *testing.T) {
	const host, guest = 77101, 77102
	oldGrace := SelfLookupGrace
	SelfLookupGrace = 0
	t.Cleanup(func() { SelfLookupGrace = oldGrace })
	addLogin(t, host, "10.1.1.1:5000", true)
	hostIP, _ := common.IPFormatToString("10.1.1.1:5000")
	otherIP, _ := common.IPFormatToString("10.9.9.9:5000")

	if NoteSelfLookupFrom(host, otherIP) || HostSelfLookupDone(host) {
		t.Fatal("lookup from another IP recorded")
	}
	// A guest behind the same public IP: ambiguous, not recorded
	addLogin(t, guest, "10.1.1.1:6000", true)
	if NoteSelfLookupFrom(host, hostIP) || HostSelfLookupDone(host) {
		t.Fatal("same-IP guest's lookup recorded as the host's self-lookup")
	}
	if !SharePublicIP(host, guest) || SharePublicIP(host, 1) {
		t.Fatal("SharePublicIP wrong")
	}
	// Guest gone: the host's own lookup is recorded
	mutex.Lock()
	delete(logins, guest)
	mutex.Unlock()
	if !NoteSelfLookupFrom(host, hostIP) || !HostSelfLookupDone(host) {
		t.Fatal("host's own lookup not recorded")
	}
	if NoteSelfLookupFrom(4294967001, hostIP) {
		t.Fatal("unknown profile recorded")
	}
}

// Ops review nit: no QR2 session -> nothing to hold; losing it mid-wait ends the wait at once.
func TestWaitEndsWhenHostLosesSession(t *testing.T) {
	const pid = 77201
	addLogin(t, pid, "10.2.2.2:5000", false)
	if has, _ := HostSelfLookupState(pid); has {
		t.Fatal("login without a QR2 session reported as hosting")
	}
	start := time.Now()
	if done, _ := WaitHostSelfLookup(pid, 2*time.Second); done || time.Since(start) > 200*time.Millisecond {
		t.Fatalf("wait without a session: done=%v after %v", done, time.Since(start))
	}

	mutex.Lock()
	logins[pid].session = &Session{Data: map[string]string{}}
	mutex.Unlock()
	time.AfterFunc(40*time.Millisecond, func() {
		mutex.Lock()
		logins[pid].session = nil
		mutex.Unlock()
	})
	start = time.Now()
	done, waited := WaitHostSelfLookup(pid, 2*time.Second)
	if done || waited < 30*time.Millisecond || waited > 500*time.Millisecond {
		t.Fatalf("done=%v waited=%v, want the wait to end right after the session went (~40ms)", done, waited)
	}
}

// Ops review S2: a backend shutdown (ffchold.Stop) ends a held RESERVATION wait at once.
func TestWaitEndsOnShutdown(t *testing.T) {
	t.Cleanup(ffchold.ResetForTest)
	const pid = 77301
	addLogin(t, pid, "10.3.3.3:5000", true)
	time.AfterFunc(40*time.Millisecond, func() { ffchold.StopAndDrain(time.Second) })
	start := time.Now()
	if done, _ := WaitHostSelfLookup(pid, 2*time.Second); done {
		t.Fatal("reported done")
	}
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("wait ended after %v on shutdown, want promptly", el)
	}
}

// Bug A: no record before the QR2 challenge is answered; the RESERVATION is relayed SelfLookupGrace after the
// record, not at the same instant.
func TestNoteSelfLookupNeedsAuthenticationAndGrace(t *testing.T) {
	const pid = 77401
	session := addLogin(t, pid, "10.4.4.4:5000", true)
	ip, _ := common.IPFormatToString("10.4.4.4:5000")
	mutex.Lock()
	session.Authenticated = false
	mutex.Unlock()
	if has, auth := SessionAuthState(pid); !has || auth {
		t.Fatalf("SessionAuthState = %v,%v", has, auth)
	}
	if NoteSelfLookupFrom(pid, ip) {
		t.Fatal("recorded before the QR2 challenge")
	}
	mutex.Lock()
	session.Authenticated = true
	mutex.Unlock()
	if !NoteSelfLookupFrom(pid, ip) {
		t.Fatal("not recorded after the QR2 challenge")
	}
	if _, done := HostSelfLookupState(pid); done {
		t.Fatal("done before the grace")
	}
	done, waited := WaitHostSelfLookup(pid, time.Second)
	if !done || waited < SelfLookupGrace-10*time.Millisecond || waited > SelfLookupGrace+300*time.Millisecond {
		t.Fatalf("done=%v after %v, want done after ~%v", done, waited, SelfLookupGrace)
	}
}

// Ops review nit (selflookup.go): a host whose public IP another logged-in profile shares (two DSes at home,
// carrier NAT) never gets its self-lookup recorded, so a guest on another IP must not wait the full hold on
// every RESERVATION to it. The wait ends at once; with the other profile gone it holds again.
func TestWaitSkipsHostWithSharedIP(t *testing.T) {
	const host, housemate = 77301, 77302
	addLogin(t, host, "10.3.3.3:5000", true)
	addLogin(t, housemate, "10.3.3.3:6000", false) // same household, no QR2 session
	if !HostIPShared(host) {
		t.Fatal("shared IP not seen")
	}
	start := time.Now()
	if done, _ := WaitHostSelfLookup(host, 2*time.Second); done || time.Since(start) > 200*time.Millisecond {
		t.Fatalf("shared-IP host held: done=%v after %v", done, time.Since(start))
	}

	mutex.Lock()
	delete(logins, housemate)
	mutex.Unlock()
	if HostIPShared(host) {
		t.Fatal("IP still shared after the housemate left")
	}
	if _, waited := WaitHostSelfLookup(host, 150*time.Millisecond); waited < 140*time.Millisecond {
		t.Fatalf("unshared host not held (waited %v)", waited)
	}
}

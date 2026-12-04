package qr2

import (
	"testing"
	"time"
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

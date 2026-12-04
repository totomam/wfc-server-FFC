package serverbrowser

import (
	"bytes"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"wwfc/ffcmatch"
	"wwfc/logging"
)

const selfLookupWait = 150 * time.Millisecond

func stubSelfLookup(t *testing.T, ready *atomic.Bool, noted *sync.Map) {
	oldServers, oldByPID, oldNote, oldAuth := sessionServers, sessionDataByPID, noteSelfLookup, sessionAuthState
	t.Cleanup(func() {
		sessionServers, sessionDataByPID, noteSelfLookup, sessionAuthState = oldServers, oldByPID, oldNote, oldAuth
	})
	sessionAuthState = func(uint32) (bool, bool) { return true, true }
	sessionServers = func() []map[string]string { return nil }
	sessionDataByPID = func(pid uint32) (map[string]string, bool) {
		if pid != 4242 || !ready.Load() {
			return nil, false
		}
		return map[string]string{"gamename": "dental2ds", "dwc_pid": "4242", "publicip": "1234"}, true
	}
	// The real qr2.NoteSelfLookupFrom decides on the host's identity (qr2 tests); here caller IP 1234 = the host.
	noteSelfLookup = func(pid uint32, ip string) bool {
		if ip != "1234" {
			return false
		}
		noted.Store(pid, true)
		return true
	}
}

// The host's entry turns up 50 ms after its lookup: answer it instead of an empty list (which costs 12 s).
func TestLookupWithWaitAnswersLateEntry(t *testing.T) {
	var ready atomic.Bool
	var noted sync.Map
	stubSelfLookup(t, &ready, &noted)

	time.AfterFunc(50*time.Millisecond, func() { ready.Store(true) })
	start := time.Now()
	servers := lookupWithWait("test", "dental2ds", "4242", "1234", selfLookupWait, 0)
	if len(servers) != 1 {
		t.Fatalf("got %d servers, want 1", len(servers))
	}
	if el := time.Since(start); el > selfLookupWait+100*time.Millisecond {
		t.Fatalf("took %v", el)
	}
	if _, ok := noted.Load(uint32(4242)); !ok {
		t.Fatal("self-lookup (caller IP = entry IP) was not recorded")
	}
}

// A lookup from another IP (a guest looking up the host) is answered but not recorded as the host's own.
func TestLookupWithWaitOtherCallerNotNoted(t *testing.T) {
	var ready atomic.Bool
	var noted sync.Map
	stubSelfLookup(t, &ready, &noted)
	ready.Store(true)

	if servers := lookupWithWait("test", "dental2ds", "4242", "9999", selfLookupWait, 0); len(servers) != 1 {
		t.Fatalf("got %d servers, want 1", len(servers))
	}
	if _, ok := noted.Load(uint32(4242)); ok {
		t.Fatal("a lookup from another IP must not count as the host's self-lookup")
	}
}

// No entry at all: the wait is bounded.
func TestLookupWithWaitBounded(t *testing.T) {
	var ready atomic.Bool
	var noted sync.Map
	stubSelfLookup(t, &ready, &noted)

	start := time.Now()
	if servers := lookupWithWait("test", "dental2ds", "4242", "1234", selfLookupWait, 0); len(servers) != 0 {
		t.Fatalf("got %d servers, want 0", len(servers))
	}
	el := time.Since(start)
	if el < selfLookupWait || el > selfLookupWait+200*time.Millisecond {
		t.Fatalf("empty answer after %v, want about %v", el, selfLookupWait)
	}
}

// Ops review S3: only dental2ds lookups wait and record self-lookups; other games answer in one pass (stock).
func TestSelfLookupWaitOnlyDental2ds(t *testing.T) {
	var ready atomic.Bool
	var noted sync.Map
	stubSelfLookup(t, &ready, &noted)
	friendKeys(t, ffcmatch.SuggestedSelfLookupWaitMs, 0)

	start := time.Now()
	if servers := answerSelfLookup("test", "mariokartds", "4242", "1234"); len(servers) != 0 {
		t.Fatalf("got %d servers, want 0", len(servers))
	}
	if el := time.Since(start); el >= selfLookupWait/2 {
		t.Fatalf("other game waited %v", el)
	}

	ready.Store(true)
	sessionDataByPID = func(pid uint32) (map[string]string, bool) {
		return map[string]string{"gamename": "mariokartds", "dwc_pid": "4242", "publicip": "1234"}, true
	}
	if servers := answerSelfLookup("test", "mariokartds", "4242", "1234"); len(servers) != 1 {
		t.Fatalf("got %d servers, want 1", len(servers))
	}
	if _, ok := noted.Load(uint32(4242)); ok {
		t.Fatal("another game's lookup recorded as a self-lookup")
	}

	// dental2ds: waits for the late entry
	ready.Store(false)
	stubSelfLookup(t, &ready, &noted)
	time.AfterFunc(50*time.Millisecond, func() { ready.Store(true) })
	start = time.Now()
	if servers := answerSelfLookup("test", "dental2ds", "4242", "1234"); len(servers) != 1 {
		t.Fatalf("dental2ds: got %d servers, want 1", len(servers))
	}
	if el := time.Since(start); el < 40*time.Millisecond {
		t.Fatalf("dental2ds answered after %v, want it to wait for the entry", el)
	}
}

func friendKeys(t *testing.T, waitMs, holdMs int) {
	c := ffcmatch.Default
	c.SelfLookupWaitMs, c.FriendResvHoldMs = waitMs, holdMs
	ffcmatch.SetConfigForTest(c)
	t.Cleanup(func() { ffcmatch.SetConfigForTest(ffcmatch.Default) })
}

// Keys: all friend-match keys off (the default) = stock: one pass, nothing recorded, even for dental2ds.
func TestSelfLookupKeysOffIsStock(t *testing.T) {
	var ready atomic.Bool
	var noted sync.Map
	stubSelfLookup(t, &ready, &noted)
	ffcmatch.SetConfigForTest(ffcmatch.Default)
	time.AfterFunc(30*time.Millisecond, func() { ready.Store(true) })
	start := time.Now()
	if servers := answerSelfLookup("test", "dental2ds", "4242", "1234"); len(servers) != 0 {
		t.Fatalf("got %d servers, want the stock empty answer", len(servers))
	}
	if el := time.Since(start); el > 20*time.Millisecond {
		t.Fatalf("keys off waited %v", el)
	}
	time.Sleep(40 * time.Millisecond)
	if servers := answerSelfLookup("test", "dental2ds", "4242", "1234"); len(servers) != 1 {
		t.Fatalf("got %d servers, want 1", len(servers))
	}
	if _, ok := noted.Load(uint32(4242)); ok {
		t.Fatal("keys off: self-lookup recorded")
	}
}

// Bug A: the host's own lookup is answered only once its QR2 session is authenticated (capped), and only then
// recorded; a guest's lookup of the host (other IP) is not delayed.
func TestSelfLookupWaitsForAuthentication(t *testing.T) {
	var ready, authed atomic.Bool
	var noted sync.Map
	stubSelfLookup(t, &ready, &noted)
	ready.Store(true)
	sessionAuthState = func(uint32) (bool, bool) { return true, authed.Load() }
	noteSelfLookup = func(pid uint32, ip string) bool {
		if ip != "1234" || !authed.Load() { // the real qr2.NoteSelfLookupFrom requires authentication
			return false
		}
		noted.Store(pid, true)
		return true
	}

	// Guest lookup (other IP): not delayed
	start := time.Now()
	lookupWithWait("test", "dental2ds", "4242", "9999", 0, time.Second)
	if el := time.Since(start); el > 20*time.Millisecond {
		t.Fatalf("guest lookup delayed %v", el)
	}

	time.AfterFunc(60*time.Millisecond, func() { authed.Store(true) })
	start = time.Now()
	if got := lookupWithWait("test", "dental2ds", "4242", "1234", 0, time.Second); len(got) != 1 {
		t.Fatalf("got %d servers", len(got))
	}
	if el := time.Since(start); el < 50*time.Millisecond || el > 500*time.Millisecond {
		t.Fatalf("self lookup answered after %v, want right after authentication (~60ms)", el)
	}
	if _, ok := noted.Load(uint32(4242)); !ok {
		t.Fatal("authenticated self-lookup not recorded")
	}

	// Never authenticated: answered at the cap, not recorded
	noted.Delete(uint32(4242))
	authed.Store(false)
	start = time.Now()
	lookupWithWait("test", "dental2ds", "4242", "1234", 0, 80*time.Millisecond)
	if el := time.Since(start); el < 80*time.Millisecond || el > 400*time.Millisecond {
		t.Fatalf("answered after %v, want the 80ms cap", el)
	}
	if _, ok := noted.Load(uint32(4242)); ok {
		t.Fatal("unauthenticated self-lookup recorded")
	}

	// self_lookup_auth_wait_ms 0: stock timing
	start = time.Now()
	lookupWithWait("test", "dental2ds", "4242", "1234", 0, 0)
	if el := time.Since(start); el > 20*time.Millisecond {
		t.Fatalf("auth wait off but waited %v", el)
	}
}

// Ops review nit: the re-read after the auth wait does not log the lookup a second time.
func TestSelfLookupAuthWaitLogsOnce(t *testing.T) {
	var ready, authed atomic.Bool
	var noted sync.Map
	stubSelfLookup(t, &ready, &noted)
	ready.Store(true)
	sessionAuthState = func(uint32) (bool, bool) { return true, authed.Load() }
	time.AfterFunc(30*time.Millisecond, func() { authed.Store(true) })

	var buf bytes.Buffer
	log.SetOutput(&buf)
	logging.SetLevel(4) // Info
	t.Cleanup(func() { log.SetOutput(os.Stderr); logging.SetLevel(0) })
	if servers := lookupWithWait("test", "dental2ds", "4242", "1234", 0, 500*time.Millisecond); len(servers) != 1 {
		t.Fatalf("got %d servers", len(servers))
	}
	log.SetOutput(os.Stderr)
	if n := strings.Count(buf.String(), "via login session"); n != 1 {
		t.Fatalf(`"via login session" logged %d times, want 1:\n%s`, n, buf.String())
	}
}

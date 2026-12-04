package serverbrowser

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"wwfc/ffcmatch"
)

const selfLookupWait = 150 * time.Millisecond

func stubSelfLookup(t *testing.T, ready *atomic.Bool, noted *sync.Map) {
	oldServers, oldByPID, oldNote := sessionServers, sessionDataByPID, noteSelfLookup
	t.Cleanup(func() { sessionServers, sessionDataByPID, noteSelfLookup = oldServers, oldByPID, oldNote })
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
	servers := lookupWithWait("test", "dental2ds", "4242", "1234", selfLookupWait)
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

	if servers := lookupWithWait("test", "dental2ds", "4242", "9999", selfLookupWait); len(servers) != 1 {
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
	if servers := lookupWithWait("test", "dental2ds", "4242", "1234", selfLookupWait); len(servers) != 0 {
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

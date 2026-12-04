package serverbrowser

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"wwfc/ffchold"
	"wwfc/ffcmatch"
)

func anyFilter(pid string) string {
	return "dwc_mver = 3 and dwc_pid != " + pid + " and maxplayers = 2 and numplayers < 2 and dwc_mtype = 0 and dwc_hoststate = 2 and dwc_suspend = 0 and (1 = 1)"
}

func ffcHost(pid string) map[string]string {
	return map[string]string{"gamename": "dental2ds", "+deviceauth": "1", "dwc_mver": "3", "dwc_pid": pid,
		"maxplayers": "2", "numplayers": "1", "dwc_mtype": "0", "dwc_hoststate": "2", "dwc_suspend": "0"}
}

func setupHold(t *testing.T, holdMs int, hosts func() []map[string]string) {
	c := ffcmatch.Default
	c.Enabled = false // no rank/region/rematch rules: only the hold is under test
	c.HoldEmptyMs = holdMs
	ffcmatch.SetConfigForTest(c)
	oldServers, oldPoll := sessionServers, holdPoll
	sessionServers = hosts
	holdPoll = 10 * time.Millisecond
	pairMu.Lock()
	pairSeen = map[[2]string]time.Time{}
	pairMu.Unlock()
	t.Cleanup(func() {
		sessionServers, holdPoll = oldServers, oldPoll
		ffcmatch.SetConfigForTest(ffcmatch.Default)
	})
}

// An empty answer is held until a compatible host registers, then answered at once.
func TestFFCHoldAnswersWhenHostAppears(t *testing.T) {
	var appeared atomic.Bool
	setupHold(t, 2000, func() []map[string]string {
		if appeared.Load() {
			return []map[string]string{ffcHost("200")}
		}
		return nil
	})
	time.AfterFunc(80*time.Millisecond, func() { appeared.Store(true) })
	start := time.Now()
	got := ffcSearch("test", anyFilter("100"))
	el := time.Since(start)
	if len(got) != 1 || got[0]["dwc_pid"] != "200" {
		t.Fatalf("got %v", got)
	}
	if el < 70*time.Millisecond || el > time.Second {
		t.Fatalf("answered after %v, want right after the host appeared (~80ms)", el)
	}
}

// Nobody appears: empty after the cap.
func TestFFCHoldCapped(t *testing.T) {
	setupHold(t, 120, func() []map[string]string { return nil })
	start := time.Now()
	if got := ffcSearch("test", anyFilter("100")); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if el := time.Since(start); el < 120*time.Millisecond || el > 600*time.Millisecond {
		t.Fatalf("empty answer after %v, want ~120ms", el)
	}
}

// hold_empty_ms = 0 is stock: empty at once; friend (dwc_mtype != 0) filters are never held.
func TestFFCHoldOffAndFriendQueries(t *testing.T) {
	setupHold(t, 0, func() []map[string]string { return nil })
	start := time.Now()
	ffcSearch("test", anyFilter("100"))
	if el := time.Since(start); el > 50*time.Millisecond {
		t.Fatalf("hold_empty_ms 0 held %v", el)
	}
	setupHold(t, 2000, func() []map[string]string { return nil })
	start = time.Now()
	ffcSearch("test", "dwc_mver = 3 and dwc_pid != 100 and dwc_mtype = 1")
	if el := time.Since(start); el > 50*time.Millisecond {
		t.Fatalf("friend query held %v", el)
	}
}

// The cap never reaches the client's 30 s list timeout, whatever ffc_match.json says.
func TestFFCHoldCapClamped(t *testing.T) {
	if holdMaxCap >= 30*time.Second-5*time.Second {
		t.Fatalf("holdMaxCap %v too close to the client's 30 s list timeout", holdMaxCap)
	}
	if ffcmatch.SuggestedHoldEmptyMs <= 4000 || time.Duration(ffcmatch.SuggestedHoldEmptyMs)*time.Millisecond > holdMaxCap {
		t.Fatalf("suggested hold %d ms should exceed the 4 s re-query gap and stay under the cap", ffcmatch.SuggestedHoldEmptyMs)
	}
	if ffcmatch.Default.HoldEmptyMs != 0 {
		t.Fatalf("built-in hold_empty_ms %d: must be off unless ffc_match.json sets it", ffcmatch.Default.HoldEmptyMs)
	}
}

// Two held searchers that appear to each other in the same instant: only one of them is given the other.
func TestFFCHoldPairGuard(t *testing.T) {
	var appeared atomic.Bool
	setupHold(t, 300, func() []map[string]string {
		if appeared.Load() {
			return []map[string]string{ffcHost("100"), ffcHost("200")}
		}
		return nil
	})
	var wg sync.WaitGroup
	results := make([]int, 2)
	for i, pid := range []string{"100", "200"} {
		wg.Add(1)
		go func(i int, pid string) {
			defer wg.Done()
			results[i] = len(ffcSearch("test", anyFilter(pid)))
		}(i, pid)
	}
	time.AfterFunc(40*time.Millisecond, func() { appeared.Store(true) })
	wg.Wait()
	if results[0]+results[1] != 1 {
		t.Fatalf("pair answers %v: want exactly one side to get the other", results)
	}

	// After the guard window the other side sees it again
	pairMu.Lock()
	for k := range pairSeen {
		pairSeen[k] = time.Now().Add(-pairGuard)
	}
	pairMu.Unlock()
	if got := ffcSearch("test", anyFilter("100")); len(got) != 1 {
		t.Fatalf("after the guard window: %v", got)
	}
}

// Ops review S2: a backend shutdown releases a held answer at once, and later queries are not held.
func TestFFCHoldReleasedOnShutdown(t *testing.T) {
	t.Cleanup(ffchold.ResetForTest)
	setupHold(t, 8000, func() []map[string]string { return nil })
	start := time.Now()
	time.AfterFunc(50*time.Millisecond, func() { ffchold.StopAndDrain(time.Second) })
	ffcSearch("test", anyFilter("100"))
	if el := time.Since(start); el > time.Second {
		t.Fatalf("held query returned after %v on shutdown, want promptly", el)
	}
	start = time.Now()
	ffcSearch("test", anyFilter("100"))
	if el := time.Since(start); el > 50*time.Millisecond {
		t.Fatalf("query held %v after shutdown", el)
	}
}

// Ops review nit: beyond hold_max_concurrent held answers, an empty answer is sent at once (stock).
func TestFFCHoldConcurrencyCap(t *testing.T) {
	setupHold(t, 400, func() []map[string]string { return nil })
	c := ffcmatch.GetConfig()
	c.HoldMaxConcurrent = 2
	ffcmatch.SetConfigForTest(c)

	var wg sync.WaitGroup
	for _, pid := range []string{"301", "302"} {
		wg.Add(1)
		go func(pid string) {
			defer wg.Done()
			ffcSearch("test", anyFilter(pid))
		}(pid)
	}
	for start := time.Now(); heldNow.Load() < 2; {
		if time.Since(start) > time.Second {
			t.Fatal("first two queries were not held")
		}
		time.Sleep(2 * time.Millisecond)
	}
	start := time.Now()
	ffcSearch("test", anyFilter("303"))
	if el := time.Since(start); el > 100*time.Millisecond {
		t.Fatalf("third query held %v beyond the cap", el)
	}
	wg.Wait()
	if heldNow.Load() != 0 {
		t.Fatalf("heldNow = %d after all returned", heldNow.Load())
	}
	if (ffcmatch.Config{}).HoldLimit() != ffcmatch.DefaultHoldMaxConcurrent || ffcmatch.DefaultHoldMaxConcurrent != 64 {
		t.Fatal("missing hold_max_concurrent must mean the default 64")
	}
}

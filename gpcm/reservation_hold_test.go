package gpcm

import (
	"sync/atomic"
	"testing"
	"time"
	"wwfc/ffcmatch"
)

func stubHold(t *testing.T, loggedIn bool, done *atomic.Bool) *atomic.Int32 {
	oldState, oldWait, oldMax, oldShare := hostSelfLookupState, waitHostSelfLookup, reservationHoldMax, sharePublicIP
	t.Cleanup(func() {
		hostSelfLookupState, waitHostSelfLookup, reservationHoldMax, sharePublicIP = oldState, oldWait, oldMax, oldShare
	})
	sharePublicIP = func(a, b uint32) bool { return false }
	c := ffcmatch.Default
	c.FriendResvHoldMs = ffcmatch.SuggestedFriendResvHoldMs
	ffcmatch.SetConfigForTest(c)
	t.Cleanup(func() { ffcmatch.SetConfigForTest(ffcmatch.Default) })
	var waits atomic.Int32
	hostSelfLookupState = func(uint32) (bool, bool) { return loggedIn, done.Load() }
	waitHostSelfLookup = func(_ uint32, max time.Duration) (bool, time.Duration) {
		waits.Add(1)
		start := time.Now()
		for time.Since(start) < max {
			if done.Load() {
				return true, time.Since(start)
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false, time.Since(start)
	}
	reservationHoldMax = 300 * time.Millisecond
	return &waits
}

func TestHoldReservationUntilHostSelfLookup(t *testing.T) {
	var done atomic.Bool
	waits := stubHold(t, true, &done)
	g := &GameSpySession{ModuleName: "test", GameName: "dental2ds"}

	time.AfterFunc(40*time.Millisecond, func() { done.Store(true) })
	start := time.Now()
	g.holdReservationForHost(5001)
	if el := time.Since(start); el < 30*time.Millisecond || el > 250*time.Millisecond {
		t.Fatalf("held %v, want until the self-lookup (~40ms)", el)
	}
	if waits.Load() != 1 {
		t.Fatal("expected one wait")
	}
}

func TestHoldReservationCapped(t *testing.T) {
	var done atomic.Bool
	stubHold(t, true, &done)
	g := &GameSpySession{ModuleName: "test", GameName: "dental2ds"}
	start := time.Now()
	g.holdReservationForHost(5001)
	if el := time.Since(start); el < reservationHoldMax || el > reservationHoldMax+200*time.Millisecond {
		t.Fatalf("held %v, want the cap %v", el, reservationHoldMax)
	}
}

func TestHoldReservationSkipped(t *testing.T) {
	var done atomic.Bool
	// other game: never held
	waits := stubHold(t, true, &done)
	(&GameSpySession{ModuleName: "test", GameName: "mariokartwii"}).holdReservationForHost(5001)
	// host already done
	done.Store(true)
	(&GameSpySession{ModuleName: "test", GameName: "dental2ds"}).holdReservationForHost(5001)
	if waits.Load() != 0 {
		t.Fatal("reservation held for another game or a ready host")
	}
	// host offline: relayed (denied) at once
	var notDone atomic.Bool
	waits = stubHold(t, false, &notDone)
	(&GameSpySession{ModuleName: "test", GameName: "dental2ds"}).holdReservationForHost(5001)
	if waits.Load() != 0 {
		t.Fatal("reservation held for an offline host")
	}
}

// The reservation guard values must stay inside the guest's 3 s resend timer.
func TestReservationHoldUnderResend(t *testing.T) {
	if reservationHoldMax > 2*time.Second {
		t.Fatalf("reservationHoldMax %v: hold + relay + RTT must stay safely under the client's 3 s RESERVATION resend", reservationHoldMax)
	}
}

// A guest sharing the host's public IP is not held: its own lookups look like the host's self-lookup.
func TestHoldReservationSkippedForSharedIP(t *testing.T) {
	var done atomic.Bool
	waits := stubHold(t, true, &done)
	sharePublicIP = func(a, b uint32) bool { return a == 9001 && b == 5001 }
	g := &GameSpySession{ModuleName: "test", GameName: "dental2ds"}
	g.User.ProfileId = 9001
	g.holdReservationForHost(5001)
	if waits.Load() != 0 {
		t.Fatal("held a guest that shares the host's public IP")
	}
	g.User.ProfileId = 9002
	time.AfterFunc(20*time.Millisecond, func() { done.Store(true) })
	g.holdReservationForHost(5001)
	if waits.Load() != 1 {
		t.Fatal("other guest not held")
	}
}

// Keys: friend_resv_hold_ms missing (default) = stock relay, never held.
func TestHoldReservationKeyOff(t *testing.T) {
	var done atomic.Bool
	waits := stubHold(t, true, &done)
	ffcmatch.SetConfigForTest(ffcmatch.Default)
	start := time.Now()
	(&GameSpySession{ModuleName: "test", GameName: "dental2ds"}).holdReservationForHost(5001)
	if waits.Load() != 0 || time.Since(start) > 20*time.Millisecond {
		t.Fatal("RESERVATION held with friend_resv_hold_ms off")
	}
	// A configured value above the clamp is clamped
	c := ffcmatch.Default
	c.FriendResvHoldMs = 60000
	ffcmatch.SetConfigForTest(c)
	start = time.Now()
	(&GameSpySession{ModuleName: "test", GameName: "dental2ds"}).holdReservationForHost(5001)
	if el := time.Since(start); el > reservationHoldMax+200*time.Millisecond {
		t.Fatalf("held %v, want at most the clamp %v", el, reservationHoldMax)
	}
}

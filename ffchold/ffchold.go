// Package ffchold lets the backend release every server-side hold at once on shutdown or reload.
//
// Two features keep a player's request waiting on purpose: an empty Battle with Anyone server-browser answer
// (serverbrowser/ffc_hold.go, up to hold_empty_ms) and a guest's friend-match RESERVATION (gpcm, up to 2 s while
// the host finishes looking itself up). On a backend reload the frontend stops forwarding traffic until every
// in-flight request has returned, so a request still held there would freeze every player's connection until its
// cap ran out. Stop ends every hold at once and makes new ones answer straight away (stock behaviour).
package ffchold

import (
	"sync"
	"sync/atomic"
	"time"
)

var (
	mu      sync.Mutex
	stop    = make(chan struct{})
	stopped bool
	active  atomic.Int64
)

// Stopping is closed once Stop has been called. A hold must select on it next to its own timer.
func Stopping() <-chan struct{} {
	mu.Lock()
	defer mu.Unlock()
	return stop
}

// Begin registers a hold that is about to start. It returns false after Stop (answer at once instead).
// Every Begin that returns true must be paired with End.
func Begin() bool {
	active.Add(1)
	mu.Lock()
	s := stopped
	mu.Unlock()
	if s {
		active.Add(-1)
		return false
	}
	return true
}

// End marks a hold registered with Begin as finished.
func End() { active.Add(-1) }

// Active is the number of holds currently in progress.
func Active() int64 { return active.Load() }

// Stop releases every hold now and makes later ones answer at once.
func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if !stopped {
		stopped = true
		close(stop)
	}
}

// StopAndDrain calls Stop and then waits up to maxWait for the holds in progress to return. It returns how many
// were still in progress when it gave up (0 = all released).
func StopAndDrain(maxWait time.Duration) int64 {
	Stop()
	deadline := time.Now().Add(maxWait)
	for {
		n := active.Load()
		if n <= 0 || !time.Now().Before(deadline) {
			return max(n, 0)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// ResetForTest re-arms the holds after a Stop (tests only).
func ResetForTest() {
	mu.Lock()
	defer mu.Unlock()
	stop, stopped = make(chan struct{}), false
}

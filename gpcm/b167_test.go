package gpcm

import (
	"testing"
	"time"

	"wwfc/qr2"
)

// qr2 may ask for a kick while the caller holds this package's lock (a match command from gpcm): it must not wait for it.
func TestB167KickUnderLock(t *testing.T) {
	setKickCallback()
	mutex.Lock()
	done := make(chan bool)
	go func() { qr2.CallGPErrorForTest(4000009001, "bad"); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("the caller waits for its own lock")
	}
	mutex.Unlock()
}

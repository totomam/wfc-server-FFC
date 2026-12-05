package natneg

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
	"time"
	"wwfc/logging"
)

// preinitPacket builds the 6-byte NN_PREINIT body handlePreinit expects: clientindex, state, 4-byte clientID.
func preinitPacket(clientIndex byte) []byte {
	return []byte{clientIndex, 0, 0, 0, 0, 0}
}

// setupPreinitLog captures logging.Notice output (gated by level) and restores both on cleanup.
func setupPreinitLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	logging.SetLevel(1) // Notice and below
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		logging.SetLevel(0)
	})
	return &buf
}

// setupPreinitClock installs a seam clock starting at an arbitrary fixed time and returns a function to advance
// it by d.
func setupPreinitClock(t *testing.T) func(d time.Duration) {
	t.Helper()
	old := preinitNow
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	preinitNow = func() time.Time { return now }
	t.Cleanup(func() { preinitNow = old })
	return func(d time.Duration) { now = now.Add(d) }
}

func TestPreinitSpeedupFirstPacketNeverFlags(t *testing.T) {
	buf := setupPreinitLog(t)
	setupPreinitClock(t)
	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x60, Clients: map[byte]*NATNEGClient{}}
	s.handlePreinit(fakeConn{}, testAddr, preinitPacket(0), "test", 3)
	if s.speedupFlagged {
		t.Fatal("a single PREINIT (no prior to compare against) must not flag")
	}
	if strings.Contains(buf.String(), "Speed-up suspected") {
		t.Fatalf("unexpected log on the first PREINIT: %s", buf.String())
	}
}

func TestPreinitSpeedupNormalCadenceNotSuspected(t *testing.T) {
	buf := setupPreinitLog(t)
	advance := setupPreinitClock(t)
	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x61, Clients: map[byte]*NATNEGClient{}}
	s.handlePreinit(fakeConn{}, testAddr, preinitPacket(0), "test", 3)
	for i := 0; i < 5; i++ {
		advance(500 * time.Millisecond) // stock cadence
		s.handlePreinit(fakeConn{}, testAddr, preinitPacket(0), "test", 3)
	}
	if s.speedupFlagged {
		t.Fatal("stock ~500ms cadence must not be suspected")
	}
	if strings.Contains(buf.String(), "Speed-up suspected") {
		t.Fatalf("unexpected log at stock cadence: %s", buf.String())
	}
}

func TestPreinitSpeedupFastCadenceSuspectedOnce(t *testing.T) {
	buf := setupPreinitLog(t)
	advance := setupPreinitClock(t)
	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x62, Clients: map[byte]*NATNEGClient{}}
	s.handlePreinit(fakeConn{}, testAddr, preinitPacket(0), "test", 3)
	// 11 PREINITs in ~2s, like the toto/Bucket report: ~200ms apart, well under preinitFastGap.
	for i := 0; i < 10; i++ {
		advance(200 * time.Millisecond)
		s.handlePreinit(fakeConn{}, testAddr, preinitPacket(0), "test", 3)
	}
	if !s.speedupFlagged {
		t.Fatal("a sustained ~200ms cadence must be suspected")
	}
	if got := strings.Count(buf.String(), "Speed-up suspected"); got != 1 {
		t.Fatalf("logged %d times, want exactly 1: %s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "0x62") && !strings.Contains(buf.String(), "98") {
		t.Fatalf("log line does not name the session: %s", buf.String())
	}
}

// Two different client indexes (host and guest both sending PREINIT) are tracked independently: one side's
// normal cadence is not thrown off by the other side's packets interleaving with it.
func TestPreinitSpeedupPerClientIndexIndependent(t *testing.T) {
	buf := setupPreinitLog(t)
	advance := setupPreinitClock(t)
	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x63, Clients: map[byte]*NATNEGClient{}}
	s.handlePreinit(fakeConn{}, testAddr, preinitPacket(0), "test", 3) // client 0, first
	advance(50 * time.Millisecond)
	s.handlePreinit(fakeConn{}, testAddr, preinitPacket(1), "test", 3) // client 1, first: no prior for index 1
	if s.speedupFlagged {
		t.Fatal("two different clients' first PREINIT each must not flag")
	}
	advance(500 * time.Millisecond)
	s.handlePreinit(fakeConn{}, testAddr, preinitPacket(0), "test", 3) // client 0's 2nd: 550ms gap, stock-ish
	if s.speedupFlagged {
		t.Fatalf("client 0 at a stock-ish gap must not flag: %s", buf.String())
	}
}

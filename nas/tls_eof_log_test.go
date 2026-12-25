package nas

import (
	"bytes"
	"errors"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"wwfc/logging"
)

// captureLog runs f at log level 3 (Error + Warn) and returns what was logged.
func captureLog(t *testing.T, f func()) string {
	t.Helper()
	var buf bytes.Buffer
	logging.SetLevel(3)
	log.SetOutput(&buf)
	defer func() {
		log.SetOutput(os.Stderr)
		logging.SetLevel(0)
	}()
	f()
	return buf.String()
}

// Batch 12 audit item C: a DS client that closes cleanly after our hello + certificate (the stock Team Plaza TLS
// client giving up) is logged as a Warn, not an Error.
func TestDSKeyExchangeEOFIsWarn(t *testing.T) {
	c := setupDSTest(t)
	c.quitBeforeKeyExchange = true
	out := captureLog(t, func() {
		if _, err := dsConnect(t, c); !errors.Is(err, errDSTestQuit) {
			t.Fatalf("expected the test client to quit, got %v", err)
		}
	})
	if !strings.Contains(out, "W[") || !strings.Contains(out, "left before its key exchange (no earlier session offered)") {
		t.Fatalf("expected a Warn for the benign EOF, got: %q", out)
	}
	if strings.Contains(out, "Failed to read client key exchange") {
		t.Fatalf("benign EOF still logged as an Error: %q", out)
	}
}

// failReadsAfterWrite: every Read after the first Write fails with a non-EOF error.
type failReadsAfterWrite struct {
	net.Conn
	mu    sync.Mutex
	wrote bool
}

func (f *failReadsAfterWrite) Write(p []byte) (int, error) {
	f.mu.Lock()
	f.wrote = true
	f.mu.Unlock()
	return f.Conn.Write(p)
}

func (f *failReadsAfterWrite) Read(p []byte) (int, error) {
	f.mu.Lock()
	wrote := f.wrote
	f.mu.Unlock()
	if wrote {
		return 0, errors.New("connection reset by peer")
	}
	return f.Conn.Read(p)
}

// Any other read error at the same point stays an Error.
func TestDSKeyExchangeOtherReadErrorIsError(t *testing.T) {
	c := setupDSTest(t)
	c.quitBeforeKeyExchange = true
	dsTestWrap = func(conn net.Conn) net.Conn { return &failReadsAfterWrite{Conn: conn} }
	defer func() { dsTestWrap = nil }()
	out := captureLog(t, func() {
		_, _ = dsConnect(t, c)
	})
	if !strings.Contains(out, "E[") || !strings.Contains(out, "Failed to read client key exchange: connection reset by peer") {
		t.Fatalf("expected an Error for a non-EOF read failure, got: %q", out)
	}
}

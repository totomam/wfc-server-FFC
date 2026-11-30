package gamestats

import (
	"bytes"
	"log"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"wwfc/common"
	"wwfc/logging"
)

// Code audit of release 2dcfbc3, tier 3 ("smaller/cheap" items): gamestats' own fake frontend, mirroring
// gpcm/fake_frontend_test.go - gamestats has no existing test harness for HandlePacket to reuse, and the two
// packages' test binaries don't share process state (common.rpcFrontend is a per-test-binary global).

type gstatsFakeFrontend struct{}

var (
	gstatsFrontendOnce sync.Once
	gstatsFrontendMu   sync.Mutex
	gstatsFrontendSent = map[uint64][]string{}
	gstatsClosed       = map[uint64]bool{}
)

func (gstatsFakeFrontend) SendPacket(args common.RPCFrontendPacket, _ *struct{}) error {
	gstatsFrontendMu.Lock()
	defer gstatsFrontendMu.Unlock()
	gstatsFrontendSent[args.Index] = append(gstatsFrontendSent[args.Index], string(args.Data))
	return nil
}

func (gstatsFakeFrontend) CloseConnection(args common.RPCFrontendPacket, _ *struct{}) error {
	gstatsFrontendMu.Lock()
	defer gstatsFrontendMu.Unlock()
	gstatsClosed[args.Index] = true
	return nil
}

func startFakeFrontend(t *testing.T) {
	t.Helper()
	gstatsFrontendOnce.Do(func() {
		srv := rpc.NewServer()
		if err := srv.RegisterName("RPCFrontendPacket", gstatsFakeFrontend{}); err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go srv.Accept(l)

		dir := t.TempDir()
		cfg := "<Config><backendFrontendAddress>" + l.Addr().String() + "</backendFrontendAddress><logOutput>StdOut</logOutput></Config>"
		if err := os.WriteFile(filepath.Join(dir, "config.xml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		wd, _ := os.Getwd()
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		common.GetConfig() // loaded once, kept in memory
		_ = os.Chdir(wd)
	})
}

func takeSent(index uint64) []string {
	gstatsFrontendMu.Lock()
	defer gstatsFrontendMu.Unlock()
	s := gstatsFrontendSent[index]
	delete(gstatsFrontendSent, index)
	return s
}

func wasClosed(index uint64) bool {
	gstatsFrontendMu.Lock()
	defer gstatsFrontendMu.Unlock()
	return gstatsClosed[index]
}

func captureLog(t *testing.T, run func()) string {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	logging.SetLevel(2) // Error level - logging.Error is a no-op below this (logging/log.go)
	defer logging.SetLevel(0)
	run()
	return buf.String()
}

// TestHandlePacketOverlappingFinalMarkerDoesNotPanic: an attacker-controlled packet can make
// session.ReadBuffer[i:i+7] (the \final\ scan, this file's HandlePacket) look like it found an extra \final\
// immediately before the real one. Consuming that spurious match (the "i += 6" jump) skips past the real
// terminator's start index entirely, after which every later i reaches the same comparison with i+7 past the
// end of the buffer. "\final\final\" right at the end of the packet (with arbitrary filler before it) is exactly
// that: the first "\final\" is spurious, the second is the real terminator the earlier suffix check already
// required, and they share one overlapping byte (both need a '\' right where they meet).
func TestHandlePacketOverlappingFinalMarkerDoesNotPanic(t *testing.T) {
	startFakeFrontend(t)
	const idx = 800001
	NewConnection(idx, "203.0.113.80:1")
	defer func() { CloseConnection(idx); takeSent(idx) }()
	takeSent(idx) // drain the login-challenge packet NewConnection sends

	packet := []byte("ABCDEFG" + `\final\final\`)

	logged := captureLog(t, func() { HandlePacket(idx, packet) })

	if strings.Contains(logged, "Panic:") {
		t.Fatalf("HandlePacket panicked (recovered internally, but still a crash per malicious packet): %s", logged)
	}
}

// TestHandlePacketBufferOverflowClosesConnection (code audit of release 2dcfbc3, tier 3 "smaller/cheap" item):
// hitting the 0x4000 buffer cap used to just return, leaving ReadBuffer exactly as it was - the same oversized
// chunk re-triggers the identical overflow on every subsequent packet, forever. It must close the connection
// instead, same as serverbrowser's own overflow check already does.
func TestHandlePacketBufferOverflowClosesConnection(t *testing.T) {
	startFakeFrontend(t)
	const idx = 800002
	NewConnection(idx, "203.0.113.80:2")
	defer takeSent(idx)
	takeSent(idx)

	HandlePacket(idx, make([]byte, 0x4001))

	if !wasClosed(idx) {
		t.Fatal("expected the connection to be closed after a buffer overflow")
	}
}

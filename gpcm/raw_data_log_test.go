package gpcm

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"

	"wwfc/logging"
)

// Code audit of release 2dcfbc3, tier 3 item 9: "Raw data:" logging on parse errors can contain auth material.
// These drive the real HandlePacket path (same harness as TestCloseConnectionFreesIndex) with a fake "auth
// token" in the packet, and assert it never reaches a captured log line.

const fakeSecret = "THIS-IS-A-FAKE-AUTH-TOKEN-THAT-MUST-NEVER-REACH-THE-LOG"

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

func TestRawDataLoggedOnNullByteIsRedacted(t *testing.T) {
	startFakeFrontend(t)
	const idx = 700001
	NewConnection(idx, "203.0.113.70:1")
	defer func() { CloseConnection(idx); takeSent(idx) }()
	takeSent(idx) // drain the login-challenge packet NewConnection sends

	// A null byte anywhere before \final\ takes the null-byte branch (gpcm/main.go), which used to log the raw
	// chunk - including the fake secret - in full.
	packet := []byte("\\login\\\x00" + fakeSecret + "\\final\\")

	logged := captureLog(t, func() { HandlePacket(idx, packet) })

	if strings.Contains(logged, fakeSecret) {
		t.Fatalf("the fake auth token survived into the log output: %q", logged)
	}
	if !strings.Contains(logged, "Null byte in packet") {
		t.Fatalf("expected the null-byte error line, got: %q", logged)
	}
	if !strings.Contains(logged, "Raw data:") {
		t.Fatalf("expected a (redacted) Raw data line, got: %q", logged)
	}
}

func TestRawDataLoggedOnParseErrorIsRedacted(t *testing.T) {
	startFakeFrontend(t)
	const idx = 700002
	NewConnection(idx, "203.0.113.70:2")
	defer func() { CloseConnection(idx); takeSent(idx) }()
	takeSent(idx)

	// Two consecutive backslashes right after the start make ParseGameSpyMessage return ErrInvalidGameSpyCommand
	// (common/gamespy_message.go: keyEnd < 2) without ever containing a null byte, so this takes the parse-error
	// branch specifically, not the null-byte one above.
	packet := []byte(fmt.Sprintf("\\\\%s\\final\\", fakeSecret))

	logged := captureLog(t, func() { HandlePacket(idx, packet) })

	if strings.Contains(logged, fakeSecret) {
		t.Fatalf("the fake auth token survived into the log output: %q", logged)
	}
	if !strings.Contains(logged, "Error parsing message:") {
		t.Fatalf("expected the parse-error line, got: %q", logged)
	}
	if !strings.Contains(logged, "Raw data:") {
		t.Fatalf("expected a (redacted) Raw data line, got: %q", logged)
	}
}

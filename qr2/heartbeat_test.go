package qr2

import (
	"net"
	"testing"
	"wwfc/common"
)

// Regression test: a heartbeat whose self-reported public IP/port doesn't
// match the real observed source address used to be dropped entirely
// (logged and returned before the session was ever touched). It should now
// be corrected - overwritten with the real observed address - and the
// heartbeat processed as normal.
func TestHeartbeatOverwritesMismatchedPublicIP(t *testing.T) {
	addr := net.UDPAddr{IP: net.ParseIP("203.0.113.9"), Port: 27900}
	lookupAddr := makeLookupAddr(addr.String())

	// Pre-register the session as already authenticated so this test
	// doesn't also kick off the (now ~15s) challenge retry goroutine.
	mutex.Lock()
	sessions[lookupAddr] = &Session{
		Addr:          addr,
		Authenticated: true,
		Data:          map[string]string{},
	}
	mutex.Unlock()
	t.Cleanup(func() {
		mutex.Lock()
		delete(sessions, lookupAddr)
		mutex.Unlock()
	})

	realIP, realPort := common.IPFormatToString(addr.String())

	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to open test socket: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	buffer := buildHeartbeatBuffer(map[string]string{
		"gamename":   "mariokartwii", // -> ClientBigEndian, exercises the mismatch check
		"publicip":   "1",            // deliberately wrong
		"publicport": "1",            // deliberately wrong
	})

	heartbeat("TEST", conn, addr, buffer)

	mutex.Lock()
	session := sessions[lookupAddr]
	mutex.Unlock()

	if session == nil {
		t.Fatalf("expected the session to still exist after a corrected mismatch, not be dropped")
	}

	if session.Data["publicip"] != realIP || session.Data["publicport"] != realPort {
		t.Fatalf("expected the mismatched public address to be overwritten with %s:%s, got %s:%s",
			realIP, realPort, session.Data["publicip"], session.Data["publicport"])
	}
}

// buildHeartbeatBuffer builds a raw QR2 heartbeat payload: a throwaway
// command byte, a 4-byte session ID (unused by these tests), then
// null-separated key/value pairs with a trailing null, matching what
// heartbeat() parses out of a real packet.
func buildHeartbeatBuffer(fields map[string]string) []byte {
	buffer := []byte{0, 0, 0, 0, 0}
	for k, v := range fields {
		buffer = append(buffer, []byte(k)...)
		buffer = append(buffer, 0)
		buffer = append(buffer, []byte(v)...)
		buffer = append(buffer, 0)
	}
	return buffer
}

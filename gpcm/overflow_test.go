package gpcm

// TestHandlePacketBufferOverflowClosesConnection (code audit of release 2dcfbc3, tier 3 "smaller/cheap" item):
// hitting the 0x4000 buffer cap used to just return, leaving ReadBuffer exactly as it was - the same oversized
// chunk re-triggers the identical overflow on every subsequent packet, forever, wedging the connection. It must
// close the connection instead, same as serverbrowser's own overflow check already does.

import "testing"

func TestHandlePacketBufferOverflowClosesConnection(t *testing.T) {
	startFakeFrontend(t)
	const idx = 800100
	NewConnection(idx, "203.0.113.90:1")
	defer takeSent(idx)
	takeSent(idx) // drain the login-challenge packet NewConnection sends

	HandlePacket(idx, make([]byte, 0x4001))

	if !wasClosed(idx) {
		t.Fatal("expected the connection to be closed after a buffer overflow")
	}
}

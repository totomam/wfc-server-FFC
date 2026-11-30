package serverbrowser

import "testing"

// Regression test for HandlePacket not looping over more than one complete
// packet in a single TCP read. Before the fix, the second packet's bytes
// were left in the connection buffer and only processed once more data
// arrived - which, for a packet that was already complete on the wire,
// never happens.
func TestHandlePacket_CoalescedPackets(t *testing.T) {
	const index = 0x7e57c0a1
	t.Cleanup(func() { CloseConnection(index) })

	// Two complete KEEPALIVE_REPLY packets (2-byte big-endian size, 1-byte
	// command, no payload) coalesced into one read.
	one := []byte{0x00, 0x03, KeepaliveReply}
	data := append(append([]byte{}, one...), one...)

	HandlePacket(index, data, "203.0.113.10:12345")

	mutex.RLock()
	buffer := connBuffers[index]
	mutex.RUnlock()

	if buffer != nil && len(*buffer) != 0 {
		t.Fatalf("expected both coalesced packets to be consumed, %d byte(s) left in the buffer", len(*buffer))
	}
}

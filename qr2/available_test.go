package qr2

import (
	"bytes"
	"net"
	"sync"
	"testing"
)

type recordPacketConn struct {
	net.PacketConn
	mu     sync.Mutex
	writes [][]byte
}

func (c *recordPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	c.mu.Lock()
	c.writes = append(c.writes, bytes.Clone(p))
	c.mu.Unlock()
	return len(p), nil
}

// The AVAILABLE reply goes out twice (a lost single reply costs the DS 4 s).
func TestAvailableReplySentTwice(t *testing.T) {
	t.Chdir("..") // game_list.tsv
	c := &recordPacketConn{}
	pkt := append([]byte{AvailableRequest, 0, 0, 0, 0}, []byte("dental2ds\x00")...)
	waitGroup.Add(1)
	handleConnection(c, net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 1234}, pkt, len(pkt))

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.writes) != 2 || !bytes.Equal(c.writes[0], c.writes[1]) {
		t.Fatalf("%d replies, want 2 identical", len(c.writes))
	}
	if want := createResponseHeader(AvailableRequest, 0); !bytes.Equal(c.writes[0], want) {
		t.Fatalf("reply %x, want %x", c.writes[0], want)
	}

	// unknown game: no reply at all, as before
	c.writes = nil
	c.mu.Unlock()
	pkt = append([]byte{AvailableRequest, 0, 0, 0, 0}, []byte("nosuchgame\x00")...)
	waitGroup.Add(1)
	handleConnection(c, net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 1234}, pkt, len(pkt))
	c.mu.Lock()
	if len(c.writes) != 0 {
		t.Fatal("replied to an unknown game")
	}
}

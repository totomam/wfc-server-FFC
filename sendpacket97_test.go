package main

import (
	"net"
	"testing"
	"time"

	"wwfc/sendqueue"
)

// Batch 97: a client that does not read holds up its own packets only.
func TestSendPacketStuckClient(t *testing.T) {
	stuckPipe, stuckPeer := net.Pipe()
	okPipe, okPeer := net.Pipe()
	var stuck, ok net.Conn = sendqueue.New(stuckPipe, time.Minute, nil), sendqueue.New(okPipe, time.Minute, nil)
	defer stuckPeer.Close()
	defer okPeer.Close()
	got := make(chan string, 4)
	go func() {
		b := make([]byte, 64)
		for {
			n, err := okPeer.Read(b)
			if err != nil {
				return
			}
			got <- string(b[:n])
		}
	}()
	connMutex.Lock()
	old := connections
	connections = map[string]map[uint64]*net.Conn{"serverbrowser": {1: &stuck}, "gpcm": {2: &ok}}
	connMutex.Unlock()
	start := time.Now()
	send := func() error {
		return (&RPCFrontendPacket{}).SendPacket(RPCFrontendPacket{Server: "serverbrowser", Index: 1, Data: []byte("x")}, nil)
	}
	for i := 0; i < 3; i++ { // batch 137: the sender does not wait for its own client either
		if err := send(); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []string{"one", "two"} {
		if err := (&RPCFrontendPacket{}).SendPacket(RPCFrontendPacket{Server: "gpcm", Index: 2, Data: []byte(m)}, nil); err != nil {
			t.Fatal(err)
		}
		if g := <-got; g != m {
			t.Fatalf("got %q, want %q", g, m)
		}
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("another player's packets took %v", d)
	}
	_ = stuckPeer.Close()
	for i := 0; send() == nil; i++ {
		if i == 200 {
			t.Fatal("packets for a closed connection are still taken")
		}
		time.Sleep(5 * time.Millisecond)
	}
	connMutex.Lock()
	connections = old
	connMutex.Unlock()
}

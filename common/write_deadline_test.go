package common

import (
	"net"
	"testing"
	"time"
)

// TestWriteDeadlineBoundsAStalledPeer (code audit of release 2dcfbc3, tier 1 item 5): proves the mechanism
// RPCFrontendPacket.SendPacket (main.go) now relies on to avoid blocking forever on a client that stops
// reading - rpcMutex is held across that Write for every connection on every game server, so without a write
// deadline, one stalled client would freeze everyone else's connection too, not just its own.
//
// main.go's RPCFrontendPacket type can't be driven directly in a unit test: package main panics on init
// without a live config.xml present (same constraint noted in the A1/A3/A4 commits). This instead opens a
// real TCP connection whose peer never reads anything, confirming (a) a stalled peer does eventually make
// Write block, and (b) net.Conn.SetWriteDeadline bounds how long any single Write call can take - the exact
// guarantee SendPacket's fix depends on.
func TestWriteDeadlineBoundsAStalledPeer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()

	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- c
	}()

	clientConn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = clientConn.Close() }()

	var serverConn net.Conn
	select {
	case serverConn = <-accepted:
	case err := <-acceptErr:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Accept")
	}
	defer func() { _ = serverConn.Close() }()

	// Shrink the client's receive buffer, and never read from it, so the server's writes fill the kernel
	// buffers (and start blocking) quickly instead of after megabytes of data.
	if tc, ok := clientConn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(1024)
	}

	const perWriteDeadline = 200 * time.Millisecond
	buf := make([]byte, 64*1024)

	start := time.Now()
	var writeErr error
	for i := 0; i < 2000; i++ { // bounded as a safety net against an infinite loop if the peer somehow keeps up
		if err := serverConn.SetWriteDeadline(time.Now().Add(perWriteDeadline)); err != nil {
			t.Fatal(err)
		}
		if _, writeErr = serverConn.Write(buf); writeErr != nil {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("writing kept succeeding for 10s - the peer's receive buffer never filled as expected")
		}
	}
	elapsed := time.Since(start)

	if writeErr == nil {
		t.Fatal("expected Write to eventually time out against a peer that never reads")
	}
	// Each attempt is bounded by perWriteDeadline, so the whole loop finishing in a few seconds (not minutes,
	// and certainly not never) is exactly what a write deadline is for.
	if elapsed > 5*time.Second {
		t.Fatalf("Write took %v to fail - expected it bounded to roughly a few times %v", elapsed, perWriteDeadline)
	}
}

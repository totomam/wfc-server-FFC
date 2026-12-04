package main

import (
	"net"
	"net/rpc"
	"testing"
	"time"
	"wwfc/ffchold"
)

// Ops review S2: the frontend's shutdown path asks the backend over RPC to release its holds before it waits for
// in-flight requests. Holds with the RESERVATION (2 s) and server-browser (8 s) caps must both return promptly,
// and releaseBackendHolds must not wait for their caps. (The real holds select on ffchold.Stopping: tests in
// qr2 and serverbrowser.)
func TestReleaseBackendHoldsEndsHeldRequests(t *testing.T) {
	t.Cleanup(ffchold.ResetForTest)

	srv := rpc.NewServer()
	if err := srv.Register(&RPCPacket{}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go srv.Accept(l)
	client, err := rpc.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	done := make(chan time.Duration, 2)
	start := time.Now()
	for _, cap := range []time.Duration{2 * time.Second, 8 * time.Second} { // RESERVATION cap, SB hold cap
		go func(cap time.Duration) {
			if ffchold.Begin() {
				defer ffchold.End()
				select {
				case <-time.After(cap):
				case <-ffchold.Stopping():
				}
			}
			done <- time.Since(start)
		}(cap)
	}
	for ffchold.Active() < 2 && time.Since(start) < time.Second {
		time.Sleep(2 * time.Millisecond)
	}

	relStart := time.Now()
	releaseBackendHolds(client)
	if el := time.Since(relStart); el > 500*time.Millisecond {
		t.Fatalf("releaseBackendHolds took %v", el)
	}
	for i := 0; i < 2; i++ {
		if el := <-done; el > time.Second {
			t.Fatalf("hold returned after %v, want well under its cap", el)
		}
	}
	if ffchold.Active() != 0 {
		t.Fatalf("%d holds still active", ffchold.Active())
	}
	releaseBackendHolds(nil) // no client: no-op
}

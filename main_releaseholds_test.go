package main

import (
	"net"
	"net/rpc"
	"testing"
	"time"
	"wwfc/ffchold"
	"wwfc/qr2"
)

// Ops review S2: the frontend's shutdown path asks the backend over RPC to release its holds before it waits for
// in-flight requests. A RESERVATION held for its 2 s cap and an 8 s server-browser style hold must both return
// promptly, and releaseBackendHolds must not wait for their caps.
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
	go func() { // held RESERVATION: unknown host never finishes its self-lookup
		qr2.WaitHostSelfLookup(4294967000, 2*time.Second)
		done <- time.Since(start)
	}()
	go func() { // held server-browser answer
		if ffchold.Begin() {
			defer ffchold.End()
			select {
			case <-time.After(8 * time.Second):
			case <-ffchold.Stopping():
			}
		}
		done <- time.Since(start)
	}()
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

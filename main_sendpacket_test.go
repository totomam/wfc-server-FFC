package main

import (
	"net"
	"testing"
	"time"

	"wwfc/sendqueue"
)

// TestShutdownWithInFlightSend: a backend reload (ShutdownBackend locks rpcMutex, then waits on rpcBusyCount)
// while an in-flight request's handler is about to answer through SendPacket. Ops reproduced this with a hold
// whose End ran 2 ms before its answer was sent (StopAndDrain had already reported 0); it is the same for any
// in-flight packet. SendPacket must not need rpcMutex, or the two wait on each other forever.
func TestShutdownWithInFlightSend(t *testing.T) {
	for i := 0; i < 20; i++ {
		pipe, cli := net.Pipe()
		var srv net.Conn = sendqueue.New(pipe, time.Second, nil)
		go func() {
			b := make([]byte, 64)
			for {
				if _, err := cli.Read(b); err != nil {
					return
				}
			}
		}()

		rpcMutex.Lock()
		oldConns, oldIntegrated, oldClient := connections, integrated, rpcClient
		connections = map[string]map[uint64]*net.Conn{"gpcm": {7: &srv}}
		integrated, rpcClient = true, nil
		// A forwarded packet in flight (handleConnection: rpcBusyCount.Add under rpcMutex)
		rpcBusyCount.Add(1)
		rpcMutex.Unlock()

		handlerDone := make(chan error, 1)
		go func() {
			time.Sleep(2 * time.Millisecond) // the gap between ffchold.End and the answer
			err := (&RPCFrontendPacket{}).SendPacket(RPCFrontendPacket{Server: "gpcm", Index: 7, Data: []byte(`\lc\2\final\`)}, nil)
			rpcBusyCount.Done()
			handlerDone <- err
		}()

		shutdownDone := make(chan struct{})
		go func() {
			var uuid string
			_ = (&RPCFrontendPacket{}).ShutdownBackend(struct{}{}, &uuid) // returns with rpcMutex locked
			close(shutdownDone)
		}()

		select {
		case <-shutdownDone:
		case <-time.After(3 * time.Second):
			t.Fatalf("iteration %d: deadlock: ShutdownBackend waits on rpcBusyCount, SendPacket on rpcMutex", i)
		}
		if err := <-handlerDone; err != nil {
			t.Fatalf("iteration %d: SendPacket: %v", i, err)
		}
		connections, integrated, rpcClient = oldConns, oldIntegrated, oldClient
		rpcMutex.Unlock() // as startBackendProcess would after the reload
		_ = srv.Close()
		_ = cli.Close()
	}
}

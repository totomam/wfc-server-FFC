package nas

import (
	"net"
	"testing"
	"time"
)

// The limit for the console's close holds although something else keeps taking the deadline away.
func TestB164CloseLimitHolds(t *testing.T) {
	old := consoleCloseWait
	consoleCloseWait = 300 * time.Millisecond
	defer func() { consoleCloseWait = old }()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close() // it never closes by itself
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				_ = server.SetReadDeadline(time.Time{})
			}
		}
	}()
	done := make(chan struct{})
	go func() { closeAnswered("test", server, server.(*net.TCPConn), 1); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the client")
	}
}

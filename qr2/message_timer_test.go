package qr2

import (
	"net"
	"testing"
	"time"

	"github.com/linkdata/deadlock"
	"gvisor.dev/gvisor/pkg/sleep"
)

// TestSendClientMessageReturnsPromptlyOnAck (code audit of release 2dcfbc3, tier 3 "smaller/cheap" item):
// SendClientMessage's retry loop re-arms a 1-second time.AfterFunc every iteration but, before this fix, never
// stopped it - an ack that arrived before that second elapsed left the stale timer (and the goroutine it would
// run on) alive for up to another second after SendClientMessage had already returned. This drives the real
// retry loop with a real masterConn and confirms the ack path still returns immediately (the loop/ack mechanism
// itself is unchanged); the leaked-timer aspect specifically (fixed with a single tracked *time.Timer stopped on
// every exit path via defer - see the comment above it in message.go) is not independently observable from
// outside the function without a flaky sleep-and-poll assertion, and is verified by code review instead, same as
// this audit's other per-goroutine fixes that resist direct testing (A1's qr2.handleConnection/RPC recover()
// blocks).
func TestSendClientMessageReturnsPromptlyOnAck(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	oldConn := masterConn
	masterConn = conn
	defer func() { masterConn = oldConn }()

	const searchID = 90001
	receiver := &Session{
		Authenticated:   true,
		Data:            map[string]string{"dwc_pid": "90002"},
		login:           &LoginInfo{ProfileID: 90002, DeviceAuthenticated: true},
		messageMutex:    &deadlock.Mutex{},
		messageAckWaker: &sleep.Waker{},
		Addr:            net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 1},
	}

	mutex.Lock()
	sessionBySearchID[searchID] = receiver
	mutex.Unlock()
	defer func() {
		mutex.Lock()
		delete(sessionBySearchID, searchID)
		mutex.Unlock()
	}()

	// Assert the ack well before the first 1-second timer would fire.
	go func() {
		time.Sleep(20 * time.Millisecond)
		receiver.messageAckWaker.Assert()
	}()

	// A minimal NATNEG cookie-push message (SendClientMessage's other, simpler branch alongside the DWC match
	// command one) - needs no sender, group or reservation state, just a receiver.
	msg := []byte{0xfd, 0xfc, 0, 0, 0, 0, 0, 0, 0, 0}

	start := time.Now()
	SendClientMessage("203.0.113.1:5000", searchID, msg)
	elapsed := time.Since(start)

	if elapsed >= 1*time.Second {
		t.Fatalf("SendClientMessage took %v - expected it to return promptly on the ack, not wait out the retry timer", elapsed)
	}
	if receiver.login == nil {
		t.Fatal("the ack path must not have kicked the player (receiver.login cleared)")
	}
}

// TestSendClientMessageResendsQuickly (s213 ops item 4): a lost first copy is resent after clientMessageRetry
// (300 ms), not 1 s; the receiver acks the second copy.
func TestSendClientMessageResendsQuickly(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	dst, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	oldConn := masterConn
	masterConn = conn
	defer func() { masterConn = oldConn }()

	const searchID = 90011
	receiver := &Session{
		Authenticated:   true,
		Data:            map[string]string{"dwc_pid": "90012"},
		login:           &LoginInfo{ProfileID: 90012, DeviceAuthenticated: true},
		messageMutex:    &deadlock.Mutex{},
		messageAckWaker: &sleep.Waker{},
		Addr:            *dst.LocalAddr().(*net.UDPAddr),
	}
	mutex.Lock()
	sessionBySearchID[searchID] = receiver
	mutex.Unlock()
	defer func() {
		mutex.Lock()
		delete(sessionBySearchID, searchID)
		mutex.Unlock()
	}()

	// Drop the first copy, ack the second
	go func() {
		buf := make([]byte, 256)
		for n := 1; ; n++ {
			if _, _, err := dst.ReadFrom(buf); err != nil {
				return
			}
			if n == 2 {
				receiver.messageAckWaker.Assert()
				return
			}
		}
	}()

	start := time.Now()
	SendClientMessage("203.0.113.1:5000", searchID, []byte{0xfd, 0xfc, 0, 0, 0, 0, 0, 0, 0, 0})
	elapsed := time.Since(start)
	if elapsed < clientMessageRetry || elapsed >= 800*time.Millisecond {
		t.Fatalf("second copy acked after %v, want about %v", elapsed, clientMessageRetry)
	}
	if receiver.login == nil {
		t.Fatal("receiver kicked")
	}
}

func TestClientMessageTimeoutUnchanged(t *testing.T) {
	if clientMessageRetry > 400*time.Millisecond || clientMessageTimeout != 10*time.Second {
		t.Fatalf("retry %v / timeout %v", clientMessageRetry, clientMessageTimeout)
	}
}

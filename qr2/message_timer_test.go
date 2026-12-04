package qr2

import (
	"net"
	"sync/atomic"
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
		messageAckKey:   &atomic.Uint64{},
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

// TestSendClientMessageRetryInterval: the first packet is lost (no ack); the resend must go out after about
// 300 ms, not 1 s, and the ack of the resend ends the loop.
func TestSendClientMessageRetryInterval(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ds, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ds.Close() }()
	oldConn := masterConn
	masterConn = conn
	defer func() { masterConn = oldConn }()

	const searchID = 90003
	receiver := &Session{
		Authenticated:   true,
		Data:            map[string]string{"dwc_pid": "90004"},
		login:           &LoginInfo{ProfileID: 90004, DeviceAuthenticated: true},
		messageMutex:    &deadlock.Mutex{},
		messageAckWaker: &sleep.Waker{},
		messageAckKey:   &atomic.Uint64{},
		Addr:            *ds.LocalAddr().(*net.UDPAddr),
	}
	mutex.Lock()
	sessionBySearchID[searchID] = receiver
	mutex.Unlock()
	defer func() {
		mutex.Lock()
		delete(sessionBySearchID, searchID)
		mutex.Unlock()
	}()

	got := make(chan time.Time, 8)
	var first []byte
	go func() {
		buf := make([]byte, 512)
		for i := 0; i < 2; i++ {
			_ = ds.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, _, err := ds.ReadFrom(buf)
			if err != nil {
				return
			}
			if i == 0 {
				first = append([]byte{}, buf[:n]...)
			} else if string(first) != string(buf[:n]) {
				t.Errorf("resend differs from the first packet")
			}
			got <- time.Now()
			if i == 1 {
				receiver.messageAckWaker.Assert() // ack only the resend
			}
		}
	}()

	msg := []byte{0xfd, 0xfc, 0, 0, 0, 0, 0, 0, 0, 0}
	start := time.Now()
	SendClientMessage("203.0.113.1:5000", searchID, msg)
	elapsed := time.Since(start)
	t1, t2 := <-got, <-got
	if gap := t2.Sub(t1); gap < 200*time.Millisecond || gap > 700*time.Millisecond {
		t.Fatalf("resend gap %v, want about 300 ms", gap)
	}
	if elapsed > 900*time.Millisecond {
		t.Fatalf("SendClientMessage took %v after one lost packet", elapsed)
	}
	if receiver.login == nil {
		t.Fatal("player kicked")
	}
}

// TestSendClientMessageGiveUp: no ack at all still kicks after clientMessageTimeout (shortened here).
func TestSendClientMessageGiveUp(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	oldConn, oldTO := masterConn, clientMessageTimeout
	masterConn, clientMessageTimeout = conn, 1*time.Second
	defer func() { masterConn, clientMessageTimeout = oldConn, oldTO }()
	oldCB := gpErrorCallback
	kicked := make(chan uint32, 1)
	gpErrorCallback = func(pid uint32, _ string) { kicked <- pid }
	defer func() { gpErrorCallback = oldCB }()

	const searchID = 90005
	receiver := &Session{
		Authenticated:   true,
		Data:            map[string]string{"dwc_pid": "90006"},
		login:           &LoginInfo{ProfileID: 90006, DeviceAuthenticated: true},
		messageMutex:    &deadlock.Mutex{},
		messageAckWaker: &sleep.Waker{},
		messageAckKey:   &atomic.Uint64{},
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
	start := time.Now()
	SendClientMessage("203.0.113.1:5000", searchID, []byte{0xfd, 0xfc, 0, 0, 0, 0, 0, 0, 0, 0})
	if e := time.Since(start); e < 1*time.Second || e > 2*time.Second {
		t.Fatalf("gave up after %v, want about 1 s", e)
	}
	select {
	case pid := <-kicked:
		if pid != 90006 {
			t.Fatalf("kicked %d", pid)
		}
	default:
		t.Fatal("not kicked")
	}
}

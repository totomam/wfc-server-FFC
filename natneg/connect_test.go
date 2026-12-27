package natneg

import (
	"net"
	"sync"
	"testing"
	"time"
)

type recConn struct {
	fakeConn
	mu sync.Mutex
	at []time.Time
}

func (c *recConn) WriteTo(p []byte, a net.Addr) (int, error) {
	if len(p) > 7 && p[7] == NNConnectRequest {
		c.mu.Lock()
		c.at = append(c.at, time.Now())
		c.mu.Unlock()
	}
	return len(p), nil
}

func (c *recConn) n() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.at) }

// TestConnectResend: without a CONNECT_ACK the server resends CONNECT about every 200 ms (was 500 ms) to
// both clients, and stops once both have acked.
func TestConnectResend(t *testing.T) {
	rc := &recConn{}
	old := natnegConn
	natnegConn = rc
	defer func() { natnegConn = old }()

	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x1234, Clients: map[byte]*NATNEGClient{}}
	for i := byte(0); i < 2; i++ {
		s.Clients[i] = &NATNEGClient{Cookie: 0x1234, Index: i, ConnectingIndex: i, Result: map[byte]byte{},
			NegotiateIP: "127.0.0.1:1000" + string('0'+i), ServerIP: "127.0.0.1:2000" + string('0'+i), LocalIP: "127.0.0.1:3000"}
	}
	s.mutex.Lock()
	s.sendConnectRequests("test")
	s.mutex.Unlock()

	time.Sleep(650 * time.Millisecond)
	if n := rc.n(); n < 6 || n > 10 {
		t.Fatalf("%d CONNECT packets in 650 ms, want 8 (2 clients x 4 rounds at 200 ms)", n)
	}
	rc.mu.Lock()
	gap := rc.at[2].Sub(rc.at[0])
	rc.mu.Unlock()
	if gap < 150*time.Millisecond || gap > 400*time.Millisecond {
		t.Fatalf("resend gap %v, want about 200 ms", gap)
	}

	s.mutex.Lock()
	s.Clients[0].ConnectAck, s.Clients[1].ConnectAck = true, true
	s.mutex.Unlock()
	time.Sleep(300 * time.Millisecond)
	n := rc.n()
	time.Sleep(500 * time.Millisecond)
	if rc.n() != n {
		t.Fatal("still resending after both acks")
	}
}

// TestConnectResendCapped: a pair that never acks gets at most connectMaxTries CONNECT rounds (S2: spoofed
// INITs must not make the server send CONNECTs until the 30 s TTL). Intervals shortened for the test.
func TestConnectResendCapped(t *testing.T) {
	rc := &recConn{}
	old := natnegConn
	natnegConn = rc
	oldF, oldS := connectResend, connectSlowResend
	connectResend, connectSlowResend = 5*time.Millisecond, 10*time.Millisecond
	oldAt := consoleAt
	consoleAt = func(net.IP) bool { return true }
	defer func() { natnegConn, connectResend, connectSlowResend, consoleAt = old, oldF, oldS, oldAt }()

	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x1235, Clients: map[byte]*NATNEGClient{}}
	for i := byte(0); i < 2; i++ {
		s.Clients[i] = &NATNEGClient{Cookie: 0x1235, Index: i, ConnectingIndex: i, Result: map[byte]byte{},
			NegotiateIP: "127.0.0.1:1000" + string('0'+i), ServerIP: "127.0.0.1:2000" + string('0'+i), LocalIP: "127.0.0.1:3000"}
	}
	s.mutex.Lock()
	s.sendConnectRequests("test")
	s.mutex.Unlock()

	time.Sleep(time.Second) // 10 x 5 ms + 15 x 10 ms = 0.2 s of resends; then nothing more
	if n := rc.n(); n != 2*connectMaxTries {
		t.Fatalf("%d CONNECT packets, want %d (2 clients x %d rounds)", n, 2*connectMaxTries, connectMaxTries)
	}
	rc.mu.Lock()
	fast, slow := rc.at[2].Sub(rc.at[0]), rc.at[2*connectMaxTries-1].Sub(rc.at[2*connectMaxTries-3])
	rc.mu.Unlock()
	if slow <= fast {
		t.Fatalf("no back-off: first gap %v, last gap %v", fast, slow)
	}
}

package natneg

import (
	"net"
	"sync"
	"testing"
	"time"
)

// countConn counts CONNECT packets written per destination.
type countConn struct {
	fakeConn
	mu    sync.Mutex
	sends map[string][]time.Time
}

func (c *countConn) WriteTo(p []byte, a net.Addr) (int, error) {
	c.mu.Lock()
	c.sends[a.String()] = append(c.sends[a.String()], time.Now())
	c.mu.Unlock()
	return len(p), nil
}

func (c *countConn) count(addr string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sends[addr])
}

// An unacked CONNECT is resent every connectResend (200 ms) until the client acks it.
func TestConnectResendInterval(t *testing.T) {
	cc := &countConn{sends: map[string][]time.Time{}}
	old := natnegConn
	natnegConn = cc
	defer func() { natnegConn = old }()

	a := &NATNEGClient{Cookie: 1, Index: 0, ConnectingIndex: 0, Result: map[byte]byte{}, NegotiateIP: "192.0.2.10:5000", ServerIP: "192.0.2.10:5000"}
	b := &NATNEGClient{Cookie: 1, Index: 1, ConnectingIndex: 1, Result: map[byte]byte{}, NegotiateIP: "192.0.2.11:5000", ServerIP: "192.0.2.11:5000"}
	s := &NATNEGSession{Open: true, Version: 3, Cookie: 1, Clients: map[byte]*NATNEGClient{0: a, 1: b}}

	s.mutex.Lock()
	s.sendConnectRequests("test")
	s.mutex.Unlock()

	time.Sleep(3*connectResend + connectResend/2)
	// both acked: the loop stops
	s.mutex.Lock()
	a.ConnectAck, b.ConnectAck = true, true
	s.mutex.Unlock()
	n := cc.count("192.0.2.10:5000")
	if n < 3 || n > 5 {
		t.Fatalf("%d CONNECTs to client 0 in %v, want 4 (one every %v)", n, 3*connectResend+connectResend/2, connectResend)
	}
	time.Sleep(2 * connectResend)
	if m := cc.count("192.0.2.10:5000"); m > n+1 {
		t.Fatalf("still resending after the ack: %d -> %d", n, m)
	}
	mutex.Lock()
	s.Open = false
	mutex.Unlock()
}

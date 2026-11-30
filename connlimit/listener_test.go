package connlimit

import (
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

// TestListenerCap: max connections are served at once; one more is closed at once; closing one (twice) frees
// exactly one slot.
func TestListenerCap(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	const max = 3
	l := NewListener(inner, max, max)
	defer l.Close()
	accepted := make(chan net.Conn, 10)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				close(accepted)
				return
			}
			accepted <- c
		}
	}()
	dial := func() net.Conn {
		c, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	var server []net.Conn
	for i := 0; i < max; i++ {
		_ = dial()
		select {
		case c := <-accepted:
			server = append(server, c)
		case <-time.After(5 * time.Second):
			t.Fatal("not accepted", i)
		}
	}
	if l.Active() != max {
		t.Fatal("active", l.Active())
	}
	over := dial()
	_ = over.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := over.Read(make([]byte, 1)); err != io.EOF && !isReset(err) {
		t.Fatal("over the cap must be closed at once, got", err)
	}
	if l.Dropped() != 1 || l.Active() != max {
		t.Fatal("dropped", l.Dropped(), "active", l.Active())
	}
	select {
	case <-accepted:
		t.Fatal("a connection over the cap was handed out")
	default:
	}
	// Close twice: one slot back, not two
	_ = server[0].Close()
	_ = server[0].Close()
	if l.Active() != max-1 {
		t.Fatal("active after double close", l.Active())
	}
	_ = dial()
	select {
	case c := <-accepted:
		defer c.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("a freed slot must accept again")
	}
	if l.Active() != max {
		t.Fatal("active", l.Active())
	}
	if NewListener(inner, 0, 0).max != 1 {
		t.Fatal("max < 1")
	}
}

func isReset(err error) bool {
	if err == nil {
		return false
	}
	ne, ok := err.(*net.OpError)
	return ok && !ne.Timeout()
}

// fakeLn hands out in-memory connections whose RemoteAddr is chosen by the test (net.Pipe has no addresses).
type fakeLn struct{ ch chan net.Conn }

func (f *fakeLn) Accept() (net.Conn, error) {
	c, ok := <-f.ch
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}
func (f *fakeLn) Close() error   { return nil }
func (f *fakeLn) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8443} }

type addrConn struct {
	net.Conn
	remote net.Addr
	closed chan struct{}
}

func (c *addrConn) RemoteAddr() net.Addr { return c.remote }
func (c *addrConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return c.Conn.Close()
}

func newAddrConn(ip string) *addrConn {
	a, _ := net.Pipe()
	return &addrConn{Conn: a, remote: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}, closed: make(chan struct{})}
}

// Review of 6f3e3bb: one host must not be able to take every slot. With max 32 and 4 per key, an attacker on one
// IPv4 address, or rotating addresses inside one IPv6 /64, gets 4 connections; the owner on another address still
// connects; closing frees the key's slot exactly once.
func TestListenerPerKeyCap(t *testing.T) {
	f := &fakeLn{ch: make(chan net.Conn, 64)}
	l := NewListener(f, 32, 4)
	got := make(chan net.Conn, 64)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			got <- c
		}
	}()
	// offer one connection: the accepted wrapper, or nil when the listener closed it (over a cap)
	offer := func(ip string) net.Conn {
		c := newAddrConn(ip)
		f.ch <- c
		select {
		case w := <-got:
			return w
		case <-c.closed:
			return nil
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: neither accepted nor closed", ip)
			return nil
		}
	}
	var attacker []net.Conn
	for i := 0; i < 4; i++ {
		w := offer("198.51.100.7")
		if w == nil {
			t.Fatalf("attacker connection %d refused under the per-key cap", i)
		}
		attacker = append(attacker, w)
	}
	for i := 0; i < 3; i++ {
		if offer("198.51.100.7") != nil {
			t.Fatal("5th+ connection from one IPv4 address accepted")
		}
	}
	if offer("203.0.113.9") == nil {
		t.Fatal("owner on another address refused while the attacker holds its share")
	}
	for i := 0; i < 4; i++ { // IPv6: rotating inside one /64 is one key
		if offer(fmt.Sprintf("2001:db8:1:2::%x", i+1)) == nil {
			t.Fatalf("IPv6 connection %d refused under the per-key cap", i)
		}
	}
	if offer("2001:db8:1:2:ffff::1") != nil {
		t.Fatal("5th connection from one IPv6 /64 accepted")
	}
	if offer("2001:db8:1:3::1") == nil {
		t.Fatal("another /64 refused")
	}
	if Key(&net.TCPAddr{IP: net.ParseIP("::ffff:198.51.100.7"), Port: 1}) != "198.51.100.7" {
		t.Fatal("IPv4-mapped IPv6 must count as the IPv4 address")
	}
	// closing one attacker connection (twice) frees exactly one slot of that key
	_ = attacker[0].Close()
	_ = attacker[0].Close()
	if n := l.ActiveKey("198.51.100.7"); n != 3 {
		t.Fatalf("after one close the key holds %d, want 3", n)
	}
	if offer("198.51.100.7") == nil {
		t.Fatal("the freed slot was not reusable")
	}
	if offer("198.51.100.7") != nil {
		t.Fatal("over the share again after reuse")
	}
	if n := l.Active(); n != 4+1+4+1 {
		t.Fatalf("total active %d, want 10", n)
	}
	if l.Dropped() != 3+1+1 {
		t.Fatalf("dropped %d, want 5", l.Dropped())
	}
	close(f.ch)
}

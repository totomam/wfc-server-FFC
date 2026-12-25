package main

import (
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

// Batch 147: the reasons come from real TCP connections, not from made-up errors.
func TestCloseReason(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	pair := func() (client, server *net.TCPConn) {
		t.Helper()
		c, err := net.Dial("tcp4", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		s, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(); s.Close() })
		return c.(*net.TCPConn), s.(*net.TCPConn)
	}
	read := func(s net.Conn) string {
		_, err := s.Read(make([]byte, 8))
		if err == nil {
			t.Fatal("read gave no error")
		}
		return closeReason(err)
	}
	check := func(got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}

	c, s := pair()
	c.Close()
	check(read(s), "closed by the console")

	c, s = pair()
	_ = c.SetLinger(0) // close sends a reset
	c.Close()
	check(read(s), "reset")

	_, s = pair()
	_ = s.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	check(read(s), "silent for too long")

	_, s = pair()
	s.Close()
	check(read(s), "closed by the server")

	check(closeReason(&net.OpError{Op: "read", Err: syscall.ETIMEDOUT}), "lost (no answer to TCP)")
	check(closeReason(errors.New("x")), "ended: x")
}

package connlimit

import (
	"net"
	"testing"
	"time"
)

// The machine's own checks get in when every slot is taken, and take none.
func TestSkipLoopback(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := NewListener(inner, 1, 1)
	l.SkipLoopback = true
	defer l.Close()
	for i := 0; i < 5; i++ {
		c, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = inner.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
		s, err := l.Accept()
		if err != nil {
			t.Fatal(i, err)
		}
		defer s.Close()
	}
	if l.Active() != 0 || l.Dropped() != 0 {
		t.Errorf("active %d, dropped %d", l.Active(), l.Dropped())
	}
}

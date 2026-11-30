package connlimit

import (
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
	l := NewListener(inner, max)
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
	if NewListener(inner, 0).max != 1 {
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

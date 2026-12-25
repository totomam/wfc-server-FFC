package sendqueue

import (
	"bytes"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

func pair(t *testing.T) (server, client net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err = net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err = l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close(); client.Close() })
	return server, client
}

// The packets arrive complete and in order, also those sent just before Close.
func TestOrderAndClose(t *testing.T) {
	s, cl := pair(t)
	c := New(s, time.Second, func(err error) { t.Error("failed:", err) })
	var want bytes.Buffer
	for i := 0; i < 2000; i++ {
		p := []byte(`\bm\` + strconv.Itoa(i) + `\final\`)
		want.Write(p)
		if err := c.Send(p); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.Close()
	if c.Send([]byte("late")) == nil {
		t.Error("a packet after Close was taken")
	}
	_ = cl.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(cl)
	if err != nil || !bytes.Equal(got, want.Bytes()) {
		t.Errorf("%d of %d bytes arrived in order, %v", len(got), want.Len(), err)
	}
}

// stuck is a connection whose client takes nothing: a write ends at its deadline, which can be moved as on a real one.
type stuck struct {
	net.Conn
	mu       sync.Mutex
	deadline time.Time
	writes   chan struct{} // a write has started
	closed   chan struct{}
	once     sync.Once
}

func newStuck() *stuck {
	return &stuck{writes: make(chan struct{}, 100), closed: make(chan struct{})}
}
func (s *stuck) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deadline = t
	return nil
}
func (s *stuck) Write([]byte) (int, error) {
	s.writes <- struct{}{}
	for {
		s.mu.Lock()
		over := !time.Now().Before(s.deadline)
		s.mu.Unlock()
		if over {
			return 0, errors.New("nobody reads")
		}
		select {
		case <-s.closed:
			return 0, net.ErrClosed
		case <-time.After(5 * time.Millisecond):
		}
	}
}
func (s *stuck) Close() error { s.once.Do(func() { close(s.closed) }); return nil }

func (s *stuck) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-s.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the connection is still open")
	}
}

// A client that does not read holds up nobody, and is disconnected when it took nothing for the timeout.
func TestStuckClient(t *testing.T) {
	s := newStuck()
	failed := make(chan error, 2)
	c := New(s, 500*time.Millisecond, func(err error) { failed <- err })
	start := time.Now()
	for i := 0; i < 50; i++ {
		if err := c.Send(make([]byte, 100)); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > 400*time.Millisecond {
		t.Errorf("sending took %v", d)
	}
	select {
	case <-failed:
	case <-time.After(10 * time.Second):
		t.Fatal("the stuck client was kept")
	}
	s.waitClosed(t)
	if c.Send([]byte("x")) == nil {
		t.Error("a packet for a closed connection was taken")
	}
}

func TestFullQueue(t *testing.T) {
	s := newStuck()
	c := New(s, time.Minute, func(err error) { t.Error("reported as a failed write too:", err) })
	// The first packet is being written; from now on everything waits.
	if err := c.Send([]byte("first")); err != nil {
		t.Fatal(err)
	}
	<-s.writes
	for i := 0; i <= MaxQueued>>10; i++ {
		if err := c.Send(make([]byte, 1024)); err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
	}
	if err := c.Send([]byte("x")); !errors.Is(err, ErrFull) {
		t.Errorf("over the limit: %v", err)
	}
	s.waitClosed(t)
	waitIdle(t, c)
}

// waitIdle waits for the write goroutine to end, so that a late report still counts.
func waitIdle(t *testing.T, c *Conn) {
	t.Helper()
	for i := 0; i < 2000; i++ {
		c.mu.Lock()
		w := c.writing
		c.mu.Unlock()
		if !w {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("still writing")
}

// Close gives a stuck client one last timeout for everything, however much is queued.
func TestCloseOfStuckClient(t *testing.T) {
	const timeout = time.Second
	s := newStuck()
	c := New(s, timeout, func(err error) { t.Error("a close is not a failed write:", err) })
	_ = c.Send([]byte("first"))
	<-s.writes
	_ = c.Send([]byte("second"))
	time.Sleep(timeout / 2)
	start := time.Now()
	_ = c.Close()
	c.mu.Lock()
	s.mu.Lock()
	last := s.deadline
	s.mu.Unlock()
	c.mu.Unlock()
	if d := last.Sub(start); d < timeout || d > timeout+500*time.Millisecond {
		t.Errorf("the last deadline is %v after the close", d)
	}
	_ = c.Close() // a second close does not give more time
	s.mu.Lock()
	if s.deadline != last {
		t.Error("a second close moved the deadline")
	}
	s.mu.Unlock()
	s.waitClosed(t)
	waitIdle(t, c)
	if time.Now().Before(last) {
		t.Error("closed before the deadline")
	}
}

// What is queued when the server closes is written under the deadline of the close, not a new one.
func TestCloseKeepsDeadline(t *testing.T) {
	s := &slow{stuck: newStuck(), next: make(chan struct{})}
	c := New(s, time.Minute, nil)
	_ = c.Send([]byte("first"))
	<-s.writes
	_ = c.Send([]byte("second"))
	_ = c.Close()
	s.mu.Lock()
	last := s.deadline
	s.mu.Unlock()
	s.next <- struct{}{}
	<-s.writes // the second write
	s.mu.Lock()
	if s.deadline != last {
		t.Error("the queued data got a deadline of its own")
	}
	s.mu.Unlock()
	s.next <- struct{}{}
	s.waitClosed(t)
}

// slow finishes a write when it is told to.
type slow struct {
	*stuck
	next chan struct{}
}

func (s *slow) Write(b []byte) (int, error) {
	s.writes <- struct{}{}
	<-s.next
	return len(b), nil
}

// Nothing the client sends is handled once the server is closing the connection.
func TestReadAfterClose(t *testing.T) {
	s, cl := pair(t)
	c := New(s, time.Second, nil)
	_, _ = cl.Write([]byte("hello"))
	b := make([]byte, 16)
	if n, err := c.Read(b); n != 5 || err != nil {
		t.Fatal(n, err)
	}
	c.mu.Lock()
	c.closing = true // still writing its last packet
	c.mu.Unlock()
	_, _ = cl.Write([]byte("more"))
	if n, err := c.Read(b); n != 0 || err == nil {
		t.Errorf("read %d bytes after the close, %v", n, err)
	}
}

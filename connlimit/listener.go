package connlimit

import (
	"net"
	"sync"
	"sync/atomic"
)

// Listener caps the number of connections accepted from the wrapped listener that are open at the same time
// (the balance editor's own HTTPS listener). Over the cap, a new connection is closed at once, right after
// accept, and Accept goes on waiting for the next one: the server's accept loop never stalls, and a client over the
// cap sees an immediate close instead of hanging in the kernel backlog. Each accepted connection gives its slot
// back on its first Close (later Close calls don't release it again).
type Listener struct {
	net.Listener
	max     int
	active  atomic.Int64
	dropped atomic.Int64
}

// NewListener wraps ln with a cap of max concurrent connections (max < 1 = 1).
func NewListener(ln net.Listener, max int) *Listener {
	if max < 1 {
		max = 1
	}
	return &Listener{Listener: ln, max: max}
}

// Accept returns the next connection under the cap; connections over it are closed and skipped.
func (l *Listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.active.Add(1) > int64(l.max) {
			l.active.Add(-1)
			l.dropped.Add(1)
			_ = c.Close()
			continue
		}
		return &conn{Conn: c, l: l}, nil
	}
}

// Active is the number of open accepted connections; Dropped counts the connections closed over the cap.
func (l *Listener) Active() int    { return int(l.active.Load()) }
func (l *Listener) Dropped() int64 { return l.dropped.Load() }

type conn struct {
	net.Conn
	l    *Listener
	once sync.Once
}

func (c *conn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.l.active.Add(-1) })
	return err
}

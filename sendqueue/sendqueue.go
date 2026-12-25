// Package sendqueue gives a game connection its own outgoing queue (batch 137): the server hands a packet over and goes on,
// and a goroutine of the connection writes it. Like connlimit it is a package of its own because package main can't be
// unit-tested.
package sendqueue

import (
	"errors"
	"net"
	"sync"
	"time"
)

// MaxQueued: a connection with more than this many bytes waiting is closed. The data being written at that moment comes on
// top of it, so up to about twice as much can be held. The largest packets are a few KB.
const MaxQueued = 256 << 10

var ErrFull = errors.New("too much data is waiting for this client")

// Conn is a connection whose packets are written in the order of the Send calls.
type Conn struct {
	net.Conn
	timeout time.Duration
	failed  func(error) // called once when a write fails; may be nil

	mu      sync.Mutex
	queue   []byte
	writing bool // the write goroutine is running
	closing bool // no more packets; the connection closes once the queue is written, or when the last deadline is over
}

// New wraps c. Each write takes all that is queued and must be finished within timeout, or the client is disconnected.
func New(c net.Conn, timeout time.Duration, failed func(error)) *Conn {
	return &Conn{Conn: c, timeout: timeout, failed: failed}
}

// Send queues a packet and never waits for the client.
func (c *Conn) Send(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return net.ErrClosed
	}
	if len(c.queue) > MaxQueued {
		c.closing, c.queue = true, nil
		_ = c.Conn.Close() // a skipped packet would leave the client's stream out of sync
		return ErrFull
	}
	c.queue = append(c.queue, data...)
	if !c.writing {
		c.writing = true
		go c.write()
	}
	return nil
}

func (c *Conn) write() {
	for {
		c.mu.Lock()
		data := c.queue
		c.queue = nil
		if len(data) == 0 {
			c.writing = false
			closing := c.closing
			c.mu.Unlock()
			if closing {
				_ = c.Conn.Close()
			}
			return
		}
		var err error
		if !c.closing { // else Close has set the last deadline
			err = c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
		}
		c.mu.Unlock()
		if err == nil {
			_, err = c.Conn.Write(data)
		}
		if err != nil {
			c.mu.Lock()
			known := c.closing // closed by the server or already reported
			c.closing, c.writing, c.queue = true, false, nil
			c.mu.Unlock()
			_ = c.Conn.Close()
			if !known && c.failed != nil {
				c.failed(err)
			}
			return
		}
	}
}

// Close closes the connection after what is already queued was written, so an error message sent just before still arrives.
// All of that gets one last timeout.
func (c *Conn) Close() error {
	c.mu.Lock()
	writing := c.writing
	if writing && !c.closing && c.Conn.SetWriteDeadline(time.Now().Add(c.timeout)) != nil {
		writing = false // closed already
	}
	c.closing = true
	c.mu.Unlock()
	if writing {
		return nil // write closes it
	}
	return c.Conn.Close()
}

// Read returns nothing any more once the connection is closing.
func (c *Conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return 0, net.ErrClosed
	}
	return n, err
}

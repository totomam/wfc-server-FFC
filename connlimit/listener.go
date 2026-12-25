package connlimit

import (
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
)

// Listener caps the connections accepted from the wrapped listener that are open at the same time (the balance
// editor's own HTTPS listener): at most max in total and at most perKey from one client key (Key: an IPv4 address,
// or the /64 of an IPv6 address), so one host cannot take every slot and starve the owner on another address.
// Over either cap a new connection is closed at once, right after accept, and Accept goes on waiting for the next
// one: the server's accept loop never stalls, and a client over the cap sees an immediate close instead of hanging
// in the kernel backlog. Each accepted connection gives its slots back on its first Close (later Close calls don't
// release them again).
type Listener struct {
	net.Listener
	// SkipLoopback: connections from this machine itself (health checks) are never refused and take no slot. Set it before
	// the first Accept.
	SkipLoopback bool

	max     int
	perKey  int
	mu      sync.Mutex
	active  int
	keys    map[string]int
	dropped atomic.Int64
}

// NewListener wraps ln with a cap of max concurrent connections in total and perKey per client key
// (max < 1 = 1; perKey < 1 or > max = max).
func NewListener(ln net.Listener, max, perKey int) *Listener {
	if max < 1 {
		max = 1
	}
	if perKey < 1 || perKey > max {
		perKey = max
	}
	return &Listener{Listener: ln, max: max, perKey: perKey, keys: map[string]int{}}
}

// Key is the client key of a remote address: an IPv4 address (IPv4-mapped IPv6 included) as is, an IPv6 address as
// its /64 (one subscriber usually holds a whole /64). Anything unparsable is its own key.
func Key(addr net.Addr) string {
	s := addr.String()
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return KeyOf(ap.Addr())
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return KeyOf(a)
	}
	return s
}

// KeyOf is Key for a parsed address.
func KeyOf(a netip.Addr) string {
	a = a.WithZone("").Unmap()
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(64)
	if err != nil {
		return a.String()
	}
	return p.String()
}

// Accept returns the next connection under both caps; connections over one are closed and skipped.
func (l *Listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if a, ok := c.RemoteAddr().(*net.TCPAddr); ok && l.SkipLoopback && a.IP.IsLoopback() {
			return c, nil
		}
		key := Key(c.RemoteAddr())
		l.mu.Lock()
		ok := l.active < l.max && l.keys[key] < l.perKey
		if ok {
			l.active++
			l.keys[key]++
		}
		l.mu.Unlock()
		if !ok {
			l.dropped.Add(1)
			_ = c.Close()
			continue
		}
		return &conn{Conn: c, l: l, key: key}, nil
	}
}

func (l *Listener) release(key string) {
	l.mu.Lock()
	l.active--
	if l.keys[key]--; l.keys[key] <= 0 {
		delete(l.keys, key)
	}
	l.mu.Unlock()
}

// Active is the number of open accepted connections; ActiveKey those of one client key; Dropped counts the
// connections closed over a cap.
func (l *Listener) Active() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active
}
func (l *Listener) ActiveKey(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.keys[key]
}
func (l *Listener) Dropped() int64 { return l.dropped.Load() }

type conn struct {
	net.Conn
	l    *Listener
	key  string
	once sync.Once
}

// NetConn is the accepted connection itself; close it only through Close, which gives the slot back.
func (c *conn) NetConn() net.Conn { return c.Conn }

func (c *conn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.l.release(c.key) })
	return err
}

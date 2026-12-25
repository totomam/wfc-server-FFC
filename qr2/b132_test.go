package qr2

import (
	"net"
	"testing"
	"time"

	"wwfc/ffcmatch"
)

// With nn_cookie_group_only a NATNEG cookie only goes to a console of the sender's own match group; the server's own
// cookies always go out. Without it every cookie does.
func TestNNCookieGroupOnly(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	const id, key = 90132, 0x130000000132
	f := newAckFixture(t, id)
	f.receiver.SearchID = id
	from := &Session{Authenticated: true, SearchID: 90133, Addr: net.UDPAddr{IP: net.ParseIP("203.0.113.50"), Port: 5000}}
	mutex.Lock()
	sessions[key] = from
	mutex.Unlock()
	defer func() { mutex.Lock(); delete(sessions, key); mutex.Unlock() }()
	g := &Group{}
	group := func(a, b *Group) { mutex.Lock(); from.groupPointer, f.receiver.groupPointer = a, b; mutex.Unlock() }
	for _, c := range []struct {
		name   string
		only   bool
		sender string
		a, b   *Group
		sent   bool
	}{
		{"off, no group", false, "203.0.113.50:4000", nil, nil, true},
		{"on, same group", true, "203.0.113.50:4000", g, g, true},
		{"on, no group", true, "203.0.113.50:4000", nil, nil, false},
		{"on, other groups", true, "203.0.113.50:4000", g, &Group{GroupID: 1}, false},
		{"on, unknown address", true, "203.0.113.99:4000", g, g, false},
		{"on, the server's own", true, "", nil, nil, true},
	} {
		ffcmatch.SetConfigForTest(ffcmatch.Config{NNCookieGroupOnly: c.only})
		group(c.a, c.b)
		done := make(chan struct{})
		go func() { SendClientMessage(c.sender, id, natnegMsg); close(done) }()
		k, sent := f.next(200 * time.Millisecond)
		if sent {
			f.ack(k)
		}
		if sent != c.sent {
			t.Errorf("%s: sent %v, want %v", c.name, sent, c.sent)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: still busy", c.name)
		}
	}
	group(nil, nil)
}

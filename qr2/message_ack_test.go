package qr2

import (
	"encoding/binary"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linkdata/deadlock"
	"gvisor.dev/gvisor/pkg/sleep"
)

// ackFixture: a receiver session reachable by handleConnection (sessions map) and by SendClientMessage
// (sessionBySearchID), whose address is a real UDP socket that sees every client message.
type ackFixture struct {
	t        *testing.T
	ds       net.PacketConn
	receiver *Session
	addr     net.UDPAddr
	keys     chan uint32
}

func newAckFixture(t *testing.T, searchID uint64) *ackFixture {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ds, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	oldConn := masterConn
	masterConn = conn
	f := &ackFixture{t: t, ds: ds, addr: *ds.LocalAddr().(*net.UDPAddr), keys: make(chan uint32, 64)}
	f.receiver = &Session{
		Authenticated:   true,
		SessionID:       0x11223344,
		Data:            map[string]string{"dwc_pid": "90010"},
		login:           &LoginInfo{ProfileID: 90010, DeviceAuthenticated: true},
		messageMutex:    &deadlock.Mutex{},
		messageAckWaker: &sleep.Waker{},
		messageAckKey:   &atomic.Uint64{},
		Addr:            f.addr,
	}
	lookup := makeLookupAddr(f.addr.String())
	mutex.Lock()
	sessionBySearchID[searchID] = f.receiver
	sessions[lookup] = f.receiver
	mutex.Unlock()
	go func() {
		buf := make([]byte, 512)
		for {
			n, _, err := ds.ReadFrom(buf)
			if err != nil {
				return
			}
			if n >= 11 && buf[2] == ClientMessageRequest {
				f.keys <- binary.BigEndian.Uint32(buf[7:11])
			}
		}
	}()
	t.Cleanup(func() {
		mutex.Lock()
		delete(sessionBySearchID, searchID)
		delete(sessions, lookup)
		mutex.Unlock()
		masterConn = oldConn
		_ = conn.Close()
		_ = ds.Close()
	})
	return f
}

// ack delivers a DS CLIENT_MESSAGE_ACK (07 | instance key | message key) through the real QR2 handler.
func (f *ackFixture) ack(key uint32) {
	pkt := []byte{ClientMessageAckRequest, 0x11, 0x22, 0x33, 0x44}
	pkt = binary.BigEndian.AppendUint32(pkt, key)
	waitGroup.Add(1)
	handleConnection(f.ds, f.addr, pkt, len(pkt))
}

func (f *ackFixture) next(within time.Duration) (uint32, bool) {
	select {
	case k := <-f.keys:
		return k, true
	case <-time.After(within):
		return 0, false
	}
}

var natnegMsg = []byte{0xfd, 0xfc, 0, 0, 0, 0, 0, 0, 0, 0}

// TestClientMessageStaleAck: a duplicate ack of message N that arrives while N+1 is pending must not end
// N+1; N+1 keeps being resent until its own ack arrives.
func TestClientMessageStaleAck(t *testing.T) {
	f := newAckFixture(t, 90011)

	// Message N, acked with its own key.
	done := make(chan struct{})
	go func() { SendClientMessage("203.0.113.1:5000", 90011, natnegMsg); close(done) }()
	keyN, ok := f.next(time.Second)
	if !ok {
		t.Fatal("message N not sent")
	}
	f.ack(keyN)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("message N not ended by its ack")
	}

	// Message N+1; a late duplicate ack of N arrives while it is pending.
	done = make(chan struct{})
	start := time.Now()
	go func() { SendClientMessage("203.0.113.1:5000", 90011, natnegMsg); close(done) }()
	keyN1, ok := f.next(time.Second)
	if !ok || keyN1 != keyN+1 {
		t.Fatalf("message N+1 key %d, want %d", keyN1, keyN+1)
	}
	f.ack(keyN)
	if k, ok := f.next(time.Second); !ok || k != keyN1 {
		t.Fatalf("N+1 not resent after a stale ack of N (got %d, %v)", k, ok)
	}
	select {
	case <-done:
		t.Fatal("a stale ack of N ended message N+1")
	default:
	}
	f.ack(keyN1)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("message N+1 not ended by its own ack")
	}
	if time.Since(start) > 2*time.Second || f.receiver.login == nil {
		t.Fatal("N+1 took too long or the player was kicked")
	}
}

// TestClientMessageAckShortOrIdle: a short ack, or an ack while nothing is pending, wakes nothing (the next
// message is not pre-acked).
func TestClientMessageAckShortOrIdle(t *testing.T) {
	f := newAckFixture(t, 90012)
	f.ack(f.receiver.PacketCount + 1) // nothing pending yet: must not pre-arm the waker
	pkt := []byte{ClientMessageAckRequest, 0x11, 0x22, 0x33, 0x44, 0, 0}
	waitGroup.Add(1)
	handleConnection(f.ds, f.addr, pkt, len(pkt))

	done := make(chan struct{})
	go func() { SendClientMessage("203.0.113.1:5000", 90012, natnegMsg); close(done) }()
	k, _ := f.next(time.Second)
	if k2, ok := f.next(time.Second); !ok || k2 != k {
		t.Fatal("message not resent: pre-acked by an idle or short ack")
	}
	f.ack(k)
	<-done
}

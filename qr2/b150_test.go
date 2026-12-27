package qr2

import (
	"bytes"
	"log"
	"net"
	"os"
	"strings"
	"testing"
	"wwfc/logging"

	"gvisor.dev/gvisor/pkg/sleep"
)

func TestSenderApart(t *testing.T) {
	s := &Session{Addr: net.UDPAddr{IP: net.ParseIP("192.0.2.7"), Port: 40000}, login: &LoginInfo{GPPublicIP: "192.0.2.8:6000"}}
	for from, want := range map[string]bool{"": false, "192.0.2.7:5000": false, "192.0.2.8:5000": false, "192.0.2.200:5000": true, "192.0.2.7": false, "198.51.100.7:5000": true, "?": true} {
		if got := senderApart(from, s); got != want {
			t.Errorf("%q: %v, want %v", from, got, want)
		}
	}
}

// The shutdown line says whether the packet had the session's ID.
func TestShutdownSaysWhoseID(t *testing.T) {
	var out bytes.Buffer
	logging.SetLevel(4)
	log.SetOutput(&out)
	defer func() { log.SetOutput(os.Stderr); logging.SetLevel(0) }()
	addr := net.UDPAddr{IP: net.ParseIP("192.0.2.9"), Port: 40150}
	key := makeLookupAddr(addr.String())
	for _, c := range []struct {
		session, packet byte
		want            string
	}{{4, 4, "Client session shutdown"}, {4, 5, "ignored"}, {0, 5, "Client session shutdown"}} {
		out.Reset()
		mutex.Lock()
		delete(sessions, key)
		if c.session != 0 {
			sessions[key] = &Session{SessionID: uint32(c.session), Addr: addr, Data: map[string]string{}, messageAckWaker: &sleep.Waker{}}
		}
		mutex.Unlock()
		heartbeat("T", nil, addr, append([]byte{HeartbeatRequest, 0, 0, 0, c.packet}, "gamename\x00dental2ds\x00statechanged\x002\x00\x00"...))
		mutex.Lock()
		_, left := sessions[key]
		mutex.Unlock()
		if left != (c.want == "ignored") || !strings.Contains(out.String(), c.want) {
			t.Errorf("%+v: session left %v, log %q", c, left, out.String())
		}
	}
}

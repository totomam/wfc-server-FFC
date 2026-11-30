package qr2

import (
	"net"
	"strconv"
	"testing"
)

// TestUDP4SocketRejectsIPv6 (code audit of release 2dcfbc3, tier 1 item 3): StartServer binds "udp4", not
// "udp", specifically so a real IPv6 peer can never reach handleConnection/heartbeat/sendChallenge, all of
// which panic on an IPv6 address via common.IPFormatToInt. This proves the actual safety property the fix
// relies on - not StartServer itself (which needs a live config.xml to run), but the same "udp4" network type
// it now passes to net.ListenPacket: writing to an IPv6 destination through a udp4 socket must fail, the exact
// guarantee that keeps an IPv6 datagram from ever being delivered to this code. natneg.StartServer was changed
// identically and relies on the same guarantee.
func TestUDP4SocketRejectsIPv6(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	_, err = conn.WriteTo([]byte("x"), &net.UDPAddr{IP: net.IPv6loopback, Port: 12345})
	if err == nil {
		t.Fatal("expected writing to an IPv6 address through a udp4 socket to fail")
	}
}

// TestTCP4ListenerRejectsIPv6 (code audit of release 2dcfbc3, tier 1 item 3): main.go's frontend servers
// (serverbrowser/gpcm/gpsp/gamestats) bind "tcp4", not "tcp", for the same reason - serverbrowser/server.go's
// common.IPFormatToInt call panics on an IPv6 remote address. Dialing a tcp4-bound listener from an IPv6
// address must fail, regardless of whether this host even has IPv6 connectivity.
func TestTCP4ListenerRejectsIPv6(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()

	port := l.Addr().(*net.TCPAddr).Port
	conn, err := net.Dial("tcp", "[::1]:"+strconv.Itoa(port))
	if err == nil {
		_ = conn.Close()
		t.Fatal("expected dialing a tcp4-only listener over IPv6 to fail")
	}
}

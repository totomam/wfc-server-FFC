package main

import (
	"net"
	"runtime"
	"testing"
)

// TestGPCMLoginRTT: the RTT line is logged for the \login\ packet only; tcpRTT reads TCP_INFO on Linux.
func TestGPCMLoginRTT(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := net.Dial("tcp4", l.Addr().String())
		if err == nil {
			_, _ = c.Write([]byte("x"))
			defer c.Close()
			b := make([]byte, 1)
			_, _ = c.Read(b)
		}
	}()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	srtt, _, ok := tcpRTT(conn)
	if runtime.GOOS == "linux" && (!ok || srtt <= 0) {
		t.Fatalf("tcpRTT = %v, %v", srtt, ok)
	}
	if logGPCMLoginRTT(conn, []byte(`\ka\\final\`)) {
		t.Fatal("logged for a non-login packet")
	}
	if !logGPCMLoginRTT(conn, []byte(`\login\\challenge\abc\final\`)) {
		t.Fatal("not logged for the login packet")
	}
	if _, _, ok := tcpRTT(&net.UDPConn{}); ok {
		t.Fatal("tcpRTT ok on a non-TCP conn")
	}
}

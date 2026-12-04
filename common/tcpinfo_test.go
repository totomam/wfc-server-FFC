package common

import (
	"net"
	"runtime"
	"testing"
)

func TestTCPRTT(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := l.Accept()
		accepted <- c
	}()
	cli, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	srv := <-accepted
	defer srv.Close()
	_, _ = cli.Write([]byte("ping"))
	buf := make([]byte, 4)
	_, _ = srv.Read(buf)

	info, err := TCPRTT(srv)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		if !info.OK || info.RTT <= 0 {
			t.Fatalf("linux TCP_INFO: %+v", info)
		}
	} else if info.OK {
		t.Fatal("non-linux build must report OK = false")
	}

	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if info, err := TCPRTT(a); runtime.GOOS == "linux" && (err == nil || info.OK) {
		t.Fatal("a non-TCP conn must fail")
	}
}

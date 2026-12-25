package nas

import (
	"net"
	"testing"
)

func TestHealthChecksPassTheLimit(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if !limitConns(l).SkipLoopback {
		t.Error("this machine's own checks are limited")
	}
}

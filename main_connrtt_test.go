package main

import (
	"net"
	"runtime"
	"testing"
	"wwfc/common"
)

// The frontend answers the backend's ConnRTT RPC from the connection table (s213 item 5).
func TestFrontendConnRTT(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			buf := make([]byte, 1)
			_, _ = c.Read(buf)
		}
	}()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	rpcMutex.Lock()
	if connections["gpcm"] == nil {
		connections["gpcm"] = map[uint64]*net.Conn{}
	}
	connections["gpcm"][991] = &c
	rpcMutex.Unlock()
	defer func() {
		rpcMutex.Lock()
		delete(connections["gpcm"], 991)
		rpcMutex.Unlock()
	}()

	var info common.TCPRTTInfo
	if err := (&RPCFrontendPacket{}).ConnRTT(RPCFrontendPacket{Server: "gpcm", Index: 991}, &info); err != nil {
		t.Fatal(err)
	}
	if info.OK != (runtime.GOOS == "linux") {
		t.Fatalf("OK = %v on %s", info.OK, runtime.GOOS)
	}
	if err := (&RPCFrontendPacket{}).ConnRTT(RPCFrontendPacket{Server: "gpcm", Index: 992}, &info); err != ErrBadIndex {
		t.Fatalf("unknown index: %v", err)
	}
}

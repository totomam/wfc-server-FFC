package natneg

import (
	"net"
	"testing"
)

// A client keeps the network it registered from.
func TestClientKeepsItsNetwork(t *testing.T) {
	session := &NATNEGSession{Open: true, Version: 3, Cookie: 0x176, Clients: map[byte]*NATNEGClient{}}
	at := func(ip string, port int) net.Addr { return &net.UDPAddr{IP: net.ParseIP(ip), Port: port} }
	initFrom := func(a net.Addr, port byte) {
		session.handleInit(fakeConn{}, a, append([]byte{port, 0, 1, 10, 0, 0, 1, 0x20, 0x00}, "dental2ds\x00"...), "T", 3)
	}
	initFrom(at("192.0.2.1", 1000), PortTypeGamePort)
	initFrom(at("192.0.2.2", 1001), PortTypeNATNEG1)
	c := session.Clients[0]
	if c.ServerIP != "192.0.2.1:1000" || c.NegotiateIP != "192.0.2.2:1001" {
		t.Fatalf("%+v", c)
	}
	initFrom(at("198.51.100.1", 1000), PortTypeGamePort)
	initFrom(at("198.51.100.1", 1001), PortTypeNATNEG1)
	if c.ServerIP != "192.0.2.1:1000" || c.NegotiateIP != "192.0.2.2:1001" {
		t.Fatalf("moved: %+v", c)
	}
	initFrom(at("192.0.2.1", 1009), PortTypeGamePort) // a new port is fine
	if c.ServerIP != "192.0.2.1:1009" {
		t.Fatalf("%+v", c)
	}
	session.handleConnectReply(fakeConn{}, at("198.51.100.1", 1001), []byte{1, 0}, "T", 3)
	if c.ConnectAck {
		t.Fatal("acknowledged from another network")
	}
	session.handleConnectReply(fakeConn{}, at("192.0.2.2", 1001), []byte{1, 0}, "T", 3)
	if !c.ConnectAck {
		t.Fatal("its own acknowledgement was ignored")
	}
}

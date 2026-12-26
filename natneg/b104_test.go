package natneg

import (
	"net"
	"testing"
)

// Batch 104: the pair's result names both players although their QR2 sessions are gone when it is reported.
func TestReportAfterConsolesLeft(t *testing.T) {
	oldP, oldR := profileIDByAddr, natnegResult
	t.Cleanup(func() { profileIDByAddr, natnegResult = oldP, oldR })
	profileIDByAddr = func(string) (string, bool) { return "", false }
	var got []string
	natnegResult = func(cookie uint32, a, b string, result byte) {
		if cookie != 77 || result != 2 {
			t.Fatal(cookie, result)
		}
		got = append(got, a, b)
	}
	s := &NATNEGSession{Open: true, Cookie: 77, Clients: map[byte]*NATNEGClient{
		0: {Cookie: 77, Index: 0, ConnectingIndex: 1, Result: map[byte]byte{}, ServerIP: "192.0.2.1:1", ProfileID: "11"},
		1: {Cookie: 77, Index: 1, ConnectingIndex: 0, Result: map[byte]byte{}, ServerIP: "192.0.2.2:2", ProfileID: "12"},
	}}
	s.handleReport(fakeConn{}, clientAddr(s, 1), []byte{0, 0, 2, 0, 0, 0, 0, 0, 0}, "test", 3) // the other console's address: ignored
	if s.Clients[0].ConnectingIndex != 1 {
		t.Fatal("a report from another address counts")
	}
	s.handleReport(fakeConn{}, clientAddr(s, 0), []byte{0, 0, 2, 0, 0, 0, 0, 0, 0}, "test", 3)
	s.handleReport(fakeConn{}, clientAddr(s, 1), []byte{0, 1, 2, 0, 0, 0, 0, 0, 0}, "test", 3)
	if len(got) != 2 || got[0] != "12" || got[1] != "11" {
		t.Fatal(got)
	}
}

// clientAddr is the address client i of s reports from.
func clientAddr(s *NATNEGSession, i byte) net.Addr {
	a, err := net.ResolveUDPAddr("udp4", s.Clients[i].ServerIP)
	if err != nil {
		panic(err)
	}
	return a
}

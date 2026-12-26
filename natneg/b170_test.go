package natneg

import (
	"net"
	"testing"

	"wwfc/ffclimit"
)

// When strangers have filled the table, consoles in matchmaking still get a session.
func TestB170RoomForConsoles(t *testing.T) {
	ffclimit.Reset()
	defer ffclimit.Reset()
	oldMax, oldMore, oldAt := maxSessions, consoleSessions, consoleAt
	defer func() { maxSessions, consoleSessions, consoleAt = oldMax, oldMore, oldAt }()
	consoleAt = func(ip net.IP) bool { return ip.Equal(net.IPv4(192, 0, 2, 9)) }
	var made []uint32
	defer func() {
		mutex.Lock()
		defer mutex.Unlock()
		for _, c := range made {
			delete(sessions, c)
		}
	}()
	open := func(ip string, cookie uint32) bool {
		made = append(made, cookie)
		waitGroup.Add(1)
		handleConnection(fakeConn{}, &net.UDPAddr{IP: net.ParseIP(ip), Port: 5}, []byte{0xfd, 0xfc, 0x1e, 0x66, 0x6a, 0xb2, 3, NNPreInitRequest,
			byte(cookie >> 24), byte(cookie >> 16), byte(cookie >> 8), byte(cookie), 0, 0, 0, 0, 0, 0})
		mutex.Lock()
		defer mutex.Unlock()
		return sessions[cookie] != nil
	}
	mutex.Lock()
	maxSessions, consoleSessions = len(sessions)+1, 1
	mutex.Unlock()
	for i, c := range []struct {
		ip   string
		want bool
	}{{"192.0.2.1", true}, {"192.0.2.2", false}, {"192.0.2.9", true}, {"192.0.2.9", false}} {
		if got := open(c.ip, 0x17000000+uint32(i)); got != c.want {
			t.Errorf("%d %s: %v", i, c.ip, got)
		}
	}
}

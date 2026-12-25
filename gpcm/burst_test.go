package gpcm

import (
	"strconv"
	"strings"
	"testing"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
)

// FFC decomp SEC-174: a read that ends in the middle of the next message used to be held back whole until some later
// read happened to end on \final\, so a long login burst (one addbuddy per saved friend) could pile up to the 0x4000 cap.

func sessionForTest(idx uint64) *GameSpySession {
	mutex.Lock()
	defer mutex.Unlock()
	return sessionsByConnIndex[idx]
}

func TestHandlePacketKeepsPartialTail(t *testing.T) {
	startFakeFrontend(t)
	const idx = 800101
	NewConnection(idx, "203.0.113.91:1")
	takeSent(idx) // the login challenge

	HandlePacket(idx, []byte(`\ka\\final\\ka\\fi`))
	if sent := takeSent(idx); len(sent) != 1 {
		t.Fatal("the complete keep-alive must be answered at once, sent:", sent)
	}
	if got := string(sessionForTest(idx).ReadBuffer); got != `\ka\\fi` {
		t.Fatalf("the partial message must be kept, got %q", got)
	}
	HandlePacket(idx, []byte(`nal\`))
	if sent := takeSent(idx); len(sent) != 1 {
		t.Fatal("the completed keep-alive must be answered, sent:", sent)
	}
	if n := len(sessionForTest(idx).ReadBuffer); n != 0 {
		t.Fatal("nothing should be left over:", n)
	}
}

func TestHandlePacketLongBurstDoesNotOverflow(t *testing.T) {
	startFakeFrontend(t)
	const idx = 800102
	NewConnection(idx, "203.0.113.92:1")
	defer takeSent(idx)
	takeSent(idx)

	// 0x8000 bytes of 11-byte messages in reads of 1500: no read ends on a message boundary within the first 0x4000 bytes
	burst := strings.Repeat(`\ka\\final\`, 0x8000/len(`\ka\\final\`))
	const chunk = 1500
	for len(burst) > chunk {
		ffclimit.Reset() // this is about the buffer, not about the command limit of batch 134
		HandlePacket(idx, []byte(burst[:chunk]))
		burst = burst[chunk:]
	}
	HandlePacket(idx, []byte(burst))

	if wasClosed(idx) {
		t.Fatal("a long burst of complete messages must not close the connection")
	}
	if n := len(sessionForTest(idx).ReadBuffer); n != 0 {
		t.Fatal("nothing should be left over:", n)
	}
}

func TestFriendListIsCapped(t *testing.T) {
	startFakeFrontend(t)
	saved := ffcFriendSeen
	ffcFriendSeen = func(uint32, uint64, uint32) {}
	defer func() { ffcFriendSeen = saved }()

	g := &GameSpySession{ModuleName: "test", ConnIndex: 800103, LoggedIn: true, GameName: "dental2ds",
		User: database.User{ProfileId: 1000000095, UserId: 4242, GsbrCode: "VDEEJ"}}
	for i := 0; i < maxFriendsPerSession+10; i++ {
		g.addFriend(common.GameSpyCommand{Command: "addbuddy",
			OtherValues: map[string]string{"newprofileid": strconv.Itoa(1100000000 + i), "reason": ""}})
	}
	if len(g.FriendList) != maxFriendsPerSession {
		t.Fatal("friend list must stop at the cap, got", len(g.FriendList))
	}
}

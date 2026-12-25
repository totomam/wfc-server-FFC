package gpcm

import (
	"testing"
	"wwfc/common"
	"wwfc/database"
)

// A roster entry with the player's own friend code (addbuddy with their own profile id) is ignored: no error reply,
// no close, nothing added. The error reply made the DS drop the connection with 91010 (2026-12-15).
func TestAddSelfAsFriendIsIgnored(t *testing.T) {
	startFakeFrontend(t)
	called := false
	saved := ffcFriendSeen
	ffcFriendSeen = func(uint32, uint64, uint32) { called = true }
	defer func() { ffcFriendSeen = saved }()

	const idx = 9101
	g := &GameSpySession{ModuleName: "test", ConnIndex: idx, LoggedIn: true, GameName: "dental2ds",
		User: database.User{ProfileId: 1900000095, UserId: 4242, GsbrCode: "VDEEJ"}}
	g.addFriend(common.GameSpyCommand{Command: "addbuddy", OtherValues: map[string]string{"newprofileid": "1900000095", "reason": ""}})

	if sent := takeSent(idx); len(sent) != 0 {
		t.Fatal("no reply expected for a self-add, sent:", sent)
	}
	if g.WriteBuffer != "" {
		t.Fatal("nothing should be queued for a self-add:", g.WriteBuffer)
	}
	if wasClosed(idx) {
		t.Fatal("the connection must stay open")
	}
	if len(g.FriendList) != 0 || called {
		t.Fatal("a self-add must not be recorded:", g.FriendList, called)
	}
}

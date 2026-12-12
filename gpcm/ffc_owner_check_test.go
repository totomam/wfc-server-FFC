package gpcm

import (
	"strconv"
	"testing"
	"wwfc/common"
	"wwfc/database"
)

// Batch 14 ownership checks: an addbuddy for the friend-bot (challenge) id is handed to ffcplay with the SENDER's
// profile (the one being proved), whether or not anything is online at that id - and the friend-bot never becomes a
// mutual friend, since nobody can be logged in as it.
func TestFFCAddFriendBotReachesOwnerCheck(t *testing.T) {
	type seen struct {
		pid    uint32
		userID uint64
		newPID uint32
	}
	var got []seen
	saved := ffcFriendSeen
	ffcFriendSeen = func(pid uint32, userID uint64, newPID uint32) { got = append(got, seen{pid, userID, newPID}) }
	defer func() { ffcFriendSeen = saved }()

	g := &GameSpySession{ModuleName: "test", LoggedIn: true, GameName: "dental2ds",
		User: database.User{ProfileId: 1000000044, UserId: 4242, GsbrCode: "VDEEJ"}}
	bot := uint32(database.ChallengePIDMin + 123)
	add := func(pid uint32) {
		g.addFriend(common.GameSpyCommand{Command: "addbuddy", OtherValues: map[string]string{"newprofileid": itoa(pid), "reason": ""}})
	}
	add(bot)
	add(bot) // the next login's friend sync sends it again
	if len(got) != 2 || got[0] != (seen{1000000044, 4242, bot}) {
		t.Fatal("friend-bot add not passed on with the sender's profile:", got)
	}
	if g.isFriendAuthorized(bot) {
		t.Fatal("the friend-bot must never become a mutual friend")
	}
	if len(g.FriendList) != 1 || g.FriendList[0] != bot {
		t.Fatal("one-sided add kept once in the session's list:", g.FriendList)
	}

	// Wrong profile: another console adding the same code is passed on with ITS profile id (the database then finds
	// no check for that profile, database TestFFCOwnerChecksPostgres).
	other := &GameSpySession{ModuleName: "test", LoggedIn: true, GameName: "dental2ds",
		User: database.User{ProfileId: 1000000045, UserId: 4343, GsbrCode: "VDEEJ"}}
	other.addFriend(common.GameSpyCommand{Command: "addbuddy", OtherValues: map[string]string{"newprofileid": itoa(bot)}})
	if len(got) != 3 || got[2].pid != 1000000045 {
		t.Fatal(got)
	}
}

func itoa(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

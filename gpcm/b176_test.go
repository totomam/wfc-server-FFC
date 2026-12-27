package gpcm

import (
	"strings"
	"testing"

	"wwfc/common"
	"wwfc/database"
)

// A profile is shown to its own player and to the players on its friend list; everybody else gets the answer for a profile that
// does not exist.
func TestProfileOnlyForFriends(t *testing.T) {
	g, r := dentalPair(t)
	g.User.GsbrCode, r.User.GsbrCode = "VDEE0001", "VDEE0002"
	r.LocString = "MO=1:NAME=Rex"
	old := getProfileFromDB
	getProfileFromDB = func(pid uint32) (database.User, bool) {
		return database.User{ProfileId: pid, GsbrCode: "VDEE0002"}, true
	}
	defer func() { getProfileFromDB = old }()
	look := func(pid string) string {
		g.WriteBuffer = ""
		g.getProfile(common.GameSpyCommand{OtherValues: map[string]string{"profileid": pid, "id": "7"}})
		return g.WriteBuffer + strings.Join(takeSent(91), "")
	}
	if a := look("9002"); !strings.Contains(a, "NAME=Rex") {
		t.Errorf("friend: %q", a)
	}
	if a := look("9001"); !strings.Contains(a, `\pi\`) {
		t.Errorf("own profile: %q", a)
	}
	r.FriendList = nil
	stranger, unknown := look("9002"), look("9003")
	if !strings.Contains(stranger, `\err\2305\`) || strings.Contains(stranger, `\fatal\`) || strings.Contains(stranger, "Rex") || len(stranger) != len(unknown) {
		t.Errorf("stranger: %q, unknown: %q", stranger, unknown)
	}
}

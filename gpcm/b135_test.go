package gpcm

import (
	"testing"

	"wwfc/common"
	"wwfc/database"
)

// wl:exlogin is for the Wii: a DS session that sends it stays as it is, connected and with its own profile.
func TestExLoginIgnoredForDS(t *testing.T) {
	startFakeFrontend(t)
	g := &GameSpySession{ModuleName: "test", ConnIndex: 801351, LoggedIn: true, GameName: ffcGameName, UnitCode: UnitCodeDS,
		User: database.User{ProfileId: 1000000935, UserId: 4242, GsbrCode: "VDEEJ"}}
	takeSent(801351)
	g.exLogin(common.GameSpyCommand{Command: "wl:exlogin", OtherValues: map[string]string{"wl:ver": "0", "wl:sig": "x"}})
	if g.User.ProfileId != 1000000935 || !g.LoggedIn || g.DeviceAuthenticated || wasClosed(801351) || len(takeSent(801351)) != 0 {
		t.Errorf("changed: profile %d, closed %v", g.User.ProfileId, wasClosed(801351))
	}
}

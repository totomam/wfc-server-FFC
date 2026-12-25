package gpcm

import (
	"strings"
	"testing"

	"wwfc/database"
	"wwfc/ffclimit"
)

// Commands before the login are refused, and so is a second login on the same connection.
func TestLoginComesFirstAndOnce(t *testing.T) {
	startFakeFrontend(t)
	ffclimit.Reset()
	defer ffclimit.Reset()
	NewConnection(801361, "192.0.2.136:1")
	defer takeSent(801361)
	takeSent(801361)
	HandlePacket(801361, []byte(`\status\1\sesskey\1\statstring\x\locstring\\final\`))
	if sent := strings.Join(takeSent(801361), ""); !strings.Contains(sent, `\error\`) || !wasClosed(801361) {
		t.Errorf("a command before the login: %q, closed %v", sent, wasClosed(801361))
	}

	g := loginAsSession(801362)
	takeSent(801362)
	logged := captureLog(t, func() {
		HandlePacket(801362, []byte(`\login\\authtoken\NDSx\gamename\dental2ds\challenge\x\response\x\final\`))
	})
	if !strings.Contains(logged, "Attempt to login twice") {
		t.Errorf("a second login was not refused as one: %q", logged)
	}
	if sent := strings.Join(takeSent(801362), ""); !strings.Contains(sent, `\error\`) || !strings.Contains(sent, ErrLogin.ErrorString) || g.User.ProfileId != 1900000936 {
		t.Errorf("a second login: %q, profile %d", sent, g.User.ProfileId)
	}
}

// loginAsSession registers a logged-in session.
func loginAsSession(index uint64) *GameSpySession {
	g := &GameSpySession{ModuleName: "test", ConnIndex: index, LoggedIn: true, GameName: ffcGameName, RemoteAddr: "192.0.2.136:2",
		User: database.User{ProfileId: 1900000936, UserId: 4242, GsbrCode: "VDEEJ"}}
	mutex.Lock()
	sessionsByConnIndex[index] = g
	mutex.Unlock()
	return g
}

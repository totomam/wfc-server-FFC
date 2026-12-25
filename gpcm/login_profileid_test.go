package gpcm

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"

	"wwfc/common"
	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/logging"
)

func TestLoginProfileIDIgnoredForDS(t *testing.T) {
	ds, wii := &GameSpySession{ModuleName: "TEST", UnitCode: UnitCodeDS}, &GameSpySession{ModuleName: "TEST", UnitCode: UnitCodeWii}
	for _, tc := range []struct {
		g    *GameSpySession
		asks uint32
		ffc  bool
		got  uint32
	}{{ds, 222333444, false, 0}, {ds, 222333444, true, 0}, {ds, 0, true, 0}, {wii, 222333444, false, 222333444}, {wii, 222333444, true, 0}} {
		if got := tc.g.allowedLoginProfileID(tc.asks, tc.ffc); got != tc.got {
			t.Errorf("unit %d (ffc %v) asks %d: %d, want %d", tc.g.UnitCode, tc.ffc, tc.asks, got, tc.got)
		}
	}
}

func loginAs(gameCode, save string, unit byte, gameName, profileID string) *GameSpySession {
	tok := common.NASAuthToken{UserID: 987654321012, UnitCode: unit, Challenge: [8]byte{'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'}}
	copy(tok.GameCode[:], gameCode)
	copy(tok.GsbrCode[:], save)
	g := &GameSpySession{ModuleName: "TEST", ConnIndex: 800134, RemoteAddr: "192.0.2.34:5000"}
	ffclimit.Reset()
	defer ffclimit.Reset()
	auth := tok.Marshal()
	g.login(common.GameSpyCommand{Command: "login", OtherValues: map[string]string{
		"authtoken": auth, "gamename": gameName, "profileid": profileID, "challenge": "x", "response": generateResponse(g.Challenge, "abcdefgh", auth, "x"), "firewall": "1", "port": "0"}})
	return g
}

// Through login() itself: a save of this game never logs in as another game or as a Wii, whatever game code the token has.
func TestLoginRefusesOtherGameWithFFCSave(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	logging.SetLevel(4)
	defer func() { log.SetOutput(os.Stderr); logging.SetLevel(0) }()
	for _, code := range []string{"VDEE", "VDEJ", "VDE", "vde", "RMCE", ""} {
		for _, c := range []struct {
			unit byte
			name string
		}{{UnitCodeWii, "mariokartwii"}, {UnitCodeWii, "dental2ds"}, {UnitCodeDS, "mariokartds"}, {UnitCodeDS, ""}} {
			buf.Reset()
			g := loginAs(code, "VDEEabcdefg", c.unit, c.name, "222333444")
			if g.LoggedIn || g.User.ProfileId != 0 || !strings.Contains(buf.String(), "names another game or unit code") {
				t.Errorf("code %q, unit %d, name %q: logged in %v, log %.300s", code, c.unit, c.name, g.LoggedIn, buf.String())
			}
		}
	}
	buf.Reset()
	if g := loginAs("VDEE", "RMCEabcdefg", UnitCodeWii, "mariokartwii", "222333444"); g.LoggedIn || !strings.Contains(buf.String(), "names another game") {
		t.Error("a VDEE code with another game's save")
	}
}

// Live Postgres (FFC_TEST_PG=1): the game itself logs in, and a profile id named by it is ignored.
func TestLoginKeepsOwnProfileIDPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	saved := db
	db = database.Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer func() { db.Close(); db = saved }()
	db.UpdateTables()
	clean := func() { _ = db.DeleteUsersForTest(987654321012) }
	clean()
	defer clean()
	for _, code := range []string{"VDEE", "VDEJ"} {
		g := loginAs(code, code+"b134abc", UnitCodeDS, ffcGameName, "222333444")
		if g.User.ProfileId < 1000000000 || g.User.GsbrCode != code+"b134abc" {
			t.Errorf("%s: profile %d, save %q", code, g.User.ProfileId, g.User.GsbrCode)
		}
	}
}

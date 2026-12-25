package gpcm

import (
	"strings"
	"testing"

	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/logging"
)

// A new save that asked for a profile before it hung up is not taken for one with error 60000.
func TestNoStatusWarning(t *testing.T) {
	startFakeFrontend(t)
	ffclimit.Reset()
	defer ffclimit.Reset()
	old := getProfileFromDB
	defer func() { getProfileFromDB = old }()
	getProfileFromDB = func(uint32) (database.User, bool) { return database.User{}, false }
	for i, lookup := range []bool{false, true} {
		g := loginAsSession(uint64(801451 + i))
		g.UnitCode = UnitCodeDS
		logged := captureLog(t, func() {
			logging.SetLevel(3) // warnings too
			if lookup {
				HandlePacket(g.ConnIndex, []byte(`\getprofile\\sesskey\1\profileid\1900000001\id\2\final\`))
			}
			g.noteLoginWithoutStatus()
		})
		if got := strings.Contains(logged, "LOGIN-NO-STATUS"); got == lookup {
			t.Errorf("asked for a profile %v: warned %v\n%s", lookup, got, logged)
		}
		takeSent(g.ConnIndex)
	}
}

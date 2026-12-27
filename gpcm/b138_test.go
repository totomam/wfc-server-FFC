package gpcm

import (
	"strings"
	"sync"
	"testing"

	"wwfc/database"
	"wwfc/ffclimit"
)

// A profile looked up while its player changes it is the old or the new one, never a mix (run with -race).
func TestProfileChangeWhileLookedUp(t *testing.T) {
	startFakeFrontend(t)
	ffclimit.Disabled.Store(true)
	defer ffclimit.Disabled.Store(false)
	old := saveProfile
	defer func() { saveProfile = old }()
	saveProfile = func(u *database.User, data map[string]string) error {
		u.FirstName = data["firstname"]
		return nil
	}
	a, b := loginAsSession(801381), loginAsSession(801382)
	a.User.GsbrCode, b.User.GsbrCode = "VDEEAAAAAAA", "VDEEBBBBBBB"
	b.User.ProfileId = 1900000938
	a.FriendList = []uint32{b.User.ProfileId}
	mutex.Lock()
	sessions[a.User.ProfileId] = a
	mutex.Unlock()
	defer func() {
		mutex.Lock()
		delete(sessions, a.User.ProfileId)
		delete(sessionsByConnIndex, 801381)
		delete(sessionsByConnIndex, 801382)
		mutex.Unlock()
		takeSent(801381)
		takeSent(801382)
	}()
	long := strings.Repeat("L", maxProfileName)
	HandlePacket(801381, []byte(`\updatepro\\sesskey\1\firstname\S\final\`))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			HandlePacket(801381, []byte(`\updatepro\\sesskey\1\firstname\`+long+`\final\`))
			HandlePacket(801381, []byte(`\updatepro\\sesskey\1\firstname\S\final\`))
		}
	}()
	replies := 0
	for i := 0; i < 600; i++ {
		HandlePacket(801382, []byte(`\getprofile\\sesskey\1\profileid\1900000936\id\2\final\`))
		for _, p := range takeSent(801382) {
			_, rest, ok := strings.Cut(p, `\firstname\`)
			if !ok {
				t.Fatalf("no profile: %.200q", p)
			}
			replies++
			if name, _, _ := strings.Cut(rest, `\`); name != "S" && name != long {
				t.Fatalf("a name nobody set: %.40q", name)
			}
		}
	}
	wg.Wait()
	if replies != 600 {
		t.Errorf("%d replies", replies)
	}
}

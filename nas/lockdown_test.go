package nas

import (
	"errors"
	"testing"
	"wwfc/ffclockdown"
)

func lockdownLoginFields(userID string) map[string][]byte {
	return map[string][]byte{
		"gamecd":  []byte("VDEE"),
		"userid":  []byte(userID),
		"gsbrcd":  []byte("VDEEabcdefg"),
		"unitcd":  []byte("0"),
		"devname": []byte{'P', 0, 'l', 0, 'a', 0, 'y', 0},
	}
}

func TestLockdown(t *testing.T) {
	oldFn := nasConsoleHasProfile
	t.Cleanup(func() { nasConsoleHasProfile = oldFn; ffclockdown.Set(false) })
	known := map[uint64]bool{4380745552628: true}
	var dbErr error
	calls := 0
	nasConsoleHasProfile = func(uid uint64) (bool, error) {
		calls++
		return known[uid], dbErr
	}

	// Off: a new console logs in and the database is never asked.
	ffclockdown.Set(false)
	if p := login("NAS", lockdownLoginFields("1234567890123")); p["returncd"] != "001" {
		t.Fatal("lockdown off: new console must log in:", p)
	}
	if calls != 0 {
		t.Fatal("lockdown off must not query the database")
	}

	ffclockdown.Set(true)
	if p := login("NAS", lockdownLoginFields("4380745552628")); p["returncd"] != "001" {
		t.Fatal("lockdown on: known console must log in:", p)
	}
	if p := login("NAS", lockdownLoginFields("1234567890123")); p["returncd"] != "103" || p["token"] != "" {
		t.Fatal("lockdown on: new console must be refused without a token:", p)
	}
	dbErr = errors.New("db down")
	if p := login("NAS", lockdownLoginFields("4380745552628")); p["returncd"] != "103" {
		t.Fatal("lockdown on + database error must fail closed:", p)
	}
}

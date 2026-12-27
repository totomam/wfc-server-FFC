package database

import (
	"errors"
	"testing"

	"wwfc/ffclimit"
)

// New profiles from one address have a limit; logins of existing ones do not count.
func TestNewProfileLimitPostgres(t *testing.T) {
	db := startRestoreTestDB(t)
	defer db.Close()
	const first = 88817600000
	var users []uint64
	for i := uint64(0); i < 40; i++ {
		users = append(users, first+i)
	}
	f := &restoreTestFixture{t: t, db: &db, users: users}
	f.clean()
	defer f.clean()
	login := func(uid uint64, ip string) error {
		_, err := db.LoginUserToGPCM(uid, "VDEE1760", 0, false, 0, ip, "", false)
		return err
	}
	n := int(ffclimit.NewProfile.Burst)
	for i := 0; i < n; i++ {
		if err := login(users[i], "192.0.2.176"); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := login(users[n], "192.0.2.176"); !errors.Is(err, ErrTooManyNewProfiles) {
		t.Errorf("over the limit: %v", err)
	}
	if err := login(users[0], "192.0.2.176"); err != nil {
		t.Errorf("an existing profile: %v", err)
	}
	if err := login(users[n], "192.0.2.177"); err != nil {
		t.Errorf("another address: %v", err)
	}
}

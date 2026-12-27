package database

import (
	"errors"
	"testing"
	"time"
)

// Batch 98 (owner): a ban covers the console (user_id), whatever save or address it uses; another console on the banned
// address gets in. The ban calls say whether the profile exists.
func TestBanCoversConsolePostgres(t *testing.T) {
	db := startRestoreTestDB(t)
	defer db.Close()
	const console, other, family = 88812398001, 88812398002, 88812398003 // as large as real ones: over 32 bits
	f := &restoreTestFixture{t: t, db: &db, users: []uint64{console, other, family}}
	f.clean()
	defer f.clean()
	f.user(900019801, console, "VDEE9801", "Banned")
	f.user(900019802, other, "VDEE9802", "Other")
	f.user(900019803, family, "VDEE9803", "Family")
	if _, err := db.pool.Exec(db.ctx, `UPDATE users SET last_ip_address = '192.0.2.10' WHERE profile_id IN (900019801, 900019803)`); err != nil {
		t.Fatal(err)
	}
	login := func(uid uint64, gsbrcd, ip string) error {
		_, err := db.LoginUserToGPCM(uid, gsbrcd, 0, false, 0, ip, "Name", false)
		return err
	}
	if err := login(console, "VDEE98NN", "192.0.2.10"); err != nil {
		t.Fatal("before the ban:", err)
	}
	if ok, err := db.BanUser(900019899, true, time.Hour, "x", "", "test"); ok || err != nil {
		t.Fatalf("banning a missing profile: %v %v", ok, err)
	}
	if ok, err := db.BanUser(900019801, true, time.Hour, "x", "", "test"); !ok || err != nil {
		t.Fatalf("ban: %v %v", ok, err)
	}
	for _, tc := range []struct {
		name, gsbrcd, ip string
		uid              uint64
		banned           bool
	}{
		{"the profile", "VDEE9801", "192.0.2.10", console, true},
		{"a save made before", "VDEE98NN", "198.51.100.1", console, true},
		{"a new save elsewhere", "VDEE98N2", "198.51.100.2", console, true},
		{"another player", "VDEE9802", "198.51.100.3", other, false},
		{"another console, same address", "VDEE9803", "192.0.2.10", family, false},
	} {
		if err := login(tc.uid, tc.gsbrcd, tc.ip); errors.Is(err, ErrProfileBannedTOS) != tc.banned || !tc.banned && err != nil {
			t.Errorf("%s: %v, want banned %v", tc.name, err, tc.banned)
		}
	}
	// Batch 175: the same for GameStats.
	if _, err := db.LoginUserToGameStats(console, "VDEE98NN"); !errors.Is(err, ErrProfileBannedTOS) {
		t.Errorf("GameStats, banned console: %v", err)
	}
	if u, err := db.LoginUserToGameStats(other, "VDEE9802"); err != nil || u.ProfileId != 900019802 || u.Restricted {
		t.Errorf("GameStats, another player: %+v %v", u, err)
	}
	var hit uint32
	if err := db.pool.QueryRow(db.ctx, SearchBanByAddress, "192.0.2.10", "", 900019803, int64(family), time.Now().UTC()).Scan(&hit); err != nil || hit != 900019801 {
		t.Fatalf("address match: %d %v", hit, err)
	}
	if ok, err := db.UnbanUser(900019801); !ok || err != nil {
		t.Fatalf("unban: %v %v", ok, err)
	}
	if err := login(console, "VDEE98NN", "192.0.2.10"); err != nil {
		t.Fatal("after the unban:", err)
	}
	if _, err := db.LoginUserToGameStats(console, "VDEE98NN"); err != nil {
		t.Errorf("GameStats after the unban: %v", err)
	}
	if ok, err := db.UnbanUser(900019899); ok || err != nil {
		t.Fatalf("unbanning a missing profile: %v %v", ok, err)
	}
}

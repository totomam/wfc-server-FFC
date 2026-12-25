package database

import (
	"testing"
	"time"
)

// Batch 147: a ban counts for every save of the console, and only while it runs.
func TestProfileBannedPostgres(t *testing.T) {
	db := startRestoreTestDB(t)
	defer db.Close()
	const console, other = 88814700001, 88814700002
	f := &restoreTestFixture{t: t, db: &db, users: []uint64{console, other}}
	f.clean()
	defer f.clean()
	f.user(900014701, console, "VDEE4701", "Banned")
	f.user(900014702, console, "VDEE4702", "Second")
	f.user(900014703, other, "VDEE4703", "Other")
	check := func(step string, first, second bool) {
		t.Helper()
		for pid, want := range map[uint32]bool{900014701: first, 900014702: second, 900014703: false, 900014799: false} {
			if got, err := db.ProfileBanned(pid); err != nil || got != want {
				t.Errorf("%s: %d banned %v (%v), want %v", step, pid, got, err, want)
			}
		}
	}
	ban := func(length time.Duration) {
		t.Helper()
		if ok, err := db.BanUser(900014701, false, length, "x", "", "test"); !ok || err != nil {
			t.Fatalf("ban: %v %v", ok, err)
		}
	}
	check("before", false, false)
	ban(time.Hour)
	check("banned", true, true)
	ban(-time.Hour)
	check("run out", false, false)
	ban(time.Hour)
	if ok, err := db.UnbanUser(900014701); !ok || err != nil {
		t.Fatalf("unban: %v %v", ok, err)
	}
	check("lifted", false, false)
}

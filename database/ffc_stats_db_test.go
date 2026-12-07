package database

import (
	"os"
	"testing"
	"time"
	"wwfc/common"
)

func TestFFCStatsPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	addr := os.Getenv("FFC_TEST_PG_ADDR")
	if addr == "" {
		addr = "127.0.0.1"
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: addr, DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	db.UpdateTables() // migrations are idempotent

	day := time.Date(2031, 1, 5, 0, 0, 0, 0, time.UTC) // far future: no clash with other tests' rows
	clean := func() {
		for _, q := range []string{`DELETE FROM ffc_searches WHERE profile_id BETWEEN 900000401 AND 900000409`,
			`DELETE FROM ffc_downloads WHERE day >= '2031-01-01'`, `DELETE FROM ffc_restore_funnel WHERE day >= '2031-01-01'`,
			`DELETE FROM ffc_daily_snapshot WHERE day >= '2031-01-01'`, `DELETE FROM ffc_country_daily WHERE day >= '2031-01-01'`,
			`DELETE FROM ffc_playtime_daily WHERE profile_id BETWEEN 900000401 AND 900000409`,
			`DELETE FROM ffc_battles WHERE host_pid BETWEEN 900000401 AND 900000409`} {
			db.pool.Exec(db.ctx, q) //nolint:errcheck
		}
	}
	clean()
	defer clean()

	from, to := time.Date(2031, 1, 5, 11, 0, 0, 0, time.UTC), time.Date(2031, 1, 6, 11, 0, 0, 0, time.UTC)
	opp, mt := uint32(900000402), 0
	if err := db.InsertSearch(Search{ProfileID: 900000401, StartedAt: from.Add(time.Hour), EndedAt: from.Add(time.Hour + 6*time.Second),
		Outcome: SearchMatched, WaitMS: 6000, MType: &mt, OpponentPID: &opp}); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertSearch(Search{ProfileID: 900000403, StartedAt: from.Add(2 * time.Hour), EndedAt: from.Add(2*time.Hour + time.Minute),
		Outcome: SearchCancelled, WaitMS: 60000}); err != nil {
		t.Fatal(err)
	}
	for _, v := range [][2]int{{3, 2}, {1, 1}} { // count adds, unique never goes down
		if err := db.AddDownloads(day, "bonus", "3", v[0], v[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AddRestoreFunnel(day, RestoreFunnel{PageViews: 4, Submits: 2, Ambiguous: 1, AmbiguousCandidates: 3}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddRestoreFunnel(day, RestoreFunnel{PageViews: 1, Success: 1, Submits: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddCountryLogins(day, "US", 3); err != nil {
		t.Fatal(err)
	}
	if err := db.AddCountryLogins(day, "US", 2); err != nil {
		t.Fatal(err)
	}
	if err := db.AddCountryLogins(day, "us", 1); err == nil {
		t.Fatal("lower-case country code accepted")
	}
	if err := db.AddSnapshotCounters(day, 5, 3); err != nil {
		t.Fatal(err)
	}
	if err := db.AddSnapshotCounters(day, 2, 2); err != nil {
		t.Fatal(err)
	}
	// Derived counts: 2 playtime rows that day, 1 connected battle inside the bounds (one outside, one not connected).
	for _, pid := range []int64{900000401, 900000402} {
		if err := db.AddPlaytime(uint32(pid), day, 60, 0, 0, 60); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range []Battle{{HostPID: 900000401, GuestPID: 900000402, ReservedAt: from.Add(time.Hour), Connected: true, WhoLeft: "guest"},
		{HostPID: 900000403, GuestPID: 900000404, ReservedAt: to.Add(time.Hour), Connected: true},
		{HostPID: 900000405, GuestPID: 900000406, ReservedAt: from.Add(time.Hour)}} {
		if _, err := db.InsertBattle(b); err != nil {
			t.Fatal(err)
		}
	}
	players, sessions, err := db.SnapshotCounts(day, from, to)
	if err != nil || players != 2 || sessions != 1 {
		t.Fatal(players, sessions, err)
	}
	disk, age := 71.2, 5.5
	if err := db.SetSnapshotDerived(day, SnapshotDerived{Players: players, Sessions: sessions, DiskPct: &disk, BackupAgeH: &age}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSnapshotDerived(day, SnapshotDerived{Players: players, Sessions: sessions}); err != nil { // nil keeps the last value
		t.Fatal(err)
	}
	var who string
	if err := db.pool.QueryRow(db.ctx, `SELECT who_left FROM ffc_battles WHERE host_pid = 900000401`).Scan(&who); err != nil || who != "guest" {
		t.Fatal(who, err)
	}

	st, err := db.StatsSince(day, from)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Snapshots) != 1 {
		t.Fatal(st.Snapshots)
	}
	s := st.Snapshots[0]
	if s.Day != "2031-01-05" || s.Logins != 7 || s.PeakOnline != 3 || s.DistinctPlayers != 2 || s.Sessions != 1 || s.DiskPct == nil ||
		*s.DiskPct < 71.1 || *s.DiskPct > 71.3 || s.NewestBackupAge == nil || *s.NewestBackupAge != 5.5 {
		t.Fatalf("%+v", s)
	}
	if len(st.Downloads) != 1 || st.Downloads[0].Count != 4 || st.Downloads[0].Unique != 2 {
		t.Fatal(st.Downloads)
	}
	if len(st.Funnel) != 1 || st.Funnel[0].PageViews != 5 || st.Funnel[0].Submits != 3 || st.Funnel[0].Success != 1 ||
		st.Funnel[0].AmbiguousCandidates != 3 {
		t.Fatal(st.Funnel)
	}
	if len(st.Countries) != 1 || st.Countries[0].Logins != 5 {
		t.Fatal(st.Countries)
	}
	if len(st.Searches) != 2 || st.Searches[0].Outcome != SearchMatched || st.Searches[0].OpponentPID == nil || *st.Searches[0].OpponentPID != 900000402 ||
		st.Searches[0].MType == nil || st.Searches[1].MType != nil || st.Searches[1].WaitMS != 60000 {
		t.Fatalf("%+v", st.Searches)
	}
}

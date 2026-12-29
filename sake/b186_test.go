package sake

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"

	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcmatch"
)

// plazaForTest: nobody has battled anybody, and equally fitting teams keep the nearest strength first.
func plazaForTest(t *testing.T, battled ...int32) {
	t.Helper()
	rated, mix := plazaRated, plazaMix
	t.Cleanup(func() { plazaRated, plazaMix = rated, mix })
	plazaRated = func(uint32, []database.SakeRecord) (map[int32]bool, error) {
		m := map[int32]bool{}
		for _, id := range battled {
			m[id] = true
		}
		return m, nil
	}
	plazaMix = func(uint32, int32) uint32 { return 0 }
}

func b186Search(t *testing.T, profile uint32, filter string, fill int, found ...database.SakeRecord) (ids []int32) {
	t.Helper()
	ffcmatch.SetConfigForTest(ffcmatch.Config{PlazaFill: fill})
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	got, err := addPlazaTeams(3026, nil, profile, StorageRequestCommon{Filter: filter, Max: 24}, slices.Clone(found))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		ids = append(ids, r.RecordId)
	}
	return ids
}

func b186Teams(t *testing.T) (exact, near, far []database.SakeRecord) {
	old := getPlazaTeams
	t.Cleanup(func() { getPlazaTeams = old })
	exact = []database.SakeRecord{plazaTeam(1, 101, 750, ""), plazaTeam(2, 102, 760, "")}
	near = []database.SakeRecord{plazaTeam(3, 103, 762, ""), plazaTeam(4, 104, 770, ""), plazaTeam(5, 105, 800, "")}
	far = []database.SakeRecord{plazaTeam(6, 106, 900, ""), plazaTeam(7, 107, 362, ""), plazaTeam(8, 108, 117, "")}
	getPlazaTeams = func(_ int, _ *SakeTable, _ string, _ []string, expr string) ([]database.SakeRecord, error) {
		if expr == "" {
			return slices.Concat(exact, near, far), nil
		}
		return slices.Concat(exact, near), nil
	}
	return exact, near, far
}

func TestB186BattledTeamsLast(t *testing.T) {
	exact, _, _ := b186Teams(t)
	plazaForTest(t, 1, 3, 6)
	for name, c := range map[string]struct{ got, want []int32 }{
		"whole list":      {b186Search(t, 99, plazaSearch, 0, exact...), []int32{2, 1, 4, 5, 7, 8, 3, 6}},
		"room for four":   {b186Search(t, 99, plazaSearch, 4, exact...), []int32{2, 1, 4, 5}},
		"exact are kept":  {b186Search(t, 99, plazaSearch, 1, exact...), []int32{2, 1}},
		"stronger search": {b186Search(t, 99, "team_rank>=850 AND team_rank<930 AND player_level>=18 AND player_level<=20", 0), []int32{6}},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: %v, want %v", name, c.got, c.want)
		}
	}
	plazaRated = func(uint32, []database.SakeRecord) (map[int32]bool, error) { return nil, errors.New("no database") }
	if got := b186Search(t, 99, plazaSearch, 4, exact...); !reflect.DeepEqual(got, []int32{1, 2, 3, 4}) {
		t.Errorf("without the ratings: %v", got)
	}
}

// Equally fitting teams change from player to player and day to day; the ones out of range still come by strength.
func TestB186AddedTeamsTakeTurns(t *testing.T) {
	b186Teams(t)
	mix := plazaMix
	if a, again := mix(1, 5), mix(1, 5); a != again || a == mix(2, 5) || a == mix(1, 6) {
		t.Error("the mix is not one per player and team")
	}
	plazaForTest(t)
	plazaMix = mix
	first := map[int32]bool{}
	for p := uint32(1000); p < 1060; p++ {
		got := b186Search(t, p, plazaSearch, 0)
		first[got[0]] = true
		if len(got) != 8 || !reflect.DeepEqual(got[5:], []int32{6, 7, 8}) {
			t.Fatalf("player %d: %v", p, got)
		}
	}
	if len(first) != 5 {
		t.Errorf("only %d of 5 teams are ever first", len(first))
	}
}

// Live Postgres: a team the player rated is known as battled, somebody else's rating doesn't count, and it moves down the list.
func TestB186BattledTeamsPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	saved := db
	db = database.Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer func() { db.Close(); db = saved }()
	const player, somebody = 1900000986, 1900000987
	game := common.GameInfo{Name: "dental2ds", GameID: 3026}
	var teams []database.SakeRecord
	for i, table := range []string{"tbl_main_na", "tbl_main_na", "tbl_main"} {
		r := plazaTeam(0, 1900000990+int32(i), 760, "2026-12-29T00:00:00")
		r.GameId, r.TableId = game.GameID, table
		var err error
		if r.RecordId, err = db.InsertSakeRecord(r); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.DeleteSakeRecord(r.GameId, r.TableId, r.RecordId, r.OwnerId) }()
		teams = append(teams, r)
	}
	for _, c := range []struct{ team, rater int32 }{{0, player}, {2, player}, {1, somebody}} {
		if _, _, err := db.RateSakeRecord(game.GameID, teams[c.team].TableId, teams[c.team].RecordId, c.rater, 200); err != nil {
			t.Fatal(err)
		}
	}
	rated, err := plazaRated(player, teams)
	if err != nil || len(rated) != 2 || !rated[teams[0].RecordId] || !rated[teams[2].RecordId] {
		t.Fatal(rated, err)
	}
	got, err := addPlazaTeams(game.GameID, GetTable("dental2ds", "tbl_main_na"), player, StorageRequestCommon{TableID: "tbl_main_na", Filter: plazaSearch, Max: 1}, slices.Clone(teams))
	if err != nil || len(got) != 3 || got[0].RecordId != teams[1].RecordId {
		t.Fatal(got, err)
	}
}

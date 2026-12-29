package sake

import (
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"wwfc/common"
	"wwfc/database"
)

const plazaSearch = "team_rank>=692 AND team_rank<833 AND player_level>=18 AND player_level<=20 AND group1=1 AND group2=1"

// Today's Top Picks of December 25 for the same player.
const plazaStronger = "team_rank>=883 AND team_rank<962 AND player_level>=18 AND player_level<=20 AND group1=3 AND group2=4"

func TestPlazaFilter(t *testing.T) {
	noGroups, rank, lowest, ok := plazaFilter(plazaSearch)
	if !ok || rank != 762 || lowest != 0 || noGroups != "team_rank>=692 AND team_rank<833 AND player_level>=18 AND player_level<=20" {
		t.Errorf("%q, %d, %d, %v", noGroups, rank, lowest, ok)
	}
	if _, _, lowest, ok := plazaFilter(plazaStronger); !ok || lowest != 883 {
		t.Errorf("the stronger search: lowest %d, %v", lowest, ok)
	}
	for _, expr := range []string{"", "ownerid=5", "group1=1 AND group2=1", "team_rank>=1 OR team_rank<5", plazaSearch + " AND ownerid=5",
		"team_rank>=1 AND team_rank<5) OR (1=1", "team_rank>=900 AND team_rank<800"} {
		if _, _, _, ok := plazaFilter(expr); ok {
			t.Errorf("%q was taken for the game's search", expr)
		}
	}
}

func plazaTeam(id, owner int32, rank int, updated string) database.SakeRecord {
	return database.SakeRecord{RecordId: id, OwnerId: owner, Fields: map[string]database.SakeField{
		"team_rank":   {Type: database.SakeFieldTypeInt, Value: strconv.Itoa(rank)},
		"update_time": {Type: database.SakeFieldTypeDateAndTime, Value: updated}}}
}

func TestAddPlazaTeams(t *testing.T) {
	old := getPlazaTeams
	defer func() { getPlazaTeams = old }()
	plazaForTest(t)
	near := []database.SakeRecord{plazaTeam(1, 11, 789, ""), plazaTeam(2, 12, 799, "")}
	all := append([]database.SakeRecord{plazaTeam(3, 13, 117, ""), plazaTeam(4, 14, 879, ""), plazaTeam(5, 99, 882, ""), plazaTeam(6, 16, 362, ""), plazaTeam(7, 17, 1100, "")}, near...)
	getPlazaTeams = func(_ int, _ *SakeTable, _ string, _ []string, expr string) ([]database.SakeRecord, error) {
		if strings.Contains(expr, "883") {
			return nil, nil
		}
		if expr == "" {
			return append([]database.SakeRecord(nil), all...), nil
		}
		return append([]database.SakeRecord(nil), near...), nil
	}
	ids := func(max, offset int32, filter string, owners []int32, found ...database.SakeRecord) []int32 {
		req := StorageRequestCommon{TableID: "tbl_main_na", Filter: filter, Max: max, Offset: offset, Sort: "update_time desc"}
		req.OwnerIDs.Int = owners
		got, err := addPlazaTeams(3026, nil, 99, req, found)
		if err != nil {
			t.Fatal(err)
		}
		out := []int32{}
		for _, r := range got {
			out = append(out, r.RecordId)
		}
		return out
	}
	for name, c := range map[string]struct{ got, want []int32 }{
		"nothing found":   {ids(24, 0, plazaSearch, nil), []int32{1, 2, 4, 7, 6, 3}}, // never the player's own team (5)
		"one exact match": {ids(24, 0, plazaSearch, nil, all[0]), []int32{3, 1, 2, 4, 7, 6}},
		"stronger":        {ids(24, 0, plazaStronger, nil), []int32{7}}, // only 7 is strong enough
		"room for three":  {ids(3, 0, plazaSearch, nil), []int32{1, 2, 4}},
		"no room":         {ids(1, 0, plazaSearch, nil, all[0]), []int32{3}},
		"another filter":  {ids(24, 0, "ownerid=5", nil), []int32{}},
		"some owners":     {ids(24, 0, plazaSearch, []int32{11}), []int32{}},
		"a later page":    {ids(24, 24, plazaSearch, nil), []int32{}},
		"no limit asked":  {ids(0, 0, plazaSearch, nil), []int32{}},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: teams %v, want %v", name, c.got, c.want)
		}
	}
	getPlazaTeams = func(int, *SakeTable, string, []string, string) ([]database.SakeRecord, error) {
		return nil, errors.New("no database")
	}
	req := StorageRequestCommon{Filter: plazaSearch, Max: 24}
	if got, err := addPlazaTeams(3026, nil, 99, req, all[:1]); err == nil || len(got) != 1 {
		t.Errorf("after an error: %d teams, %v", len(got), err)
	}
	if !GetTable("dental2ds", "tbl_main_na").TeamPlaza || !GetTable("dental2ds", "tbl_main").TeamPlaza {
		t.Error("not switched on for both games")
	}
}

// Live Postgres: the game's own search finds a team of other groups, through the real request handler.
func TestPlazaSearchPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	saved := db
	db = database.Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer func() { db.Close(); db = saved }()
	game := common.GameInfo{Name: "dental2ds", GameID: 3026}
	const owner, other = 1900000939, 1900000940
	req := StorageRequestCommon{TableID: "tbl_main_na"}
	for k, v := range map[string]string{"player_level": "20", "player_symbol": "200", "formation": "0", "ai_1": "0", "ai_2": "0", "ai_3": "0",
		"ai_4": "0", "team_rank": "789", "group1": "4", "group2": "5"} {
		req.Values.RecordFields = append(req.Values.RecordFields, ffcField(k, "intValue", v))
	}
	for n := 1; n <= 5; n++ {
		for k, v := range ffcValidSlot(n, "102") {
			if !strings.HasSuffix(k, "_name") {
				req.Values.RecordFields = append(req.Values.RecordFields, ffcField(k, "intValue", v.Value))
			}
		}
		req.Values.RecordFields = append(req.Values.RecordFields, ffcField("rev"+strconv.Itoa(n)+"_name", "unicodeStringValue", "V"))
	}
	req.Values.RecordFields = append(req.Values.RecordFields, ffcField("team_name", "unicodeStringValue", "Test"), ffcField("player_name", "unicodeStringValue", "ops"))
	r := createRecord("test", owner, game, req).CreateRecordResponse
	if r == nil || r.CreateRecordResult != ResultSuccess {
		t.Fatalf("create: %+v", r)
	}
	defer deleteRecord("test", owner, game, StorageRequestCommon{TableID: "tbl_main_na", RecordID: r.RecordID})
	search := func(profile uint32) int {
		q := StorageRequestCommon{TableID: "tbl_main_na", Filter: plazaSearch, Sort: "update_time desc", Max: 24, Fields: ArrayOfString{String: []string{"recordid", "team_rank"}}}
		res := searchForRecords("test", profile, game, q).SearchForRecordsResponse
		if res == nil || res.SearchForRecordsResult != ResultSuccess {
			t.Fatalf("search: %+v", res)
		}
		return len(res.Values.ArrayOfRecordValue)
	}
	if mine, others := search(owner), search(other); others < 1 || mine != others-1 {
		t.Errorf("another player sees %d teams, the owner %d", others, mine)
	}
}

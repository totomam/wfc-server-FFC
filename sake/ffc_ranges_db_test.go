package sake

import (
	"os"
	"strconv"
	"sync"
	"testing"
	"wwfc/common"
	"wwfc/database"
)

// Live Postgres (FFC_TEST_PG=1; address from FFC_TEST_PG_ADDR (host:port, required), user wwfc/CHANGEME, database wwfc):
// CreateRecord and UpdateRecord refuse out-of-range Team Plaza records before anything is written, and accept the
// real-shaped record.
func TestFFCTblMainNaRangesPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	addr := testPGAddr(t)
	saved := db
	db = database.Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: addr, DatabaseName: "wwfc"})
	defer func() { db.Close(); db = saved }()

	game := common.GameInfo{Name: "dental2ds", GameID: 3026}
	const owner = 1900000900
	fieldsOf := func(rec map[string]string) []RecordField {
		var out []RecordField
		for k, v := range rec {
			tag := "intValue"
			if k == "player_name" || k == "team_name" || (len(k) > 5 && k[len(k)-5:] == "_name") {
				tag = "unicodeStringValue"
			}
			out = append(out, ffcField(k, tag, v))
		}
		return out
	}
	valid := map[string]string{"player_level": "20", "player_symbol": "200", "team_name": "Test", "formation": "0",
		"ai_1": "0", "ai_2": "0", "ai_3": "0", "ai_4": "0", "team_rank": "882", "group1": "1", "group2": "1", "player_name": "ops"}
	for n := 1; n <= 5; n++ {
		s := strconv.Itoa(n)
		for k, v := range ffcValidSlot(n, "102") {
			valid[k] = v.Value
		}
		valid["rev"+s+"_name"] = "V" + s
	}

	bad := map[string]string{}
	for k, v := range valid {
		bad[k] = v
	}
	bad["rev2_after_id"] = "5000"
	req := StorageRequestCommon{TableID: "tbl_main_na"}
	req.Values.RecordFields = fieldsOf(bad)
	if r := createRecord("test", owner, game, req).CreateRecordResponse; r == nil || r.CreateRecordResult != ResultFieldTypeInvalid {
		t.Fatalf("create with rev2_after_id 5000: %+v, want FieldTypeInvalid", r)
	}
	if recs, err := db.GetSakeRecords(game.GameID, []int32{owner}, "tbl_main_na", nil, nil, ""); err != nil || len(recs) != 0 {
		t.Fatalf("refused create still stored %d records (err %v)", len(recs), err)
	}

	req.Values.RecordFields = fieldsOf(valid)
	cr := createRecord("test", owner, game, req).CreateRecordResponse
	if cr == nil || cr.CreateRecordResult != ResultSuccess {
		t.Fatalf("create of a valid record: %+v", cr)
	}
	defer func() {
		_ = db.DeleteSakeRecord(game.GameID, "tbl_main_na", cr.RecordID, owner)
	}()

	up := StorageRequestCommon{TableID: "tbl_main_na", RecordID: cr.RecordID}
	up.Values.RecordFields = []RecordField{ffcField("rev3_head_pt", "intValue", "0")} // rev_id_3 stored as 102
	if r := updateRecord("test", owner, game, up).UpdateRecordResponse; r == nil || r.UpdateRecordResult != ResultFieldTypeInvalid {
		t.Fatalf("partial update head_pt 0 on a filled slot: %+v, want FieldTypeInvalid", r)
	}
	up.Values.RecordFields = []RecordField{ffcField("rev_id_3", "intValue", "0"), ffcField("rev3_head_pt", "intValue", "0")}
	if r := updateRecord("test", owner, game, up).UpdateRecordResponse; r == nil || r.UpdateRecordResult != ResultSuccess {
		t.Fatalf("update emptying slot 3: %+v, want Success", r)
	}
	recs, err := db.GetSakeRecords(game.GameID, []int32{owner}, "tbl_main_na", []int32{cr.RecordID}, nil, "")
	if err != nil || len(recs) != 1 || recs[0].Fields["rev_id_3"].Value != "0" {
		t.Fatalf("stored after update: %v %v", recs, err)
	}

	// Batch 99: two updates at the same moment. Each passes against slot 3 as it is (empty: its fields aren't checked);
	// stored together they would be a filled slot with a value the check refuses.
	table := GetTable("dental2ds", "tbl_main_na")
	empty := []RecordField{ffcField("rev_id_3", "intValue", "0"), ffcField("rev3_after_id", "intValue", "0")}
	var fill []RecordField
	for k, v := range ffcValidSlot(3, "102") {
		if k != "rev3_after_id" {
			fill = append(fill, ffcField(k, "intValue", v.Value))
		}
	}
	for round := 0; round < 60; round++ {
		up.Values.RecordFields = empty
		if r := updateRecord("test", owner, game, up).UpdateRecordResponse; r == nil || r.UpdateRecordResult != ResultSuccess {
			t.Fatalf("round %d: emptying: %+v", round, r)
		}
		var wg sync.WaitGroup
		for _, fields := range [][]RecordField{fill, {ffcField("rev3_after_id", "intValue", "2000000000")}} {
			req := StorageRequestCommon{TableID: "tbl_main_na", RecordID: cr.RecordID}
			req.Values.RecordFields = fields
			wg.Add(1)
			go func() { defer wg.Done(); updateRecord("test", owner, game, req) }()
		}
		wg.Wait()
		recs, err := db.GetSakeRecords(game.GameID, []int32{owner}, "tbl_main_na", []int32{cr.RecordID}, nil, "")
		if err != nil || len(recs) != 1 {
			t.Fatal(recs, err)
		}
		if bad := table.CheckRecordFunc(recs[0].Fields); bad != "" {
			t.Fatalf("round %d: two updates stored %s = %s", round, bad, recs[0].Fields[bad].Value)
		}
	}
}

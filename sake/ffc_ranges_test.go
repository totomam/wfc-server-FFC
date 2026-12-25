package sake

import (
	"strconv"
	"testing"
	"wwfc/common"
	"wwfc/database"
)

// TestFFCTblMainNaRanges: single-field ranges (decomp s210-online plaza_fields.md), on both create and update input.
func TestFFCTblMainNaRanges(t *testing.T) {
	table := GetTable("dental2ds", "tbl_main_na")
	cases := []struct {
		name, value string
		ok          bool
	}{
		{"player_level", "0", false}, {"player_level", "1", true}, {"player_level", "20", true}, {"player_level", "21", false},
		{"player_symbol", "0", false}, {"player_symbol", "1", true}, {"player_symbol", "200", true}, {"player_symbol", "201", false},
		{"formation", "-1", false}, {"formation", "0", true}, {"formation", "1", true}, {"formation", "2", false},
		{"team_rank", "-1", false}, {"team_rank", "0", true}, {"team_rank", "882", true}, {"team_rank", "1279", true}, {"team_rank", "9999", true}, {"team_rank", "10000", false}, {"team_rank", "2147483647", false},
		{"group2", "0", false}, {"group2", "1", true}, {"group2", "8", true}, {"group2", "9", false},
		{"rev_id_1", "-1", false}, {"rev_id_1", "0", true}, {"rev_id_1", "1", true}, {"rev_id_2", "192", true},
		{"rev_id_3", "193", false}, {"rev_id_4", "198", false}, {"rev_id_5", "199", true}, {"rev_id_5", "210", true},
		{"rev_id_5", "211", false}, {"rev_id_1", "2147483647", false},
	}
	for _, c := range cases {
		for _, create := range []bool{true, false} {
			req := StorageRequestCommon{TableID: "tbl_main_na"}
			req.Values.RecordFields = []RecordField{ffcField(c.name, "intValue", c.value)}
			_, res := getInputFields("test", req, table, create)
			if got := res == ResultSuccess; got != c.ok {
				t.Errorf("%s=%s (create=%v): accepted=%v, want %v", c.name, c.value, create, got, c.ok)
			}
		}
	}
}

// ffcValidSlot returns the fields of one filled vivosaur slot, shaped like the real stored record of 2026-12-05
// (part points 125: the game keeps the low 8 bits, so this is a real, accepted value).
func ffcValidSlot(n int, id string) map[string]database.SakeField {
	s := strconv.Itoa(n)
	f := func(v string) database.SakeField {
		return database.SakeField{Type: database.SakeFieldTypeInt, Value: v}
	}
	return map[string]database.SakeField{
		"rev_id_" + s: f(id), "rev" + s + "_rank": f("20"), "rev" + s + "_bp": f("1000"),
		"rev" + s + "_head_id": f("2"), "rev" + s + "_body_id": f("2"), "rev" + s + "_arm_id": f("2"), "rev" + s + "_leg_id": f("2"),
		"rev" + s + "_head_pt": f("125"), "rev" + s + "_body_pt": f("125"), "rev" + s + "_arm_pt": f("125"), "rev" + s + "_leg_pt": f("125"),
		"rev" + s + "_after_id": f("903"), "rev" + s + "_after_pt": f("100"),
	}
}

func ffcRecord(slots ...map[string]database.SakeField) map[string]database.SakeField {
	out := map[string]database.SakeField{}
	for _, s := range slots {
		for k, v := range s {
			out[k] = v
		}
	}
	return out
}

func TestFFCTblMainNaSlotRules(t *testing.T) {
	check := GetTable("dental2ds", "tbl_main_na").CheckRecordFunc
	if check == nil {
		t.Fatal("tbl_main_na has no record check")
	}
	full := func() map[string]database.SakeField {
		return ffcRecord(ffcValidSlot(1, "102"), ffcValidSlot(2, "175"), ffcValidSlot(3, "129"), ffcValidSlot(4, "101"), ffcValidSlot(5, "66"))
	}
	if bad := check(full()); bad != "" {
		t.Fatalf("real-shaped record refused at %s", bad)
	}
	cases := []struct {
		field, value string
		ok           bool
	}{
		{"rev1_rank", "-1", false}, {"rev1_rank", "0", true}, {"rev1_rank", "20", true}, {"rev1_rank", "21", false},
		{"rev2_bp", "-1", false}, {"rev2_bp", "0", true}, {"rev2_bp", "1000", true}, {"rev2_bp", "1001", false},
		{"rev3_head_id", "3", false}, {"rev3_body_id", "-1", false}, {"rev3_arm_id", "0", true}, {"rev3_leg_id", "2", true}, {"rev3_leg_id", "3", false},
		{"rev4_head_pt", "0", false}, {"rev4_head_pt", "1", true}, {"rev4_head_pt", "255", true}, {"rev4_head_pt", "256", false},
		{"rev4_body_pt", "0", true}, {"rev4_arm_pt", "256", false}, {"rev4_leg_pt", "-1", false},
		{"rev5_after_id", "0", true}, {"rev5_after_id", "500", true}, {"rev5_after_id", "904", true}, {"rev5_after_id", "905", false},
		{"rev5_after_id", "1023", false}, {"rev5_after_id", "-1", false}, {"rev5_after_pt", "255", true}, {"rev5_after_pt", "256", false},
	}
	for _, c := range cases {
		r := full()
		r[c.field] = database.SakeField{Type: database.SakeFieldTypeInt, Value: c.value}
		if got := check(r) == ""; got != c.ok {
			t.Errorf("%s=%s: accepted=%v, want %v", c.field, c.value, got, c.ok)
		}
	}
	// Empty slot: none of its other rules apply.
	r := full()
	r["rev_id_3"] = database.SakeField{Type: database.SakeFieldTypeInt, Value: "0"}
	for _, f := range []string{"rev3_head_pt", "rev3_after_id", "rev3_bp", "rev3_rank"} {
		r[f] = database.SakeField{Type: database.SakeFieldTypeInt, Value: "99999"}
	}
	if bad := check(r); bad != "" {
		t.Errorf("empty slot 3 checked anyway: %s", bad)
	}
}

// TestFFCTblMainNaUpdateUsesStoredSlot: a partial UpdateRecord is checked against the stored record, so a slot's
// rules follow its stored rev_id_N. The refused case returns before any database write.
func TestFFCTblMainNaUpdateUsesStoredSlot(t *testing.T) {
	saved := sakeStoredRecordFields
	defer func() { sakeStoredRecordFields = saved }()
	sakeStoredRecordFields = func(int, int32, string, int32) (map[string]database.SakeField, error) {
		return ffcRecord(ffcValidSlot(1, "102")), nil
	}
	req := StorageRequestCommon{TableID: "tbl_main_na", RecordID: 7}
	req.Values.RecordFields = []RecordField{ffcField("rev1_head_pt", "intValue", "0")} // rev_id_1 not sent; stored 102
	resp := updateRecord("test", 1900000004, common.GameInfo{Name: "dental2ds"}, req)
	if resp.UpdateRecordResponse == nil || resp.UpdateRecordResponse.UpdateRecordResult != ResultFieldTypeInvalid {
		t.Fatalf("partial update with head_pt 0 on a filled stored slot: got %+v, want FieldTypeInvalid", resp.UpdateRecordResponse)
	}
}

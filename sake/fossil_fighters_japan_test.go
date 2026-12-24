package sake

import "testing"

func TestJapaneseTeamTable(t *testing.T) {
	japan, usa := GetTable("dental2ds", "tbl_main"), GetTable("dental2ds", "tbl_main_na")
	if japan == nil || usa == nil {
		t.Fatal("both team tables must be defined")
	}
	if japan.Hardened || japan.RequireAllFields || !japan.EnforceLimit || japan.LimitPerOwner != usa.LimitPerOwner {
		t.Errorf("tbl_main must keep the record limit but accept other or missing fields: %+v", *japan)
	}
	if !usa.Hardened || !usa.RequireAllFields {
		t.Error("tbl_main_na must stay strict")
	}
	if len(japan.Fields) != len(usa.Fields) {
		t.Errorf("tbl_main has %d fields, tbl_main_na has %d", len(japan.Fields), len(usa.Fields))
	}
}

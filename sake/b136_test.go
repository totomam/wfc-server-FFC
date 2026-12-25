package sake

import (
	"encoding/xml"
	"os"
	"strconv"
	"strings"
	"testing"

	"wwfc/common"
	"wwfc/database"
)

// asReferences writes a text as the game does: one lowercase hex character reference per UTF-8 byte.
func asReferences(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		b.WriteString("&#x" + strconv.FormatUint(uint64(s[i]), 16) + ";")
	}
	return b.String()
}

func nameFieldXML(t *testing.T, name, value string) RecordField {
	t.Helper()
	var f RecordField
	text := "<RecordField><name>" + name + "</name><value><unicodeStringValue><value>" + value + "</value></unicodeStringValue></value></RecordField>"
	if err := xml.Unmarshal([]byte(text), &f); err != nil {
		t.Fatal(err)
	}
	if f.Name != name || f.Value.Value.XMLName.Local != "unicodeStringValue" {
		t.Fatalf("the test's XML was read as %+v", f)
	}
	return f
}

// Names sent byte by byte are stored as text, in both tables and both requests.
func TestNamesAreJoined(t *testing.T) {
	for _, tableID := range []string{"tbl_main_na", "tbl_main"} {
		table := GetTable("dental2ds", tableID)
		if table == nil {
			t.Fatal(tableID, "is not defined")
		}
		for _, c := range []struct {
			field, xml, want string
			ok               bool
		}{
			{"player_name", asReferences("カ"), "カ", true},
			{"team_name", asReferences("ティラノ"), "ティラノ", true},
			{"rev1_name", asReferences("ティラノサウルス"), "ティラノサウルス", true},
			{"player_name", asReferences("é"), "é", true},
			{"player_name", asReferences("A&B"), "A&B", true},
			{"player_name", "Toto", "Toto", true},
			{"player_name", "", "", true},
			{"player_name", "カ", "カ", true},
			{"player_name", "&#xe3;&#x82;", "", false},            // half a character
			{"player_name", "&#xff;", "", false},                  // never UTF-8
			{"player_name", "&#xed;&#xa0;&#x80;", "", false},      // half a surrogate pair
			{"player_name", asReferences("😀"), "", false},         // beyond the basic plane
			{"player_name", asReferences("A\nB"), "", false},      // control character
			{"player_name", asReferences("カカカカカカカカカ"), "", false}, // nine
		} {
			for _, create := range []bool{true, false} {
				req := StorageRequestCommon{TableID: tableID}
				req.Values.RecordFields = []RecordField{nameFieldXML(t, c.field, c.xml)}
				got, res := getInputFields("test", req, table, create)
				if (res == ResultSuccess) != c.ok || (c.ok && got[c.field].Value != c.want) {
					t.Errorf("%s %s %s (create %v): %q, result %v", tableID, c.field, c.xml, create, got[c.field].Value, res)
				}
			}
		}
	}
}

// The Japanese table has the fields and rules of the US one, with shorter names.
func TestJapanesePlazaTable(t *testing.T) {
	us, jp := GetTable("dental2ds", "tbl_main_na"), GetTable("dental2ds", "tbl_main")
	if us == nil || jp == nil {
		t.Fatal("a Team Plaza table is missing")
	}
	if len(jp.Fields) != len(us.Fields) || jp.LimitPerOwner != us.LimitPerOwner || !jp.EnforceLimit || !jp.RequireAllFields || jp.CheckRecordFunc == nil {
		t.Error("the Japanese table does not have the rules of the US one")
	}
	longest := map[string][2]int{"player_name": {8, 4}, "team_name": {20, 12}}
	for n := 1; n <= 5; n++ {
		longest["rev"+strconv.Itoa(n)+"_name"] = [2]int{16, 8}
	}
	for name, f := range us.Fields {
		j, ok := jp.Fields[name]
		if !ok || j.Type != f.Type || (j.IsValidFunc == nil) != (f.IsValidFunc == nil) {
			t.Errorf("%s differs", name)
		}
		if _, isName := longest[name]; !isName && (j.LengthLimit != f.LengthLimit || f.Type == database.SakeFieldTypeUnicodeString) {
			t.Errorf("%s: limit %d and %d, or a text without a limit of its own", name, f.LengthLimit, j.LengthLimit)
		}
	}
	for name, limits := range longest {
		for i, table := range []*SakeTable{us, jp} {
			for extra, want := range []Result{ResultSuccess, ResultFieldTypeInvalid} {
				v := database.SakeField{Type: database.SakeFieldTypeUnicodeString, Value: strings.Repeat("カ", limits[i]+extra)}
				if got := table.CheckValidField(name, v); (got == ResultSuccess) != (want == ResultSuccess) {
					t.Errorf("table %d, %s of %d characters: %v", i, name, limits[i]+extra, got)
				}
			}
		}
	}
	for field, v := range map[string]string{"group1": "9", "formation": "-1", "team_rank": "10000"} {
		if jp.CheckValidField(field, database.SakeField{Type: database.SakeFieldTypeInt, Value: v}) == ResultSuccess {
			t.Errorf("%s = %s was accepted", field, v)
		}
	}
}

// Live Postgres: a Japanese team is stored, read back as text and changed; the two tables stay apart.
func TestJapanesePlazaPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	saved := db
	db = database.Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	defer func() { db.Close(); db = saved }()
	game := common.GameInfo{Name: "dental2ds", GameID: 3026}
	const owner = 1000000936
	req := StorageRequestCommon{TableID: "tbl_main"}
	for k, v := range map[string]string{"player_level": "20", "player_symbol": "200", "formation": "0", "ai_1": "0", "ai_2": "0", "ai_3": "0",
		"ai_4": "0", "team_rank": "882", "group1": "1", "group2": "1"} {
		req.Values.RecordFields = append(req.Values.RecordFields, ffcField(k, "intValue", v))
	}
	for n := 1; n <= 5; n++ {
		for k, v := range ffcValidSlot(n, "102") {
			if !strings.HasSuffix(k, "_name") {
				req.Values.RecordFields = append(req.Values.RecordFields, ffcField(k, "intValue", v.Value))
			}
		}
		req.Values.RecordFields = append(req.Values.RecordFields, nameFieldXML(t, "rev"+strconv.Itoa(n)+"_name", asReferences("ティラノ")))
	}
	req.Values.RecordFields = append(req.Values.RecordFields, nameFieldXML(t, "team_name", asReferences("チーム")), nameFieldXML(t, "player_name", asReferences("カ")))
	r := createRecord("test", owner, game, req).CreateRecordResponse
	if r == nil || r.CreateRecordResult != ResultSuccess {
		t.Fatalf("create: %+v", r)
	}
	defer deleteRecord("test", owner, game, StorageRequestCommon{TableID: "tbl_main", RecordID: r.RecordID})
	read := func(tableID string) []database.SakeRecord {
		recs, err := db.GetSakeRecords(game.GameID, []int32{owner}, tableID, nil, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return recs
	}
	recs := read("tbl_main")
	if len(recs) != 1 || recs[0].Fields["player_name"].Value != "カ" || recs[0].Fields["team_name"].Value != "チーム" || recs[0].Fields["rev5_name"].Value != "ティラノ" {
		t.Fatalf("stored: %+v", recs)
	}
	if n := len(read("tbl_main_na")); n != 0 {
		t.Errorf("%d records in the US table", n)
	}
	if again := createRecord("test", owner, game, req).CreateRecordResponse; again != nil && again.CreateRecordResult == ResultSuccess && len(read("tbl_main")) != 1 {
		t.Error("a second team for one player")
	}
	up := StorageRequestCommon{TableID: "tbl_main", RecordID: r.RecordID}
	up.Values.RecordFields = []RecordField{nameFieldXML(t, "team_name", asReferences("ミカタ"))}
	if u := updateRecord("test", owner, game, up).UpdateRecordResponse; u == nil || u.UpdateRecordResult != ResultSuccess {
		t.Fatalf("update: %+v", u)
	}
	if recs = read("tbl_main"); len(recs) != 1 || recs[0].Fields["team_name"].Value != "ミカタ" {
		t.Errorf("after the update: %+v", recs)
	}
}

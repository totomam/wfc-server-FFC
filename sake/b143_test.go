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
	"wwfc/ffcbonus"
	"wwfc/ffcmatch"
)

func TestFitText(t *testing.T) {
	for _, c := range []struct {
		in    string
		limit int
		want  string
	}{{"", 4, ""}, {"Toto", 4, "Toto"}, {"Champion", 4, "Cham"}, {"ティラノサウルス", 4, "ティラノ"}, {"A&B", 2, "A&"}, {"é123456", 4, "é123"}, {"ab😀", 3, "ab"}, {"ab", 0, ""}} {
		if got := fitText(c.in, c.limit); got != c.want {
			t.Errorf("%q in %d: %q, want %q", c.in, c.limit, got, c.want)
		}
	}
}

// sharedTeam is a stored team with names of the given text.
func sharedTeam(table string, id, owner int32, text string) database.SakeRecord {
	f := map[string]database.SakeField{"team_rank": {Type: database.SakeFieldTypeInt, Value: "700"}}
	for _, name := range plazaNames {
		f[name] = database.SakeField{Type: database.SakeFieldTypeUnicodeString, Value: text}
	}
	return database.SakeRecord{GameId: 3026, TableId: table, RecordId: id, OwnerId: owner, Fields: f}
}

var plazaNames = []string{"player_name", "team_name", "rev1_name", "rev2_name", "rev3_name", "rev4_name", "rev5_name"}

func TestSharedRecords(t *testing.T) {
	ffcmatch.SetConfigForTest(ffcmatch.Config{})
	old := getSakeRecords
	defer func() { getSakeRecords = old; ffcmatch.SetConfigForTest(ffcmatch.Config{}) }()
	stored := []database.SakeRecord{sharedTeam("tbl_main_na", 1, 11, "a"), sharedTeam("tbl_main_na", 2, 12, "b"), sharedTeam("tbl_main", 2, 13, "c"), sharedTeam("tbl_main", 3, 14, "d")}
	failing := ""
	getSakeRecords = func(_ int, _ []int32, tableID string, ids []int32, _ []string, _ string) (out []database.SakeRecord, err error) {
		if tableID == failing {
			return nil, errors.New("no database")
		}
		for _, r := range stored {
			wanted := len(ids) == 0
			for _, id := range ids {
				wanted = wanted || id == r.RecordId
			}
			if r.TableId == tableID && wanted {
				out = append(out, r)
			}
		}
		return out, nil
	}
	read := func(tableID string, ids ...int32) string {
		got, err := getSharedRecords(3026, GetTable("dental2ds", tableID), nil, tableID, ids, nil, "")
		if err != nil {
			return err.Error()
		}
		var s []string
		for _, r := range got {
			s = append(s, r.Fields["team_name"].Value)
		}
		return strings.Join(s, "")
	}
	for name, c := range map[string][2]string{
		"US list":                      {read("tbl_main_na"), "abd"}, // c has the number of b
		"Japanese list":                {read("tbl_main"), "cda"},
		"one of the other game":        {read("tbl_main", 1), "a"},
		"a number both have, US":       {read("tbl_main_na", 2), "b"},
		"a number both have, Japanese": {read("tbl_main", 2), "c"},
		"a number neither has":         {read("tbl_main", 9), ""},
	} {
		if c[0] != c[1] {
			t.Errorf("%s: %q, want %q", name, c[0], c[1])
		}
	}
	stored = append(stored, sharedTeam("tbl_main", 7, 11, "e")) // the US player 11 has a Japanese team as well
	if us, jp := read("tbl_main_na"), read("tbl_main"); us != "abd" || jp != "cde" {
		t.Errorf("a player with two teams: %q and %q", us, jp)
	}
	if got := read("tbl_main_na", 7); got != "e" {
		t.Errorf("that player's other team, by number: %q", got)
	}
	stored = stored[:4]
	failing = "tbl_main"
	if got := read("tbl_main_na"); got != "ab" {
		t.Errorf("without the other table: %q", got)
	}
	if got := read("tbl_main"); got != "no database" {
		t.Errorf("without the own table: %q", got)
	}
	failing = ""
	ffcmatch.SetConfigForTest(ffcmatch.Config{PlazaSeparate: true})
	if us, jp := read("tbl_main_na"), read("tbl_main"); us != "ab" || jp != "cd" {
		t.Errorf("switched off: %q and %q", us, jp)
	}
}

// Every name in a reply fits the game that asked, badges included, whatever is stored.
func TestNamesFitTheAskingGame(t *testing.T) {
	oldBadge := ffcbonus.BadgeSource
	defer func() { ffcbonus.BadgeSource = oldBadge }()
	req := StorageRequestCommon{Fields: ArrayOfString{String: plazaNames}}
	const long = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for _, badge := range []string{"", "#1", "A long badge"} {
		ffcbonus.BadgeSource = func(uint32) string { return badge }
		for tableID, limits := range map[string][]int{"tbl_main": {4, 12, 8, 8, 8, 8, 8}, "tbl_main_na": {8, 20, 16, 16, 16, 16, 16}} {
			for _, stored := range []string{"tbl_main_na", "tbl_main"} {
				for _, requester := range []uint32{11, 99} { // the owner, and another player
					values, res := fillResponseValues("test", requester, GetTable("dental2ds", tableID), []database.SakeRecord{sharedTeam(stored, 1, 11, long)}, req)
					if res != ResultSuccess || len(values.ArrayOfRecordValue) != 1 || len(values.ArrayOfRecordValue[0].RecordValues) != len(plazaNames) {
						t.Fatalf("%s from %s: %v", tableID, stored, res)
					}
					for i, v := range values.ArrayOfRecordValue[0].RecordValues {
						if n := utf16Len(v.Value.Value); n == 0 || n > limits[i] || (badge == "" && n != limits[i]) {
							t.Errorf("%s from %s, badge %q: %s is %q", tableID, stored, badge, plazaNames[i], v.Value.Value)
						}
					}
				}
			}
		}
	}
}

func TestTextForOtherGame(t *testing.T) {
	for _, c := range []struct{ in, jp, us string }{
		{"Toto", "Toto", "Toto"},
		{"", "", ""},
		{`a@b\c~d`, "a＠b/c-d", `aab\c~d`},
		{"Zoé Ñu", "Zoe Nu", "Zoe Nu"},
		{"ＡＢｃｄ＠！　１", "ＡＢｃｄ＠！　１", "ABcda! 1"},
		{"ティラノ♪", "ティラノ♪", "ティラノ♪"},
		{"ﾃｨﾗﾉ ｶﾞﾊﾟｳﾞ", "ティラノ ガパヴ", "ティラノ ガパヴ"},
		{"ﾞｱﾞ", "゛ア゛", "゛ア゛"},
		{"角竜20℃", "角竜20℃", "?竜20?"},
		{"a😀b", "a?b", "a?b"},
		{"Жδ", "??", "??"},
	} {
		if got := textForOtherGame(c.in, true); got != c.jp {
			t.Errorf("%q for the Japanese game: %q, want %q", c.in, got, c.jp)
		}
		if got := textForOtherGame(c.in, false); got != c.us {
			t.Errorf("%q for the US game: %q, want %q", c.in, got, c.us)
		}
	}
	if len([]rune(latinFrom)) != len([]rune(latinTo)) || len(kanaWide) != 0xff9f-0xff61+1 {
		t.Errorf("tables: %d and %d letters, %d kana", len([]rune(latinFrom)), len([]rune(latinTo)), len(kanaWide))
	}
	// In a reply: replaced first, then cut; an empty player name is a "?"; teams of the own game are left as they are.
	for _, c := range []struct{ asked, stored, name, player, nick string }{
		{"tbl_main", "tbl_main_na", "@@éà~abcdefgh", "＠＠ea", "＠＠ea-abc"},
		{"tbl_main", "tbl_main_na", "", "?", ""},
		{"tbl_main", "tbl_main", "", "", ""},
		{"tbl_main_na", "tbl_main", "ＡＢ角", "AB?", "AB?"},
		{"tbl_main_na", "tbl_main_na", "é@", "é@", "é@"},
	} {
		values, _ := fillResponseValues("test", 99, GetTable("dental2ds", c.asked), []database.SakeRecord{sharedTeam(c.stored, 1, 11, c.name)}, StorageRequestCommon{Fields: ArrayOfString{String: []string{"player_name", "rev1_name"}}})
		if v := values.ArrayOfRecordValue[0].RecordValues; v[0].Value.Value != c.player || v[1].Value.Value != c.nick {
			t.Errorf("%q from %s to %s: %q and %q", c.name, c.stored, c.asked, v[0].Value.Value, v[1].Value.Value)
		}
	}
}

func TestPartners(t *testing.T) {
	for a, b := range map[string]string{"tbl_main_na": "tbl_main", "tbl_main": "tbl_main_na"} {
		if got := GetTable("dental2ds", a).Partner; got != b {
			t.Errorf("%s has the partner %q", a, got)
		}
	}
}

// Live Postgres: a US and a Japanese team, each found, opened and rated from the other game; the players' own teams stay apart.
func TestSharedPlazaPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{})
	saved := db
	db = database.Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	t.Cleanup(func() { db.Close(); db = saved }) // after the teams are deleted
	game := common.GameInfo{Name: "dental2ds", GameID: 3026}
	const us, jp = 1900000943, 1900000944
	for tableID, owner := range map[string]int32{"tbl_main_na": us, "tbl_main": jp} { // left by a run that was cut off
		old, err := db.GetSakeRecords(3026, []int32{owner}, tableID, nil, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range old {
			_ = db.DeleteSakeRecord(3026, tableID, r.RecordId, owner)
		}
	}
	create := func(tableID string, owner uint32, player, team, nick string) int32 {
		req := StorageRequestCommon{TableID: tableID}
		for k, v := range map[string]string{"player_level": "20", "player_symbol": "200", "formation": "0", "ai_1": "0", "ai_2": "0", "ai_3": "0",
			"ai_4": "0", "team_rank": "760", "group1": "4", "group2": "5"} {
			req.Values.RecordFields = append(req.Values.RecordFields, ffcField(k, "intValue", v))
		}
		for n := 1; n <= 5; n++ {
			for k, v := range ffcValidSlot(n, "102") {
				if !strings.HasSuffix(k, "_name") {
					req.Values.RecordFields = append(req.Values.RecordFields, ffcField(k, "intValue", v.Value))
				}
			}
			req.Values.RecordFields = append(req.Values.RecordFields, nameFieldXML(t, "rev"+strconv.Itoa(n)+"_name", asReferences(nick)))
		}
		req.Values.RecordFields = append(req.Values.RecordFields, nameFieldXML(t, "team_name", asReferences(team)), nameFieldXML(t, "player_name", asReferences(player)))
		r := createRecord("test", owner, game, req).CreateRecordResponse
		if r == nil || r.CreateRecordResult != ResultSuccess {
			t.Fatalf("create in %s: %+v", tableID, r)
		}
		t.Cleanup(func() {
			if err := db.DeleteSakeRecord(3026, tableID, r.RecordID, int32(owner)); err != nil {
				t.Error(err)
			}
		})
		return r.RecordID
	}
	t.Run("both games", func(t *testing.T) {
		usID := create("tbl_main_na", us, "Champion", "The longest team nam", "A long nickname!")
		jpID := create("tbl_main", jp, "カセキ", "チーム", "ティラノ")
		fields := ArrayOfString{String: []string{"recordid", "player_name", "team_name", "rev1_name", "my_rating", "num_ratings"}}
		for _, c := range []struct {
			tableID    string
			asker      uint32
			own, other int32
			want       []string
		}{
			{"tbl_main", jp, jpID, usID, []string{"Cham", "The longest ", "A long n"}},
			{"tbl_main_na", us, usID, jpID, []string{"カセキ", "チーム", "ティラノ"}},
		} {
			found := map[string][]string{}
			res := searchForRecords("test", c.asker, game, StorageRequestCommon{TableID: c.tableID, Filter: plazaSearch, Sort: "update_time desc", Max: 24, Fields: fields}).SearchForRecordsResponse
			for _, r := range res.Values.ArrayOfRecordValue {
				var v []string
				for _, x := range r.RecordValues {
					v = append(v, x.Value.Value)
				}
				if found[v[0]] != nil {
					t.Errorf("%s: team %s is listed twice", c.tableID, v[0])
				}
				found[v[0]] = v[1:]
			}
			other := strconv.Itoa(int(c.other))
			if found[strconv.Itoa(int(c.own))] != nil || len(found[other]) != 5 || !reflect.DeepEqual(found[other][:3], c.want) {
				t.Errorf("%s: search found %v", c.tableID, found)
			}
			open := StorageRequestCommon{TableID: c.tableID, RecordIDs: ArrayOfInt{Int: []int32{c.other}}, Fields: fields}
			rate := StorageRequestCommon{TableID: c.tableID, RecordID: c.other, Rating: 100}
			if r := rateRecord("test", c.asker, game, rate).RateRecordResponse; r.RateRecordResult != ResultSuccess || r.NumRatings != 1 || r.AverageRating != 100 {
				t.Errorf("%s: rating %+v", c.tableID, r)
			}
			if r := rateRecord("test", c.asker, game, rate).RateRecordResponse; r.RateRecordResult != ResultAlreadyRated {
				t.Errorf("%s: a second rating: %+v", c.tableID, r)
			}
			got := getSpecificRecords("test", c.asker, game, open).GetSpecificRecordsResponse.Values.ArrayOfRecordValue
			if len(got) != 1 || len(got[0].RecordValues) != 6 || got[0].RecordValues[1].Value.Value != c.want[0] || got[0].RecordValues[4].Value.Value != "100" || got[0].RecordValues[5].Value.Value != "1" {
				t.Errorf("%s: opened %+v", c.tableID, got)
			}
			mine := getMyRecords("test", c.asker, game, StorageRequestCommon{TableID: c.tableID, Fields: fields}).GetMyRecordsResponse.Values.ArrayOfRecordValue
			if len(mine) != 1 || mine[0].RecordValues[0].Value.Value != strconv.Itoa(int(c.own)) {
				t.Errorf("%s: my records %+v", c.tableID, mine)
			}
			owner := int32(us)
			if c.asker == us {
				owner = jp
			}
			random := StorageRequestCommon{TableID: c.tableID, OwnerIDs: ArrayOfInt{Int: []int32{owner}}, Max: 1, Fields: fields}
			if r := getRandomRecords("test", c.asker, game, random).GetRandomRecordsResponse.Values.ArrayOfRecordValue; len(r) != 1 || r[0].RecordValues[0].Value.Value != other || r[0].RecordValues[1].Value.Value != c.want[0] {
				t.Errorf("%s: a specific player's team: %+v", c.tableID, r)
			}
			if r := rateRecord("test", c.asker, game, StorageRequestCommon{TableID: c.tableID, RecordID: 2147480000, Rating: 100}).RateRecordResponse; r.RateRecordResult != ResultRecordNotFound {
				t.Errorf("%s: rating a team that isn't there: %+v", c.tableID, r)
			}
		}
	})
}

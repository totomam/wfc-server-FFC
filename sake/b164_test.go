package sake

import (
	"testing"

	"wwfc/database"
	"wwfc/ffcmatch"
)

// plaza_fill: how many teams a search is filled up to. Exact matches are never cut.
func TestB164PlazaFill(t *testing.T) {
	old := getPlazaTeams
	defer func() { getPlazaTeams = old; ffcmatch.SetConfigForTest(ffcmatch.Default) }()
	plazaForTest(t)
	var all []database.SakeRecord
	for i := int32(1); i <= 40; i++ {
		all = append(all, plazaTeam(i, 100+i, 762, ""))
	}
	getPlazaTeams = func(int, *SakeTable, string, []string, string) ([]database.SakeRecord, error) {
		return append([]database.SakeRecord(nil), all...), nil
	}
	for _, c := range []struct{ fill, found, want int }{{0, 2, 24}, {12, 2, 12}, {12, 15, 15}, {12, 0, 12}, {99, 0, 24}} {
		ffcmatch.SetConfigForTest(ffcmatch.Config{PlazaFill: c.fill})
		got, err := addPlazaTeams(3026, nil, 99, StorageRequestCommon{Filter: plazaSearch, Max: 24}, append([]database.SakeRecord(nil), all[:c.found]...))
		if err != nil || len(got) != c.want {
			t.Errorf("fill %d, %d found: %d teams, want %d (%v)", c.fill, c.found, len(got), c.want, err)
		}
	}
}

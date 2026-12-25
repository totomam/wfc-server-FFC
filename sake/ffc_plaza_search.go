package sake

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"wwfc/database"
)

// Batch 139: the game searches the Team Plaza with a strength range, a level range and two exact group numbers, e.g.
// "team_rank>=692 AND team_rank<833 AND player_level>=18 AND player_level<=20 AND group1=1 AND group2=1". With few teams that
// finds nothing nearly every time. So when a search leaves room in the list, other teams follow its exact matches: first
// those with the same strength and level in any group, then the rest, the nearest strength first.

var plazaTerm = regexp.MustCompile(`^(team_rank|player_level|group1|group2)(>=|<=|<|>|=)([0-9]{1,5})$`)

// plazaFilter reads the game's own search: the same search without the groups, and the middle of the strength range.
// ok = false: another filter, which is left alone.
func plazaFilter(expr string) (noGroups string, rank int, ok bool) {
	var terms []string
	lo, hi := -1, -1
	for _, part := range strings.Split(expr, " AND ") {
		m := plazaTerm.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			return "", 0, false
		}
		if strings.HasPrefix(m[1], "group") {
			continue
		}
		terms = append(terms, m[0])
		if m[1] == "team_rank" {
			n, _ := strconv.Atoi(m[3])
			if m[2][0] == '>' {
				lo = n
			} else {
				hi = n
			}
		}
	}
	if lo < 0 || hi < lo {
		return "", 0, false
	}
	return strings.Join(terms, " AND "), (lo + hi) / 2, true
}

// getPlazaTeams reads the teams of a table that match a filter (a test replaces it).
var getPlazaTeams = func(gameID int, tableID string, fields []string, expr string) ([]database.SakeRecord, error) {
	return db.GetSakeRecords(gameID, nil, tableID, nil, fields, expr)
}

// addPlazaTeams fills found, the sorted exact matches, up to request.Max teams. The searching player's own team is never added.
func addPlazaTeams(gameID int, profileID uint32, request StorageRequestCommon, found []database.SakeRecord) ([]database.SakeRecord, error) {
	noGroups, rank, ok := plazaFilter(request.Filter)
	if !ok || len(request.OwnerIDs.Int) > 0 || request.Offset != 0 || request.Max <= 0 || len(found) >= int(request.Max) {
		return found, nil
	}
	have := map[int32]bool{}
	for _, r := range found {
		have[r.RecordId] = true
	}
	for _, expr := range []string{noGroups, ""} {
		teams, err := getPlazaTeams(gameID, request.TableID, request.Fields.String, expr)
		if err != nil {
			return found, err
		}
		sortRecords(teams, request.Sort)
		sort.SliceStable(teams, func(i, j int) bool { return rankDistance(teams[i], rank) < rankDistance(teams[j], rank) })
		for _, r := range teams {
			if len(found) >= int(request.Max) {
				return found, nil
			}
			if !have[r.RecordId] && uint32(r.OwnerId) != profileID {
				have[r.RecordId] = true
				found = append(found, r)
			}
		}
	}
	return found, nil
}

func rankDistance(r database.SakeRecord, rank int) int {
	n, _ := strconv.Atoi(r.Fields["team_rank"].Value)
	if n < rank {
		return rank - n
	}
	return n - rank
}

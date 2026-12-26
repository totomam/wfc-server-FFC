package sake

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"wwfc/database"
	"wwfc/ffcmatch"
)

// Batch 139: the game searches the Team Plaza with a strength range, a level range and two exact group numbers, e.g.
// "team_rank>=692 AND team_rank<833 AND player_level>=18 AND player_level<=20 AND group1=1 AND group2=1". With few teams that
// finds nothing nearly every time. So when a search leaves room in the list, other teams follow its exact matches: first
// those with the same strength and level in any group, then the rest, the nearest strength first. Only the "Equal" search gets
// teams of any strength: the others, Today's Top Picks among them, get none below the strength they asked for.

var plazaTerm = regexp.MustCompile(`^(team_rank|player_level|group1|group2)(>=|<=|<|>|=)([0-9]{1,5})$`)

const (
	plazaMax   = 24  // the most the game asks for
	plazaEqual = 141 // "Equal" asks for the player's own strength - 70 up to + 70 (decomp and a real search, 2026-12-25)
)

// plazaFilter reads the game's own search: the same search without the groups, the middle of the strength range and the lowest
// strength of a team that may be added. ok = false: another filter, which is left alone.
func plazaFilter(expr string) (noGroups string, rank, lowest int, ok bool) {
	var terms []string
	lo, hi := -1, -1
	for _, part := range strings.Split(expr, " AND ") {
		m := plazaTerm.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			return "", 0, 0, false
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
		return "", 0, 0, false
	}
	lowest = lo
	if hi-lo == plazaEqual {
		lowest = 0
	}
	return strings.Join(terms, " AND "), (lo + hi) / 2, lowest, true
}

// getPlazaTeams reads the teams of a table that match a filter (a test replaces it).
var getPlazaTeams = func(gameID int, table *SakeTable, tableID string, fields []string, expr string) ([]database.SakeRecord, error) {
	return getSharedRecords(gameID, table, nil, tableID, nil, fields, expr)
}

// addPlazaTeams fills found, the sorted exact matches, up to request.Max teams (24 at most, or plaza_fill). The searching player's own team is never added.
func addPlazaTeams(gameID int, table *SakeTable, profileID uint32, request StorageRequestCommon, found []database.SakeRecord) ([]database.SakeRecord, error) {
	noGroups, rank, lowest, ok := plazaFilter(request.Filter)
	room := min(int(request.Max), plazaMax)
	if n := ffcmatch.GetConfig().PlazaFill; n > 0 {
		room = min(room, n)
	}
	if !ok || len(request.OwnerIDs.Int) > 0 || request.Offset != 0 || len(found) >= room {
		return found, nil
	}
	have := map[int32]bool{}
	for _, r := range found {
		have[r.RecordId] = true
	}
	for _, expr := range []string{noGroups, ""} {
		teams, err := getPlazaTeams(gameID, table, request.TableID, request.Fields.String, expr)
		if err != nil {
			return found, err
		}
		sortRecords(teams, request.Sort)
		sort.SliceStable(teams, func(i, j int) bool { return rankDistance(teams[i], rank) < rankDistance(teams[j], rank) })
		for _, r := range teams {
			if len(found) >= room {
				return found, nil
			}
			if !have[r.RecordId] && uint32(r.OwnerId) != profileID && teamRank(r) >= lowest {
				have[r.RecordId] = true
				found = append(found, r)
			}
		}
	}
	return found, nil
}

func teamRank(r database.SakeRecord) int {
	n, _ := strconv.Atoi(r.Fields["team_rank"].Value)
	return n
}

func rankDistance(r database.SakeRecord, rank int) int {
	return max(teamRank(r)-rank, rank-teamRank(r))
}

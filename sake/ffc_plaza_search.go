package sake

import (
	"encoding/binary"
	"hash/fnv"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"wwfc/database"
	"wwfc/ffcmatch"
	"wwfc/logging"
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

// plazaRated tells which of teams the player has rated, that is, has already battled (a test replaces it).
var plazaRated = func(profileID uint32, teams []database.SakeRecord) (map[int32]bool, error) {
	ids := map[string][]int32{}
	for _, r := range teams {
		ids[r.TableId] = append(ids[r.TableId], r.RecordId)
	}
	rated := map[int32]bool{}
	for tableID, list := range ids {
		mine, err := db.GetSakeMyRatings(teams[0].GameId, tableID, int32(profileID), list)
		if err != nil {
			return nil, err
		}
		for id := range mine {
			rated[id] = true
		}
	}
	return rated, nil
}

// plazaMix is a number that puts equally fitting teams in another order for every player and day (UTC). A test replaces it.
var plazaMix = func(profileID uint32, recordID int32) uint32 {
	h := fnv.New32a()
	_ = binary.Write(h, binary.LittleEndian, [3]int64{int64(profileID), int64(recordID), time.Now().Unix() / 86400})
	return h.Sum32()
}

// addPlazaTeams fills found, the sorted exact matches, up to request.Max teams (24 at most, or plaza_fill). The searching player's own team is never added.
// Batch 186: a player's list hardly ever changed. Teams the player has not battled come first, among the exact matches and among
// the added ones, and added teams that fit equally well take turns. No exact match is left out for that.
func addPlazaTeams(gameID int, table *SakeTable, profileID uint32, request StorageRequestCommon, found []database.SakeRecord) ([]database.SakeRecord, error) {
	noGroups, rank, lowest, ok := plazaFilter(request.Filter)
	if !ok || len(request.OwnerIDs.Int) > 0 || request.Offset != 0 {
		return found, nil
	}
	room := min(int(request.Max), plazaMax)
	if n := ffcmatch.GetConfig().PlazaFill; n > 0 {
		room = min(room, n)
	}
	var added []database.SakeRecord
	inRange := map[int32]bool{}
	if len(found) < room {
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
			for _, r := range teams {
				if !have[r.RecordId] && uint32(r.OwnerId) != profileID && teamRank(r) >= lowest {
					have[r.RecordId] = true
					inRange[r.RecordId] = expr != ""
					added = append(added, r)
				}
			}
		}
	}
	if len(found)+len(added) == 0 {
		return found, nil
	}
	rated, err := plazaRated(profileID, append(slices.Clone(found), added...))
	if err != nil {
		logging.Error("SAKE", "Failed to read which Team Plaza teams a player has battled:", err) // the list is only less varied
	}
	sort.SliceStable(found, func(i, j int) bool { return !rated[found[i].RecordId] && rated[found[j].RecordId] })
	sort.SliceStable(added, func(i, j int) bool {
		a, b := added[i], added[j]
		if x, y := rated[a.RecordId], rated[b.RecordId]; x != y {
			return y
		}
		if x, y := inRange[a.RecordId], inRange[b.RecordId]; x != y {
			return x
		} else if !x {
			if x, y := rankDistance(a, rank), rankDistance(b, rank); x != y {
				return x < y
			}
		}
		if x, y := plazaMix(profileID, a.RecordId), plazaMix(profileID, b.RecordId); x != y {
			return x < y
		}
		return rankDistance(a, rank) < rankDistance(b, rank)
	})
	return append(found, added[:max(0, min(len(added), room-len(found)))]...), nil
}

func teamRank(r database.SakeRecord) int {
	n, _ := strconv.Atoi(r.Fields["team_rank"].Value)
	return n
}

func rankDistance(r database.SakeRecord, rank int) int {
	return max(teamRank(r)-rank, rank-teamRank(r))
}

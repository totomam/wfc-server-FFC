package battlebot

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"wwfc/ffcmatch"
	"wwfc/logging"
)

// Batch 208 (owner): a player can practise against certain teams, for example those of their next tournament opponent.
// battle_bot_practice_teams names a file for a host profile id: {"teams": [{"rows": [5 row numbers], "kaseki": [5 fossils]}, ...]}. Against that
// player the bot brings only these, none twice before all were used, and fields three of the five as against anybody. Level and name are
// those of the tier the player shows. The seer goes before it. Read live; a file that can't be used counts as not set.

var (
	practiceMu    sync.Mutex
	practiceFiles = map[string]practiceFile{} // path -> what was read last
)

type practiceFile struct {
	key   string
	teams []Team
}

// practiceTeams are the teams host practises against, nil = none.
func practiceTeams(host uint32) []Team {
	path := ffcmatch.GetConfig().BattleBotPractice[host]
	if host == 0 || path == "" || Seer(host) {
		return nil
	}
	practiceMu.Lock()
	defer practiceMu.Unlock()
	key := "missing"
	if st, err := os.Stat(path); err == nil {
		key = st.ModTime().String() + "\x00" + ffcmatch.GetConfig().BattleBotCounterPickPath()
	}
	if f, ok := practiceFiles[path]; ok && f.key == key {
		return f.teams
	}
	teams := readPracticeTeams(path)
	practiceFiles[path] = practiceFile{key, teams}
	return teams
}

func readPracticeTeams(path string) (out []Team) {
	var f struct {
		Teams []struct{ Rows, Kaseki []int } `json:"teams"`
	}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if err != nil {
		logging.Warn("BATTLEBOT", "Practice teams:", err)
		return nil
	}
	m, err := LoadTrioModel(ffcmatch.GetConfig().BattleBotCounterPickPath())
	if err != nil {
		m = nil // the first three of each team then
	}
	var fives [][5]int
	for _, s := range f.Teams {
		if len(s.Rows) == 5 {
			fives = append(fives, [5]int(s.Rows))
		}
	}
	name := strings.TrimSuffix(filepath.Base(path), ".json")
	for i, s := range f.Teams {
		if len(s.Rows) == 5 {
			if t, ok := strongTeam(s.Rows, s.Kaseki, bestThree(m, [5]int(s.Rows), fives)); ok {
				t.ID = name + "/" + strconv.Itoa(i+1)
				out = append(out, t)
				continue
			}
		}
		logging.Warn("BATTLEBOT", "Practice teams:", name, "entry", i+1, "is not a team of five; skipped")
	}
	logging.Notice("BATTLEBOT", "Practice teams:", name, len(out))
	return out
}

// practiceTeam draws the next one for host; ok = false: host has none.
func practiceTeam(host uint32, rng *rand.Rand) (t Team, ok bool) {
	teams := practiceTeams(host)
	if len(teams) == 0 {
		return t, false
	}
	return nextFor(host, teams, rng), true
}

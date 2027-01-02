package battlebot

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"
)

// Batch 84: the bot's team pool. Every bot match fields one team picked at random from the pool: every entry of every
// list of every configured file (battle_bot_teams; battle_bot_team_lists narrows it to named lists). The format is the
// decomp's bot_teams.json: a JSON object of named lists ("boss", "daily", ...), each a list of
// {"rows":[a,b,c],"kaseki":[k1,k2,k3],"names":[...],"rank_in_list":n}. A file may also be a bare list; keys that are
// not lists (the 150-team file's "source" and "notes") are ignored. The default pool is the 150 tournament teams
// (tournament_teams_150.json, list "teams"): "rows"/"kaseki" are the fielded three, "roster_rows"/"roster_kaseki" all
// five (shown in the lobby preview). Batch 91 (owner): the bot's vivosaurs are nicknamed after the tournament player
// whose team it fields, as public tournament names: "credit_name" (the bracket name), else "player" (the roster-sheet
// name). That is the only use of a name: it goes to the AI's team request and so, inside the bot's vivosaur messages, to the
// opponent's console and the private match record. It is never logged.

// Team is one pool entry.
type Team struct {
	Levels [2]int // batch 204: for the ladder's levels from, to (tiers.go weakList); zeros = any

	ID     string // "<file>/<list>/<position in the list, from 1>", for records and logs
	Rows   [3]int // the fielded three
	Kaseki [3]int
	Names  []string
	Roster int     // the entry's "roster" number (0 if none)
	Bench  []Extra // the roster's other two vivosaurs (roster_rows minus the fielded three), when the entry has five
	Lobby  [5]int  // the five rows of the lobby preview (fielded first), filled by PickTeam
	// Batch 87: the entry's "win_pct_vs_field" (0 if none; Battle with Anyone fields the strongest) and "formation"
	// (the serve team op's formation, 0 if none).
	WinPct    float64
	Formation int
	Credit    string // batch 91: the tournament player's public name, for the nicknames ("" if none)
	// Orders (batch 114): for each three of the roster's five (sorted rows), those rows with the best attack-zone starter
	// first (the pool's best_threes). Empty = not known.
	Orders map[[3]int][3]int
}

const (
	maxPoolTeams  = 5000
	maxRow        = 1000 // vivosaur row numbers are small (the game has ~160); anything above is a broken file
	poolRecheck   = 5 * time.Second
	defaultFossil = 904 // gold fossil (bot_teams.json: 904 gold / 900 silver)
)

type poolEntry struct {
	Rows         []int    `json:"rows"`
	Kaseki       []int    `json:"kaseki"`
	Names        []string `json:"names"`
	Roster       int      `json:"roster"`
	RosterRows   []int    `json:"roster_rows"`
	RosterKaseki []int    `json:"roster_kaseki"`
	WinPct       float64  `json:"win_pct_vs_field"`
	Formation    int      `json:"formation"`
	BestThrees   []struct {
		Rows []int `json:"rows"`
	} `json:"best_threes"`
	CreditName string `json:"credit_name"`
	Player     string `json:"player"`
}

// ParsePool reads one pool file's content. name is the file's short name (used in team ids); lists, when not empty,
// keeps only those list names. Entries that are not a valid team are skipped and counted in bad.
func ParsePool(name string, data []byte, lists []string) (teams []Team, bad int, err error) {
	keep := func(list string) bool {
		if len(lists) == 0 {
			return true
		}
		for _, l := range lists {
			if l == list {
				return true
			}
		}
		return false
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, 0, err
	}
	byList := map[string]json.RawMessage{}
	switch raw.(type) {
	case map[string]any:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(data, &obj); err != nil {
			return nil, 0, err
		}
		byList = obj
	case []any:
		byList[""] = json.RawMessage(data)
	default:
		return nil, 0, errors.New("not a JSON object or list")
	}
	names := make([]string, 0, len(byList))
	for k := range byList {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, list := range names {
		if !keep(list) {
			continue
		}
		var entries []json.RawMessage
		if json.Unmarshal(byList[list], &entries) != nil {
			continue // not a list (a comment or a version key): not teams
		}
		for i, e := range entries {
			var pe poolEntry
			if json.Unmarshal(e, &pe) != nil {
				bad++
				continue
			}
			t, ok := pe.team()
			if !ok {
				bad++
				continue
			}
			n := i + 1
			t.ID = fmt.Sprintf("%s/%s/%d", name, list, n)
			if list == "" {
				t.ID = fmt.Sprintf("%s/%d", name, n)
			}
			teams = append(teams, t)
		}
	}
	return teams, bad, nil
}

func (pe poolEntry) team() (Team, bool) {
	var t Team
	if len(pe.Rows) != 3 || (len(pe.Kaseki) != 0 && len(pe.Kaseki) != 3) {
		return t, false
	}
	for i, r := range pe.Rows {
		if r <= 0 || r > maxRow {
			return t, false
		}
		for j := 0; j < i; j++ {
			if pe.Rows[j] == r {
				return t, false // the same vivosaur twice is not a legal team
			}
		}
		t.Rows[i] = r
		t.Kaseki[i] = defaultFossil
		if len(pe.Kaseki) == 3 {
			if pe.Kaseki[i] <= 0 || pe.Kaseki[i] > 0xffff {
				return t, false
			}
			t.Kaseki[i] = pe.Kaseki[i]
		}
	}
	t.Names, t.Roster, t.WinPct, t.Formation = pe.Names, pe.Roster, pe.WinPct, pe.Formation
	t.Credit = strings.TrimSpace(pe.CreditName)
	if t.Credit == "" {
		t.Credit = strings.TrimSpace(pe.Player)
	}
	if len(t.Credit) > 64 { // the AI keeps what the game can show (US 16, JP 8); this only bounds the request
		t.Credit = t.Credit[:64]
	}
	// The bench: a five-vivosaur roster holding the fielded three and two others (else none: PickTeam borrows two).
	if len(pe.RosterRows) == 5 && (len(pe.RosterKaseki) == 0 || len(pe.RosterKaseki) == 5) {
		var bench []Extra
		fielded, seen := 0, map[int]bool{}
		for i, r := range pe.RosterRows {
			if r <= 0 || r > maxRow || seen[r] {
				bench = nil
				break
			}
			seen[r] = true
			if r == t.Rows[0] || r == t.Rows[1] || r == t.Rows[2] {
				fielded++
				continue
			}
			k := defaultFossil
			if len(pe.RosterKaseki) == 5 {
				k = pe.RosterKaseki[i]
			}
			if k <= 0 || k > 0xffff {
				bench = nil
				break
			}
			bench = append(bench, Extra{Row: r, Kaseki: k})
		}
		if fielded == 3 && len(bench) == 2 {
			t.Bench = bench
		}
	}
	for _, b := range pe.BestThrees[:min(len(pe.BestThrees), 10)] {
		if len(b.Rows) != 3 || b.Rows[0] == b.Rows[1] || b.Rows[0] == b.Rows[2] || b.Rows[1] == b.Rows[2] {
			continue
		}
		order := [3]int(b.Rows)
		key := order
		sortTrio(&key)
		if t.Orders == nil {
			t.Orders = map[[3]int][3]int{}
		}
		t.Orders[key] = order
	}
	return t, true
}

// Order returns trio with its best attack-zone starter first when the pool knows it, else trio unchanged. The first
// vivosaur starts in the attack zone (formation 0).
func (t Team) Order(trio [3]int) [3]int {
	key := trio
	sortTrio(&key)
	if o, ok := t.Orders[key]; ok {
		return o
	}
	return trio
}

// LoadPool reads every file and returns all their teams (a file that cannot be read is an error: the operator named it).
func LoadPool(paths []string, lists []string) ([]Team, error) {
	var all []Team
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		teams, bad, err := ParsePool(name, data, lists)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", filepath.Base(p), err)
		}
		if bad > 0 {
			logging.Warn("BATTLEBOT", "Team pool", filepath.Base(p)+":", bad, "entries are not valid teams; skipped")
		}
		all = append(all, teams...)
		if len(all) > maxPoolTeams {
			return nil, fmt.Errorf("team pool has more than %d teams", maxPoolTeams)
		}
	}
	if len(all) == 0 {
		return nil, errors.New("team pool is empty")
	}
	return all, nil
}

var (
	poolMu      sync.Mutex
	poolTeams   []Team
	poolErr     error
	poolKey     string
	poolBase    string
	poolChecked time.Time
)

// Pool returns the configured team pool, re-read when the configured files or their modification times change
// (checked at most every 5 s).
func Pool() ([]Team, error) {
	c := ffcmatch.GetConfig()
	files := c.BattleBotTeamFiles()
	now := Now()
	poolMu.Lock()
	defer poolMu.Unlock()
	base := strings.Join(files, "\x00") + "\x01" + strings.Join(c.BattleBotTeamLists, "\x00")
	if base == poolBase && now.Sub(poolChecked) < poolRecheck {
		return poolTeams, poolErr
	}
	poolBase, poolChecked = base, now
	key := base + "\x02"
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			key += st.ModTime().String() + fmt.Sprint(st.Size())
		}
		key += "\x00"
	}
	if key == poolKey {
		return poolTeams, poolErr
	}
	poolKey = key
	poolTeams, poolErr = LoadPool(files, c.BattleBotTeamLists)
	if poolErr != nil {
		logging.Error("BATTLEBOT", "Team pool:", poolErr.Error())
	} else {
		logging.Notice("BATTLEBOT", "Team pool:", len(poolTeams), "teams from", len(files), "file(s)")
	}
	return poolTeams, poolErr
}

// PickTeam returns a random team of the pool and two more vivosaurs (rows not in the team, taken from other pool
// teams) for the lobby preview, which shows five.
func PickTeam(rng *rand.Rand, anyone bool) (Team, [2]Extra, error) { return pickTeam(0, rng, anyone) }

func pickTeam(host uint32, rng *rand.Rand, anyone bool) (Team, [2]Extra, error) {
	teams, err := Pool()
	if err != nil {
		return Team{}, [2]Extra{}, err
	}
	n0 := len(teams)
	if anyone {
		n0 = ffcmatch.GetConfig().BattleBotAnyoneTopN()
	}
	t := nextFor(host, strongest(teams, n0), rng)
	var extras [2]Extra
	n := 0
	used := map[int]bool{t.Rows[0]: true, t.Rows[1]: true, t.Rows[2]: true}
	if len(t.Bench) == 2 {
		extras, n = [2]Extra{t.Bench[0], t.Bench[1]}, 2 // the roster's own two
	}
	for _, i := range rng.Perm(len(teams)) {
		if n == 2 {
			break
		}
		for j, r := range teams[i].Rows {
			if n < 2 && !used[r] {
				used[r] = true
				extras[n] = Extra{Row: r, Kaseki: teams[i].Kaseki[j]}
				n++
			}
		}
		if n == 2 {
			break
		}
	}
	if n < 2 {
		return Team{}, extras, errors.New("team pool has too few different vivosaurs for a five-vivosaur lobby team")
	}
	t.Lobby = [5]int{t.Rows[0], t.Rows[1], t.Rows[2], extras[0].Row, extras[1].Row}
	return t, extras, nil
}

// Batch 105 (owner: "rotate between all 150 teams"): a team comes again only once every other one has been used.
var (
	usedMu    sync.Mutex
	usedTeams = map[string]bool{} // Team.ID
)

// Batch 154: the used teams outlive a restart, which comes with every update. UsedTeamsFile "" = memory only (tests).
var (
	UsedTeamsFile string
	usedRead      bool       // under usedMu
	usedFileMu    sync.Mutex // one write at a time
)

type usedTeamsState struct {
	Last string   `json:"last"`
	Used []string `json:"used"`
}

func readUsedTeams() { // under usedMu
	if usedRead || UsedTeamsFile == "" {
		return
	}
	usedRead = true
	data, err := os.ReadFile(UsedTeamsFile)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var st usedTeamsState
	if err == nil {
		err = json.Unmarshal(data, &st)
	}
	if err != nil {
		logging.Warn("BATTLEBOT", "Used teams not read, the round starts over:", err)
		return
	}
	lastTeam = st.Last
	for _, id := range st.Used {
		usedTeams[id] = true
	}
}

// saveUsedTeams writes the list off the caller's locks; the newest state wins.
func saveUsedTeams() {
	usedFileMu.Lock()
	defer usedFileMu.Unlock()
	usedMu.Lock()
	file, st := UsedTeamsFile, usedTeamsState{Last: lastTeam}
	for id := range usedTeams {
		st.Used = append(st.Used, id)
	}
	usedMu.Unlock()
	if file == "" {
		return
	}
	sort.Strings(st.Used)
	data, err := json.Marshal(st)
	if err == nil {
		if err = os.WriteFile(file+".tmp", data, 0o600); err == nil {
			err = os.Rename(file+".tmp", file)
		}
	}
	if err != nil {
		logging.Warn("BATTLEBOT", "Used teams not saved:", err)
	}
}

// nextTeam draws a random one of teams that has not been used since the last time they all were.
func nextTeam(teams []Team, rng *rand.Rand) Team {
	usedMu.Lock()
	defer usedMu.Unlock()
	readUsedTeams()
	fresh := func() (out []Team) {
		for _, t := range teams {
			if !usedTeams[t.ID] {
				out = append(out, t)
			}
		}
		return out
	}
	left := fresh()
	if len(left) == 0 {
		for _, t := range teams {
			delete(usedTeams, t.ID)
		}
		left = teams
		if len(teams) > 1 && lastTeam != "" { // not the same one twice in a row at the turn
			usedTeams[lastTeam] = true
			if f := fresh(); len(f) > 0 {
				left = f
			}
			delete(usedTeams, lastTeam)
		}
	}
	t := left[rng.Intn(len(left))]
	usedTeams[t.ID], lastTeam = true, t.ID
	if UsedTeamsFile != "" {
		go saveUsedTeams()
	}
	return t
}

var lastTeam string // under usedMu

// strongest returns the n pool teams with the highest win_pct_vs_field; ties keep pool order. n <= 0, or no win figures
// in the pool: all of them.
func strongest(teams []Team, n int) []Team {
	idx := make([]int, len(teams))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return teams[idx[a]].WinPct > teams[idx[b]].WinPct })
	if n < 1 || n > len(idx) || teams[idx[0]].WinPct == 0 {
		n = len(idx)
	}
	out := make([]Team, n)
	for i := range out {
		out[i] = teams[idx[i]]
	}
	return out
}

// Extra is one of the two lobby-only vivosaurs.
type Extra struct{ Row, Kaseki int }

// ResetPoolForTest drops the cached pool (tests only).
func ResetPoolForTest() {
	poolMu.Lock()
	poolKey, poolBase, poolTeams, poolErr = "", "", nil, nil
	poolMu.Unlock()
	usedMu.Lock()
	usedTeams, lastTeam, usedRead = map[string]bool{}, "", false
	usedMu.Unlock()
}

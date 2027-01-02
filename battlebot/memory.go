package battlebot

import (
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"
)

// Batch 155 (owner: "remember your last team", "stronger teams against S-tier players"): in friend battles the bot chooses its five
// by the five this player showed in their last friend battle against it, as a returning rival would. It never uses the preview of
// the battle it is about to play for that. The first battle with a player, and Battle with Anyone, go through all teams as before.
// Batch 184 (tiers.go): with battle_bot_tier_teams it also keeps the tier of the last team a player used, in Battle with Anyone too.

const (
	rememberBest   = 10   // the bot draws one of this many best rosters (batch 165: was 20; 1.7 points more by the model on recorded battles)
	rememberStrong = 10   // ... of the stronger sets
	rememberMax    = 5000 // players; the longest unseen go first
	strongTier     = 2    // this many S or A tier vivosaurs in the player's five bring the stronger sets
)

// topTier are the species of the S+, S and A tiers (row numbers).
var topTier = idSet(1, 8, 16, 22, 23, 25, 47, 48, 56, 57, 58, 60, 63, 64, 65, 66, 72, 73, 77, 79, 90, 92, 93, 94, 98, 99, 101,
	102, 104, 111, 113, 114, 115, 116, 117, 119, 120, 121, 123, 128, 129, 132, 133, 135, 136, 137, 140, 141, 142, 143, 145, 150,
	152, 153, 154, 155, 156, 157, 158, 160, 161, 162, 163, 164, 165, 166, 167, 172, 173, 174, 175, 176, 177, 178, 179, 180, 190,
	196, 201, 210)

// memory is what the bot knows about one player.
type memory struct {
	Five   [5]int   `json:"five"`              // the last preview of a friend battle (zeros: none yet)
	FiveAt int64    `json:"five_at,omitempty"` // when (unix time); 0 = At, from before batch 184
	Tier   string   `json:"tier,omitempty"`    // batch 184: the tier of the last team seen, friend battle or Battle with Anyone
	At     int64    `json:"at"`                // when the last team was seen (unix time)
	Met    []string `json:"met,omitempty"`     // Team.ID of the rosters brought since all good ones were used
	Level  int      `json:"level,omitempty"`   // batch 203: the bot's level against this player (ladder.go), 0 = none yet
	Row    int      `json:"row,omitempty"`     // batch 203: battles won (above 0) or lost (below) in a row since the level last moved
	// batch 204: the level in each tier (battle_bot_ladder_tiers). A tier without one starts at Level.
	Tiers map[string]tierLevel `json:"tiers,omitempty"`
	best  []Team               // the rosters that do best against Five; not saved
	level int                  // batch 204: the level best is for; not saved
}

var (
	MemoryFile  string // "" = memory only (tests)
	memMu       sync.Mutex
	memories    = map[uint32]*memory{}
	memRead     bool
	memDropped  bool // something old went and the file may still have it
	memFileMu   sync.Mutex
	memSaves    sync.WaitGroup // saves under way (tests wait for them)
	strongMu    sync.Mutex
	strongKey   string
	strongTeams []Team
)

func readMemories() { // under memMu
	if memRead || MemoryFile == "" {
		return
	}
	memRead = true
	data, err := os.ReadFile(MemoryFile)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	got := map[uint32]*memory{}
	if err == nil {
		err = json.Unmarshal(data, &got)
	}
	if err != nil {
		logging.Warn("BATTLEBOT", "Remembered teams not read, starting over:", err)
		return
	}
	for host, m := range got {
		if m != nil && memories[host] == nil {
			memories[host] = m
		}
	}
}

// keepsFive reports whether the bot remembers the five of a friend battle: only without battle_bot_tier_teams, which takes nothing but the tier
// from the last battle (batch 207).
func keepsFive() bool { return ffcmatch.GetConfig().BattleBotTierTeams == "" }

// forgetOld drops what is older than the setting allows, and every five while they are not used, and keeps the list short; true = something
// went. Under memMu. The five have their own age: Battle with Anyone keeps only the tier fresh.
func forgetOld() bool {
	before, fives, keep := len(memories), 0, keepsFive()
	oldest := Now().AddDate(0, 0, -ffcmatch.GetConfig().BattleBotRememberDays).Unix()
	var hosts []uint32
	for host, m := range memories {
		if m.At < oldest {
			delete(memories, host)
			continue
		}
		hosts = append(hosts, host)
		if m.Five != [5]int{} && (!keep || m.FiveAt != 0 && m.FiveAt < oldest) || !keep && len(m.Met) > 0 {
			m.Tier = m.tier()
			m.Five, m.FiveAt, m.Met, m.best = [5]int{}, 0, nil, nil
			fives++
		}
	}
	if len(hosts) > rememberMax {
		sort.Slice(hosts, func(i, j int) bool { return memories[hosts[i]].At < memories[hosts[j]].At })
		for _, host := range hosts[:len(hosts)-rememberMax] {
			delete(memories, host)
		}
	}
	went := fives > 0 || len(memories) != before
	memDropped = memDropped || went
	return went
}

// forgetEvery: how often old entries are looked for when nobody plays (the privacy page promises at most 30 days).
const forgetEvery = time.Hour

// StartForgetting drops old entries now and every hour, from the file too.
func StartForgetting() {
	go func() {
		for {
			forgetNow()
			time.Sleep(forgetEvery)
		}
	}()
}

func forgetNow() {
	if ffcmatch.GetConfig().BattleBotRememberDays <= 0 {
		forgetAll()
		return
	}
	memMu.Lock()
	readMemories()
	forgetOld() // or a battle did it since the last save
	dropped := memDropped
	memMu.Unlock()
	if dropped {
		saveMemories()
	}
}

func saveMemories() {
	memFileMu.Lock()
	defer memFileMu.Unlock()
	memMu.Lock()
	file := MemoryFile
	data, err := json.Marshal(memories)
	memDropped = false
	memMu.Unlock()
	if file == "" || ffcmatch.GetConfig().BattleBotRememberDays <= 0 {
		return
	}
	if err == nil {
		if err = os.WriteFile(file+".tmp", data, 0o600); err == nil {
			err = os.Rename(file+".tmp", file)
		}
	}
	if err != nil {
		memMu.Lock()
		memDropped = true // the next hour tries again
		memMu.Unlock()
		logging.Warn("BATTLEBOT", "Remembered teams not saved:", err)
	}
}

// Remember keeps the five host showed in a friend battle and works out the rosters for the next one (about 50 ms: not under a lock). With
// battle_bot_tier_teams it keeps only their tier, as Saw does.
func Remember(host uint32, five [5]int) {
	if ffcmatch.GetConfig().BattleBotRememberDays <= 0 {
		forgetAll()
		return
	}
	if !keepsFive() {
		Saw(host, five[:]...)
		return
	}
	tier := TierOf(five[:]...)
	level := levelOr0(host, tier)
	best := rostersAgainst(host, five, tier)
	memMu.Lock()
	readMemories()
	m := memoryOf(host)
	if n := len(m.Met); n > 1 && !sameFive(m.Five, five) {
		m.Met = slices.Clone(m.Met[n-1:]) // other rosters now, but not the last one twice in a row
	}
	m.Five, m.Tier, m.At, m.best, m.level = five, tier, Now().Unix(), best, level
	m.FiveAt = m.At
	forgetOld()
	memMu.Unlock()
	if MemoryFile != "" {
		memSaves.Add(1)
		go func() { defer memSaves.Done(); saveMemories() }()
	}
}

// memoryOf is host's memory, a new one if there is none. Under memMu.
func memoryOf(host uint32) *memory {
	m := memories[host]
	if m == nil {
		m = &memory{}
		memories[host] = m
	}
	return m
}

// Saw keeps the tier of the vivosaurs host fielded in Battle with Anyone, or showed in a friend battle, for the bot's next team against them.
// Only the tier is kept.
func Saw(host uint32, rows ...int) {
	c := ffcmatch.GetConfig()
	tier := TierOf(rows...)
	if c.BattleBotRememberDays <= 0 || c.BattleBotTierTeams == "" || tier == "" {
		return
	}
	memMu.Lock()
	readMemories()
	m := memoryOf(host)
	if m.tier() != tier {
		m.best = nil // the friend battle rosters were for the other tier
	}
	if m.FiveAt == 0 && m.Five != [5]int{} {
		m.FiveAt = m.At // kept before batch 184
	}
	m.Tier, m.At = tier, Now().Unix()
	forgetOld()
	memMu.Unlock()
	if MemoryFile != "" {
		memSaves.Add(1)
		go func() { defer memSaves.Done(); saveMemories() }()
	}
}

// tier is the tier of the last team seen. What was kept before batch 184 has only the five.
func (m *memory) tier() string {
	if m.Tier != "" {
		return m.Tier
	}
	return TierOf(m.Five[:]...)
}

// seenTier is the tier host played last ("" = not seen, or too long ago).
func seenTier(host uint32) string {
	if ffcmatch.GetConfig().BattleBotRememberDays <= 0 {
		return ""
	}
	memMu.Lock()
	defer memMu.Unlock()
	readMemories()
	forgetOld()
	if m := memories[host]; m != nil {
		return m.tier()
	}
	return ""
}

// forgetAll drops everything, the file too: the setting was switched off. Settings that could not be read are no reason for it.
func forgetAll() {
	if !ffcmatch.ConfigKnown() {
		return
	}
	memFileMu.Lock()
	defer memFileMu.Unlock()
	memMu.Lock()
	clear(memories)
	memRead = true // what the file held is gone
	file := MemoryFile
	memMu.Unlock()
	if file == "" {
		return
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		logging.Warn("BATTLEBOT", "Remembered teams not deleted:", err)
	}
}

func sameFive(a, b [5]int) bool {
	sort.Ints(a[:])
	sort.Ints(b[:])
	return a == b
}

// rememberedTeam draws a roster for host by its last five; ok = false: nothing is known, or it can't be worked out.
func rememberedTeam(host uint32, rng *rand.Rand) (t Team, ok bool) {
	if ffcmatch.GetConfig().BattleBotRememberDays <= 0 {
		forgetAll()
		return t, false
	}
	memMu.Lock()
	readMemories()
	forgetOld()
	m := memories[host]
	if m == nil || m.Five == [5]int{} {
		memMu.Unlock()
		return t, false
	}
	five, tier, best, bestLevel := m.Five, m.tier(), m.best, m.level
	rest := resting(host)
	memMu.Unlock()
	level := levelOr0(host, tier)
	if best == nil || bestLevel != level { // after a restart, or the level moved
		best = rostersAgainst(host, five, tier)
	}
	if len(best) == 0 {
		return t, false
	}
	memMu.Lock()
	defer memMu.Unlock()
	if m = memories[host]; m == nil {
		return t, false
	}
	if sameFive(m.Five, five) && m.tier() == tier {
		m.best, m.level = best, level
	}
	best = rested(best, rest) // batch 194
	var left []Team
	for _, b := range best {
		if !slices.Contains(m.Met, b.ID) {
			left = append(left, b)
		}
	}
	if len(left) == 0 {
		left = best
		if last := m.Met[len(m.Met)-1]; len(best) > 1 { // some of best are in Met, so it is not empty
			left = slices.DeleteFunc(slices.Clone(best), func(b Team) bool { return b.ID == last })
		}
		m.Met = nil
	}
	t = left[rng.Intn(len(left))]
	m.Met = append(m.Met, t.ID)
	t = restThree(t, best, rest)
	if MemoryFile != "" {
		memSaves.Add(1)
		go func() { defer memSaves.Done(); saveMemories() }()
	}
	return t, true
}

// rostersAgainst are the rosters of five whose best three have the highest worst case against five, best first: of the teams of
// tier (batch 184), else of the pool, or of the stronger sets when five has several top tier vivosaurs. nil = no model, no pool or an
// unreadable preview.
func rostersAgainst(host uint32, five [5]int, tier string) []Team {
	m, err := LoadTrioModel(ffcmatch.GetConfig().BattleBotCounterPickPath())
	if err != nil || len(trios(five)) == 0 {
		return nil
	}
	teams, err := Pool()
	if err != nil {
		return nil
	}
	n, top := rememberBest, 0
	for _, r := range five {
		if topTier[r] {
			top++
		}
	}
	if s := teamsFor(host, tier); len(s) > 0 {
		teams = s
	} else if top >= strongTier {
		if s := strongPool(); len(s) > 0 {
			teams, n = s, rememberStrong
		}
	}
	avoid := ffcmatch.GetConfig().BattleBotAvoid
	type scored struct {
		t Team
		v float64
	}
	var s []scored
	for _, t := range teams {
		if len(t.Bench) == 2 {
			trio, v := m.Best([5]int{t.Rows[0], t.Rows[1], t.Rows[2], t.Bench[0].Row, t.Bench[1].Row}, five, avoid...)
			s = append(s, scored{t, v - costOf(trio, avoid)})
		}
	}
	sort.SliceStable(s, func(i, j int) bool { return s[i].v > s[j].v })
	out := make([]Team, 0, n)
	for i := 0; i < len(s) && i < n; i++ {
		out = append(out, s[i].t)
	}
	return out
}

// strongPool reads battle_bot_strong_teams (ffc-assets replay/bot_sets5.json, lists "boss" and "daily": "rows" are five, "base_trio"
// the three to field when nothing is picked). nil = switched off or not readable.
func strongPool() []Team {
	path := ffcmatch.GetConfig().BattleBotStrongTeams
	if path == "" {
		return nil
	}
	st, err := os.Stat(path)
	if err != nil {
		logging.Warn("BATTLEBOT", "Stronger teams:", err)
		return nil
	}
	key := path + st.ModTime().String()
	strongMu.Lock()
	defer strongMu.Unlock()
	if key == strongKey {
		return strongTeams
	}
	strongKey, strongTeams = key, nil
	data, err := os.ReadFile(path)
	var lists map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(data, &lists)
	}
	if err != nil {
		logging.Warn("BATTLEBOT", "Stronger teams:", err)
		return nil
	}
	for _, name := range []string{"boss", "daily"} {
		var sets []struct {
			Rows, Kaseki []int
			Trio         []int `json:"base_trio"`
		}
		if json.Unmarshal(lists[name], &sets) != nil {
			continue
		}
		for i, s := range sets {
			if t, ok := strongTeam(s.Rows, s.Kaseki, s.Trio); ok {
				t.ID = "strong/" + name + "/" + strconv.Itoa(i+1)
				strongTeams = append(strongTeams, t)
			}
		}
	}
	logging.Notice("BATTLEBOT", "Stronger teams:", len(strongTeams))
	return strongTeams
}

func strongTeam(rows, kaseki, trio []int) (t Team, ok bool) {
	if len(rows) != 5 || len(kaseki) != 5 || len(trio) != 3 {
		return t, false
	}
	seen := map[int]bool{}
	n := 0
	for i, r := range rows {
		if r < 1 || r > maxRow || seen[r] {
			return t, false
		}
		seen[r] = true
		if p := slices.Index(trio, r); p >= 0 {
			t.Rows[p], t.Kaseki[p] = r, kaseki[i]
			n++
		} else {
			t.Bench = append(t.Bench, Extra{Row: r, Kaseki: kaseki[i]})
		}
	}
	return t, n == 3
}

// PickTeamFor is PickTeam for a battle with host: in a friend battle by the five it showed last time, when the bot knows it, else by the
// tier it plays (batch 184, battle_bot_tier_teams).
func PickTeamFor(host uint32, rng *rand.Rand, anyone bool) (Team, [2]Extra, error) {
	if Seer(host) { // batch 200
		t, extras := SeerTeam()
		return t, extras, nil
	}
	if t, ok := practiceTeam(host, rng); ok { // batch 208
		extras := [2]Extra{t.Bench[0], t.Bench[1]}
		t.Lobby = [5]int{t.Rows[0], t.Rows[1], t.Rows[2], extras[0].Row, extras[1].Row}
		return t, extras, nil
	}
	// Batch 205: with the tier's teams on any team of the list may come, whatever this player showed last time.
	if !anyone && ffcmatch.GetConfig().BattleBotTierTeams == "" {
		if t, ok := rememberedTeam(host, rng); ok {
			extras := [2]Extra{t.Bench[0], t.Bench[1]}
			t.Lobby = [5]int{t.Rows[0], t.Rows[1], t.Rows[2], extras[0].Row, extras[1].Row}
			return t, extras, nil
		}
	}
	if t, ok := tierTeam(host, rng, anyone); ok {
		extras := [2]Extra{t.Bench[0], t.Bench[1]}
		t.Lobby = [5]int{t.Rows[0], t.Rows[1], t.Rows[2], extras[0].Row, extras[1].Row}
		return t, extras, nil
	}
	return pickTeam(host, rng, anyone)
}

// ResetMemoryForTest forgets everybody (tests only).
func ResetMemoryForTest() {
	memSaves.Wait()
	memMu.Lock()
	memories, memRead = map[uint32]*memory{}, false
	memMu.Unlock()
	strongMu.Lock()
	strongKey, strongTeams = "", nil
	strongMu.Unlock()
	tierMu.Lock()
	tierKey, tierTeams = "", nil
	tierMu.Unlock()
	fieldedMu.Lock()
	clear(fielded)
	fieldedMu.Unlock()
	practiceMu.Lock()
	clear(practiceFiles)
	practiceMu.Unlock()
}

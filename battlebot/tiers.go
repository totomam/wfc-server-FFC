package battlebot

import (
	"encoding/json"
	"math/rand"
	"os"
	"regexp"
	"slices"
	"strconv"
	"sync"

	"wwfc/ffcmatch"
	"wwfc/logging"
)

// Batch 184: the bot brings a team of the tier its opponent plays. A team's tier is that of its highest-tier vivosaur, as in the
// Discord bot. The bot has a team ready before the player shows theirs, by the last team it saw of them, in a friend battle or Battle with
// Anyone; a player it has not seen gets the B tier teams in Battle with Anyone and the whole pool in a friend battle.
// Batch 190 (owner): the console shows its five before the bot has to. If they are of another tier than the team that is ready, the bot
// brings one of theirs (SameTier). It goes by the tier alone, not by the vivosaurs.

// anyoneTier is the tier for Battle with Anyone against a player the bot has not seen.
const anyoneTier = "B"

// tierRows are the vivosaurs (row numbers) of each tier, lowest tier first: the mods' tier list of January 2027. D* counts as D.
var tierRows = []struct {
	tier string
	rows []int
}{
	{"F", []int{40, 42, 43, 185, 186, 188, 189, 198}},
	{"E", []int{5, 7, 29, 30, 62, 76, 88, 127, 146, 181, 182, 183, 184, 192, 205, 206, 207, 208}},
	{"D", []int{3, 4, 11, 12, 14, 19, 20, 21, 24, 26, 31, 34, 35, 51, 54, 70, 71, 74, 86, 89, 105, 149, 168, 169, 170,
		187, 195, 197, 199, 204, 209}},
	{"C", []int{9, 13, 15, 17, 18, 27, 28, 32, 37, 38, 39, 41, 52, 59, 82, 83, 84, 95, 96, 100, 106, 107, 108, 110, 125, 126, 131,
		134, 171, 191, 200}},
	{"B", []int{2, 6, 10, 33, 36, 44, 45, 46, 49, 50, 53, 55, 61, 67, 68, 69, 75, 78, 80, 81, 85, 87, 91, 97, 103, 109, 112,
		118, 122, 124, 130, 138, 139, 144, 147, 148, 151, 159, 193, 194, 202, 203}},
	{"A", []int{1, 22, 25, 47, 48, 56, 60, 63, 64, 66, 72, 77, 90, 94, 98, 99, 101, 102, 111, 116, 121, 129, 132, 135, 136,
		140, 141, 143, 150, 153, 155, 157, 158, 163, 164, 165, 173, 174, 175, 176, 177, 180, 190, 196}},
	{"S", []int{8, 16, 57, 58, 65, 73, 79, 92, 104, 113, 115, 120, 123, 128, 133, 142, 145, 154, 156, 161, 166, 167, 172, 179,
		201, 210}},
	{"S+", []int{23, 93, 114, 117, 119, 137, 152, 160, 162, 178}},
}

// tierIndex: row number -> position in tierRows.
var tierIndex = func() map[int]int {
	m := map[int]int{}
	for i, t := range tierRows {
		for _, r := range t.rows {
			m[r] = i
		}
	}
	return m
}()

// TierOf is the tier of a team: that of its highest-tier vivosaur. Empty slots (0) and unknown rows don't count; "" = none known.
func TierOf(rows ...int) string {
	best := -1
	for _, r := range rows {
		if i, ok := tierIndex[r]; ok {
			best = max(best, i)
		}
	}
	if best < 0 {
		return ""
	}
	return tierRows[best].tier
}

var (
	tierMu    sync.Mutex
	tierKey   string
	tierTeams map[string][]Team
)

// teamsOfTier are the teams of battle_bot_tier_teams for tier (ffc-assets replay/bot_sets5.json, the lists "limit_F" to "limit_S+").
// nil = switched off, not readable or no such list. The file is read again when it changes.
func teamsOfTier(tier string) []Team {
	c := ffcmatch.GetConfig()
	if c.BattleBotTierTeams == "" || tier == "" {
		return nil
	}
	st, err := os.Stat(c.BattleBotTierTeams)
	if err != nil {
		logging.Warn("BATTLEBOT", "Tier teams:", err)
		return nil
	}
	key := c.BattleBotTierTeams + "\x00" + st.ModTime().String() + "\x00" + c.BattleBotCounterPickPath()
	tierMu.Lock()
	defer tierMu.Unlock()
	if key != tierKey {
		tierKey, tierTeams = key, readTierTeams(c.BattleBotTierTeams)
	}
	return tierTeams[tier]
}

// weakList is the list of weaker teams of tier for the levels below the ladder's top (batch 204): "ladder_F" to "ladder_S+", each team with the
// "levels" [from, to] it is for. A file may have none.
func weakList(tier string) string { return "ladder_" + tier }

// tierSteps (batch 208) is how the AI plays at each level of the ladder in each tier: "ladder_ai" of the team file, a policy of ffc_replay for
// levels 1 to 20. The teams get stronger with the level too, in some tiers faster than in others; these make up for it, so that every level
// beats the one below about as often. A tier that is missing plays ffc_replay's own levels. Guarded by tierMu like tierTeams.
var tierSteps map[string][]string

var policyName = regexp.MustCompile(`^[a-z0-9_]+(~[a-z0-9_]+~[0-9]{1,3})?$`)

func readSteps(raw json.RawMessage) map[string][]string {
	if raw == nil {
		return nil
	}
	var steps map[string][]string
	if err := json.Unmarshal(raw, &steps); err != nil {
		logging.Warn("BATTLEBOT", "Tier teams: ladder_ai:", err)
		return nil
	}
	for tier, s := range steps {
		// 95 characters are all that ffc_replay takes
		if len(s) != LadderLevels || slices.ContainsFunc(s, func(p string) bool { return len(p) > 95 || !policyName.MatchString(p) }) {
			logging.Warn("BATTLEBOT", "Tier teams: ladder_ai:", tier, "is not a policy for each level; skipped")
			delete(steps, tier)
		}
	}
	return steps
}

// Policy is how the AI plays at level with a team of these vivosaurs, "" = as ffc_replay's level of that name.
func Policy(level string, rows ...int) string {
	n := ladderOf(level)
	if n == 0 || ffcmatch.GetConfig().BattleBotTierTeams == "" {
		return ""
	}
	tier := TierOf(rows...)
	teamsOfTier(tier) // reads the file when it is new
	tierMu.Lock()
	defer tierMu.Unlock()
	if s := tierSteps[tier]; s != nil {
		return s[n-1]
	}
	return ""
}

// teamsFor are the teams of tier for host: at a level of the ladder that has weaker ones those, else the tier's own.
func teamsFor(host uint32, tier string) []Team {
	level := levelOr0(host, tier)
	if level == 0 {
		return teamsOfTier(tier)
	}
	var out []Team
	for _, t := range teamsOfTier(weakList(tier)) {
		if t.Levels[0] <= level && level <= t.Levels[1] {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return teamsOfTier(tier)
	}
	return out
}

// levelOr0 is host's level in tier, 0 for a player who is not on the ladder.
func levelOr0(host uint32, tier string) int {
	if !OnLadder(host) {
		return 0
	}
	return LadderLevel(host, tier)
}

func readTierTeams(path string) map[string][]Team {
	data, err := os.ReadFile(path)
	var lists map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(data, &lists)
	}
	if err != nil {
		logging.Warn("BATTLEBOT", "Tier teams:", err)
		return nil
	}
	m, err := LoadTrioModel(ffcmatch.GetConfig().BattleBotCounterPickPath())
	if err != nil {
		m = nil // the first three of each team then
	}
	out, n, weaker := map[string][]Team{}, 0, 0
	tierSteps = readSteps(lists["ladder_ai"])
	for _, tr := range tierRows {
		var sets []struct{ Rows, Kaseki []int }
		if json.Unmarshal(lists["limit_"+tr.tier], &sets) != nil {
			continue
		}
		var fives [][5]int
		for _, s := range sets {
			if len(s.Rows) == 5 {
				fives = append(fives, [5]int(s.Rows))
			}
		}
		for i, s := range sets {
			if len(s.Rows) != 5 || TierOf(s.Rows...) != tr.tier {
				logging.Warn("BATTLEBOT", "Tier teams: limit_"+tr.tier, "entry", i+1, "is not a team of five of that tier; skipped")
				continue
			}
			if t, ok := strongTeam(s.Rows, s.Kaseki, bestThree(m, [5]int(s.Rows), fives)); ok {
				t.ID = "limit_" + tr.tier + "/" + strconv.Itoa(i+1)
				out[tr.tier] = append(out[tr.tier], t)
				n++
			}
		}
		var weak []struct{ Rows, Kaseki, Levels []int }
		if raw := lists[weakList(tr.tier)]; raw == nil || json.Unmarshal(raw, &weak) != nil {
			continue
		}
		for i, s := range weak {
			if len(s.Rows) != 5 || TierOf(s.Rows...) != tr.tier || len(s.Levels) != 2 || s.Levels[0] < 1 || s.Levels[1] < s.Levels[0] {
				logging.Warn("BATTLEBOT", "Tier teams:", weakList(tr.tier), "entry", i+1, "is not a team of five of that tier with its levels; skipped")
				continue
			}
			if t, ok := strongTeam(s.Rows, s.Kaseki, bestThree(m, [5]int(s.Rows), fives[:min(len(fives), weakFives)])); ok {
				t.ID, t.Levels = weakList(tr.tier)+"/"+strconv.Itoa(i+1), [2]int(s.Levels)
				out[weakList(tr.tier)] = append(out[weakList(tr.tier)], t)
				weaker++
			}
		}
	}
	logging.Notice("BATTLEBOT", "Tier teams:", n, "and for the lower levels", weaker)
	return out
}

// weakFives: against so many teams of the tier a weaker team's first three are chosen.
const weakFives = 10

// bestThree are the three of five, in its order, that do best on average against every three of fives: what the bot fields where it has
// no preview to go by (Battle with Anyone). Without a model: the first three. rest: see restThree.
func bestThree(m *TrioModel, five [5]int, fives [][5]int, rest ...int) []int {
	if m == nil {
		out := slices.DeleteFunc(slices.Clone(five[:]), func(r int) bool { return slices.Contains(rest, r) })
		for _, r := range five {
			if len(out) < 3 && slices.Contains(rest, r) {
				out = append(out, r)
			}
		}
		return out[:3]
	}
	avoid := ffcmatch.GetConfig().BattleBotAvoid
	var best [3]int
	top := -1e9
	for _, a := range trios(five) {
		sum, n := 0.0, 0
		for _, f := range fives {
			for _, b := range trios(f) {
				sum += m.Predict(a, b)
				n++
			}
		}
		if v := sum/float64(max(n, 1)) - costOf(a, avoid) - restCost*float64(restingIn(a, rest)); v > top {
			best, top = a, v
		}
	}
	var out []int
	for _, r := range five {
		if slices.Contains(best[:], r) {
			out = append(out, r)
		}
	}
	return out
}

// tierTeam draws a team for host by the tier it plays; ok = false: switched off, or nothing to go by.
func tierTeam(host uint32, rng *rand.Rand, anyone bool) (Team, bool) {
	if ffcmatch.GetConfig().BattleBotTierTeams == "" {
		return Team{}, false
	}
	tier := seenTier(host)
	if tier == "" && anyone {
		tier = anyoneTier
	}
	teams := teamsFor(host, tier)
	if len(teams) == 0 {
		return Team{}, false
	}
	return nextFor(host, teams, rng), true
}

// SameTier is a team of the tier of five, the vivosaurs host has just shown, to bring instead of ready. ok = false: ready is of that
// tier and for host's level, or the file has no such team, or battle_bot_tier_teams is off.
func SameTier(host uint32, five [5]int, ready Team, rng *rand.Rand) (t Team, extras [2]Extra, ok bool) {
	if Seer(host) {
		return t, extras, false // batch 200: its own team (SeerTeamFor)
	}
	tier := TierOf(five[:]...)
	if tier == "" {
		return t, extras, false
	}
	teams := teamsFor(host, tier)
	if len(teams) == 0 {
		return t, extras, false
	}
	if tier == TierOf(ready.Lobby[:]...) {
		// batch 204: of that tier, but for another level? The level in this tier was not known when it was chosen.
		byLevel := levelOr0(host, tier) != 0 && len(teamsOfTier(weakList(tier))) > 0
		if !byLevel || slices.ContainsFunc(teams, func(o Team) bool { return o.ID == ready.ID }) {
			return t, extras, false
		}
	}
	t = nextFor(host, teams, rng)
	extras = [2]Extra{t.Bench[0], t.Bench[1]}
	t.Lobby = [5]int{t.Rows[0], t.Rows[1], t.Rows[2], extras[0].Row, extras[1].Row}
	return t, extras, true
}

package battlebot

import (
	"fmt"
	"slices"
	"strconv"

	"wwfc/ffcmatch"
)

// Batch 200 (owner, a test): the seer. Against the players of battle_bot_seer_hosts, and nobody else, the AI plans with the random
// numbers the battle is going to use (ffc_replay 1.22, level "seer"). No player can see those, so it is no fair opponent: it plays under a
// name of its own, and battle_bot_level cannot turn it on for everybody. It rests no vivosaur.
// Batch 208 (owner: no level should come close to it): it brings the team of the player's tier that does best against the five the player shows
// (SeerTeamFor); before, and where it has no teams to choose from, always the same S+ team.

// SeerLevel is the AI's level for it; an ffc_replay before 1.22 answers an error (relay/bot_ai.go then asks for "hard").
const SeerLevel = "seer"

const (
	seerName   = "Seer Bot"
	seerNameJP = "Seer" // the Japanese game holds 4 characters
)

// seerTeam: Dacentrurus, Parapuzosia, Zanthadon; Nigersaurus, Pelorovis. It won all of its 66 test battles (bot against bot).
var seerTeam = Team{ID: "seer", Rows: [3]int{117, 142, 178}, Kaseki: [3]int{defaultFossil, defaultFossil, defaultFossil},
	Lobby: [5]int{117, 142, 178, 114, 129}}

// Seer reports whether the bot plays host as the seer.
func Seer(host uint32) bool {
	return host != 0 && slices.Contains(ffcmatch.GetConfig().BattleBotSeerHosts, host)
}

// SeerTeam is the seer's team and its bench.
func SeerTeam() (Team, [2]Extra) {
	t := seerTeam
	extras := [2]Extra{{Row: t.Lobby[3], Kaseki: defaultFossil}, {Row: t.Lobby[4], Kaseki: defaultFossil}}
	t.Bench = extras[:]
	return t, extras
}

// SeerTeamFor is the strongest team of battle_bot_tier_teams against five, which the player has just shown in this order: of their tier, always the
// full-strength ones. anyone: the player fields the first three (Battle with Anyone); else the usual habit counts. ok = false: no such
// team or no pick model, or it is the one that is ready.
func SeerTeamFor(five [5]int, ready Team, anyone bool) (Team, [2]Extra, string, bool) {
	teams := teamsOfTier(TierOf(five[:]...))
	m, err := LoadTrioModel(ffcmatch.GetConfig().BattleBotCounterPickPath())
	if len(teams) == 0 || err != nil || slices.Contains(five[:3], 0) {
		return Team{}, [2]Extra{}, "", false
	}
	first := [3]int(five[:3])
	avoid := ffcmatch.GetConfig().BattleBotAvoid
	var best Team
	top := -1.0
	for _, t := range teams {
		mine := [5]int{t.Rows[0], t.Rows[1], t.Rows[2], t.Bench[0].Row, t.Bench[1].Row}
		win := 0.0
		if anyone {
			for _, a := range trios(mine) {
				win = max(win, m.Predict(a, first))
			}
		} else { // the three that CounterPick is going to take, against each three the player may field
			a, _ := m.bestByHabit(mine, five, avoid, nil)
			win = habitFirstThree * m.Predict(a, first)
			other, n := 0.0, 0
			for _, b := range trios(five) {
				if !sameThree(b, first) {
					other += m.Predict(a, b)
					n++
				}
			}
			if n > 0 {
				win += (1 - habitFirstThree) * other / float64(n)
			} else {
				win /= habitFirstThree
			}
		}
		if win > top {
			best, top = t, win
		}
	}
	if best.ID == ready.ID {
		return Team{}, [2]Extra{}, "", false
	}
	extras := [2]Extra{best.Bench[0], best.Bench[1]}
	best.Lobby = [5]int{best.Rows[0], best.Rows[1], best.Rows[2], extras[0].Row, extras[1].Row}
	return best, extras, fmt.Sprintf("the best of %d against %v: %.1f%%", len(teams), five, 100*top), true
}

func sameThree(a, b [3]int) bool {
	return !slices.ContainsFunc(a[:], func(r int) bool { return !slices.Contains(b[:], r) })
}

// LevelFor is the AI level against host, before the host has shown a team.
func LevelFor(host uint32) string { return LevelIn(host, "") }

// LevelIn is the AI level against host in tier (batch 204).
func LevelIn(host uint32, tier string) string {
	if Seer(host) {
		return SeerLevel
	}
	if OnLadder(host) {
		return "l" + strconv.Itoa(LadderLevel(host, tier)) // batch 203
	}
	return Level()
}

// SeatNameFor is the bot's name for host before the host has shown a team: in the friend list too.
func SeatNameFor(host, bot uint32, jp bool) string { return SeatNameIn(host, bot, "", jp) }

// SeatNameIn is the bot's name in a battle with host in tier. With a level for each tier and no tier yet it has its usual name.
func SeatNameIn(host, bot uint32, tier string, jp bool) string {
	switch {
	case !Listed(bot):
		return SeatName(bot, jp)
	case TierLadder(host) && tier == "":
		return SeatName(bot, jp)
	case TierLadder(host):
		return tierLadderName(tier, LadderLevel(host, tier), jp)
	case OnLadder(host):
		return ladderName(LadderLevel(host, ""), jp)
	case !Seer(host):
		return SeatName(bot, jp)
	case jp:
		return seerNameJP
	}
	return seerName
}

package battlebot

import (
	"slices"
	"strconv"

	"wwfc/ffcmatch"
)

// Batch 200 (owner, a test): the seer. Against the players of battle_bot_seer_hosts, and nobody else, the AI plans with the random
// numbers the battle is going to use (ffc_replay 1.22, level "seer"). No player can see those, so it is no fair opponent: it plays under a
// name of its own, and battle_bot_level cannot turn it on for everybody. It always brings one S+ team and rests no vivosaur.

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

package battlebot

import (
	"slices"

	"wwfc/ffcmatch"
)

// Owner 2026-12-30 ("fix this too"): the trio model learned from battles without the confusion clause, so it rates threes with
// Stupendemys too high: their best move is one the bot may not use (clause.go). This is the win chance they lose with the clause,
// measured in simulated battles. Of 17 species with such a move only this one is worse off than the other choices: a cost for the
// others made the picks worse, so they have none (FFC-DECOMP docs/sessions/bot121/PICK.md).

// clauseCost: by species, for its own moves.
var clauseCost = map[int]float64{
	134: 0.06, // Stupendemys
}

// clauseTeamCost: by species, on top, when its team skill is one of those moves and the three can use it.
var clauseTeamCost = map[int]float64{
	134: 0.20, // Stupendemys: Ancient Boulder
}

// skillGroups are the groups Stupendemys is in: a three has its team skill when all are in one group.
var skillGroups = [][]int{
	{2, 13, 17, 18, 22, 45, 47, 48, 55, 60, 64, 67, 69, 76, 78, 90, 98, 104, 113, 114, 118, 127, 130, 132, 134, 139, 141, 146, 163, 169, 172, 176, 177, 178, 192, 193, 207},                                                              // earth
	{1, 6, 22, 23, 24, 32, 33, 40, 41, 42, 43, 80, 82, 83, 88, 107, 109, 110, 111, 114, 119, 121, 122, 126, 127, 134, 135, 141, 143, 144, 145, 146, 148, 150, 152, 157, 159, 161, 162, 170, 194, 196, 197, 198, 205, 206, 207, 208, 209}, // violent
	{3, 6, 22, 23, 24, 32, 33, 40, 41, 42, 43, 80, 82, 85, 87, 88, 107, 109, 110, 111, 114, 119, 121, 122, 126, 127, 134, 135, 141, 143, 144, 145, 146, 148, 152, 157, 159, 161, 170, 179, 194, 198, 205, 206, 207, 208, 209},            // group8
	{10, 12, 21, 22, 23, 24, 32, 33, 40, 41, 42, 43, 81, 82, 83, 88, 108, 114, 116, 117, 124, 127, 128, 129, 134, 140, 141, 146, 147, 149, 152, 162, 170, 174, 194, 197, 198, 205, 206, 207, 208, 209},                                   // group9
	{23, 24, 33, 40, 42, 43, 80, 83, 84, 101, 108, 109, 117, 121, 124, 127, 128, 129, 130, 132, 134, 141, 151, 152, 162, 192, 205, 206, 207, 208, 209},                                                                                   // group18
	{22, 24, 33, 40, 42, 43, 82, 83, 108, 110, 115, 117, 121, 124, 127, 128, 129, 130, 132, 134, 143, 152, 162, 192, 205, 206, 207, 208, 209},                                                                                            // group19
	{14, 15, 17, 44, 49, 73, 75, 78, 80, 81, 84, 90, 91, 92, 104, 109, 114, 115, 121, 122, 124, 125, 126, 129, 130, 134, 159, 160, 161, 164, 172, 177, 192, 205, 206, 207, 208, 209},                                                     // rotate
	{6, 11, 13, 25, 27, 45, 54, 56, 59, 61, 64, 71, 72, 73, 78, 90, 93, 107, 111, 114, 119, 120, 122, 127, 132, 134, 135, 136, 138, 139, 143, 148, 157, 158, 159, 160, 177, 192, 205, 206, 207, 208, 209},                                // group26
}

func hasTeamSkill(trio [3]int) bool {
	for _, g := range skillGroups {
		if slices.Contains(g, trio[0]) && slices.Contains(g, trio[1]) && slices.Contains(g, trio[2]) {
			return true
		}
	}
	return false
}

// clauseCostOf is what the model overrates the bot's trio by, 0 while the clause is off.
func clauseCostOf(trio [3]int) (cost float64) {
	if ffcmatch.GetConfig().BattleBotClauseOff {
		return 0
	}
	skill := hasTeamSkill(trio)
	for _, r := range trio {
		cost += clauseCost[r]
		if skill {
			cost += clauseTeamCost[r]
		}
	}
	return cost
}

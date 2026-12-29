package relay

import (
	"math/rand"

	"wwfc/ffcmatch"
)

// Batch 189 (owner): the bot's vivosaurs carry names of characters from the game, drawn anew for every battle. Before, they were named
// after the tournament player whose team it was; the teams by tier have no player, and their names stayed empty.

// botNames are characters of Fossil Fighters: Champions, at most 16 characters each. battle_bot_nicknames replaces the list.
var botNames = []string{"Rupert", "Todd", "Pauleen", "Joe Wildwest", "Prof. Scatterly", "Zongazonga", "Don Boneyard", "Cole", "Lester", "Lola",
	"KL-33N", "Ty Tull, Jr.", "Rosie", "John Guano"}

// botNamesJP are for a Japanese console, which shows 8 characters. battle_bot_nicknames_jp replaces the list.
var botNamesJP = []string{"Rupert", "Todd", "Pauleen", "Cole", "Lester", "Lola", "KL-33N", "Rosie"}

// newNames draws a name for each of rows; none comes twice while there are enough.
func newNames(rows [5]int, jp bool, rng *rand.Rand) map[int]string {
	c := ffcmatch.GetConfig()
	names := botNames
	if len(c.BattleBotNicknames) > 0 {
		names = c.BattleBotNicknames
	}
	if jp {
		names = botNamesJP
		if len(c.BattleBotNicknamesJP) > 0 {
			names = c.BattleBotNicknamesJP
		}
	}
	order := rng.Perm(len(names))
	out := map[int]string{}
	for i, r := range rows {
		out[r] = names[order[i%len(order)]]
	}
	return out
}

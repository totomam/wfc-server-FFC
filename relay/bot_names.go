package relay

import (
	"encoding/binary"
	"math/rand"

	"wwfc/ffcmatch"
)

// Batch 189 (owner): the bot's vivosaurs carry names of characters from the game, drawn anew for every battle. Before, they were named
// after the tournament player whose team it was; the teams by tier have no player, and their names stayed empty.

// botNames are characters of Fossil Fighters: Champions as the game's own text spells them, at most 16 characters each: battle opponents,
// people who trade, and four from the story. battle_bot_nicknames replaces the list.
var botNames = []string{
	"Todd", "Rupert", "Devon Strait", "Jerry", "Rockin' Billy", "Di66-R", "BB Brigade Goon", "Nell", "Joanie", "Cole",
	"Lucinda", "Pat Bull", "Lester", "Princess Pooch", "Lola", "Lord Tonzilla", "Pauleen", "Don Boneyard", "FossilDig CEO",
	"Guardian", "Zongazonga", "Minister Pomposa", "Rosie", "Robinson", "Stella", "Terry", "Kent", "Joe Wildwest", "Petula",
	"Ned Tudor", "Jed Tudor", "Fred Tudor", "Ryne", "Duna", "Raptin", "Dynal", "Kevin", "Carey", "Beanie", "F1GHT3R", "Penny",
	"Rocco", "Raven", "Hal", "Big Hoss", "Cletus", "Tommy", "Zach", "Stumpy", "Dimsdale", "Parker", "Marty", "Slim", "Bozo",
	"Lenny", "JJ", "Rachel", "Danno", "Tippy", "Buzz", "Nat", "Niles", "Sara", "Burt", "Papa", "Vivian", "RJ-2", "Madeline",
	"Paul", "Rob", "Johnny", "Downie", "Reiko", "Tim", "Shino", "Cormac", "MacD", "Tak", "Samira", "Lebron", "Gordie", "Cyd",
	"Tabitha", "Ronald", "Hiro", "Doug", "Prof. Scatterly", "KL-33N", "Ty Tull, Jr.", "John Guano",
}

// botNamesJP are the Japanese game's names for them, those of at most 8 kana (the AI drops other signs). battle_bot_nicknames_jp replaces
// the list.
var botNamesJP = []string{
	"トッチ", "ラプター", "マッカーソン", "ダマシー", "ホラフキン", "ホネホネだん", "ネリン", "ジェイニー", "スカル", "ヒカル", "ブリード", "ボーン", "リブ", "ノドチー", "ポリュン",
	"ドクロン", "プレジデント", "ゾンガゾンガ", "ペルゼット", "ロビンソン", "ステラ", "テリー", "ケント", "ジョー", "アマエル", "ホセ", "エル", "リコ", "ライン", "デュナ", "ロキ",
	"ディノキング", "あんこ", "トンカツ", "イエヤス", "かかし", "ハル", "ケンター", "サコツ", "ザック", "スタンプ", "ほりすけ", "パーク", "ドラお", "タイキ", "ほねぞう", "ダイチ",
	"トリケン", "リュータ", "ディンク", "トントン", "おおゆき", "ナット", "ニラさん", "ソックス", "パパ", "はるぴ", "マドリン", "ハーシー", "ママ", "ミング", "ムズキ", "トリコ",
	"トリオ", "くりん", "コールド", "ほねほね", "リョウタ", "トンボ", "ロンロン", "ホリン",
}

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

// Random colours (owner). A vivosaur's record carries a recipe that both consoles recolour its model with: bits 0-4 the mix, 1 to 27, which
// says from which of the old red, green and blue each new one comes; then 9 bits each for red, green and blue in percent, 100 = as it was
// (decomp; the game's own colours and players' vivosaurs use it, 135 different ones in the recorded battles). It works on any species.
const (
	vivosaurLen    = 0x78 // a 0x100d1 body, US layout
	vivosaurRecipe = 0x10
	vivosaurMedal  = 0x6b // bits 4 to 6: which of its five medal pictures, 0 to 4. Pictures can't take free colours
	recipeMin      = 25   // the percentages the game's own colours use
	recipeMax      = 225
	recipeBright   = 80 // one of the three at least this, so that nothing is nearly black
	recipeTint     = 14 // the mix that takes all three from the old green: shades of one colour
)

// colour is how one vivosaur is painted.
type colour struct {
	recipe uint32
	medal  byte
}

// newColours draws a colour for each of rows: mostly any mix, which keeps several colours on a vivosaur, now and then shades of one.
func newColours(rows [5]int, rng *rand.Rand) map[int]colour {
	out := map[int]colour{}
	if ffcmatch.GetConfig().BattleBotPlainColours {
		return out
	}
	for _, r := range rows {
		mix := uint32(1 + rng.Intn(27))
		if rng.Intn(4) == 0 {
			mix = recipeTint
		}
		var p [3]uint32
		for i := range p {
			p[i] = uint32(recipeMin + rng.Intn(recipeMax-recipeMin+1))
		}
		if max(p[0], p[1], p[2]) < recipeBright {
			p[rng.Intn(3)] = uint32(recipeBright + rng.Intn(recipeMax-recipeBright+1))
		}
		out[r] = colour{mix | p[0]<<5 | p[1]<<14 | p[2]<<23, byte(rng.Intn(5))}
	}
	return out
}

// paint puts the colour into a vivosaur message; the lobby preview copies its record from there.
func (c colour) paint(b []byte) {
	if len(b) == vivosaurLen {
		binary.LittleEndian.PutUint32(b[vivosaurRecipe:], c.recipe)
		b[vivosaurMedal] = c.medal<<4 | b[vivosaurMedal]&0x8f // the top bit is something else
	}
}

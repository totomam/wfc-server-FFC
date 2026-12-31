package battlebot

import (
	"math/rand"
	"slices"
	"testing"

	"wwfc/ffcmatch"
)

// Batch 199: the seer plays the listed players only.
func TestSeerOnlyForListedHosts(t *testing.T) {
	const listed, other, bot = 1900000101, 1900000102, 999000001
	rng := rand.New(rand.NewSource(1))
	setConfig(t, ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}, BattleBotSeerHosts: []uint32{listed}, BattleBotName: "FFC Bot"})
	if !Seer(listed) || Seer(other) || Seer(0) {
		t.Fatal("wrong players")
	}
	if a, b := LevelFor(listed), LevelFor(other); a != "seer" || b != "hard" {
		t.Fatal("levels", a, b)
	}
	if a, b, c := SeatNameFor(listed, bot, false), SeatNameFor(other, bot, false), SeatNameFor(listed, bot, true); a != "Seer Bot" || b != "FFC Bot" || c != "Seer" {
		t.Fatal("names", a, b, c)
	}
	for _, anyone := range []bool{false, true} {
		for range 5 { // never rests, never another tier
			tm, extras, err := PickTeamFor(listed, rng, anyone)
			if err != nil || tm.ID != "seer" || tm.Lobby != [5]int{117, 142, 178, 114, 129} || extras != [2]Extra{{Row: 114, Kaseki: 904}, {Row: 129, Kaseki: 904}} {
				t.Fatal(tm, extras, err)
			}
			if TierOf(tm.Lobby[:]...) != "S+" {
				t.Fatal("tier")
			}
			if _, _, ok := SameTier(listed, [5]int{40, 42, 43, 185, 186}, tm, rng); ok {
				t.Fatal("another tier's team")
			}
			Fielded(listed, tm.Rows)
			if r := resting(listed); len(r) != 0 {
				t.Fatal("rests", r)
			}
		}
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotProfiles: []uint32{bot}})
	if Seer(listed) || LevelFor(listed) != "hard" {
		t.Fatal("on without the list")
	}
}

// battle_bot_level cannot turn it on for everybody.
func TestSeerIsNoGeneralLevel(t *testing.T) {
	setConfig(t, ffcmatch.Config{BattleBotLevel: SeerLevel})
	if Level() != DefaultLevel || LevelFor(5) != DefaultLevel {
		t.Fatal(Level())
	}
	a, _ := SeerTeam()
	a.Bench[0].Row = 1
	if b, _ := SeerTeam(); b.Bench[0].Row != 114 || !slices.Equal(b.Rows[:], []int{117, 142, 178}) {
		t.Fatal("shared")
	}
}

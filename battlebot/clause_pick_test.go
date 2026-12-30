package battlebot

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"wwfc/ffcmatch"
)

// The bot's teams of 2026-12-30: Stupendemys with its team skill costs most; nothing is taken off without a blocked move, or with the clause off.
func TestClauseCost(t *testing.T) {
	old := ffcmatch.GetConfig()
	defer ffcmatch.SetConfigForTest(old)
	ffcmatch.SetConfigForTest(ffcmatch.Config{})
	for _, c := range []struct {
		trio [3]int
		want float64
	}{
		{[3]int{82, 134, 107}, clauseCost[134] + clauseTeamCost[134]},
		{[3]int{159, 53, 69}, 0},
	} {
		if got := costOf(c.trio, nil); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%v costs %v, want %v", c.trio, got, c.want)
		}
	}
	if got := costOf([3]int{159, 53, 69}, []int{53}); got != avoidCost {
		t.Errorf("avoided species: %v", got)
	}
	if got := costOf([3]int{82, 134, 107}, []int{134}); got != max(avoidCost, clauseCost[134]+clauseTeamCost[134]) {
		t.Errorf("avoided species with a blocked move: %v", got)
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotClauseOff: true})
	if got := costOf([3]int{82, 134, 107}, nil); got != 0 {
		t.Errorf("clause off: %v", got)
	}
}

// FFC_CLAUSE_CASES: a JSON list of [[a, b, c], cost] from the script that measured them.
func TestClauseCostCases(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("FFC_CLAUSE_CASES"))
	if err != nil {
		t.Skip("FFC_CLAUSE_CASES is not set")
	}
	var cases [][2]json.RawMessage
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{})
	for _, c := range cases {
		var trio [3]int
		var want float64
		if json.Unmarshal(c[0], &trio) != nil || json.Unmarshal(c[1], &want) != nil {
			t.Fatal("unreadable case")
		}
		if got := costOf(trio, nil); math.Abs(got-want) > 1e-6 {
			t.Fatalf("%v costs %v, want %v", trio, got, want)
		}
	}
	t.Log(len(cases), "cases")
}

// plainModel: the test is about the model's own numbers, without clauseCostOf.
func plainModel(t *testing.T) {
	old := ffcmatch.GetConfig()
	c := old
	c.BattleBotClauseOff = true
	ffcmatch.SetConfigForTest(c)
	t.Cleanup(func() { ffcmatch.SetConfigForTest(old) })
}

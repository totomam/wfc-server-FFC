package battlebot

import (
	"encoding/json"
	"math/rand"
	"os"
	"strings"
	"testing"

	"wwfc/ffcmatch"
)

// Batch 208: the team file's "ladder_ai" says how the AI plays at each level in a tier.
func TestPolicy(t *testing.T) {
	tierSetup(t)
	c := ffcmatch.GetConfig()
	data, err := os.ReadFile(c.BattleBotTierTeams)
	if err != nil {
		t.Fatal(err)
	}
	if got := Policy("l5", 2, 6, 10); got != "" {
		t.Error("a file without steps:", got)
	}
	var lists map[string]any
	if err := json.Unmarshal(data, &lists); err != nil {
		t.Fatal(err)
	}
	steps := func(p string) []string {
		out := make([]string, LadderLevels)
		for i := range out {
			out[i] = p
		}
		return out
	}
	b := steps("rom~greedy2~300")
	b[0], b[19] = "rom", "search10_mt50000"
	lists["ladder_ai"] = map[string][]string{"B": b, "C": b[:19], "A": steps("greedy2~search10~5; x"), "S+": steps(strings.Repeat("a", 96))}
	if data, err = json.Marshal(lists); err != nil {
		t.Fatal(err)
	}
	c.BattleBotTierTeams += "2"
	if err := os.WriteFile(c.BattleBotTierTeams, data, 0o644); err != nil {
		t.Fatal(err)
	}
	ffcmatch.SetConfigForTest(c)
	for _, x := range []struct {
		level string
		rows  []int
		want  string
	}{{"l1", []int{2, 6, 10}, "rom"}, {"l5", []int{2, 6, 10}, "rom~greedy2~300"}, {"l20", []int{2, 6, 10}, "search10_mt50000"}, {"hard", []int{2, 6, 10}, ""},
		{SeerLevel, []int{2, 6, 10}, ""}, {"l21", []int{2, 6, 10}, ""}, {"l5", []int{9, 12, 15}, ""}, {"l5", []int{1, 2, 6}, ""}, {"l5", []int{23, 93}, ""},
		{"l5", []int{40, 42}, ""}, {"l5", nil, ""}} {
		if got := Policy(x.level, x.rows...); got != x.want {
			t.Errorf("%s %v: %q, want %q", x.level, x.rows, got, x.want)
		}
	}
	c.BattleBotTierTeams = ""
	ffcmatch.SetConfigForTest(c)
	if got := Policy("l5", 2, 6, 10); got != "" {
		t.Error("switched off:", got)
	}
}

// Batch 208: the seer brings the team of the player's tier that does best against the five shown, in the friend battle's way or against the
// first three alone.
func TestSeerTeamFor(t *testing.T) {
	tierSetup(t)
	c := ffcmatch.GetConfig()
	c.BattleBotSeerHosts = []uint32{7}
	if v := os.Getenv("FFC_BOT_TEST_MODEL"); v != "" {
		c.BattleBotCounterPick = v
	}
	ffcmatch.SetConfigForTest(c)
	m, err := LoadTrioModel(c.BattleBotCounterPickPath())
	if err != nil {
		if _, _, _, ok := SeerTeamFor([5]int{2, 6, 10, 33, 9}, seerTeam, false); ok {
			t.Error("a team without a model")
		}
		t.Skip("no model in this test setup")
	}
	five := [5]int{45, 2, 49, 9, 12}
	for _, anyone := range []bool{false, true} {
		got, extras, note, ok := SeerTeamFor(five, seerTeam, anyone)
		if !ok || TierOf(got.Lobby[:]...) != "B" || got.Lobby[3] != extras[0].Row || got.Lobby[4] != extras[1].Row {
			t.Fatalf("anyone %v: %+v %v %q", anyone, got, ok, note)
		}
		if _, _, _, again := SeerTeamFor(five, got, anyone); again {
			t.Error("the team that is ready was brought again")
		}
		if !anyone {
			continue
		}
		best := func(t Team) (p float64) {
			for _, a := range trios(fiveOf(t)) {
				p = max(p, m.Predict(a, [3]int(five[:3])))
			}
			return p
		}
		for _, o := range teamsOfTier("B") {
			if best(o) > best(got)+1e-9 {
				t.Errorf("%s does better than %s", o.ID, got.ID)
			}
		}
		if f, _, _, ok := Front(7, got, extras, five, rand.New(rand.NewSource(1))); !ok || m.Predict(f.Rows, [3]int(five[:3])) < best(got)-1e-9 {
			t.Errorf("front: %v, %v", ok, f.Rows)
		}
	}
	if _, _, _, ok := SeerTeamFor([5]int{40, 42, 43, 0, 0}, seerTeam, false); ok {
		t.Error("a tier without teams") // F is not in the test's file
	}
	if _, _, _, ok := SeerTeamFor([5]int{}, seerTeam, false); ok {
		t.Error("nothing readable")
	}
	if _, _, _, ok := SeerTeamFor([5]int{2, 6, 45, 0, 0}, seerTeam, false); !ok {
		t.Error("a player with three")
	}
}

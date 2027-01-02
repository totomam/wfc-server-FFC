package battlebot

import (
	"encoding/json"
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

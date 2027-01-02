package relay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// Batch 208: the AI is asked with the level's own way to play in the team's tier, and with the level alone where there is none.
func TestChoosePolicy(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	p := filepath.Join(t.TempDir(), "tiers.json")
	if err := os.WriteFile(p, []byte(`{"ladder_ai":{"B":["rom"`+strings.Repeat(`,"rom~greedy2~300"`, 19)+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotTierTeams: p})
	for _, x := range []struct {
		level string
		row   int
		want  any
	}{{"l7", 2, "rom~greedy2~300"}, {"hard", 2, nil}, {"l7", 9, nil}} {
		sim := &recordingSim{}
		d := &aiDriver{level: x.level, team: battlebot.Team{Rows: [3]int{x.row, 40, 42}}, extras: [2]battlebot.Extra{{Row: 43}, {Row: 41}}, timeout: time.Second, sim: sim}
		_ = d.do(aiOp{kind: aiChoose}) // the recording sim answers nothing; the first question is what counts
		if len(sim.reqs) == 0 || sim.reqs[0]["level"] != x.level || sim.reqs[0]["policy"] != x.want {
			t.Errorf("%+v: %v", x, sim.reqs)
		}
	}
}

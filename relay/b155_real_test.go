package relay

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// TestB155PairsRealAI plays the same made-up battles (pool teams, hard on both sides) with and without the batch 155 rules.
// FFC_BOT_TEST_PAIRS = how many pairs, FFC_BOT_TEST_FIRST = the first seed. Slow; skipped without the first.
func TestB155PairsRealAI(t *testing.T) {
	pairs, _ := strconv.Atoi(os.Getenv("FFC_BOT_TEST_PAIRS"))
	first, _ := strconv.Atoi(os.Getenv("FFC_BOT_TEST_FIRST"))
	sim, pack := os.Getenv("FFC_BOT_TEST_SIM"), os.Getenv("FFC_BOT_TEST_PACK")
	if pairs == 0 || sim == "" {
		t.Skip("FFC_BOT_TEST_PAIRS not set")
	}
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	conf := ffcmatch.Config{BattleBot: true, BattleBotSim: sim, BattleBotPack: pack}
	ffcmatch.SetConfigForTest(conf)
	teams, err := battlebot.Pool()
	if err != nil {
		t.Fatal(err)
	}
	// FFC_BOT_TEST_ROWS = the bot's team has at least one of these species (those with status moves).
	var rows []int
	if err := json.Unmarshal([]byte("["+os.Getenv("FFC_BOT_TEST_ROWS")+"]"), &rows); err != nil {
		t.Fatal(err)
	}
	var mine []battlebot.Team
	for _, tm := range teams {
		if len(rows) == 0 || slices.ContainsFunc(tm.Rows[:], func(r int) bool { return slices.Contains(rows, r) }) {
			mine = append(mine, tm)
		}
	}
	t.Logf("%d teams, %d for the bot", len(teams), len(mine))
	run := func(passive bool, seed int) (win bool, replaced int, ok bool) {
		rng := rand.New(rand.NewSource(int64(seed)))
		s, err := battlebot.StartSim()
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		do := func(r map[string]any) []Line {
			ls, err := s.Do(r, 30*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			return ls
		}
		for side := 0; side < 2; side++ {
			tm := teams[rng.Intn(len(teams))]
			if side == botSide {
				tm = mine[rng.Intn(len(mine))]
			}
			for _, l := range do(map[string]any{"op": "team", "side": side, "rows": tm.Rows[:], "kaseki": tm.Kaseki[:], "rank": 20, "formation": 0, "name": "T", "seed": seed}) {
				if l.Type() != "team" {
					continue
				}
				for _, m := range l["messages"].([]any) {
					if b, _ := hex.DecodeString(m.(map[string]any)["hex"].(string)); len(b) < 400 {
						do(map[string]any{"op": "msg", "from": side, "hex": hex.EncodeToString(b)})
					}
				}
			}
		}
		d := &aiDriver{sim: s, level: "hard", timeout: 30 * time.Second}
		d.attackRules.Store(!passive)
		turn := 0
		for step := 0; step < 400; step++ {
			ls := do(map[string]any{"op": "choose", "side": turn, "level": "hard"})
			a, err := parseChoose(ls, turn)
			if err != nil {
				t.Logf("seed %d: %v", seed, err)
				return false, replaced, false
			}
			if a.end == "turn" {
				turn = a.waiting
				continue
			}
			if a.end != "" {
				return a.winner == botSide, replaced, a.end == "ko"
			}
			if turn == botSide {
				b, err := d.keepClause(a, ls)
				if err != nil {
					t.Fatal(err)
				}
				if b != a {
					replaced++
				}
				a = b
			}
			for _, w := range a.wires {
				do(map[string]any{"op": "msg", "from": turn, "hex": hex.EncodeToString(w)})
				if binary.LittleEndian.Uint32(w) == idEndTurn {
					turn = 1 - turn
				}
			}
		}
		return false, replaced, false
	}
	var n, before, after, changed int
	for seed := first; seed < first+pairs; seed++ {
		w1, r1, ok1 := run(false, seed)
		if r1 == 0 { // the rules changed nothing: the same battle
			t.Logf("seed %d: nothing replaced, win %v", seed, w1)
			continue
		}
		w0, r0, ok0 := run(true, seed)
		t.Logf("seed %d: before win %v (%d replaced), after win %v (%d replaced), usable %v", seed, w0, r0, w1, r1, ok0 && ok1)
		if ok0 && ok1 {
			n++
			if w0 {
				before++
			}
			if w1 {
				after++
			}
			if w0 != w1 {
				changed++
			}
		}
	}
	t.Logf("%d pairs: won %d before, %d after, %d differ", n, before, after, changed)
}

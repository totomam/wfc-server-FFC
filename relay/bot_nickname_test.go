package relay

import (
	"encoding/binary"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// recordingSim records each request and answers nothing useful (the test looks only at what is asked).
type recordingSim struct{ reqs []map[string]any }

func (s *recordingSim) Do(req map[string]any, _ time.Duration) ([]battlebot.Line, error) {
	s.reqs = append(s.reqs, req)
	return []battlebot.Line{{"type": "done"}}, nil
}
func (s *recordingSim) Close() {}

// Batch 189 (owner): the AI's team request names each vivosaur after a character of the game, whatever team it is, and has the JP
// region for a JP host; a person's vivosaurs get none.
func TestTeamRequestNickname(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	for name, tc := range map[string]struct {
		jp, person bool
		own        []string
		from       []string
	}{"US": {false, false, nil, botNames}, "JP": {true, false, nil, botNamesJP}, "own list": {false, false, []string{"A", "B", "C", "D", "E"}, []string{"A", "B", "C", "D", "E"}},
		"short list": {false, false, []string{"A"}, []string{"A"}}, "a person": {false, true, nil, nil}} {
		ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotNicknames: tc.own})
		sim := &recordingSim{}
		d := &aiDriver{team: battlebot.Team{Rows: [3]int{2, 138, 159}, Credit: "Somebody"}, extras: [2]battlebot.Extra{{Row: 53}, {Row: 61}}, jp: tc.jp,
			person: tc.person, name: "FFC Bot", timeout: time.Second, sim: sim}
		_ = d.buildTeam() // the recording sim makes no team; the request is what counts
		if len(sim.reqs) != 1 {
			t.Fatalf("%s: %d requests", name, len(sim.reqs))
		}
		nicks, has := sim.reqs[0]["nicknames"].([]string)
		if _, old := sim.reqs[0]["nickname"]; old || has == tc.person {
			t.Fatalf("%s: %v", name, sim.reqs[0])
		}
		for i, n := range nicks {
			if !slices.Contains(tc.from, n) || len(tc.from) > 2 && slices.Contains(nicks[:i], n) {
				t.Errorf("%s: names %v", name, nicks)
			}
		}
		if reg, has := sim.reqs[0]["region"]; tc.jp != (has && reg == "JP") {
			t.Errorf("%s: region %v", name, reg)
		}
	}
}

// The names fit the console, and change from battle to battle but not between the preview and the battle.
func TestBotNames(t *testing.T) {
	for limit, list := range map[int][]string{16: botNames, 8: botNamesJP} {
		for _, n := range list {
			if n == "" || len([]rune(n)) > limit || strings.ContainsAny(n, "$@\\") {
				t.Errorf("%q", n)
			}
		}
	}
	rows, seen := [5]int{2, 138, 159, 53, 61}, map[string]bool{}
	for seed := int64(0); seed < 1500; seed++ {
		got := newNames(rows, false, rand.New(rand.NewSource(seed)))
		if len(got) != 5 {
			t.Fatal(got)
		}
		seen[got[2]] = true
	}
	if len(seen) != len(botNames) {
		t.Errorf("only %d of %d names used", len(seen), len(botNames))
	}
}

// With the real AI (skipped elsewhere): every vivosaur of the setup and of the preview has one of the names, the same in both, and
// another battle has others.
func TestBotNamesRealAI(t *testing.T) {
	for _, f := range []string{ffcmatch.DefaultBattleBotSim, ffcmatch.DefaultBattleBotPack} {
		if _, err := os.Stat(f); err != nil {
			t.Skipf("%s not on this host", f)
		}
	}
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotSim: ffcmatch.DefaultBattleBotSim, BattleBotPack: ffcmatch.DefaultBattleBotPack})
	nameAt := func(b []byte) string {
		var u []uint16
		for i := 0; i < 17; i++ {
			c := binary.LittleEndian.Uint16(b[2*i:])
			if c == 0 {
				break
			}
			u = append(u, c)
		}
		return string(utf16.Decode(u))
	}
	for _, jp := range []bool{false, true} {
		sim, err := battlebot.StartSim()
		if err != nil {
			t.Fatal(err)
		}
		list, all := botNames, map[string]bool{}
		if jp {
			list = botNamesJP
		}
		for battle := 0; battle < 3; battle++ {
			d := &aiDriver{team: battlebot.Team{Rows: [3]int{53, 69, 138}, Kaseki: [3]int{904, 904, 904}}, extras: [2]battlebot.Extra{{Row: 140, Kaseki: 904}, {Row: 159, Kaseki: 904}},
				jp: jp, name: "FFC Bot", timeout: 8 * time.Second, sim: sim}
			if err := d.buildTeam(); err != nil {
				t.Fatal(err)
			}
			set := ""
			for i := 0; i < 5; i++ {
				n := nameAt(d.lobby[4+0xf8+0x60*i+0x30:])
				if !slices.Contains(list, n) {
					t.Errorf("jp %v: preview name %q", jp, n)
				}
				if i < 3 && nameAt(d.setup[i+1][0x40:]) != n {
					t.Errorf("jp %v: %q in the preview, %q in the battle", jp, n, nameAt(d.setup[i+1][0x40:]))
				}
				rec, row := d.lobby[4+0xf8+0x60*i:][:0x60], d.five()[i]
				if w := binary.LittleEndian.Uint32(rec); w != d.colours[row].recipe || w == 0 || rec[0x5b]>>4 != d.colours[row].medal {
					t.Errorf("jp %v: preview colour %#x, want %+v", jp, w, d.colours[row])
				}
				if i < 3 && string(d.setup[i+1][0x10:0x70]) != string(rec) {
					t.Errorf("jp %v: vivosaur %d differs between the preview and the battle", jp, i)
				}
				set += n + "|"
			}
			all[set] = true
			t.Log(jp, set)
		}
		if len(all) < 2 {
			t.Error("the same names every time")
		}
		sim.Close()
	}
}

// Every recipe is one the game knows how to use, none is nearly black, and they differ.
func TestBotColours(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	ffcmatch.SetConfigForTest(ffcmatch.Config{})
	rows, seen, tint := [5]int{2, 138, 159, 53, 61}, map[uint32]bool{}, 0
	for seed := int64(0); seed < 2000; seed++ {
		got := newColours(rows, rand.New(rand.NewSource(seed)))
		if len(got) != 5 {
			t.Fatal(got)
		}
		for _, c := range got {
			seen[c.recipe] = true
			mix, r, g, b := c.recipe&31, c.recipe>>5&511, c.recipe>>14&511, c.recipe>>23
			if mix < 1 || mix > 27 || min(r, g, b) < 25 || max(r, g, b) > 225 || max(r, g, b) < 80 || c.medal > 4 {
				t.Fatalf("%#x: mix %d, %d %d %d, medal %d", c.recipe, mix, r, g, b, c.medal)
			}
			if mix == recipeTint {
				tint++
			}
		}
	}
	if len(seen) < 9900 || tint < 2000 || tint > 3500 {
		t.Errorf("%d different of 10000, %d in shades of one colour", len(seen), tint)
	}
	b := make([]byte, vivosaurLen)
	b[vivosaurMedal] = 0x97
	colour{0x32190c86, 4}.paint(b)
	if binary.LittleEndian.Uint32(b[0x10:]) != 0x32190c86 || b[vivosaurMedal] != 0xc7 {
		t.Errorf("%x", b)
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotPlainColours: true})
	if got := newColours(rows, rand.New(rand.NewSource(1))); len(got) != 0 {
		t.Error("colours although switched off")
	}
}

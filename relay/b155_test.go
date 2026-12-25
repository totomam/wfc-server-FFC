package relay

import (
	"fmt"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// levelAnswers is an AI that answers by level.
type levelAnswers map[string][]Line

func (l levelAnswers) Do(req map[string]any, _ time.Duration) ([]Line, error) {
	level, _ := req["level"].(string)
	return l[level], nil
}
func (l levelAnswers) Close() {}

// stateLines are the state and the legal attacks of a made-up position with foes opponents.
func stateLines(foes int, legal ...int) []string {
	opp := ""
	for i := 1; i <= foes; i++ {
		opp += fmt.Sprintf(`{"slot":%d,"row":%d,"lp":400,"max_lp":500,"zone":%d,"status":0},`, i, i+1, i-1)
	}
	cs := ""
	for _, id := range legal {
		if id == 10 || id == 687 {
			continue
		}
		cs += fmt.Sprintf(`{"actor":[1,1],"target":[0,1],"skill_slot":1,"attack_id":%d,"shift":0,"fp_left":100},`, id)
	}
	cut := func(s string) string {
		if s == "" {
			return s
		}
		return s[:len(s)-1]
	}
	return []string{`{"type":"state","deciding_side":1,"state":{"fp":[45,500],"vivosaurs":[[` + cut(opp) + `],[{"slot":1,"row":134,"lp":300,"max_lp":400,"zone":0,"status":0}]]}}`,
		`{"type":"legal","side":1,"pass":true,"commands":[` + cut(cs) + `]}`}
}

func attackLines(id int) []string {
	side := 0
	if id == 10 || id == 687 { // boosts, on the own team
		side = 1
	}
	return []string{fmt.Sprintf(`{"type":"choice","side":1,"kind":"attack","actor":[1,1],"target":[%d,1],"skill_slot":1,"attack_id":%d,"shift":0}`, side, id),
		fmt.Sprintf(`{"type":"wire","side":1,"id":"0x100d7","hex":"d7000100000000000100000001000100010000000100%04x"}`, id&0xff),
		`{"type":"bot_done","how":"attack"}`, `{"type":"done"}`}
}

var endLines = []string{`{"type":"choice","side":1,"kind":"end_turn"}`, `{"type":"wire","side":1,"id":"0x100e4","hex":"e4000100"}`,
	`{"type":"bot_done","how":"end_turn"}`, `{"type":"done"}`}

func TestB155AttackInsteadOfStatusOrEmptyTurn(t *testing.T) {
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	const hit, status, poison, harden, charge = 510, 238, 278, 10, 687
	end := -1
	answer := func(foes, id int, legal ...int) []Line {
		s := stateLines(foes, legal...)
		if id == end {
			return parseLines(t, append(s, endLines...)...)
		}
		return parseLines(t, append(s, attackLines(id)...)...)
	}
	for _, c := range []struct {
		name            string
		foes            int
		hard, normal    int
		legal           []int
		attacked, passv bool   // passv = a battle without the rules
		want            string // hard, normal, list, end
		after           bool   // attacked afterwards
	}{
		{"status against three", 3, status, hit, []int{status, hit}, false, false, "normal", true},
		{"the normal level wants a status too", 3, status, status, []int{status, hit}, false, false, "list", true},
		{"status against the last opponent", 1, status, hit, []int{status, hit}, false, false, "hard", false},
		{"poison stays", 3, poison, hit, []int{poison, hit}, false, false, "hard", false},
		{"no damaging attack to use", 3, status, hit, []int{status}, false, false, "hard", false},
		{"switched off", 3, status, hit, []int{status, hit}, false, true, "hard", false},
		{"a boost is fine, the turn goes on", 3, harden, hit, []int{harden, hit}, false, false, "hard", false},
		{"end of a turn without an attack", 2, end, hit, []int{hit}, false, false, "normal", true},
		{"end after an attack", 2, end, hit, []int{hit}, true, false, "hard", false},
		{"end, and no attack is possible", 2, end, hit, []int{status}, false, false, "hard", false},
		{"end, and the normal level ends too", 2, end, end, []int{hit}, false, false, "hard", false},
		{"end, and the normal level only boosts", 2, end, harden, []int{hit, harden}, false, false, "hard", false},
		{"end, switched off", 2, end, hit, []int{hit}, false, true, "hard", false},
		{"charge counts as an attack", 3, charge, hit, []int{charge, hit}, false, false, "hard", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true})
			hl, nl := answer(c.foes, c.hard, c.legal...), answer(c.foes, c.normal, c.legal...)
			d := &aiDriver{sim: levelAnswers{"normal": nl, "easy": nl}, level: "hard", timeout: time.Second, attacked: c.attacked}
			d.attackRules.Store(!c.passv)
			a, err := parseChoose(hl, botSide)
			if err != nil {
				t.Fatal(err)
			}
			n, err := parseChoose(nl, botSide)
			if err != nil {
				t.Fatal(err)
			}
			b, err := d.keepClause(a, hl)
			if err != nil {
				t.Fatal(err)
			}
			got := fmt.Sprintf("%x", b.wires[0])
			want := ""
			switch c.want {
			case "hard":
				want = fmt.Sprintf("%x", a.wires[0])
			case "normal":
				want = fmt.Sprintf("%x", n.wires[0])
			case "list":
				want = fmt.Sprintf("%x", battlebot.AttackMessage(battlebot.Move{Actor: [2]int{1, 1}, Target: [2]int{0, 1}, Slot: 1}))
			}
			if got != want {
				t.Errorf("sent %s, want %s (%s)", got, want, c.want)
			}
			if d.attacked != c.after {
				t.Errorf("attacked %v, want %v", d.attacked, c.after)
			}
		})
	}
}

// The attack from the list has damage, whatever costs most FP.
func TestB155OtherMoveHasDamage(t *testing.T) {
	legal := []battlebot.Move{{Actor: [2]int{1, 1}, Target: [2]int{0, 1}, Attack: 238, FPLeft: 0}, {Actor: [2]int{1, 1}, Target: [2]int{0, 1}, Attack: 510, FPLeft: 200}}
	if m, ok := battlebot.OtherMove(legal, map[int]bool{1: false, 2: false}); !ok || m.Attack != 510 {
		t.Fatalf("%+v %v", m, ok)
	}
}

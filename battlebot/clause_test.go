package battlebot

import (
	"encoding/hex"
	"encoding/json"
	"testing"
)

func jsonLine(t *testing.T, s string) Line {
	t.Helper()
	l := Line{}
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestClauseBreach(t *testing.T) {
	at := func(attack, slot int) Move { return Move{Actor: [2]int{1, 1}, Target: [2]int{0, slot}, Attack: attack} }
	none, first := map[int]bool{1: false, 2: false, 3: false}, map[int]bool{1: true, 2: false, 3: false}
	for _, c := range []struct {
		name string
		m    Move
		opp  map[int]bool
		ok   bool
	}{
		{"one target, nobody confused", at(204, 2), none, true},
		{"the confused one again", at(204, 1), first, true},
		{"a second one", at(204, 2), first, false},
		{"a second one with a side effect", at(159, 3), first, false},
		{"a second one with a random ailment", at(528, 2), first, false},
		{"random ailment, nobody confused", at(528, 2), none, true},
		{"whole team, three left", at(774, 1), none, false},
		{"whole team, two left", at(774, 1), map[int]bool{1: false, 3: false}, false},
		{"whole team, the last one", at(774, 3), map[int]bool{3: false}, true},
		{"an ordinary attack", at(184, 2), first, true},
		{"infection", at(423, 1), map[int]bool{1: false}, false},
		{"own team", Move{Actor: [2]int{1, 1}, Target: [2]int{1, 2}, Attack: 30}, first, true},
	} {
		if why := ClauseBreach(c.m, c.opp); (why == "") != c.ok {
			t.Errorf("%s: %q", c.name, why)
		}
	}
	if len(confuseOne) != 33 || len(confuseAll) != 15 {
		t.Errorf("%d and %d confusing attacks", len(confuseOne), len(confuseAll))
	}
}

func TestClauseReading(t *testing.T) {
	lines := []Line{
		jsonLine(t, `{"type":"state","deciding_side":1,"state":{"fp":[0,230],"vivosaurs":[[{"slot":1,"lp":0,"status":64},{"slot":2,"lp":40,"status":68},{"slot":3,"lp":9,"status":2048}],[{"slot":1,"lp":5,"status":64}]]}}`),
		jsonLine(t, `{"type":"legal","side":1,"commands":[
{"actor":[1,1],"attack_id":204,"fp_left":10,"shift":0,"skill_slot":2,"target":[0,3]},
{"actor":[1,1],"attack_id":184,"fp_left":60,"shift":-1,"skill_slot":0,"target":[0,3]},
{"actor":[1,1],"attack_id":184,"fp_left":70,"shift":0,"skill_slot":0,"target":[0,3]},
{"actor":[1,1],"attack_id":163,"fp_left":50,"shift":0,"skill_slot":1,"target":[0,2]},
{"actor":[1,1],"attack_id":30,"fp_left":0,"shift":0,"skill_slot":3,"target":[1,1]}]}`),
		jsonLine(t, `{"type":"choice","kind":"attack","actor":[1,1],"attack_id":204,"shift":0,"skill_slot":2,"target":[0,3]}`),
	}
	opp, ok := Opponents(lines, 1)
	if !ok || len(opp) != 2 || !opp[2] || opp[3] {
		t.Fatalf("opponents %v %v", opp, ok)
	}
	m, ok := ChosenMove(lines)
	if !ok || m.Attack != 204 || m.Target != [2]int{0, 3} || ClauseBreach(m, opp) == "" {
		t.Fatalf("%+v %v", m, ok)
	}
	// Not the banned one, not the one at the own team, not the one that rotates: the dearest of the rest.
	o, ok := OtherMove(LegalMoves(lines, 1), opp)
	if !ok || o.Attack != 163 {
		t.Fatalf("%+v %v", o, ok)
	}
	if _, ok := OtherMove(LegalMoves(lines, 1)[:1], opp); ok {
		t.Fatal("the banned move is no replacement")
	}
	if _, ok := Opponents(lines[1:], 1); ok {
		t.Fatal("no state line")
	}
	// Two messages the AI built (ffc_replay 1.13).
	for _, c := range []struct {
		m    Move
		want string
	}{
		{Move{Actor: [2]int{1, 3}, Target: [2]int{0, 1}, Slot: 2}, "d70001000000000001000000030001000100000002000000"},
		{Move{Actor: [2]int{0, 3}, Target: [2]int{1, 3}, Slot: 0}, "d70001000000000000000000030000000300010000000000"},
	} {
		if got := hex.EncodeToString(AttackMessage(c.m)); got != c.want {
			t.Errorf("%+v: %s, want %s", c.m, got, c.want)
		}
	}
}

func TestWastedBoost(t *testing.T) {
	lines := []Line{jsonLine(t, `{"type":"state","state":{"vivosaurs":[[{"slot":1,"lp":100,"max_lp":400,"status":4}],[
{"slot":1,"lp":522,"max_lp":660,"status":36},{"slot":2,"lp":76,"max_lp":420,"status":4},{"slot":3,"lp":35,"max_lp":360,"status":1024},{"slot":4,"lp":50,"max_lp":400,"status":128},{"slot":5,"lp":0,"max_lp":400,"status":4}]]}}`)}
	own := OwnTeam(lines, 1)
	if len(own) != 4 || own[2] != (Fighter{76, 420, 4}) {
		t.Fatalf("%+v", own)
	}
	at := func(attack, side, slot int) Move {
		return Move{Actor: [2]int{1, 1}, Target: [2]int{side, slot}, Attack: attack}
	}
	for _, c := range []struct {
		name string
		m    Move
		ok   bool
	}{
		{"Harden for the dying Pteranodon (recorded battle)", at(10, 1, 2), false},
		{"Harden for a poisoned one with plenty of LP", at(10, 1, 1), true},
		{"Harden for a weak one without poison", at(10, 1, 3), true},
		{"Harden for a weak excited one", at(10, 1, 4), true},
		{"Unearthly Armor for the dying one", at(354, 1, 2), false},
		{"Frozen Armor for the dying one", at(408, 1, 2), false},
		{"Frenzied Mockery for the dying one", at(353, 1, 2), false},
		{"Neutralize for the dying one", at(697, 1, 2), true},
		{"Healing Song for the dying one", at(395, 1, 2), true},
		{"an attack", at(184, 0, 1), true},
	} {
		if why := WastedBoost(c.m, own); (why == "") != c.ok {
			t.Errorf("%s: %q", c.name, why)
		}
	}
	if WastedBoost(at(10, 1, 2), nil) != "" {
		t.Error("no state: the move stays")
	}
}

func TestWastedCure(t *testing.T) {
	own := map[int]Fighter{1: {500, 500, 0}, 2: {300, 400, 4}, 3: {200, 400, 1024}, 5: {100, 400, 1024 | 64}}
	at := func(attack, side, slot int) Move {
		return Move{Actor: [2]int{1, 1}, Target: [2]int{side, slot}, Attack: attack}
	}
	for _, c := range []struct {
		name string
		m    Move
		ok   bool
	}{
		{"Rallying Cry on itself without any effect (recorded battle)", at(697, 1, 1), false},
		{"Mother's Care for one without any effect", at(464, 1, 1), false},
		{"Rallying Cry for a poisoned one", at(697, 1, 2), true},
		{"Rallying Cry for a hardened one: it keeps that", at(697, 1, 3), false},
		{"Rallying Cry for a confused and hardened one", at(697, 1, 5), true},
		{"a cure for the whole team, one is poisoned", at(199, 1, 1), true},
		{"a cure that heals too", at(691, 1, 1), true},
		{"Rallying Cry for one the state doesn't have", at(697, 1, 4), true},
		{"Harden for one without any effect", at(10, 1, 1), true},
		{"an attack", at(184, 0, 1), true},
	} {
		if why := WastedCure(c.m, own); (why == "") != c.ok {
			t.Errorf("%s: %q", c.name, why)
		}
	}
	if WastedCure(at(697, 1, 1), nil) != "" || WastedCure(at(394, 1, 1), nil) != "" {
		t.Error("no state: the move stays")
	}
	if healthy := (map[int]Fighter{1: {500, 500, 0}, 3: {200, 400, 0x1f00}}); WastedCure(at(394, 1, 1), healthy) == "" {
		t.Error("a cure for a whole team with only helpful effects")
	}
}

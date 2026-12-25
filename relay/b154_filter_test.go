package relay

import (
	"encoding/json"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// oneAnswer is an AI that gives the same answer to every question.
type oneAnswer struct{ lines []Line }

func (o *oneAnswer) Do(map[string]any, time.Duration) ([]Line, error) { return o.lines, nil }
func (o *oneAnswer) Close()                                           {}

func parseLines(t *testing.T, s ...string) (out []Line) {
	t.Helper()
	for _, x := range s {
		var l Line
		if err := json.Unmarshal([]byte(x), &l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

// The hard AI wants an attack the confusion clause does not allow, and the "normal" level says "end turn": the bot uses another allowed
// attack it has the FP for (made-up lines).
func TestB154AllowedAttackBeforeEndTurn(t *testing.T) {
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true})
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	hard := parseLines(t,
		`{"type":"state","deciding_side":1,"state":{"fp":[45,900],"vivosaurs":[[{"slot":1,"row":2,"lp":645,"max_lp":800,"zone":0,"status":0},{"slot":2,"row":3,"lp":235,"max_lp":520,"zone":1,"status":32},{"slot":3,"row":4,"lp":249,"max_lp":520,"zone":2,"status":32}],[{"slot":1,"row":134,"lp":172,"max_lp":400,"zone":4,"status":0}]]}}`,
		`{"type":"legal","side":1,"pass":true,"commands":[{"actor":[1,1],"target":[0,2],"skill_slot":2,"attack_id":510,"shift":0,"fp_left":700},{"actor":[1,1],"target":[0,1],"skill_slot":4,"attack_id":735,"shift":0,"fp_left":500}]}`,
		`{"type":"choice","side":1,"kind":"attack","actor":[1,1],"target":[0,1],"skill_slot":4,"attack_id":735,"shift":0}`,
		`{"type":"wire","side":1,"id":"0x100d7","hex":"d70001000000000001000000010001000100000004000000"}`,
		`{"type":"bot_done","how":"attack","stalled":false}`, `{"type":"done"}`)
	normal := parseLines(t, `{"type":"choice","side":1,"kind":"end_turn"}`, `{"type":"wire","side":1,"id":"0x100e4","hex":"e4000100"}`,
		`{"type":"bot_done","how":"end_turn"}`, `{"type":"done"}`)
	d := &aiDriver{sim: &oneAnswer{normal}, level: "hard", timeout: time.Second}
	a, err := parseChoose(hard, botSide)
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.keepClause(a, hard)
	if err != nil {
		t.Fatal(err)
	}
	opp, _ := battlebot.Opponents(hard, botSide)
	other, found := battlebot.OtherMove(battlebot.LegalMoves(hard, botSide), opp)
	t.Logf("the bot sends %x; an allowed attack was there: %v (attack %d)", b.wires[0], found, other.Attack)
	if len(b.wires[0]) == 4 && found {
		t.Error("the bot ends its turn with 900 FP although an attack is allowed")
	}
}

// Both consoles of a match send the lower of the two players' ranks in their 0x100ba (+0x24); it sets the FP per turn. So does the bot.
func TestB154BotRankAgainstLowRankPlayer(t *testing.T) {
	setBotTimingForTest(t)
	botConfigForTest(t, 1)
	r, _, ds := startBotMatch(t, 600000910)
	defer r.Close()
	defer ds.conn.Close()
	ds.dwcHandshake()
	ds.sendApp(dsf("ready"))
	ds.expect(idReady)
	ds.sendApp(mustHex(dsTeamHex))
	ds.expect(idTeam)
	ds.sendApp(dsf("go"))
	ds.expect(idGo)
	bundle := mustHex(dsBundleHex)
	bundle[4+0x24] = 12 // the host is a rank 12 player
	ds.sendApp(append(dsf("scene"), bundle...))
	f := ds.expect(idSetup, idVivosaur, idVivosaur, idVivosaur)
	got := f[0].body[0x24]
	t.Logf("host rank 12, the bot's setup says rank %d", got)
	if got > 12 {
		t.Error("a real opponent would send 12")
	}
}

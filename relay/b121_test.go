package relay

import (
	"encoding/binary"
	"encoding/hex"
	"os"
	"slices"
	"testing"
	"time"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
	"wwfc/relay/xplay"
)

// Batch 121: which rules end the match, with the switch on and off; the same for both versions of the game (batch 150).
func TestValueRules(t *testing.T) {
	for _, reg := range []xplay.Region{xplay.US, xplay.JP} {
		for _, tc := range []struct {
			name string
			end  bool
			msg  []byte
		}{
			{"setup", false, setupBody(1, nil)},
			{"vivosaur", false, vivoBody(reg, 1, 0, 53, 0)},
			{"size", true, gm(0x100e4, 1)},
			{"side", true, gm(0x100b9, 77)},
			{"species 0", true, vivoBody(reg, 1, 0, 0, 0)},
			{"species 219", false, vivoBody(reg, 1, 0, 219, 0)},
			{"species 220", true, vivoBody(reg, 1, 0, 220, 0)},
			{"zone 5", false, vivoBody(reg, 1, 5, 53, 0)},
			{"zone 6", true, vivoBody(reg, 1, 6, 53, 0)},
			{"flag", true, setupBody(1, func(b []byte) { b[0x2e] = 9 })},
			{"rotation direction 2", true, gm(0x100c9, 0, 1, 2, 0, 1, 1)},
			{"rotation 0 steps", true, gm(0x100c9, 0, 1, 1, 5, 0, 1)},
			{"rotation 1 step", false, gm(0x100c9, 0, 1, 1, 5, 1, 1)},
			{"rotation 4 steps, FP back", false, gm(0x100c9, 0, 1, 1, 0xfffffff6, 4, 1)},
			{"rotation 5 steps, no cost", false, gm(0x100c9, 0, 1, 0, 0, 5, 1)},
			{"rotation 6 steps", false, gm(0x100c9, 0, 1, 1, 5, 6, 1)},
			{"rotation 7 steps", true, gm(0x100c9, 0, 1, 1, 5, 7, 1)},
			{"actor", true, gm(0x100d7, 0, 1, 0x10004, 1, 0)},
			{"target", true, gm(0x100d7, 0, 1, 0x10001, 0x10004, 0)},
			{"skill 4", false, gm(0x100d7, 0, 1, 0x10001, 1, 4)},
			{"skill 5", true, gm(0x100d7, 0, 1, 0x10001, 1, 5)},
			{"unknown type", true, gm(0x100d5, 1, 2)},
			{"rank 0", true, setupBody(1, func(b []byte) { b[0x24] = 0 })},
			{"rank 1", false, setupBody(1, func(b []byte) { b[0x24] = 1 })},
			{"name", true, setupBody(1, func(b []byte) { b[0x0d] = '$' })},
			{"give-up", false, gm(0x100e5, 0, 1)},
			{"give-up, junk in the last byte", false, gm(0x100e5, 1, 0x04000001)},
			{"give-up side", true, gm(0x100e5, 5, 1)},
			{"give-up round limit", true, gm(0x100e5, 999, 1)},
			{"give-up result", true, gm(0x100e5, 0, 2)},
			{"give-up second byte", true, gm(0x100e5, 0, 0x101)},
			// log only
			{"rank 22", false, setupBody(1, func(b []byte) { b[0x24] = 22 })},
		} {
			if got := (&pair{pidA: 1, pidB: 2}).checkGameMessage(0, reg, true, tc.msg); got != tc.end {
				t.Errorf("region %v, %s: ends the match %v", reg, tc.name, got)
			}
		}
		p := &pair{pidA: 1, pidB: 2}
		p.checkGameMessage(0, reg, true, setupBody(1, nil))
		for z := uint32(0); z < 4; z++ {
			if got := p.checkGameMessage(0, reg, true, vivoBody(reg, 1, z, 53, 0)); got != (z == 3) {
				t.Errorf("region %v, vivosaur %d: ends the match %v", reg, z+1, got)
			}
		}
	}
	valueRulesOff(t)
	for _, reg := range []xplay.Region{xplay.US, xplay.JP} {
		if (&pair{pidA: 1, pidB: 2}).checkGameMessage(0, reg, true, gm(0x100b9, 77)) {
			t.Error("switched off, but the match ends", reg)
		}
	}
}

func valueRulesOff(t *testing.T) {
	c := ffcmatch.Default
	c.RelayValueRulesOff = true
	ffcmatch.SetConfigForTest(c)
	t.Cleanup(func() { ffcmatch.SetConfigForTest(ffcmatch.Default) })
}

// Through the relay: the message doesn't arrive and the match ends for both; switched off, it arrives and nothing ends.
func TestValueRuleEndsMatch(t *testing.T) {
	bad := gm(0x100b9, 77)
	for _, off := range []bool{false, true} {
		if off {
			valueRulesOff(t)
		}
		r := NewRelay("")
		if err := r.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		const pa, pb = 600000421, 600000422
		r.ExpectPair(pa, xplay.US, pb, xplay.US)
		a, b := dialConsole(t, r.LocalAddr(), pa, 1), dialConsole(t, r.LocalAddr(), pb, 2)
		a.handshake()
		b.handshake()
		var p *pair
		r.mu.Lock()
		for q := range r.active {
			p = q
		}
		links, rec := p.links, p.rec // the relay clears both soon after the end
		r.mu.Unlock()
		a.sendApp(bad)
		if off {
			if _, got := b.recvApp(); !slices.Equal(got, bad) {
				t.Fatalf("switched off, but the message changed: %x", got)
			}
			continue
		}
		waitFor(t, func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return links[0].dead && links[1].dead
		})
		r.mu.Lock()
		s := rec.summary(time.Now())
		r.mu.Unlock()
		if s.EndReason != "invalid_message" || s.CheckHits["leg0 side_range 0x100b9"] != 1 {
			t.Fatalf("end reason %q, hits %v", s.EndReason, s.CheckHits)
		}
	}
}

func rotation(side, dir uint32, cost int32, steps uint32) (b []byte) {
	for _, w := range []uint32{idAction2, 0, side, dir, uint32(cost), steps, 1} {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return b
}

func TestSimRotation(t *testing.T) {
	for _, tc := range []struct{ in, want []byte }{
		{rotation(0, 1, 0, 4), rotation(0, 0, 0, 2)},
		{rotation(0, 0, -5, 5), rotation(0, 1, -5, 1)},
		{rotation(1, 0, 10, 3), rotation(1, 0, 10, 3)},
		{rotation(1, 1, -5, 1), rotation(1, 1, -5, 1)},
		{rotation(1, 1, 0, 6), rotation(1, 1, 0, 6)},
		{rotation(1, 2, 0, 4), rotation(1, 2, 0, 4)},
		{gm(0x100e4), gm(0x100e4)},
		{nil, nil},
	} {
		in := slices.Clone(tc.in)
		if got := simRotation(tc.in); !slices.Equal(got, tc.want) || !slices.Equal(in, tc.in) {
			t.Errorf("%x: got %x, want %x", in, got, tc.want)
		}
	}
}

// The real AI (skipped when it is not on this host) takes every turn a console can send, and answers after it.
func TestRotationsRealAI(t *testing.T) {
	sim, pack := ffcmatch.DefaultBattleBotSim, ffcmatch.DefaultBattleBotPack
	if v := os.Getenv("FFC_BOT_TEST_SIM"); v != "" {
		sim, pack = v, os.Getenv("FFC_BOT_TEST_PACK")
	}
	if _, err := os.Stat(sim); err != nil || testing.Short() {
		t.Skip("no simulator on this host")
	}
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBot: true, BattleBotSim: sim, BattleBotPack: pack})
	s, err := battlebot.StartSim()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	do := func(r map[string]any) []Line {
		ls, err := s.Do(r, 20*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return ls
	}
	for _, turns := range [][][3]int{ // direction, cost, steps
		{{1, -10, 2}, {0, 0, 4}}, {{0, -10, 2}, {1, -5, 5}}, {{1, -5, 1}, {0, 0, 4}}, {{1, -10, 2}, {0, 10, 2}},
	} {
		d := &aiDriver{sim: s, level: "hard", timeout: 20 * time.Second}
		op := func(side int, b []byte) {
			if err := d.do(aiOp{kind: aiMsg, side: side, hex: hex.EncodeToString(simRotation(b))}); err != nil {
				t.Fatalf("%v: %v", turns, err)
			}
		}
		do(map[string]any{"op": "reset"})
		for side, rows := range [][]int{{33, 140, 53}, {61, 132, 140}} {
			for _, l := range do(map[string]any{"op": "team", "side": side, "rows": rows, "rank": 20, "formation": 0, "name": "T", "seed": 5, "team_skill": 1}) {
				if l.Type() != "team" {
					continue
				}
				for _, m := range l["messages"].([]any) {
					if b, _ := hex.DecodeString(m.(map[string]any)["hex"].(string)); len(b) < 400 {
						op(side, b)
					}
				}
			}
		}
		a, err := parseChoose(do(map[string]any{"op": "choose", "side": 0, "level": "easy"}), 0)
		if err != nil {
			t.Fatal(err)
		}
		mover := 0
		if a.end == "turn" {
			mover = a.waiting
		}
		for _, r := range turns {
			op(mover, rotation(uint32(mover), uint32(r[0]), int32(r[1]), uint32(r[2])))
		}
		op(mover, binary.LittleEndian.AppendUint32(nil, idEndTurn))
		a, err = parseChoose(do(map[string]any{"op": "choose", "side": 1 - mover, "level": "hard"}), 1-mover)
		if err != nil || len(a.wires) == 0 {
			t.Errorf("%v: no answer after it: %+v %v", turns, a, err)
		}
	}
}

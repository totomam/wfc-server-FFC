package relay

import (
	"testing"

	"wwfc/relay/xplay"
)

// Batch 150: a move in the other side's turn ends the match; a give-up names the other side.
func TestTurnAndGiveUp(t *testing.T) {
	for _, reg := range []xplay.Region{xplay.US, xplay.JP} {
		start := func() *pair { // leg 0 plays side 1, leg 1 side 0
			p := &pair{pidA: 1, pidB: 2}
			for leg, side := range []uint32{1, 0} {
				if p.checkGameMessage(leg, reg, true, setupBody(side, nil)) {
					t.Fatal("setup refused")
				}
			}
			return p
		}
		p := start()
		for i, m := range []struct {
			leg  int
			id   uint32
			ends bool
		}{{1, 0x100e4, false}, {0, 0x100e4, false}, {1, 0x100e4, false}, {1, 0x100e4, true}} {
			if got := p.checkGameMessage(m.leg, reg, true, gm(m.id)); got != m.ends {
				t.Errorf("region %v, turn message %d: ends the match %v", reg, i, got)
			}
		}
		// A rematch starts over: either side may have the first turn.
		p = start()
		p.checkGameMessage(0, reg, true, gm(0x100e4))
		for leg, side := range []uint32{1, 0} {
			p.checkGameMessage(leg, reg, true, setupBody(side, nil))
		}
		if p.checkGameMessage(0, reg, true, gm(0x100e4)) {
			t.Error("the first turn of a rematch was refused")
		}
		if start().checkGameMessage(1, reg, true, gm(0x100e5, 1, 1)) || !start().checkGameMessage(1, reg, true, gm(0x100e5, 0, 1)) {
			t.Errorf("region %v: a give-up must name the other side", reg)
		}
	}
}

// Batch 150: a console vanished when it was last heard well before the other one. The figures are from real records.
func TestVanished(t *testing.T) {
	for name, c := range map[string]struct {
		a, b float64
		want uint32
	}{
		"both until the end": {826400, 826400, 0}, "0.6 s apart": {535800, 535200, 0}, "a cut off": {773000, 792500, 7}, "b cut off": {897700, 877900, 8},
		"7 s": {2841700, 2834500, 8}, "just under": {10000, 14999, 0}, "just over": {10000, 15001, 7}, "a never heard": {0, 90000, 0}, "nothing": {0, 0, 0},
	} {
		s := &Summary{}
		s.Legs[0].PID, s.Legs[1].PID = 7, 8
		s.Legs[0].LastHeardMs, s.Legs[1].LastHeardMs = c.a, c.b
		if got := s.vanished(); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// Batch 151: both fixed words of a vivosaur message must be 0, in both layouts.
func TestBothFixedWords(t *testing.T) {
	for _, reg := range []xplay.Region{xplay.US, xplay.JP} {
		for back, ok := range map[int]bool{0: true, 4: false, 8: false} {
			frame := vivoBody(reg, 0, 0, 53, 0)
			if back != 0 {
				frame[len(frame)-back] = 1
			}
			if _, bad := transcodeAppPayload(frame, true, reg, reg); bad == ok {
				t.Errorf("region %v, word %d from the end: refused %v", reg, back, bad)
			}
		}
	}
}

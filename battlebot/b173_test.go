package battlebot

import (
	"encoding/hex"
	"testing"
)

// The rotation as ffc_replay 1.17 writes it (its shift n and -n), and the names of every slot.
func TestRotateMessageAndNames(t *testing.T) {
	for _, c := range []struct {
		shift, change int
		want          string
	}{{-1, -5, "c9000100000000000100000001000000fbffffff0100000001000000"}, {2, -10, "c9000100000000000100000000000000f6ffffff0200000001000000"}, {-3, 0, "c9000100000000000100000001000000000000000300000001000000"}} {
		if got := hex.EncodeToString(RotateMessage(1, c.shift, c.change)); got != c.want {
			t.Errorf("shift %d: %s, want %s", c.shift, got, c.want)
		}
	}
	if p := (&Person{name: "Jo Ann"}); p.NameFor(true) != "Jo A" || p.NameFor(false) != "Jo Ann" {
		t.Error("the name for a Japanese console")
	}
	n := browserNameTable()
	if len(n.Vivosaurs) < 200 || VivosaurName(1) != "T-Rex" || VivosaurName(9999) != "Vivosaur 9999" {
		t.Fatal("vivosaur names")
	}
	for row, slots := range n.Slots {
		for _, id := range slots {
			if n.Attacks[id][0] == "" {
				t.Errorf("row %d: move %d has no name", row, id)
			}
		}
	}
}

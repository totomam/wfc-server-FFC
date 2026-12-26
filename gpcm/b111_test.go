package gpcm

import "testing"

// A friend's name reaches a Japanese console in the length its game holds (4 characters); a US console gets it whole.
func TestNameForJapaneseConsole(t *testing.T) {
	for _, c := range []struct{ code, in, want string }{
		{"VDEJ", "|s|1|ss||ls|MO=1:NAME=ABCDEFGH|ip|0|p|0|qm|0", "|s|1|ss||ls|MO=1:NAME=ABCD|ip|0|p|0|qm|0"},
		{"VDEE", "|s|1|ss||ls|MO=1:NAME=ABCDEFGH|ip|0|p|0|qm|0", "|s|1|ss||ls|MO=1:NAME=ABCDEFGH|ip|0|p|0|qm|0"},
		{"VDEJ", "MO=1:NAME=りゅうか", "MO=1:NAME=りゅうか"},
		{"VDEJ", "MO=1:NAME=りゅうかあ", "MO=1:NAME=りゅうか"},
		{"VDEJ", "MO=1:NAME=ＡｂＣ", "MO=1:NAME=ＡｂＣ"},
		{"VDEJ", "MO=1:NAME=abc\U0001F600", "MO=1:NAME=abc"}, // never half of a two-unit character
		{"VDEJ", "", ""},
		{"VDEJ", "|s|0|ss||ls||ip|0|p|0|qm|0", "|s|0|ss||ls||ip|0|p|0|qm|0"},
	} {
		if got := ffcNameFor(c.code, c.in); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.code, c.in, got, c.want)
		}
	}
}

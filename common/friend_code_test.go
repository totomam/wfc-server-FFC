package common

import (
	"strings"
	"testing"
)

func TestFriendCodeDSUsesMD5(t *testing.T) {
	// Codes the game (Fossil Fighters: Champions, VDEE) shows and accepts in "Register a Friend".
	cases := []struct {
		pid  uint32
		game string
		want string
	}{
		{1000000000, "VDEE", "2243-3829-9392"},
		{1000000001, "VDEE", "0439-4967-2961"},
	}
	for _, c := range cases {
		if got := CalcFriendCodeString(c.pid, c.game); got != c.want {
			t.Errorf("CalcFriendCodeString(%d, %q) = %s, want %s", c.pid, c.game, got, c.want)
		}
	}
}

func TestFriendCodeWiiSpecialCasesUnchanged(t *testing.T) {
	if typ, rev := getCRCType("RSBE"); typ != fcCRC8 || rev {
		t.Errorf("RSBE: got %d %v", typ, rev)
	}
	if typ, rev := getCRCType("HDME"); typ != fcCRC8 || !rev {
		t.Errorf("HDME: got %d %v", typ, rev)
	}
	if typ, _ := getCRCType("RMCE"); typ != fcMD5 {
		t.Errorf("RMCE: got %d", typ)
	}
}

// Restore page item 10: players type the code as shown in-game (two groups of 6) or with the 4-4-4 dashes the
// API returns, or with no separators at all. Every form must decode to the same profile ID.
func TestFriendCodePIDSeparators(t *testing.T) {
	for _, pid := range []uint32{1, 123456789, 999999999} {
		d := strings.ReplaceAll(CalcFriendCodeString(pid, "VDEE"), "-", "")
		for _, fc := range []string{
			d,
			d[:6] + " " + d[6:],
			d[:6] + "-" + d[6:],
			d[:4] + " " + d[4:8] + " " + d[8:],
			d[:4] + "-" + d[4:8] + "-" + d[8:],
		} {
			if got, ok := FriendCodePID(fc, "VDEE"); !ok || got != pid {
				t.Errorf("%q -> %d %v, want %d", fc, got, ok, pid)
			}
		}
	}
}

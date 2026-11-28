package api

import (
	"testing"

	"wwfc/common"
)

func TestFFCFriendCodePID(t *testing.T) {
	for _, pid := range []uint32{1, 123456789, 999999999} {
		fc := common.CalcFriendCodeString(pid, "VDEE")
		got, ok := ffcFriendCodePID(fc, "VDEE")
		if !ok || got != pid {
			t.Fatalf("%s -> %d %v, want %d", fc, got, ok, pid)
		}
		if got, ok := ffcFriendCodePID(fc[:4]+fc[5:9]+fc[10:], "VDEE"); !ok || got != pid {
			t.Fatal("no-dash form refused", fc)
		}
	}
	good := common.CalcFriendCodeString(123456789, "VDEE")
	bad := []byte(good)
	if bad[13] == '9' {
		bad[13] = '0'
	} else {
		bad[13]++
	}
	for _, c := range []string{string(bad), "1234-5678", "abcd-efgh-ijkl", "", "0000-0000-0000"} {
		if _, ok := ffcFriendCodePID(c, "VDEE"); ok {
			t.Error("accepted", c)
		}
	}
	if _, ok := ffcFriendCodePID(good, "ADAE"); ok {
		t.Error("accepted another game's checksum")
	}
}

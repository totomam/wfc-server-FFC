package common

import (
	"strings"
	"testing"
)

func TestFriendCodeFullWidthDigits(t *testing.T) {
	code := CalcFriendCodeString(1900000001, "VDEJ")
	wide := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r - '0' + '０'
		}
		return '－'
	}, code)
	if pid, ok := FriendCodePID(wide, "VDEJ"); !ok || pid != 1900000001 {
		t.Fatalf("%q: %d %v", wide, pid, ok)
	}
	if _, ok := FriendCodePID(wide, "VDEE"); ok {
		t.Fatal("a Japanese code passed as an English one")
	}
}

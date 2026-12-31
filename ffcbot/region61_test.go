package main

import (
	"strings"
	"testing"
)

func TestOtherVersionCode(t *testing.T) {
	const pid = uint32(1234567)
	us := friendCodeFor(pid, gameEnglish)
	jp := friendCodeFor(pid, gameJapanese)
	if us == "" || jp == "" || us == jp {
		t.Fatalf("bad codes us=%q jp=%q", us, jp)
	}
	if o, v := otherVersionCode(pid, us); o != jp || v != "Japanese" {
		t.Fatalf("from US: got %q %q, want %q Japanese", o, v, jp)
	}
	if o, v := otherVersionCode(pid, jp); o != us || v != "US" {
		t.Fatalf("from JP: got %q %q, want %q US", o, v, us)
	}
	if o, _ := otherVersionCode(pid, "999999999999"); o != "" {
		t.Fatalf("unrelated code should give no other version, got %q", o)
	}
}

func TestCrossCodeText(t *testing.T) {
	const pid = uint32(1234567)
	us := friendCodeFor(pid, gameEnglish)
	jp := friendCodeFor(pid, gameJapanese)
	txt, ok := CrossCodeText([]Profile{{ProfileID: pid, FriendCode: us, Name: "Ren"}})
	if !ok || !strings.Contains(txt, "the Japanese game") || !strings.Contains(txt, fmtFC(jp)) {
		t.Fatalf("US crosscode: %q", txt)
	}
	txt, ok = CrossCodeText([]Profile{{ProfileID: pid, FriendCode: jp, Name: "レン"}})
	if !ok || !strings.Contains(txt, "the US game") || !strings.Contains(txt, fmtFC(us)) {
		t.Fatalf("JP crosscode: %q", txt)
	}
	if _, ok := CrossCodeText(nil); ok {
		t.Fatal("no linked game should be not-ok")
	}
}

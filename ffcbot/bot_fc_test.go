package main

import (
	"strings"
	"testing"
)

func TestFmtFC(t *testing.T) {
	for in, want := range map[string]string{"4444-5555-6666": "444455 556666", "444455556666": "444455 556666", "444455 556666": "444455 556666", "123": "123"} {
		if got := fmtFC(in); got != want {
			t.Errorf("fmtFC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCodeText(t *testing.T) {
	ps := []Profile{{Name: "toto", FriendCode: "1111-2222-3333"}, {Name: "Toto2", FriendCode: "444455556666"}}
	if s, ok := CodeText(ps, "", false); !ok || s != "**toto**: `111122 223333`\n**Toto2**: `444455 556666`" {
		t.Fatal(s)
	}
	if s, ok := CodeText(ps, "TOTO", false); !ok || s != "**toto**: `111122 223333`" {
		t.Fatal(s)
	}
	if s, ok := CodeText(ps, "nobody", false); ok || !strings.Contains(s, "toto, Toto2") {
		t.Fatal(s)
	}
	if _, ok := CodeText(nil, "", false); ok {
		t.Fatal("no profiles")
	}
}

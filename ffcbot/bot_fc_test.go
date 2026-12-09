package main

import (
	"strings"
	"testing"
)

func TestFmtFC(t *testing.T) {
	for in, want := range map[string]string{"1513-2297-8669": "151322 978669", "151322978669": "151322 978669", "151322 978669": "151322 978669", "123": "123"} {
		if got := fmtFC(in); got != want {
			t.Errorf("fmtFC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCodeText(t *testing.T) {
	ps := []Profile{{Name: "toto", FriendCode: "4176-1182-7716"}, {Name: "Toto2", FriendCode: "151322978669"}}
	if s, ok := CodeText(ps, ""); !ok || s != "**toto**: `417611 827716`\n**Toto2**: `151322 978669`" {
		t.Fatal(s)
	}
	if s, ok := CodeText(ps, "TOTO"); !ok || s != "**toto**: `417611 827716`" {
		t.Fatal(s)
	}
	if s, ok := CodeText(ps, "nobody"); ok || !strings.Contains(s, "toto, Toto2") {
		t.Fatal(s)
	}
	if _, ok := CodeText(nil, ""); ok {
		t.Fatal("no profiles")
	}
}

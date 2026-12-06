package main

import "testing"

func TestFmtFC(t *testing.T) {
	for in, want := range map[string]string{"1513-2297-8669": "151322 978669", "151322978669": "151322 978669", "151322 978669": "151322 978669", "123": "123"} {
		if got := fmtFC(in); got != want {
			t.Errorf("fmtFC(%q) = %q, want %q", in, got, want)
		}
	}
}

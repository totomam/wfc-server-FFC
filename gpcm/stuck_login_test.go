package gpcm

import "testing"

func TestIsStuckLogin(t *testing.T) {
	cases := []struct {
		created  bool
		req, got uint32
		want     bool
	}{
		{true, 0, 5, false}, {true, 7, 5, true}, {true, 5, 5, false}, {false, 7, 5, false},
	}
	for _, c := range cases {
		if isStuckLogin(c.created, c.req, c.got) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

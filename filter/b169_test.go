package filter

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// "and" binds tighter than "or", with and without brackets: compared with the same expression worked out in Go.
func TestB169AndBeforeOr(t *testing.T) {
	for _, c := range []struct {
		q    string
		want bool
	}{
		{"a = 1 or b = 5 and c = 3", true}, {"b = 5 and c = 3 or a = 1", true}, {"a = 0 or b = 2 and c = 3", false}, {"a = 1 and b = 5 or c = 9 and b = 2", true},
		{"(a = 1 or b = 5) and c = 3", false}, {"a = 1 and (b = 5 or c = 3)", false},
	} {
		tree, err := Parse(c.q)
		if err != nil {
			t.Fatal(c.q, err)
		}
		got, err := Eval(tree, map[string]string{"a": "1", "b": "2", "c": "9"}, "")
		if err != nil || (got != 0) != c.want {
			t.Errorf("%s: %d %v", c.q, got, err)
		}
	}
	r := rand.New(rand.NewSource(169))
	for range 3000 {
		n := 2 + r.Intn(5)
		var q strings.Builder
		any, all := false, true
		for i := range n {
			v := r.Intn(2)
			if i > 0 {
				if r.Intn(2) == 0 {
					q.WriteString(" or ")
					any, all = any || all, true
				} else {
					q.WriteString(" and ")
				}
			}
			fmt.Fprintf(&q, "a = %d", v)
			all = all && v == 1
		}
		tree, err := Parse(q.String())
		if err != nil {
			t.Fatal(q.String(), err)
		}
		if got, err := Eval(tree, map[string]string{"a": "1"}, ""); err != nil || (got != 0) != (any || all) {
			t.Fatalf("%s: %d %v, want %v", q.String(), got, err, any || all)
		}
	}
}

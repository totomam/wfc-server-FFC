package filter

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"
	"time"
)

func like(t *testing.T, value, pattern string) bool {
	t.Helper()
	tree, err := Parse("a like '" + pattern + "'")
	if err != nil {
		t.Fatalf("%q: %v", pattern, err)
	}
	n, err := Eval(tree, map[string]string{"a": value}, "dental2ds")
	if err != nil {
		t.Fatalf("%q: %v", pattern, err)
	}
	return n != 0
}

func TestLike(t *testing.T) {
	for _, c := range []struct {
		value, pattern string
		want           bool
	}{
		{"abc", "abc", true}, {"abc", "ab", false}, {"abc", "a%", true}, {"abc", "%c", true}, {"abc", "%b%", true}, {"abc", "a_c", true},
		{"abc", "a_", false}, {"", "%", true}, {"", "_", false}, {"abcbc", "a%bc", true}, {"abcbd", "a%bc", false}, {"x.z", "x_z", true},
	} {
		if got := like(t, c.value, c.pattern); got != c.want {
			t.Errorf("%q like %q: %v", c.value, c.pattern, got)
		}
	}
	// The same answers as the regular expression of before, on random short texts.
	r := rand.New(rand.NewSource(1))
	text := func(from string, n int) string {
		b := make([]byte, r.Intn(n))
		for i := range b {
			b[i] = from[r.Intn(len(from))]
		}
		return string(b)
	}
	for i := 0; i < 20000; i++ {
		v, p := text("ab", 9), text("ab%_", 7)
		var pat []rune
		for _, c := range p {
			pat = append(pat, map[rune]rune{'%': likeAny, '_': likeOne, 'a': 'a', 'b': 'b'}[c])
		}
		want := regexp.MustCompile("^" + strings.NewReplacer("%", ".*", "_", ".").Replace(p) + "$").MatchString(v)
		if got := likeMatch([]rune(v), pat); got != want {
			t.Fatalf("%q like %q: %v, want %v", v, p, got, want)
		}
	}
}

// The longest patterns a filter may hold stay cheap (52 ms each before).
func TestLikeIsCheap(t *testing.T) {
	for _, p := range []string{strings.Repeat("%", 490) + "b", strings.Repeat("a%", 245) + "b", "%" + strings.Repeat("a", 480) + "b"} {
		start := time.Now()
		for i := 0; i < 20; i++ {
			if like(t, strings.Repeat("a", 500), p) {
				t.Fatal("matched")
			}
		}
		if d := time.Since(start) / 20; d > 5*time.Millisecond {
			t.Errorf("%.10s...: %v", p, d)
		} else {
			t.Logf("%.10s...: %v", p, d)
		}
	}
}

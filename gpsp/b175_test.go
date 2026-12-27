package gpsp

import (
	"strconv"
	"strings"
	"testing"
)

// The answer names each profile id once and in order.
func TestOthersListAnswer(t *testing.T) {
	const nick = "000000000VDEE0000000"
	entry := func(id string) string { return `\o\` + id + `\uniquenick\` + nick }
	for _, c := range []struct{ ids, want string }{
		{"", ""},
		{"1900000002", entry("1900000002")},
		{"1900000003|1900000002", entry("1900000003") + entry("1900000002")},
		{"5||5|x|0|6|4294967296", entry("5") + entry("6")},
	} {
		if got, want := othersListAnswer(strings.Split(c.ids, "|"), nick), `\otherslist\`+c.want+`\oldone\\final\`; got != want {
			t.Errorf("%q: %q, want %q", c.ids, got, want)
		}
	}
	var many []string
	for i := 1; i <= 2*maxOthers; i++ {
		many = append(many, strconv.Itoa(i))
	}
	if n := strings.Count(othersListAnswer(many, nick), `\o\`); n != maxOthers {
		t.Errorf("%d entries, want %d", n, maxOthers)
	}
}

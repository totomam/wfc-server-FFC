package main

import (
	"strings"
	"testing"
)

func TestStatsText(t *testing.T) {
	s := StatsText(map[string]int{EventLinkDone: 2, EventDisputed: 1, "unknown_kind": 9})
	for _, want := range []string{"last 7 days", "Links completed: 2", "Score disagreements: 1"} {
		if !strings.Contains(s, want) {
			t.Fatal(want, s)
		}
	}
	if strings.Contains(s, "unknown_kind") || strings.Count(s, "\n") != 2 || !strings.Contains(StatsText(nil), "Nothing happened.") {
		t.Fatal(s)
	}
}

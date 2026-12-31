package main

import (
	"strings"
	"testing"
)

// Batch 43 (owner @totomam: "Let's overhaul the mod section ... Ease of use and understanding is key"; "Leave server
// stuff here between you and me, mods are only for moderation and basic troubleshooting").

// Owner (batch 43 tweak): no NEW tag or legend on any leaderboard view (only established players are listed, so it
// could never show); /profile keeps "New: …" with the NEW icon, following rules42.go Established.
func TestBatch43NewMarkFollowsEstablished(t *testing.T) {
	d := BoardData{Board: []*PlayerRating{{DiscordID: "a", Rating: 1500, Rated: 1, Opponents: 0}, {DiscordID: "b", Rating: 1490, Rated: 40, Opponents: 9}},
		Names: map[string]string{"a": "Ann", "b": "Bea"}, Days: 30}
	for _, q := range []BoardQuery{{Sort: SortRating, Page: 1}, {Sort: SortLevel, Page: 1}, {Sort: SortActive, Page: 1}} {
		if s := BoardText(d, q, "a"); strings.Contains(s, "(new)") || strings.Contains(s, "not yet rated") || strings.Contains(s, "rated matches.") {
			t.Fatal(s)
		}
	}
	if s := LeaderboardText(d.Board, d.Names, 20); strings.Contains(s, "(new)") { // the weekly post's renderer
		t.Fatal(s)
	}
	r := RatingRules{EstOpponents: 5}
	for _, n := range []int{0, 4, 5, 9} {
		if (NewPlayerLine(n, r.EstOpponents, 0) != "") != !r.Established(n) {
			t.Fatal("profile line disagrees with Established at", n)
		}
	}
	if l := NewPlayerLine(3, 5, 0); !strings.HasPrefix(l, "New player: on the leaderboard after rated matches vs 5 different players (3 of 5 so far)") {
		t.Fatal(l)
	}
}

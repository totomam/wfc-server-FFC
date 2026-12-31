package main

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Batch 46: the leaderboard (button, command and live board) has a tier select: Combined + every tier, the current
// one selected, keeping scope and sort.
func TestBatch46BoardTierSelect(t *testing.T) {
	q := BoardQuery{Scope: scopeAll, Sort: SortLevel, Page: 1, Owner: "42", Tier: "A"}
	rows := BoardComponents(q, 3)
	if len(rows) != 3 {
		t.Fatalf("rows: %d", len(rows))
	}
	sel := rows[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if sel.CustomID != boardTierSelect+scopeAll+":"+SortLevel+":42" || len(sel.Options) != 1+len(FormatTiers) {
		t.Fatal(sel.CustomID, len(sel.Options))
	}
	if sel.Options[0].Label != "All tiers" || sel.Options[0].Default {
		t.Fatal("combined option", sel.Options[0])
	}
	for _, o := range sel.Options {
		if o.Default != (o.Value == "A") {
			t.Fatal("default", o)
		}
		if len(sel.CustomID) > 100 {
			t.Fatal("custom id too long")
		}
	}
	if s := BoardComponents(BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: noOwner}, 0)[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); !s.Options[0].Default {
		t.Fatal("combined is the default with no tier")
	}
}

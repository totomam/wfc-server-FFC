package sake

import (
	"strings"
	"testing"

	"wwfc/database"
)

// Batch 99: the DS buffers hold UTF-16 units; a character above U+FFFF takes two.
func TestNameLimitCountsUTF16(t *testing.T) {
	for s, want := range map[string]int{"": 0, "Toto": 4, "ポケット": 4, "😀": 2, "a😀b": 4, "\xff": 1} {
		if got := utf16Len(s); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
	table := GetTable("dental2ds", "tbl_main_na")
	// Batch 136: the game has no characters beyond the basic plane, so they are refused.
	for v, ok := range map[string]bool{strings.Repeat("a", 8): true, strings.Repeat("a", 9): false, strings.Repeat("カ", 8): true, strings.Repeat("カ", 9): false,
		"😀": false} {
		got := table.CheckValidField("player_name", database.SakeField{Type: database.SakeFieldTypeUnicodeString, Value: v}) == ResultSuccess
		if got != ok {
			t.Errorf("player_name %q: accepted %v", v, got)
		}
	}
}

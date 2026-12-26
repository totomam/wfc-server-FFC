package sake

import (
	"testing"

	"wwfc/ffcbonus"
)

// With a badge the name still fits the game's buffer, whatever characters it has.
func TestB162BadgeUnits(t *testing.T) {
	old := ffcbonus.BadgeSource
	defer func() { ffcbonus.BadgeSource = old }()
	ffcbonus.BadgeSource = func(uint32) string { return "#1" }
	for _, name := range []string{"\U0001F600\U0001F600\U0001F600\U0001F600\U0001F600\U0001F600\U0001F600\U0001F600\U0001F600\U0001F600", "Frigis Ghost", "ガウス"} {
		got := ffcBadgeName(ffcBadgeTable, ffcBadgeField, 5, 9, name)
		if n := utf16Len(got); n > ffcBadgeMaxUnits || n < 4 {
			t.Errorf("%q: %d units", got, n)
		}
	}
}

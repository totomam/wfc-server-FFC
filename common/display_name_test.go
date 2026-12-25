package common

import "testing"

// Batch 37 (red team S4): bidi/format/control characters never reach a displayed name.
func TestCleanDisplayName(t *testing.T) {
	for in, want := range map[string]string{
		"ALICE":                 "ALICE",
		"Ev\u202eil\u202c":      "Evil",
		"a\u200bb\u2066c\u2069": "abc",
		"  two   words\t\n ":    "two words",
		"\x1b[31mred\x1b[0m":    "[31mred[0m",
		"bad\xffutf8":           "badutf8",
		"Zoë 化石":                "Zoë 化石",
		"1234567890abcdefghij":  "1234567890abcdef",
		"123456789012345 6789":  "123456789012345",
	} {
		if got := CleanDisplayName(in, 16); got != want {
			t.Errorf("CleanDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}

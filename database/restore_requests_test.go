package database

import (
	"strings"
	"testing"
)

// Second independent review, cap-stored-text follow-up: truncateStoredText must cut long input down to
// storedTextMaxLen runes without ever splitting a multi-byte rune into invalid UTF-8, and must leave anything
// already short enough untouched.
func TestTruncateStoredText(t *testing.T) {
	short := "Nate"
	if got := truncateStoredText(short); got != short {
		t.Fatalf("expected a short string unchanged, got %q", got)
	}

	exact := strings.Repeat("a", storedTextMaxLen)
	if got := truncateStoredText(exact); got != exact {
		t.Fatalf("expected a string exactly at the limit unchanged, got len %d", len([]rune(got)))
	}

	long := strings.Repeat("a", storedTextMaxLen+100)
	got := truncateStoredText(long)
	if n := len([]rune(got)); n != storedTextMaxLen {
		t.Fatalf("expected %d runes, got %d", storedTextMaxLen, n)
	}

	// Multi-byte runes: truncation must count runes, not bytes, and must never produce invalid UTF-8 by cutting
	// a multi-byte rune in half.
	longMultibyte := strings.Repeat("日", storedTextMaxLen+10)
	gotMB := truncateStoredText(longMultibyte)
	if n := len([]rune(gotMB)); n != storedTextMaxLen {
		t.Fatalf("expected %d runes for multi-byte input, got %d", storedTextMaxLen, n)
	}
	if !strings.ContainsRune(gotMB, '日') || strings.ContainsRune(gotMB, '�') {
		t.Fatalf("expected %d intact multi-byte runes, got %q", storedTextMaxLen, gotMB)
	}
}

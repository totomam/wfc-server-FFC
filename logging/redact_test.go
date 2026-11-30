package logging

import (
	"strings"
	"testing"
)

// Code audit of release 2dcfbc3, tier 3 item 9: "Raw data:" logging on parse errors (gpcm/main.go,
// gamestats/main.go) can contain auth material - this is the one place that decides how much of the raw packet
// ever reaches a log line.
func TestRawDataForLog(t *testing.T) {
	short := "short string"
	if got := RawDataForLog(short); got != short {
		t.Fatalf("a string at or under the limit must pass through unchanged: got %q", got)
	}

	exact := strings.Repeat("x", rawDataLogMaxLen)
	if got := RawDataForLog(exact); got != exact {
		t.Fatalf("a string exactly at the limit must pass through unchanged: got %q", got)
	}

	fakeAuthToken := `\login\\challenge\AAAAAAAAAA\authtoken\THIS-IS-A-FAKE-AUTH-TOKEN-THAT-MUST-NEVER-REACH-THE-LOG\final\`
	got := RawDataForLog(fakeAuthToken)
	if strings.Contains(got, "THIS-IS-A-FAKE-AUTH-TOKEN-THAT-MUST-NEVER-REACH-THE-LOG") {
		t.Fatalf("the auth token must not survive truncation: %q", got)
	}
	if len([]rune(got)) <= rawDataLogMaxLen {
		t.Fatalf("expected a '...(truncated)' suffix appended after cutting to the limit, got %q", got)
	}
	if !strings.HasPrefix(fakeAuthToken, got[:rawDataLogMaxLen]) {
		t.Fatalf("expected the kept prefix to be an exact prefix of the input, got %q", got)
	}

	// Multi-byte runes must never be split mid-rune.
	multiByte := strings.Repeat("é", rawDataLogMaxLen+10)
	got = RawDataForLog(multiByte)
	if !strings.HasSuffix(got, "...(truncated)") {
		t.Fatalf("expected the truncation suffix, got %q", got)
	}
	kept := strings.TrimSuffix(got, "...(truncated)")
	if len([]rune(kept)) != rawDataLogMaxLen {
		t.Fatalf("expected exactly %d runes kept, got %d (%q)", rawDataLogMaxLen, len([]rune(kept)), kept)
	}
	for _, r := range kept {
		if r != 'é' {
			t.Fatalf("a multi-byte rune was split/corrupted: %q", kept)
		}
	}
}

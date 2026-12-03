package logging

import (
	"fmt"
	"strings"
	"testing"
)

// Code audit of release 2dcfbc3, tier 3 item 9: "Raw data:" logging on parse errors (gpcm/main.go,
// gamestats/main.go) can contain auth material - this is the one place that decides how much of the raw packet
// ever reaches a log line.
func TestRawDataForLog(t *testing.T) {
	short := "short"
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
	if got != `\login\\...(truncated, `+fmt.Sprint(len(fakeAuthToken))+` bytes)` {
		t.Fatalf("expected only the 8-rune command prefix plus the length, got %q", got)
	}
	if strings.Contains(got, "challenge") {
		t.Fatalf("no field name or value past the command may survive: %q", got)
	}
	if !strings.HasPrefix(fakeAuthToken, got[:rawDataLogMaxLen]) {
		t.Fatalf("expected the kept prefix to be an exact prefix of the input, got %q", got)
	}

	// Multi-byte runes must never be split mid-rune.
	multiByte := strings.Repeat("é", rawDataLogMaxLen+10)
	got = RawDataForLog(multiByte)
	suffix := fmt.Sprintf("...(truncated, %d bytes)", len(multiByte))
	if !strings.HasSuffix(got, suffix) {
		t.Fatalf("expected the truncation suffix %q, got %q", suffix, got)
	}
	kept := strings.TrimSuffix(got, suffix)
	if len([]rune(kept)) != rawDataLogMaxLen {
		t.Fatalf("expected exactly %d runes kept, got %d (%q)", rawDataLogMaxLen, len([]rune(kept)), kept)
	}
	for _, r := range kept {
		if r != 'é' {
			t.Fatalf("a multi-byte rune was split/corrupted: %q", kept)
		}
	}
}

func TestRedactSakeSecrets(t *testing.T) {
	in := `<a><loginTicket>abc123</loginTicket><ns:secretKey>k</ns:secretKey><gameid>1</gameid></a>`
	want := `<a><loginTicket><redacted></loginTicket><ns:secretKey><redacted></ns:secretKey><gameid>1</gameid></a>`
	if got := RedactSakeSecrets(in); got != want {
		t.Fatalf("got %s", got)
	}
}

package logging

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
)

func TestDebugRespectsLevel(t *testing.T) {
	origLevel := logLevel
	defer func() { logLevel = origLevel }()

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	SetLevel(4) // Info and below only - Debug must stay silent
	Debug("TEST", "should not appear")
	if strings.Contains(buf.String(), "should not appear") {
		t.Fatalf("Debug logged at level 4, want suppressed: %s", buf.String())
	}

	buf.Reset()
	SetLevel(5)
	Debug("TEST", "should appear")
	if !strings.Contains(buf.String(), "should appear") {
		t.Fatalf("Debug did not log at level 5: %s", buf.String())
	}
}

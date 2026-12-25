package logging

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/logrusorgru/aurora/v3"
)

func TestOneLimitedLine(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	SetLevel(5)
	defer func() { log.SetOutput(os.Stderr); SetLevel(0) }()
	get := func(f func(string, ...any), args ...any) string {
		t.Helper()
		buf.Reset()
		f("TEST", args...)
		s := buf.String()
		if strings.Count(s, "\n") != 1 || !strings.HasSuffix(s, "\n") || len(s) > maxLine+300 {
			t.Fatalf("%d lines, %d bytes: %.200q", strings.Count(s, "\n"), len(s), s)
		}
		return s
	}
	const forged = "x\n2026/01/01 00:00:00 N[API]: forged\r\x1b[2J\x00\u2028y"
	for _, f := range []func(string, ...any){Notice, Error, Warn, Info, Debug} {
		for _, a := range []any{forged, aurora.Cyan(forged), aurora.Cyan(forged).String() + ":", []byte(forged), aurora.Red(aurora.Cyan(forged))} {
			if s := get(f, "a", a, 7); strings.ContainsAny(s[:len(s)-1], "\n\r\x00\u2028") || strings.Contains(s, "\x1b[2J") || !strings.Contains(s, "7 ") {
				t.Errorf("%T: %q", a, s)
			}
		}
		get(f, strings.Repeat("x", 1<<20), aurora.Cyan(strings.Repeat("é", 1<<19)))
	}
	many := make([]any, 5000)
	for i := range many {
		many[i] = "0123456789"
	}
	if s := get(Info, many...); !strings.Contains(s, "more not logged") {
		t.Error("nothing says that the rest is missing")
	}
	// Ordinary lines keep their text and colors.
	want := "Name " + aurora.Cyan("カセキ é").String() + " " + aurora.Cyan(12).String() + ": <nil> 3.5 "
	if s := get(Info, "Name", aurora.Cyan("カセキ é"), aurora.Cyan(12).String()+":", nil, 3.5); !strings.Contains(s, want) {
		t.Errorf("%q does not contain %q", s, want)
	}
	if s := get(Info, strings.Repeat("é", 600)); !strings.Contains(s, "é...(1200 bytes)") || strings.Contains(s, `\x`) {
		t.Errorf("cut in the middle of a character: %q", s[len(s)-40:])
	}
	buf.Reset()
	Info("QR2\nN[API]", "x")
	if strings.Count(buf.String(), "\n") != 1 {
		t.Errorf("module name: %q", buf.String())
	}
	// Control characters grow when they are escaped: still limited, and what comes after them is kept.
	for _, a := range []any{strings.Repeat("\x01", 1<<16), aurora.Red(strings.Repeat("\n", 1000)), strings.Repeat("\xff", 5000)} {
		if s := get(Info, a, a, a, "profile", aurora.Cyan(1900000015)); !strings.Contains(s, "1900000015") || len(s) > 3*maxArgument+500 {
			t.Errorf("%d bytes, id kept: %v", len(s), strings.Contains(s, "1900000015"))
		}
	}
	big := strings.Repeat("y", 1000)
	if s := get(Info, big, big, big, big, big, "id", 42); !strings.Contains(s, "id 42") || !strings.Contains(s, "1 more not logged") {
		t.Errorf("a long argument pushed out the ones after it: %.80q", s[len(s)-80:])
	}
}

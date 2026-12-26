package logging

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestCappedWriter(t *testing.T) {
	var b bytes.Buffer
	c := &cappedWriter{w: &b, left: 10}
	for i := 0; i < 5; i++ {
		if n, err := c.Write([]byte("abcd")); n != 4 || err != nil {
			t.Fatal(n, err)
		}
	}
	if s := b.String(); !strings.HasPrefix(s, "abcdabcd") || strings.Count(s, "abcd") != 2 || strings.Count(s, "full") != 1 {
		t.Fatalf("%q", s)
	}
}

func TestCappedWriterNextFile(t *testing.T) {
	var a, b strings.Builder
	c := &cappedWriter{w: &a, left: 10}
	n := 0
	c.next = func() (io.Writer, error) {
		if n++; n > 1 {
			return nil, io.ErrClosedPipe
		}
		return &b, nil
	}
	for _, s := range []string{"12345678", "abcdef", "ghi"} {
		if k, err := c.Write([]byte(s)); k != len(s) || err != nil {
			t.Fatal(k, err)
		}
	}
	if a.String() != "12345678" || b.String() != "abcdefghi" {
		t.Errorf("%q %q", a.String(), b.String())
	}
	c.left = 2
	if k, err := c.Write([]byte("last")); k != 4 || err != nil || !strings.Contains(b.String(), "log file full") {
		t.Errorf("%d %v %q", k, err, b.String())
	}
}

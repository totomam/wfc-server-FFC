package ffcbonus

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInfoPages(t *testing.T) {
	old := Dir
	Dir = t.TempDir()
	defer func() { Dir = old }()
	if p, err := InfoPages("VDEE"); err != nil || p != nil {
		t.Fatalf("no file: %v %v", p, err)
	}
	body := "HOW IT WORKS\nModded rules.\r\n---\n\n---\n" + strings.Repeat("x", InfoPageMax+1) + "\n---\nBAD \x01\n---\nWI-FI TIPS\nUse 2.4 GHz.\n"
	if err := os.WriteFile(filepath.Join(Dir, "VDEE.info"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := InfoPages("VDEE")
	if err != nil || len(p) != 2 || p[0] != "HOW IT WORKS\nModded rules." || p[1] != "WI-FI TIPS\nUse 2.4 GHz." {
		t.Fatalf("pages %q %v", p, err)
	}
	if _, err := InfoPages("../x"); err == nil {
		t.Fatal("bad game code accepted")
	}
}

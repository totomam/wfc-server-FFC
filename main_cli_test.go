package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wwfc/ffcedit"
	"wwfc/ffcedit/ffcetest"
)

// The offline commands run without config.xml (package main no longer loads it at init).
func TestCLIMain(t *testing.T) {
	dir := t.TempDir()
	cat := filepath.Join(dir, "VDEE.base.json")
	_ = os.WriteFile(cat, ffcetest.CatalogJSON(200), 0o600)
	good := filepath.Join(dir, "good.ffco")
	_ = os.WriteFile(good, ffcedit.BuildFFCO([]ffcedit.Row{{File: 0, ID: 1, Field: 1, Value: 9}}, 3), 0o600)
	bad := filepath.Join(dir, "bad.ffco")
	_ = os.WriteFile(bad, ffcedit.BuildFFCO([]ffcedit.Row{{File: 1, ID: 0, Field: 0x10, Value: 1}}, 3), 0o600)
	run := func(args ...string) (int, bool, string) {
		var out bytes.Buffer
		code, ok := cliMain(args, os.Stdin, &out)
		return code, ok, out.String()
	}
	if code, ok, out := run("-ffco-check", good, "-catalog", cat); !ok || code != 0 || out != "OK 1\n" {
		t.Fatal(code, ok, out)
	}
	if code, ok, out := run("-ffco-check", bad, "-catalog", cat); !ok || code != 1 || !strings.HasPrefix(out, "REFUSED: row 0") {
		t.Fatal(code, ok, out)
	}
	if code, ok, _ := run("-ffco-check", good); !ok || code != 2 {
		t.Fatal("no catalog", code)
	}
	if code, ok, _ := run("-ffco-check", good, "-catalog", cat, "extra"); !ok || code != 2 {
		t.Fatal("extra arg", code)
	}
	if _, ok, _ := run("backend"); ok {
		t.Fatal("server args taken as a command")
	}
	if _, ok, _ := run(); ok {
		t.Fatal("no args")
	}
}

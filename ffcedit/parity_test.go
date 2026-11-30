package ffcedit_test

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"testing"
	. "wwfc/ffcedit"
)

// TestParityWithConsole: ffcedit's verdict equals the console C code's (pn_ovl.c PnOvlCheck) on every synthetic
// vector in testdata/parity (see its README: the expected verdicts come from the C harness, not from Go).
func TestParityWithConsole(t *testing.T) {
	c, err := LoadCatalog("testdata/parity/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	ef, err := os.Open("testdata/parity/expected.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer ef.Close()
	for sc := bufio.NewScanner(ef); sc.Scan(); {
		f := strings.Fields(sc.Text())
		if len(f) != 2 || (f[1] != "OK" && f[1] != "REFUSED") {
			t.Fatalf("expected.txt: %q", sc.Text())
		}
		want[f[0]] = f[1]
	}
	of, err := os.Open("testdata/parity/overlays.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer of.Close()
	n, ok, mismatch := 0, 0, 0
	sc := bufio.NewScanner(of)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			t.Fatalf("overlays.txt: %q", sc.Text())
		}
		var rows []Row
		for _, r := range f[1:] {
			p := strings.Split(r, ":")
			if len(p) != 4 {
				t.Fatalf("%s: row %q", f[0], r)
			}
			var v [4]int64
			for i := range p {
				if v[i], err = strconv.ParseInt(p[i], 10, 64); err != nil {
					t.Fatalf("%s: row %q", f[0], r)
				}
			}
			rows = append(rows, Row{File: int(v[0]), Field: int(v[1]), ID: int(v[2]), Value: int32(v[3])})
		}
		exp, found := want[f[0]]
		if !found {
			t.Fatalf("%s: no expected verdict", f[0])
		}
		got := "OK"
		_, rerr := c.CheckFile(BuildFFCO(rows, 1))
		if rerr != nil {
			got = "REFUSED"
		}
		n++
		if exp == "OK" {
			ok++
		}
		if got != exp {
			mismatch++
			t.Errorf("%s: console %s, ffcedit %s (%v)", f[0], exp, got, rerr)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(want) || n < 300 || ok < 50 || n-ok < 50 {
		t.Fatalf("%d vectors (%d expected verdicts), %d OK: the set is incomplete", n, len(want), ok)
	}
	t.Logf("%d vectors (%d OK, %d REFUSED), %d mismatches", n, ok, n-ok, mismatch)
}

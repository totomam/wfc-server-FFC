package ffcboot

import (
	"bufio"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// TestParityWithStage0: Parse's verdict equals stage-0 v2's own C parser (FFC-DECOMP mods/net_stage0/hooks/stage0.c
// S0Check: header + record walk + parts, no signature) on every format-3 vector in testdata/parity. The expected
// verdicts come from the C harness, not from Go: FFC-DECOMP mods/net_stage0/test/server_parity.py OUT_DIR (good and
// hostile manifests: oversized records, wrong KEY records, unknown critical / non-critical types, 31-33 parts, both
// window edges, chunk sizes 0 / 1 / 16 / 17, entry points, 400 seeded byte flips). Regenerate after any S0Check change.
func TestParityWithStage0(t *testing.T) {
	want := map[string]string{}
	ef, err := os.Open("testdata/parity/expected.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer ef.Close()
	for sc := bufio.NewScanner(ef); sc.Scan(); {
		f := strings.Fields(sc.Text())
		if len(f) != 3 || (f[1] != "OK" && f[1] != "REFUSED") {
			t.Fatalf("expected.txt: %q", sc.Text())
		}
		want[f[0]] = f[1]
	}
	mf, err := os.Open("testdata/parity/manifests.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer mf.Close()
	n, ok := 0, 0
	sc := bufio.NewScanner(mf)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 {
			t.Fatalf("manifests.txt: %.60q", sc.Text())
		}
		m, err := hex.DecodeString(f[1])
		if err != nil {
			t.Fatalf("%s: %v", f[0], err)
		}
		exp, found := want[f[0]]
		if !found {
			t.Fatalf("%s: no expected verdict", f[0])
		}
		got := "OK"
		_, perr := Parse(m)
		if perr != nil {
			got = "REFUSED"
		}
		n++
		if exp == "OK" {
			ok++
		}
		if got != exp {
			t.Errorf("%s: stage-0 %s, server %s (%v)", f[0], exp, got, perr)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(want) || n < 300 || ok < 50 || n-ok < 50 {
		t.Fatalf("%d vectors (%d expected), %d OK: too few or unbalanced", n, len(want), ok)
	}
}

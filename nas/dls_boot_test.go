package nas

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDlsBoot(t *testing.T) {
	dir := t.TempDir()
	old := bootDir
	bootDir = dir
	defer func() { bootDir = old }()
	f := map[string][]byte{"rhgamecd": []byte("VDEE")}
	if got := dlsBoot("test", f); string(got) != "NONE" {
		t.Fatalf("missing: %q", got)
	}
	man := append([]byte("FFCM"), bytes.Repeat([]byte{1}, 200)...)
	if err := os.WriteFile(filepath.Join(dir, "VDEE.bin"), man, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := dlsBoot("test", f); !bytes.Equal(got, man) {
		t.Fatalf("manifest: %d bytes", len(got))
	}
	// Stage-0 v2 item 3: attr2 = hex of the first 8 SHA-512 bytes of the manifest this request gets -> "SAME".
	h := sha512.Sum512(man)
	have := hex.EncodeToString(h[:8])
	f2 := map[string][]byte{"rhgamecd": []byte("VDEE"), "attr2": []byte(have)}
	if got := dlsBoot("test", f2); string(got) != "SAME" {
		t.Fatalf("matching attr2: %q", got)
	}
	for _, a2 := range []string{"0000000000000000", strings.ToUpper(have), have[:15], have + "0", ""} {
		f2["attr2"] = []byte(a2)
		if got := dlsBoot("test", f2); !bytes.Equal(got, man) {
			t.Fatalf("attr2 %q: want the manifest, got %d bytes", a2, len(got))
		}
	}
	for i := 0; i < bootRepeatQuiet+3; i++ { // repeats past the quiet threshold still answer SAME
		f2["attr2"] = []byte(have)
		if got := dlsBoot("test", f2); string(got) != "SAME" {
			t.Fatalf("repeat %d: %q", i, got)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "VDEE.bin"), []byte("FFCPxxxx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := dlsBoot("test", f); string(got) != "NONE" {
		t.Fatalf("not a manifest: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "parts"), 0o755); err != nil {
		t.Fatal(err)
	}
	part := make([]byte, 40000)
	for i := range part {
		part[i] = byte(i * 7)
	}
	if err := os.WriteFile(filepath.Join(dir, "parts", "0123456789abcdef.bin"), part, 0o644); err != nil {
		t.Fatal(err)
	}
	q := func(c, h string) []byte {
		return dlsBootPart("test", map[string][]byte{"rhgamecd": []byte("VDEE"), "attr1": []byte("0"), "attr2": []byte(c), "attr3": []byte(h)})
	}
	if got := q("0", "0123456789abcdef"); !bytes.Equal(got, part[:16384]) {
		t.Fatal("chunk 0")
	}
	if got := q("2", "0123456789abcdef"); !bytes.Equal(got, part[32768:]) {
		t.Fatal("last chunk")
	}
	// stage-0 v2 (item 10): attr1 "k<KB>" = the part's chunk size
	qk := func(a1, c string) []byte {
		return dlsBootPart("test", map[string][]byte{"rhgamecd": []byte("VDEE"), "attr1": []byte(a1), "attr2": []byte(c), "attr3": []byte("0123456789abcdef")})
	}
	if got := qk("k4", "1"); !bytes.Equal(got, part[4096:8192]) {
		t.Fatal("k4 chunk 1")
	}
	if got := qk("k1", "39"); !bytes.Equal(got, part[39936:]) {
		t.Fatal("k1 last chunk")
	}
	if got := qk("k16", "2"); !bytes.Equal(got, part[32768:]) {
		t.Fatal("k16 last chunk")
	}
	for _, a := range []string{"k0", "k17", "k04", "k-1", "kx"} {
		if got := qk(a, "0"); string(got) != "NONE" {
			t.Fatalf("%s: %d bytes", a, len(got))
		}
	}
	if got := qk("k1", "40"); string(got) != "NONE" {
		t.Fatal("k1 past the end")
	}
	for _, c := range [][2]string{{"3", "0123456789abcdef"}, {"-1", "0123456789abcdef"}, {"0", "../../etc/passwd"}, {"0", "0123456789ABCDEF"}, {"x", "0123456789abcdef"}} {
		if got := q(c[0], c[1]); string(got) != "NONE" {
			t.Fatalf("%v: %q", c, got)
		}
	}
}

func TestBootLogHelpers(t *testing.T) {
	if got := bootPlayerTag(map[string][]byte{}); got != "-" {
		t.Fatal(got)
	}
	a := bootPlayerTag(map[string][]byte{"userid": []byte("1234567890123")})
	b := bootPlayerTag(map[string][]byte{"userid": []byte("1234567890123")})
	c := bootPlayerTag(map[string][]byte{"userid": []byte("1234567890124")})
	if len(a) != 8 || a != b || a == c || bytes.Contains([]byte(a), []byte("1234")) {
		t.Fatal(a, b, c)
	}
	for in, want := range map[string]string{"": "default", "default": "default", "blue": "blue", "../x": "(invalid)"} {
		if got := bootModeName(map[string][]byte{"attr1": []byte(in)}); got != want {
			t.Fatal(in, got)
		}
	}
	// a userid in the request must not change what is served
	dir := t.TempDir()
	old := bootDir
	bootDir = dir
	defer func() { bootDir = old }()
	man := append([]byte("FFCM"), bytes.Repeat([]byte{1}, 200)...)
	if err := os.WriteFile(filepath.Join(dir, "VDEE.bin"), man, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := dlsBoot("test", map[string][]byte{"rhgamecd": []byte("VDEE"), "userid": []byte("42")}); !bytes.Equal(got, man) {
		t.Fatal("served bytes changed")
	}
}

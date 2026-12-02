package nas

import (
	"bytes"
	"os"
	"path/filepath"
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

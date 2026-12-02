package nas

import (
	"bytes"
	"crypto/sha512"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"wwfc/ffcboot"
)

// bootTestManifest: a format 2 (stage-0 v1) or format 3 (v2) manifest with one data part img at addr (zero signature:
// the server never checks it).
func bootTestManifest(format byte, counter, addr uint32, img []byte) []byte {
	le := binary.LittleEndian
	h := sha512.Sum512(img)
	body := le.AppendUint32(nil, addr)
	body = le.AppendUint32(body, uint32(len(img)))
	body = le.AppendUint32(body, 0)
	if format == 3 {
		body = append(body, 0, 4, 0, 0) // role data, 4 KB chunks
	}
	body = append(body, h[:32]...)
	rec := le.AppendUint16(nil, 1)
	rec = le.AppendUint16(rec, 0)
	rec = le.AppendUint32(rec, uint32(len(body)))
	rec = append(rec, body...)
	m := append([]byte("FFCM"), format, 0)
	m = le.AppendUint16(m, 1)
	m = le.AppendUint32(m, counter)
	m = le.AppendUint32(m, uint32(48+len(rec)+64))
	m = append(m, "VDEE"...)
	m = le.AppendUint32(m, 1)          // abi_min
	m = le.AppendUint32(m, 0)          // entry
	m = le.AppendUint32(m, 0)          // flags
	m = le.AppendUint32(m, 0x12345678) // mode tag
	m = le.AppendUint32(m, 1)          // expires (primary class signs one)
	m = append(m, make([]byte, 8)...)  // floor_min, reserved
	m = append(m, rec...)
	return append(m, make([]byte, 64)...)
}

// Review of fddabab (2026-12-02), point 3: a format-3 manifest uploaded for mode "beta" alone leaves the default mode
// and every format-2 console untouched: the default manifest file, its parts and the mode list stay byte-identical, a
// request without a mode (or with mode "default", or any other mode) still gets the format-2 manifest and its parts,
// and only a request naming "beta" while it is listed gets the format-3 one.
func TestBootBetaFormat3LeavesDefault(t *testing.T) {
	boot, pkg := t.TempDir(), t.TempDir()
	oldB, oldP, oldFD, oldFM := bootDir, packageDir, ffcboot.Dir, ffcboot.ModeDir
	bootDir, packageDir, ffcboot.Dir, ffcboot.ModeDir = boot, pkg, boot, pkg
	defer func() { bootDir, packageDir, ffcboot.Dir, ffcboot.ModeDir = oldB, oldP, oldFD, oldFM }()

	img2 := bytes.Repeat([]byte{2}, 3000)
	man2 := bootTestManifest(2, 103, 0x021D7E00, img2)
	if _, err := ffcboot.Install("VDEE", "default", "Standard", man2, [][]byte{img2}, false); err != nil {
		t.Fatal("format 2 default:", err)
	}
	snap := func() map[string][]byte {
		out := map[string][]byte{}
		_ = filepath.Walk(boot, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				out[p], _ = os.ReadFile(p)
			}
			return nil
		})
		modes, _ := os.ReadFile(filepath.Join(pkg, "modes.tsv"))
		out["modes.tsv"] = modes
		return out
	}
	before := snap()
	f := func(mode string) map[string][]byte {
		return map[string][]byte{"rhgamecd": []byte("VDEE"), "attr1": []byte(mode)}
	}
	checkDefault := func(stage string) {
		t.Helper()
		for _, mode := range []string{"", "default", "gamma"} {
			if mode == "gamma" {
				if got := dlsBoot("test", f(mode)); string(got) != "NONE" {
					t.Fatalf("%s: unlisted mode %q got %d bytes", stage, mode, len(got))
				}
				continue
			}
			if got := dlsBoot("test", f(mode)); !bytes.Equal(got, man2) {
				t.Fatalf("%s: mode %q: not the format-2 manifest", stage, mode)
			}
		}
		m, _ := ffcboot.Parse(man2)
		part := dlsBootPart("test", map[string][]byte{"rhgamecd": []byte("VDEE"), "attr1": []byte("0"),
			"attr2": []byte("0"), "attr3": []byte(m.Parts[0].Name())})
		if !bytes.Equal(part, img2) {
			t.Fatalf("%s: v1 part fetch (16 KB chunks, attr1 = part index) changed", stage)
		}
	}
	checkDefault("before")

	img3 := bytes.Repeat([]byte{3}, 5000)
	man3 := bootTestManifest(3, 1, 0x021DBF00, img3)
	// unlisted upload (no display): nothing else changes, nobody is offered beta
	if _, err := ffcboot.Install("VDEE", "beta", "", man3, [][]byte{img3}, false); err != nil {
		t.Fatal("format 3 beta:", err)
	}
	after := snap()
	for p, b := range before {
		if !bytes.Equal(after[p], b) {
			t.Fatalf("unlisted beta upload changed %s", p)
		}
	}
	if len(after) != len(before)+2 { // VDEE.beta.bin + its part
		t.Fatalf("unlisted beta upload wrote %d files", len(after)-len(before))
	}
	if string(dlsModes("test", nil)) != "default\tStandard\n" {
		t.Fatalf("mode list: %q", dlsModes("test", nil))
	}
	if got := dlsBoot("test", f("beta")); string(got) != "NONE" {
		t.Fatal("unlisted beta served")
	}
	checkDefault("unlisted beta")

	// listed upload: only modes.tsv gains the beta row; default unchanged
	if _, err := ffcboot.Install("VDEE", "beta", "Beta", man3, nil, true); err != nil {
		t.Fatal("format 3 beta listed:", err)
	}
	after = snap()
	for p, b := range before {
		if p != "modes.tsv" && !bytes.Equal(after[p], b) {
			t.Fatalf("listed beta upload changed %s", p)
		}
	}
	if string(after["modes.tsv"]) != string(before["modes.tsv"])+"beta\tBeta\n" {
		t.Fatalf("modes.tsv: %q", after["modes.tsv"])
	}
	if got := dlsBoot("test", f("beta")); !bytes.Equal(got, man3) {
		t.Fatal("listed beta: not the format-3 manifest")
	}
	checkDefault("listed beta")
}

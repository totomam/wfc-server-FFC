package ffcboot

import (
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// Format 3 (stage-0 v2, FFC-DECOMP s206-stage0v2). testdata/v3_fixture.hex = tools/online_boot.py build output (zero
// signature): 4 parts (data 4 KB chunks, ITCM, SITES, EXT), mode "blue", one KEY set record, a label.
func TestParseV3Fixture(t *testing.T) {
	h, err := os.ReadFile("testdata/v3_fixture.hex")
	if err != nil {
		t.Fatal(err)
	}
	m, err := hex.DecodeString(strings.TrimSpace(string(h)))
	if err != nil {
		t.Fatal(err)
	}
	man, err := Parse(m)
	if err != nil {
		t.Fatal(err)
	}
	if man.Format != 3 || man.Counter != 7 || man.Label != "fixture" || man.KeyOps != 1 || len(man.Parts) != 4 {
		t.Fatalf("%+v", man)
	}
	p := man.Parts
	if p[0].Addr != 0x021DBF00 || p[0].Len != 10240 || p[0].Bss != 64 || p[0].ChunkKB != 4 || p[0].Chunk() != 4096 ||
		p[1].Addr != 0x01FFFD40 || p[1].Chunk() != 16384 || p[2].Role != 1 || p[3].Role != 2 {
		t.Fatalf("%+v", p)
	}
}

func part3(addr, n, bss uint32, role, ckb uint8, pad uint16) []byte {
	img := make([]byte, n)
	h := sha512.Sum512(img)
	b := binary.LittleEndian.AppendUint32(nil, addr)
	b = binary.LittleEndian.AppendUint32(b, n)
	b = binary.LittleEndian.AppendUint32(b, bss)
	b = append(b, role, ckb)
	b = binary.LittleEndian.AppendUint16(b, pad)
	return rec(1, append(b, h[:32]...))
}

func keyRec(op, slot byte, pad byte) []byte {
	b := []byte{op, slot, pad, 0, 0, 0, 0, 0}
	return rec(recKey, append(b, make([]byte, 32)...))
}

func critRec(t uint16, body []byte) []byte {
	r := rec(t, body)
	r[2] = 1
	return r
}

// mk3: format 3 header (key slot ks, flags @28).
func mk3(ks byte, flags uint32, recs ...[]byte) []byte {
	m := mkManifest(9, recs...)
	m[4], m[5] = 3, ks
	binary.LittleEndian.PutUint32(m[28:], flags)
	binary.LittleEndian.PutUint32(m[36:], 1)
	return m
}

func TestParseV3(t *testing.T) {
	good := part3(0x021DBF00, 100, 0, 0, 0, 0)
	ok := map[string][]byte{
		"basic":              mk3(0, 0, good),
		"key slot 3":         mk3(3, 0, good),
		"window top":         mk3(0, 0, part3(0x02210C00-200, 100, 100, 0, 16, 0)),
		"layout record 4":    mk3(0, 0, good, rec(4, make([]byte, 8))),
		"unknown non-crit":   mk3(0, 0, good, rec(77, []byte("x"))),
		"4 key ops":          mk3(1, 0, good, keyRec(2, 0, 0), keyRec(2, 2, 0), keyRec(1, 2, 0), keyRec(1, 3, 0)),
		"no parts (S0Check)": mk3(0, 0, rec(3, []byte("l"))), // stage-0 v2 accepts it (parity_test.go)
	}
	for n, m := range ok {
		if _, err := Parse(m); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	var parts32, parts33 [][]byte
	for i := uint32(0); i < 33; i++ {
		r := part3(0x021DBF00+i*0x100, 16, 0, 0, 0, 0)
		if i < 32 {
			parts32 = append(parts32, r)
		}
		parts33 = append(parts33, r)
	}
	if man, err := Parse(mk3(0, 0, parts32...)); err != nil || len(man.Parts) != 32 {
		t.Fatal("32 parts:", err)
	}
	var recs256 [][]byte
	recs256 = append(recs256, good)
	for len(recs256) < 257 {
		recs256 = append(recs256, rec(3, nil))
	}
	bad := map[string][]byte{
		"33 parts":            mk3(0, 0, parts33...),
		"257 records":         mk3(0, 0, recs256...),
		"key slot 4":          mk3(4, 0, good),
		"flags @28":           mk3(0, 1, good),
		"staging overlap":     mk3(0, 0, part3(0x021DBF00-4, 100, 0, 0, 0, 0)),
		"above window":        mk3(0, 0, part3(0x02210C00-50, 100, 0, 0, 0, 0)),
		"v1 PART length":      mk3(0, 0, partRec(0x021DBF00, make([]byte, 10))),
		"role 4":              mk3(0, 0, part3(0x021DBF00, 100, 0, 4, 0, 0)),
		"EARLY bss":           mk3(0, 0, good, part3(0x021E0000, 100, 4, 3, 0, 0)),
		"EARLY short":         mk3(0, 0, good, part3(0x021E0000, 12, 0, 3, 0, 0)),
		"EARLY > 36 KB":       mk3(0, 0, good, part3(0x021E0000, 0x9001, 0, 3, 0, 0)),
		"2 EARLY parts":       mk3(0, 0, good, part3(0x021E0000, 100, 0, 3, 0, 0), part3(0x021F0000, 100, 0, 3, 0, 0)),
		"2 SITES parts":       mk3(0, 0, good, part3(0x021E0000, 100, 0, 1, 0, 0), part3(0x021F0000, 100, 0, 1, 0, 0)),
		"2 EXT parts":         mk3(0, 0, good, part3(0x021E0000, 100, 0, 2, 0, 0), part3(0x021F0000, 100, 0, 2, 0, 0)),
		"chunk 17":            mk3(0, 0, part3(0x021DBF00, 100, 0, 0, 17, 0)),
		"pad":                 mk3(0, 0, part3(0x021DBF00, 100, 0, 0, 0, 1)),
		"KEY op 3":            mk3(1, 0, good, keyRec(3, 2, 0)),
		"KEY slot 4":          mk3(1, 0, good, keyRec(1, 4, 0)),
		"KEY pad":             mk3(1, 0, good, keyRec(1, 2, 1)),
		"KEY short":           mk3(1, 0, good, rec(recKey, make([]byte, 39))),
		"5 key ops":           mk3(1, 0, good, keyRec(2, 0, 0), keyRec(2, 2, 0), keyRec(1, 2, 0), keyRec(1, 3, 0), keyRec(1, 3, 0)),
		"critical unknown":    mk3(0, 0, good, critRec(77, []byte("x"))),
		"overlap":             mk3(0, 0, good, part3(0x021DBF00+50, 100, 0, 0, 0, 0)),
		"format 4":            func() []byte { m := mk3(0, 0, good); m[4] = 4; return m }(),
		"format 2 key slot 2": func() []byte { m := mkManifest(1, partRec(0x021D7E00, make([]byte, 8))); m[5] = 2; return m }(),
	}
	for n, m := range bad {
		if _, err := Parse(m); err == nil {
			t.Errorf("%s accepted", n)
		}
	}
	// format 2 keeps its own rules (v1 consoles): v1 window bottom still allowed, 9 parts refused
	if _, err := Parse(mkManifest(1, partRec(0x021D7E00, make([]byte, 8)))); err != nil {
		t.Fatal("format 2:", err)
	}
}

// Items 20-21 (FFC-DECOMP s206-stage0v2 session 2): testdata/v3_early_fixture.hex = tools/online_boot.py build output
// (zero signature): data part, SITES part with a self-repair site (module 0xFFFE), EARLY part (a 4 KB early set).
func TestParseV3EarlyFixture(t *testing.T) {
	h, err := os.ReadFile("testdata/v3_early_fixture.hex")
	if err != nil {
		t.Fatal(err)
	}
	m, err := hex.DecodeString(strings.TrimSpace(string(h)))
	if err != nil {
		t.Fatal(err)
	}
	man, err := Parse(m)
	if err != nil {
		t.Fatal(err)
	}
	if man.Counter != 8 || man.Label != "early fixture" || len(man.Parts) != 3 || man.Parts[1].Role != 1 ||
		man.Parts[2].Role != 3 || man.Parts[2].Len != 4280 {
		t.Fatalf("%+v", man)
	}
}

// Ops re-review 2026-12-03: a format-3 upload says that v1 consoles can't load it; a format-2 one does not.
func TestInstallFormat3Warns(t *testing.T) {
	setup(t)
	m := mk3(0, 0, part3(0x021DBF00, 1024, 0, 0, 0, 0))
	res, err := Install("VDEE", "", "", m, [][]byte{make([]byte, 1024)}, false)
	if err != nil || res.Format != 3 || res.Warning != WarnFormat3 {
		t.Fatalf("%+v %v", res, err)
	}
	code := []byte(strings.Repeat("c", 1000))
	res, err = Install("VDEE", "two", "", mkManifest(1, partRec(0x021D7E00, code)), [][]byte{code}, false)
	if err != nil || res.Format != 2 || res.Warning != "" {
		t.Fatalf("format 2: %+v %v", res, err)
	}
}

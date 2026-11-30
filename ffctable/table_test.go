package ffctable

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Build makes a valid FFCO v1 body with n rows.
func Build(n int, serial uint32) []byte {
	rows := make([]byte, 0, 8*n)
	for i := 0; i < n; i++ {
		rows = append(rows, byte(i&1), 3)
		rows = binary.LittleEndian.AppendUint16(rows, uint16(i))
		rows = binary.LittleEndian.AppendUint32(rows, uint32(100+i))
	}
	b := []byte("FFCO\x01\x00")
	b = binary.LittleEndian.AppendUint16(b, uint16(n))
	b = binary.LittleEndian.AppendUint32(b, serial)
	b = binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE(rows))
	return append(b, rows...)
}

func TestValidate(t *testing.T) {
	if n, s, _, err := Validate(Build(3, 9)); err != nil || n != 3 || s != 9 {
		t.Fatal(n, s, err)
	}
	if _, _, _, err := Validate(Build(2000, 1)); err != nil {
		t.Fatal("2000:", err)
	}
	mut := func(f func(b []byte) []byte) []byte { return f(Build(3, 1)) }
	cases := map[string][]byte{
		"magic":   mut(func(b []byte) []byte { b[0] = 'X'; return b }),
		"version": mut(func(b []byte) []byte { b[4] = 2; return b }),
		"crc":     mut(func(b []byte) []byte { b[20] ^= 1; return b }),
		"short":   mut(func(b []byte) []byte { return b[:len(b)-1] }),
		"long":    mut(func(b []byte) []byte { return append(b, 0) }),
		"file2":   nil,
		"n0":      Build(0, 1),
		"n2001":   Build(2001, 1),
		"tiny":    []byte("FFCO"),
	}
	r := Build(1, 1)
	r[16] = 2
	binary.LittleEndian.PutUint32(r[12:], crc32.ChecksumIEEE(r[16:]))
	cases["file2"] = r
	for k, b := range cases {
		if _, _, _, err := Validate(b); err == nil {
			t.Fatal("accepted:", k)
		}
	}
}

func TestInstallListFile(t *testing.T) {
	Dir = t.TempDir()
	p, _ := File("VDEE", "")
	if p != filepath.Join(Dir, "VDEE.ffco") {
		t.Fatal(p)
	}
	if p, _ := File("VDEE", "blue"); p != filepath.Join(Dir, "VDEE.blue.ffco") {
		t.Fatal(p)
	}
	if _, err := File("VDEE", "../x"); err == nil {
		t.Fatal("bad mode")
	}
	if _, err := Install("VDEE", "", Build(2, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := Install("VDEE", "blue", Build(3, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := Install("VDEE", "blue", []byte("junk")); err == nil {
		t.Fatal("junk")
	}
	l, err := List("VDEE")
	if err != nil || len(l) != 2 || l[0].Mode != "blue" || l[0].Rows != 3 || l[1].Mode != "default" || l[1].Bytes != 32 {
		t.Fatal(l, err)
	}
	if h, _ := filepath.Glob(filepath.Join(Dir, "history", "*")); len(h) == 0 {
		t.Fatal("history")
	}
	if _, err := Install("VDEE", "blue", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(Dir, "VDEE.blue.ffco")); err == nil {
		t.Fatal("not removed")
	}
	if l, _ := List("VDEE"); len(l) != 1 {
		t.Fatal(l)
	}
}

func TestInstallInHistory(t *testing.T) {
	dir := t.TempDir()
	old := Dir
	Dir = t.TempDir() // the In variants must not touch Dir
	defer func() { Dir = old }()
	r1, err := InstallIn(dir, "VDEE", "blue", Build(2, 5))
	if err != nil || !r1.HistoryOK || r1.Warning() != "" {
		t.Fatal(r1, err)
	}
	r2, err := InstallIn(dir, "VDEE", "blue", Build(3, 6)) // same second: gets a -2 suffix
	if err != nil || r1.History == r2.History {
		t.Fatal(r1, r2, err)
	}
	r3, err := InstallIn(dir, "VDEE", "blue", nil)
	if err != nil || !strings.HasSuffix(r3.History, ".removed") {
		t.Fatal(r3, err)
	}
	n1, n2, n3 := r1.History, r2.History, r3.History
	if _, err := InstallIn(dir, "VDEE", "", Build(1, 1)); err != nil {
		t.Fatal(err)
	}
	h, err := History(dir, "VDEE", "blue")
	if err != nil || len(h) != 3 || h[0].Name != n3 || !h[0].Removed || h[1].Name != n2 || h[1].Serial != 6 || h[2].Rows != 2 {
		t.Fatalf("%+v %v", h, err)
	}
	if b, err := ReadHistory(dir, "VDEE", "blue", n2); err != nil || len(b) != 16+24 {
		t.Fatal(err)
	}
	for _, bad := range []string{"../VDEE.ffco", "VDEE.ffco." + "1", n1 + "/x"} {
		if _, err := ReadHistory(dir, "VDEE", "blue", bad); err == nil {
			t.Fatal("read", bad)
		}
	}
	if l, _ := ListIn(dir, "VDEE"); len(l) != 1 || l[0].Mode != "default" {
		t.Fatal(l)
	}
	if e, _ := os.ReadDir(Dir); len(e) != 0 {
		t.Fatal("Dir touched")
	}
}

// TestHistoryFirst: the history copy exists before the live file changes; a failed history write still installs
// (with a warning, no path in the reason); a failed live write leaves no history entry behind.
func TestHistoryFirst(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "VDEE.ffco")
	var seen []string
	afterHistory = func() {
		h, _ := filepath.Glob(filepath.Join(dir, "history", "VDEE.ffco.*"))
		b, _ := os.ReadFile(live)
		seen = append(seen, fmt.Sprint(len(h), len(b)))
	}
	defer func() { afterHistory = nil }()
	if _, err := InstallIn(dir, "VDEE", "", Build(2, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallIn(dir, "VDEE", "", nil); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(seen) != "[1 0 2 32]" { // history entry there, live file still the old one (none / 2 rows)
		t.Fatal(seen)
	}
	afterHistory = nil

	// history dir unusable: the live file is still written, the result warns
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "history"), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := InstallIn(bad, "VDEE", "", Build(3, 2))
	if err != nil || res.HistoryOK || res.History != "" || res.HistoryErr == "" || res.Warning() == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Contains(res.HistoryErr, bad) {
		t.Fatal("path in the reason:", res.HistoryErr)
	}
	if b, _ := os.ReadFile(filepath.Join(bad, "VDEE.ffco")); len(b) != 16+24 {
		t.Fatal("live not written", len(b))
	}
	res, err = InstallIn(bad, "VDEE", "", nil)
	if err != nil || res.HistoryOK {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(bad, "VDEE.ffco")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("not removed")
	}

	// live write fails (a directory in the way): error, and the history entry is taken back
	d2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(d2, "VDEE.x.ffco", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallIn(d2, "VDEE", "x", Build(1, 1)); err == nil {
		t.Fatal("live write over a directory must fail")
	}
	if h, _ := History(d2, "VDEE", "x"); len(h) != 0 {
		t.Fatal("history entry left behind", h)
	}
}

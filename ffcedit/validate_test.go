package ffcedit_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	. "wwfc/ffcedit"
	"wwfc/ffcedit/ffcetest"
)

func synthCatalog(t *testing.T, pool int) *Catalog {
	t.Helper()
	c, err := ParseCatalog(ffcetest.CatalogJSON(pool))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func r0(id, field int, v int32) Row { return Row{0, id, field, v} }
func r1(id, field int, v int32) Row { return Row{1, id, field, v} }

func TestCheckRules(t *testing.T) {
	c := synthCatalog(t, 200)
	cases := []struct {
		name string
		rows []Row
		ok   bool
		want string
	}{
		{"hdr ok", []Row{r0(1, 0x01, 200)}, true, ""},
		{"range", []Row{r0(1, 0x01, 256)}, false, "out of range"},
		{"unknown field", []Row{r0(1, 0x6c, 1)}, false, "unknown field"},
		{"file 2", []Row{{2, 1, 1, 1}}, false, "file 2"},
		{"no record", []Row{r0(4, 0x01, 1)}, false, "does not exist"},
		{"no tail record", []Row{r0(0, 0x01, 1)}, false, "does not exist"},
		{"mem member", []Row{r0(1, 0x19, 30)}, true, ""},
		{"mem not member", []Row{r0(1, 0x19, 31)}, false, "not used by any species"},
		{"mref 0", []Row{r0(1, 0x16, 0)}, true, ""},
		{"mref std", []Row{r0(1, 0x60, 2)}, true, ""},
		{"mref nonstd", []Row{r0(1, 0x60, 3)}, false, "not a standard move"},
		{"move ok", []Row{r0(1, 0x21, 2)}, true, ""},
		{"move nonstd", []Row{r0(1, 0x21, 0)}, false, "not a standard move"},
		{"move slot beyond count", []Row{r0(1, 0x22, 1)}, false, "only 2 moves"},
		{"learn beyond count", []Row{r0(1, 0x2a, 1)}, false, "only 2 moves"},
		{"order ok", []Row{r0(1, 0x65, 2)}, true, ""},
		{"order above count", []Row{r0(1, 0x65, 3)}, false, "above the move count"},
		{"order slot beyond", []Row{r0(1, 0x66, 1)}, false, "only 2 moves"},
		{"rank_hp", []Row{r0(1, 0x4b, 999)}, true, ""},
		{"ally sup ok", []Row{r0(1, 0x30, -100)}, true, ""},
		{"enemy sup missing", []Row{r0(1, 0x34, 5)}, false, "no enemy support"},
		{"attack ok", []Row{r1(2, 0x09, 9999)}, true, ""},
		{"attack hit beyond", []Row{r1(1, 0x01, 1)}, false, "does not exist on attack"},
		{"attack nonstd", []Row{r1(3, 0x10, 1)}, false, "no standard layout"},
		{"attack missing", []Row{r1(4, 0x10, 1)}, false, "does not exist"},
		// structure
		{"struct grow needs move", []Row{r0(1, 0x69, 3)}, false, "added move slot 2 needs a move"},
		{"struct grow ok", []Row{r0(1, 0x69, 3), r0(1, 0x22, 2)}, true, ""},
		{"struct grow move nonstd", []Row{r0(1, 0x69, 3), r0(1, 0x22, 3)}, false, "not a standard move"},
		{"struct shrink ok", []Row{r0(2, 0x69, 1)}, true, ""},
		{"struct shrink then slot", []Row{r0(2, 0x69, 1), r0(2, 0x21, 1)}, false, "only 1 moves"},
		{"struct order uses final count", []Row{r0(2, 0x69, 2), r0(2, 0x64, 3)}, false, "above the move count 2"},
		{"struct add enemy", []Row{r0(1, 0x6b, 1), r0(1, 0x35, 50)}, true, ""},
		{"struct remove ally", []Row{r0(1, 0x6a, 0), r0(1, 0x30, 1)}, false, "no ally support"},
		{"struct last row wins", []Row{r0(1, 0x69, 5), r0(1, 0x69, 2)}, true, ""},
		{"struct count 0", []Row{r0(1, 0x69, 0)}, false, "out of range"},
		{"struct no record", []Row{r0(0, 0x69, 2)}, false, "does not exist"},
		// cross
		{"status ok", []Row{r0(1, 0x14, 0x12), r0(1, 0x17, 3)}, true, ""},
		{"status bad arg", []Row{r0(1, 0x14, 0x12), r0(1, 0x17, 4)}, false, "status id"},
		{"status base arg 0", []Row{r0(1, 0x14, 0x12)}, false, "status id"},
		{"arg alone fine", []Row{r0(1, 0x17, 999)}, true, ""},
		{"last row wins ability", []Row{r0(1, 0x14, 0x12), r0(1, 0x14, 3)}, true, ""},
		{"look partial", []Row{r0(1, 0x71, 2000+0x71)}, false, "appearance"},
		{"look not member", []Row{r0(1, 0x71, 7)}, false, "must equal one existing species"},
		{"look overridden row", []Row{r0(1, 0x71, 7), r0(1, 0x71, 1000*1+0x71)}, true, ""},
	}
	// whole look set of species 2 on creature 1 (incl. the signed i32 field)
	var look []Row
	for _, f := range LookFields() {
		v, _ := c.Rec(0, 2).Value(f)
		look = append(look, r0(1, f, int32(v)))
	}
	cases = append(cases, struct {
		name string
		rows []Row
		ok   bool
		want string
	}{"look full set", look, true, ""})
	for _, tc := range cases {
		errs := c.Check(tc.rows, false)
		if tc.ok != (len(errs) == 0) {
			t.Errorf("%s: ok=%v errs=%v", tc.name, tc.ok, errs)
			continue
		}
		if !tc.ok && !strings.Contains(errs[0].Reason, tc.want) {
			t.Errorf("%s: reason %q, want %q", tc.name, errs[0].Reason, tc.want)
		}
	}
}

func TestPoolBudget(t *testing.T) {
	// c=3 on a record with base ally support: 36 + 2*8 + 4 = 56; adding the enemy support: +4 = 60
	rows := []Row{r0(1, 0x69, 3), r0(1, 0x22, 1), r0(1, 0x6b, 1)}
	if errs := synthCatalog(t, 60).Check(rows, false); len(errs) != 0 {
		t.Fatal(errs)
	}
	errs := synthCatalog(t, 59).Check(rows, false)
	if len(errs) != 1 || !strings.Contains(errs[0].Reason, "tail pool") {
		t.Fatal(errs)
	}
	// two records: 56 + (c=1 on record 2: 36 + 8 + 4 = 48)
	rows = []Row{r0(1, 0x69, 3), r0(1, 0x22, 1), r0(2, 0x69, 1)}
	if errs := synthCatalog(t, 104).Check(rows, false); len(errs) != 0 {
		t.Fatal(errs)
	}
	if errs := synthCatalog(t, 103).Check(rows, false); len(errs) != 1 || errs[0].Row != 2 {
		t.Fatal(errs)
	}
}

func TestCheckAllCollects(t *testing.T) {
	c := synthCatalog(t, 200)
	errs := c.Check([]Row{r0(1, 0x01, 999), r0(1, 0x01, 3), r0(1, 0x22, 1), r0(1, 0x34, 1)}, true)
	if len(errs) != 3 || errs[0].Row != 0 || errs[1].Row != 2 || errs[2].Row != 3 {
		t.Fatal(errs)
	}
	if errs := c.Check(nil, true); len(errs) != 1 || errs[0].Row != -1 {
		t.Fatal(errs)
	}
}

func TestFFCORoundTripAndForm(t *testing.T) {
	c := synthCatalog(t, 200)
	rows := []Row{r1(2, 0x09, 5), r0(1, 0x01, 3), r0(1, 0x30, -7)}
	SortRows(rows)
	if rows[0].File != 0 || rows[0].Field != 0x01 || rows[2].File != 1 {
		t.Fatal(rows)
	}
	b := BuildFFCO(rows, 42)
	got, serial, _, err := ParseFFCO(b)
	if err != nil || serial != 42 || len(got) != 3 || got[1].Value != -7 {
		t.Fatal(got, serial, err)
	}
	if n, err := c.CheckFile(b); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	bad := map[string][]byte{
		"magic":   append([]byte("XFCO"), b[4:]...),
		"version": append(append([]byte{}, b[:4]...), append([]byte{2}, b[5:]...)...),
		"length":  b[:len(b)-1],
		"crc":     append(append([]byte{}, b[:len(b)-1]...), b[len(b)-1]^1),
		"n0":      BuildFFCO(nil, 1),
	}
	for k, x := range bad {
		if _, err := c.CheckFile(x); err == nil || err.Row != -1 {
			t.Errorf("%s: %v", k, err)
		}
	}
}

func TestParseCatalogRefusesOtherSchema(t *testing.T) {
	var m map[string]any
	_ = json.Unmarshal(ffcetest.CatalogJSON(10), &m)
	m["kinds"].(map[string]any)["0:1"] = "FK_MEM"
	b, _ := json.Marshal(m)
	if _, err := ParseCatalog(b); err == nil {
		t.Fatal("kind mismatch accepted")
	}
	_ = json.Unmarshal(ffcetest.CatalogJSON(10), &m)
	m["fields"].(map[string]any)["0"].(map[string]any)["1"].(map[string]any)["max"] = 300
	b, _ = json.Marshal(m)
	if _, err := ParseCatalog(b); err == nil {
		t.Fatal("range mismatch accepted")
	}
}

func TestCheckMain(t *testing.T) {
	dir := t.TempDir()
	cat := filepath.Join(dir, "VDEE.base.json")
	_ = os.WriteFile(cat, ffcetest.CatalogJSON(200), 0o600)
	good := filepath.Join(dir, "good.ffco")
	_ = os.WriteFile(good, BuildFFCO([]Row{r0(1, 0x01, 3)}, 1), 0o600)
	badf := filepath.Join(dir, "bad.ffco")
	_ = os.WriteFile(badf, BuildFFCO([]Row{r0(1, 0x01, 3), r0(1, 0x34, 1)}, 1), 0o600)
	var out bytes.Buffer
	if code := CheckMain(good, cat, &out); code != 0 || out.String() != "OK 1\n" {
		t.Fatal(code, out.String())
	}
	out.Reset()
	if code := CheckMain(badf, cat, &out); code != 1 || !strings.HasPrefix(out.String(), "REFUSED: row 1 ") {
		t.Fatal(code, out.String())
	}
	out.Reset()
	if code := CheckMain(good, "", &out); code != 2 {
		t.Fatal(code)
	}
	if code := CheckMain(filepath.Join(dir, "nope"), cat, &out); code != 2 {
		t.Fatal(code)
	}
}

func TestCatalogModesAndLoader(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"VDEE.base.json", "VDEE.blue.base.json", "VDEE.x.y.base.json", "other.json"} {
		_ = os.WriteFile(filepath.Join(dir, n), ffcetest.CatalogJSON(1), 0o600)
	}
	if m := CatalogModes(dir, "VDEE"); strings.Join(m, ",") != "default,blue" {
		t.Fatal(m)
	}
	var l Loader
	c1, err := l.Load(dir, "VDEE", "blue")
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := l.Load(dir, "VDEE", "blue")
	if c1 != c2 {
		t.Fatal("not cached")
	}
	if _, err := l.Load(dir, "VDEE", "red"); err != ErrNoCatalog {
		t.Fatal(err)
	}
	if _, err := l.Load(dir, "VDEE", "../x"); err == nil {
		t.Fatal("bad mode")
	}
}

func TestCheckServed(t *testing.T) {
	boot := t.TempDir()
	sum, err := ffcetest.WritePackage(boot, "VDEE", "", []byte("synthetic table"))
	if err != nil {
		t.Fatal(err)
	}
	c := synthCatalog(t, 1)
	if err := c.CheckServed(boot, ""); !errors.Is(err, ErrOtherPackage) {
		t.Fatal(err)
	}
	c.Table.SHA256 = sum
	if err := c.CheckServed(boot, "default"); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckServed(boot, "blue"); err == nil || !strings.Contains(err.Error(), "no package manifest") {
		t.Fatal(err)
	}
}

// Review 2026-12-01: package 100 serves the same table bytes as 103 but with the older overlay schema; a catalog for
// 103 must not be used while 100 (or any lower counter) is served, and must be for 103 and later re-signs.
func TestCheckServedCounter(t *testing.T) {
	for _, tc := range []struct {
		served uint32
		ok     bool
	}{{100, false}, {102, false}, {103, true}, {104, true}} {
		boot := t.TempDir()
		sum, err := ffcetest.WritePackageCounter(boot, "VDEE", "", []byte("synthetic table"), tc.served)
		if err != nil {
			t.Fatal(err)
		}
		c := synthCatalog(t, 1)
		c.Table.SHA256 = sum
		c.Package.Counter = 103
		err = c.CheckServed(boot, "")
		if tc.ok && err != nil {
			t.Fatalf("served %d: %v", tc.served, err)
		}
		if !tc.ok && !errors.Is(err, ErrOtherPackage) {
			t.Fatalf("served %d with a 103 catalog: want ErrOtherPackage, got %v", tc.served, err)
		}
	}
}

// s204-ai: a catalog made for the 46 KB layout (7,688 B tails) is capped to package 103's pool after the AI cut.
func TestCatalogTailPoolCapped(t *testing.T) {
	if c := synthCatalog(t, 7688); c.Package.TailPoolBytes != MaxTailPoolBytes {
		t.Fatalf("tail pool %d, want the cap %d", c.Package.TailPoolBytes, MaxTailPoolBytes)
	}
	if c := synthCatalog(t, 150); c.Package.TailPoolBytes != 150 {
		t.Fatalf("a smaller pool changed: %d", c.Package.TailPoolBytes)
	}
}

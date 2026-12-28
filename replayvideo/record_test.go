package replayvideo

import (
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

const recName = "20261227-120000_1900000001_999000001.jsonl.gz"

func frame(id uint32, rest ...byte) string {
	b := []byte{1, 0, 0, 0}
	b = binary.LittleEndian.AppendUint32(b, id)
	b = append(b, rest...)
	binary.LittleEndian.PutUint16(b[2:], uint16(len(b)))
	return hex.EncodeToString(b)
}

func teamFrame(side byte, name string) string {
	b := []byte{side, 0, 0, 0}
	for _, u := range utf16.Encode([]rune(name)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return frame(idTeam, append(b, 0, 0)...)
}

func u32(v byte) []byte { return []byte{v, 0, 0, 0} }

// battle writes the messages of a battle in which leg plays side 1-leg.
func battle(t float64, end bool) (out []string) {
	msg := func(at float64, leg int, h string) {
		out = append(out, fmt.Sprintf(`{"t":%g,"from":%d,"rel":true,"kind":1,"hex":"%s"}`, at, leg, h))
	}
	msg(t, 0, frame(idSetup, u32(1)...))
	msg(t+10.5, 1, frame(idSetup, u32(0)...))
	msg(t+500, 0, frame(idAttack, u32(1)...))
	msg(t+900, 1, frame(idMove, u32(0)...))
	if end {
		msg(t+1500.5, 0, frame(idEnd, u32(0)...))
	}
	return out
}

func writeRecord(t *testing.T, dir, name string, lines ...string) {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	fmt.Fprintln(z, `{"summary":{"start":"2026-12-27T12:00:00.5Z","duration_s":60.25,"end_reason":"closed","legs":[{"pid":1900000001,"region":"US","role":"connected","rtt_samples":3},{"pid":999000001,"region":"JP","role":"bot"}]}}`)
	for _, l := range lines {
		fmt.Fprintln(z, l)
	}
	fmt.Fprintln(z, `{"leg":0,"series":"rtt_ms","points":[[1,2]]}`)
	if err := errors.Join(z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
}

func session(t *testing.T, dir, name string) {
	lines := []string{`{"t":1,"from":0,"rel":true,"kind":2,"hex":"01000000"}`,
		`{"t":100,"from":0,"rel":true,"kind":1,"hex":"` + teamFrame(0, "Rex\u202e<b>") + `"}`,
		`{"t":101,"from":1,"rel":true,"kind":1,"hex":"` + teamFrame(1, "りゅう") + `"}`}
	lines = append(lines, battle(1000, true)...)
	lines = append(lines, battle(5000, false)...)
	// a message that waited for an earlier lost one belongs where it arrived
	lines = append(lines, `{"t":5600,"from":1,"rel":true,"kind":1,"hex":"`+frame(idAttack, 0, 0, 0, 0)+`","hold_ms":300}`)
	writeRecord(t, dir, name, lines...)
}

func TestRecord(t *testing.T) {
	dir := t.TempDir()
	session(t, dir, recName)
	r, err := Load(dir, recName)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Battles) != 2 {
		t.Fatalf("%+v", r.Battles)
	}
	a, b := r.Battles[0], r.Battles[1]
	if a.Index != 1 || a.StartMs != 1000 || a.EndMs != 2500 || *a.SideLegs != [2]int{1, 0} || !a.CanRender() || a.Names() != [2]string{"Rex<b>", "りゅう"} {
		t.Errorf("first: %+v %v", a, a.Names())
	}
	if b.Index != 2 || b.StartMs != 5000 || b.EndMs != 5900 || !b.CanRender() {
		t.Errorf("second: %+v", b)
	}
}

func TestRecordNamesAndDamage(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"", "..", "../" + recName, "/etc/passwd", "20261227-120000_1_2.jsonl", "20261227-120000_1_2_3.jsonl.gz", recName + "/x", "x" + recName} {
		if _, err := Load(dir, n); err == nil {
			t.Error("loaded", n)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, recName), []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, recName); !errors.Is(err, errRecord) {
		t.Error(err)
	}
	for _, l := range []string{`{"t":`, `[1]`} {
		writeRecord(t, dir, recName, l)
		if _, err := Load(dir, recName); err == nil {
			t.Error("read", l)
		}
	}
	writeRecord(t, dir, recName, `{"t":1,"from":0,"kind":1,"hex":"zz"}`, `{"t":2,"from":0,"kind":1,"hex":"01000300"}`, `{"t":3,"from":7,"kind":1,"hex":"00"}`)
	if r, err := Load(dir, recName); err != nil || len(r.Battles) != 0 {
		t.Error(r, err)
	}
}

func TestBattles(t *testing.T) {
	dir := t.TempDir()
	session(t, dir, recName)
	session(t, dir, "20261228-120000_1900000005_1900000001.jsonl.gz")
	session(t, dir, "20261229-120000_1900000005_1900000006.jsonl.gz") // two others
	if err := os.WriteFile(filepath.Join(dir, "20261230-120000_1900000001_1900000006.jsonl.gz"), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	isBot := func(p uint32) bool { return p >= 999000000 && p <= 999099999 }
	es, skipped, err := Battles(dir, map[uint32]bool{1900000001: true}, 10, true, isBot)
	if err != nil || skipped || len(es) != 4 {
		t.Fatal(es, err)
	}
	if es[0].Record[:8] != "20261228" || es[0].Battle != 2 || es[0].Mine != 1 || es[0].Bot || es[3].Battle != 1 || es[3].Mine != 0 || !es[3].Bot {
		t.Errorf("%+v", es)
	}
	if es[0].View != 1 || es[0].Regions != [2]string{"US", "JP"} {
		t.Errorf("%+v", es[0])
	}
	// the second player of the test records is on the Japanese version; as the bot it does not count
	if es, skipped, _ := Battles(dir, map[uint32]bool{1900000005: true}, 10, false, isBot); len(es) != 0 && !skipped {
		t.Error(es, skipped)
	}
	if es, skipped, _ := Battles(dir, map[uint32]bool{1900000001: true}, 10, false, isBot); len(es) != 2 || !es[0].Bot || !skipped {
		t.Error("without JP:", es, skipped)
	}
	if es, _, _ := Battles(dir, map[uint32]bool{1900000001: true}, 3, true, isBot); len(es) != 3 {
		t.Error("limit", len(es))
	}
	if es, _, err := Battles(filepath.Join(dir, "none"), map[uint32]bool{1: true}, 3, true, isBot); err != nil || es != nil {
		t.Error(es, err)
	}
}

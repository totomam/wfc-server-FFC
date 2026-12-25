package nas

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"testing"
	"unicode/utf16"
)

// Red team 2026-12-14 S4, batch 37: the reporter's console sets BOTH names in its report, so a modified console could
// put any text (bidi overrides, abuse) in its opponent's public name. The stored row now has each player's own name
// from their GP login; the opponent's name from the report is never used, and every name is cleaned.
func TestResultNamesComeFromEachPlayer(t *testing.T) {
	f := goldenFields(t)
	raw := append(append([]byte{}, f["attr1"]...), f["attr2"]...)
	// The reporter (aid 0, pid ...101) writes a forged opponent name into slot 1.
	forged := utf16.Encode([]rune("\u202eSCAM.exe"))
	p := raw[resultHdrLen+resultPlayerLen : resultHdrLen+resultPlayerLen+18]
	for i := range p {
		p[i] = 0
	}
	for i, c := range forged[:9] {
		binary.LittleEndian.PutUint16(p[i*2:], c)
	}
	binary.LittleEndian.PutUint32(raw[resultCrcOfs:], crc32.ChecksumIEEE(raw[:resultCrcOfs]))

	for _, tc := range []struct {
		names        map[uint32]string
		wantA, wantB string
	}{
		{map[uint32]string{1000000101: "Alice\u202e", 1000000202: "Bob"}, "Alice", "Bob"}, // both from GP logins
		{nil, "ALICE", ""}, // unknown: the reporter keeps its own name, the opponent gets none
	} {
		fake := &fakeResultDB{owners: map[uint32]uint64{1000000101: 4242, 1000000202: 777}, names: tc.names}
		old := resultDB
		resultDB = fake
		out := dlsResult(context.Background(), "t", map[string][]byte{"attr1": raw[:96], "attr2": raw[96:], "userid": f["userid"], "token": f["token"]})
		resultDB = old
		if len(fake.stored) != 1 {
			t.Fatalf("not stored: %q", out)
		}
		if m := fake.stored[0]; m.NameA != tc.wantA || m.NameB != tc.wantB {
			t.Fatalf("names %q / %q, want %q / %q", m.NameA, m.NameB, tc.wantA, tc.wantB)
		}
	}
}

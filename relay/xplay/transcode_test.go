package xplay

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// putUTF16 writes an ASCII string as UTF-16LE into b (no terminator written; caller leaves room).
func putUTF16(b []byte, s string) {
	for i, r := range []byte(s) {
		binary.LittleEndian.PutUint16(b[i*2:], uint16(r))
	}
}

// buildUS makes a message body of the US size for id, filled with a nonzero pattern.
func buildUS(id uint32, idx uint32) []byte {
	n, _ := MessageSize(id, US)
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i%251)+1) | 1
	}
	binary.LittleEndian.PutUint32(b[0:4], id)
	binary.LittleEndian.PutUint32(b[4:8], idx)
	if id == msgD1 {
		binary.LittleEndian.PutUint32(b[n-4:], 0) // the game always sends 0
	}
	if id == msgD1 {
		clear(b[len(b)-8:]) // the game sends 0 in both last words
	}
	return b
}

func TestSizesMatchLayouts(t *testing.T) {
	cases := []struct {
		id     uint32
		jp, us int
	}{
		{msgTeam, 624, 728}, {msgD1, 104, 120}, {msg13e, 112, 128}, {msgFa, 100, 116},
	}
	for _, c := range cases {
		if n, _ := MessageSize(c.id, JP); n != c.jp {
			t.Errorf("%#x JP size %d, want %d", c.id, n, c.jp)
		}
		if n, _ := MessageSize(c.id, US); n != c.us {
			t.Errorf("%#x US size %d, want %d", c.id, n, c.us)
		}
	}
}

func TestTeamPacketTranscode(t *testing.T) {
	src := buildUS(msgTeam, 3)
	// w14 sits at the start of the common(0x84) block: US wire 0x1c -> JP wire 0x14.
	binary.LittleEndian.PutUint32(src[0x1c:], 0xA1B2C3D4)

	jp, ok := TranscodeMessage(src, US, JP)
	if !ok {
		t.Fatal("dropped a valid team packet")
	}
	if len(jp) != 624 {
		t.Fatalf("JP size %d", len(jp))
	}
	if binary.LittleEndian.Uint32(jp[0:4]) != msgTeam || binary.LittleEndian.Uint32(jp[4:8]) != 3 {
		t.Fatal("id/idx not preserved")
	}
	if got := binary.LittleEndian.Uint32(jp[0x14:]); got != 0xA1B2C3D4 {
		t.Fatalf("w14 did not move to the JP offset: %#x", got)
	}
	// Round-trip the common fields: US->JP->US restores the non-text bytes.
	back, ok := TranscodeMessage(jp, JP, US)
	if !ok || len(back) != 728 {
		t.Fatalf("reverse transcode failed: ok=%v len=%d", ok, len(back))
	}
	if binary.LittleEndian.Uint32(back[0x1c:]) != 0xA1B2C3D4 {
		t.Fatal("w14 not preserved round-trip")
	}
}

func TestOtherMessagesTranscode(t *testing.T) {
	for _, id := range []uint32{msgD1, msg13e, msgFa} {
		src := buildUS(id, 1)
		jpSize, _ := MessageSize(id, JP)
		jp, ok := TranscodeMessage(src, US, JP)
		if !ok {
			t.Fatalf("%#x: dropped", id)
		}
		if len(jp) != jpSize {
			t.Fatalf("%#x: JP size %d, want %d", id, len(jp), jpSize)
		}
		if binary.LittleEndian.Uint32(jp[0:4]) != id {
			t.Fatalf("%#x: id not preserved", id)
		}
		// The leading common bytes (before the record) are identical in both games.
		if !bytes.Equal(jp[0:0x10], src[0:0x10]) {
			t.Fatalf("%#x: leading common bytes changed", id)
		}
	}
}

func TestNicknameTruncation(t *testing.T) {
	// A 16-char US nickname must become 8 chars + NUL in JP. In 0x100d1 the record starts at 0x10,
	// its text (nickname) at 0x10+0x30 = 0x40.
	src := buildUS(msgD1, 0)
	const nickOff = 0x10 + 0x30
	for i := 0; i < 17*2; i++ { // clear the 34-byte US nickname field first
		src[nickOff+i] = 0
	}
	putUTF16(src[nickOff:], "ABCDEFGHIJKLMNOP") // 16 chars

	jp, ok := TranscodeMessage(src, US, JP)
	if !ok {
		t.Fatal("dropped")
	}
	// JP nickname field is 9 halfwords at the same 0x40 offset: 8 chars + NUL.
	got := jp[nickOff : nickOff+9*2]
	want := make([]byte, 9*2)
	putUTF16(want, "ABCDEFGH") // first 8 chars, 9th halfword stays NUL
	if !bytes.Equal(got, want) {
		t.Fatalf("nickname not truncated to 8+NUL: %v", got)
	}
}

func TestConvTextStopsAtNul(t *testing.T) {
	src := make([]byte, 17*2)
	putUTF16(src, "Hi") // "Hi\0..."
	dst := make([]byte, 9*2)
	for i := range dst {
		dst[i] = 0xff // ensure convText zeroes the tail
	}
	// reset dst to zero as a fresh buffer would be
	for i := range dst {
		dst[i] = 0
	}
	convText(dst, src, 17, 9)
	want := make([]byte, 9*2)
	putUTF16(want, "Hi")
	if !bytes.Equal(dst, want) {
		t.Fatalf("convText = %v, want %v", dst, want)
	}
}

func TestNameSetup0x100ba(t *testing.T) {
	mk := func(name string) []byte {
		b := make([]byte, 52)
		binary.LittleEndian.PutUint32(b[0:4], msgName)
		copy(b[0x0c:], name)
		return b
	}
	// US->JP shortens to 4 chars.
	out, ok := TranscodeMessage(mk("Maximilian"), US, JP)
	if !ok {
		t.Fatal("dropped 0x100ba")
	}
	name := out[0x0c : 0x0c+24]
	if string(name[:4]) != "Maxi" || name[4] != 0 {
		t.Fatalf("name not cut to 4 chars: %q", name)
	}
	// JP->US passes through unchanged.
	in := mk("あいう")
	out2, ok := TranscodeMessage(in, JP, US)
	if !ok || !bytes.Equal(out2, in) {
		t.Fatal("JP->US 0x100ba should pass through unchanged")
	}
}

func TestTruncUTF8Boundary(t *testing.T) {
	// 4 multi-byte chars (each 3 bytes) then more: must keep exactly 4 chars, NUL after.
	field := make([]byte, 24)
	s := "ああああい" // 5 kana, 3 bytes each
	copy(field, s)
	truncUTF8(field, 4)
	if string(field[:12]) != "ああああ" || field[12] != 0 {
		t.Fatalf("UTF-8 truncation wrong: %q", field)
	}
}

func TestDropAndPassthrough(t *testing.T) {
	// Out-of-range team index -> drop.
	if _, ok := TranscodeMessage(buildUS(msgTeam, 5), US, JP); ok {
		t.Fatal("idx=5 should drop")
	}
	// Known id, wrong size -> drop.
	if _, ok := TranscodeMessage(buildUS(msgD1, 0)[:50], US, JP); ok {
		t.Fatal("short known message should drop")
	}
	// Unknown id -> passthrough unchanged.
	unk := make([]byte, 40)
	binary.LittleEndian.PutUint32(unk[0:4], 0x12345)
	for i := 8; i < len(unk); i++ {
		unk[i] = byte(i)
	}
	out, ok := TranscodeMessage(unk, US, JP)
	if !ok || !bytes.Equal(out, unk) {
		t.Fatal("unknown id should pass through unchanged")
	}
	// Same region (batch 82): checked, and a valid message keeps every byte (its text fields already end in NUL).
	same := make([]byte, len(buildUS(msgTeam, 2))) // text fields all NUL, like a real message
	copy(same, buildUS(msgTeam, 2)[:8])
	for i := 0x30; i < 0x40; i++ {
		same[i] = 0xAB // some non-text payload that must survive as sent
	}
	if out, ok := TranscodeMessage(same, US, US); !ok || !bytes.Equal(out, same) {
		t.Fatal("a valid same-region message must pass unchanged")
	}
	// Text fields with no NUL get one (only their last halfword changes), and doing it twice changes nothing more.
	raw := buildUS(msgTeam, 2)
	out1, ok := TranscodeMessage(raw, US, US)
	if !ok || len(out1) != len(raw) {
		t.Fatal("same-region message refused or resized")
	}
	if out2, _ := TranscodeMessage(out1, US, US); !bytes.Equal(out1, out2) {
		t.Fatal("NUL-termination is not stable")
	}
	diff := 0
	for i := range raw {
		if raw[i] != out1[i] {
			diff++
		}
	}
	if diff == 0 || diff > 2*16 {
		t.Fatalf("%d bytes changed; want only text-field endings", diff)
	}
	if _, ok := TranscodeMessage(buildUS(msgTeam, 9), US, US); ok {
		t.Fatal("same-region 0x100b4 with an out-of-range index must be refused (SEC-175)")
	}
	if _, ok := TranscodeMessage(buildUS(msgD1, 0)[:50], US, US); ok {
		t.Fatal("same-region short known message must be refused")
	}
}

// Batch 92: a 0x100d1 whose fixed last word is not 0 is refused for every region pair.
func TestFixedWordRefused(t *testing.T) {
	for _, reg := range []Region{US, JP} {
		n, _ := MessageSize(msgD1, reg)
		for _, to := range []Region{US, JP} {
			for off := n - 4; off < n; off++ {
				b := make([]byte, n)
				binary.LittleEndian.PutUint32(b, msgD1)
				if _, ok := TranscodeMessage(b, reg, to); !ok {
					t.Fatalf("%v->%v: a stock message was refused", reg, to)
				}
				b[off] = 1
				if _, ok := TranscodeMessage(b, reg, to); ok {
					t.Fatalf("%v->%v: byte %#x set and still forwarded", reg, to, off)
				}
			}
		}
	}
}

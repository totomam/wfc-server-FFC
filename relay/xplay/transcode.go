package xplay

import (
	"bytes"
	"encoding/binary"
)

// Cross-region transcoder for the battle messages whose on-the-wire layout differs between the US (VDEE)
// and JP (VDEJ) games. Both run the same code compiled with shorter text arrays in JP, so each differing
// message is re-laid field by field into the target region's layout; every other message is identical in
// both games and passes through untouched. Layouts and the text rule come from the retired JP cross-play
// patch (FFC-DECOMP mods/xplay_jp: xplay_core.c + README), which ran these exact conversions live.
//
// A reassembled message body is [u32 id][u32 side-or-idx][payload], little-endian; offsets below include
// those 8 bytes. Field vocabulary:
//
//	common(n)   n bytes identical in both games (copied through)
//	pad(n)      n bytes of zero padding
//	text(j,u)   UTF-16 text: j halfwords in JP, u in US, NUL included
//	record      one vivosaur record (0x50 JP / 0x60 US): common(0x30) text(9,17) pad(2) common(0x0c)

type Region int

const (
	US Region = iota
	JP
)

// Message ids whose layout differs US<->JP.
const (
	msgTeam = 0x100b4 // battle-start team; its second word is an entry index (SEC-175: clamp 0..4)
	msgD1   = 0x100d1
	msg13e  = 0x1013e
	msgFa   = 0x100fa
	msgName = 0x100ba // same size in both games; US->JP shortens the sender name
)

type segKind int

const (
	kCommon segKind = iota
	kPad
	kText
)

type seg struct {
	kind         segKind
	n            int // common/pad byte count
	jHalf, uHalf int // text halfword counts
}

func common(n int) seg  { return seg{kind: kCommon, n: n} }
func pad(n int) seg     { return seg{kind: kPad, n: n} }
func text(j, u int) seg { return seg{kind: kText, jHalf: j, uHalf: u} }

func (s seg) half(r Region) int {
	if r == JP {
		return s.jHalf
	}
	return s.uHalf
}

// size is the bytes this segment occupies in region r.
func (s seg) size(r Region) int {
	if s.kind == kText {
		return s.half(r) * 2
	}
	return s.n
}

// recordSegs is the per-vivosaur record R (0x50 JP / 0x60 US).
var recordSegs = []seg{common(0x30), text(9, 17), pad(2), common(0x0c)}

func withRecords(prefix, suffix []seg, nRecords int) []seg {
	out := append([]seg{}, prefix...)
	for i := 0; i < nRecords; i++ {
		out = append(out, recordSegs...)
	}
	return append(out, suffix...)
}

type spec struct {
	clampIdx bool
	segs     []seg
}

var specs = map[uint32]spec{
	// C 8 | S 5/9 | Z 2 | C 0x84 | C 4 | S 13/21 | Z 2 | C 4 | C 0x14 | C 0x10 | R x5  (624/728)
	msgTeam: {clampIdx: true, segs: withRecords(
		[]seg{common(8), text(5, 9), pad(2), common(0x84), common(4), text(13, 21), pad(2), common(4), common(0x14), common(0x10)},
		nil, 5)},
	msgD1:  {segs: withRecords([]seg{common(0x10)}, []seg{common(0x08)}, 1)}, // 104/120
	msg13e: {segs: withRecords([]seg{common(0x18)}, []seg{common(0x08)}, 1)}, // 112/128
	msgFa:  {segs: withRecords([]seg{common(0x14)}, nil, 1)},                 // 100/116
}

func sizeOf(segs []seg, r Region) int {
	n := 0
	for _, s := range segs {
		n += s.size(r)
	}
	return n
}

// convText copies a UTF-16 text field with the patch's rule: at most dstHalf-1 characters, stopping at the
// first NUL, zero-filling the rest so the result always ends in NUL. dst is a fresh (zeroed) slice.
func convText(dst, src []byte, srcHalf, dstHalf int) {
	max := dstHalf - 1
	for i := 0; i < max && i < srcHalf; i++ {
		lo, hi := src[i*2], src[i*2+1]
		if lo == 0 && hi == 0 {
			return // NUL: the rest stays zero
		}
		dst[i*2], dst[i*2+1] = lo, hi
	}
}

// runScript re-lays src (from-region layout) into dst (to-region layout, fresh/zeroed) per segs.
func runScript(dst, src []byte, from, to Region, segs []seg) bool {
	di, si := 0, 0
	for _, s := range segs {
		switch s.kind {
		case kCommon:
			if si+s.n > len(src) || di+s.n > len(dst) {
				return false
			}
			copy(dst[di:di+s.n], src[si:si+s.n])
			di += s.n
			si += s.n
		case kPad:
			if si+s.n > len(src) || di+s.n > len(dst) {
				return false
			}
			di += s.n // dst already zero
			si += s.n
		case kText:
			sb, db := s.half(from)*2, s.half(to)*2
			if si+sb > len(src) || di+db > len(dst) {
				return false
			}
			convText(dst[di:di+db], src[si:si+sb], s.half(from), s.half(to))
			di += db
			si += sb
		}
	}
	return true
}

// TranscodeMessage converts one reassembled app message from the sender's region to the receiver's. It
// returns the (possibly rewritten) body with ok=true to forward, or ok=false to drop it: a known message
// with the wrong size for the sender's region, a 0x100b4 whose entry index is out of range (SEC-175), or (batch 92) a
// 0x100d1 whose two fixed last words differ from what the game sends.
// Messages identical in both games, and any unknown id, pass through unchanged.
//
// Batch 82: the same checks now run for same-region matches too (from == to): a known message of the wrong size or
// a 0x100b4 with an out-of-range index is refused, and text fields are rewritten through the same script, which
// always NUL-terminates them. Before, same-region traffic passed unchecked, so a crafted message reached a stock
// opponent as sent.
func TranscodeMessage(body []byte, from, to Region) ([]byte, bool) {
	if len(body) < 4 {
		return body, len(body) == 0 // a keepalive has no body; anything else needs an id
	}
	id := binary.LittleEndian.Uint32(body[0:4])
	if id == msgName {
		return transcodeName(body, from, to)
	}
	sp, ok := specs[id]
	if !ok {
		return body, true // identical layout in both games
	}
	if len(body) != sizeOf(sp.segs, from) {
		return nil, false // malformed for the sender's region
	}
	if sp.clampIdx && binary.LittleEndian.Uint32(body[4:8]) > 4 {
		return nil, false // SEC-175: out-of-range entry index
	}
	if id == msgD1 && binary.LittleEndian.Uint64(body[len(body)-8:]) != 0 {
		// Batch 92, 151: the game always sends 0 in both.
		return nil, false
	}
	if from == to {
		return terminateText(body, from, sp.segs), true // checked; same layout, every other byte left as sent
	}
	out := make([]byte, sizeOf(sp.segs, to))
	if !runScript(out, body, from, to, sp.segs) {
		return nil, false
	}
	return out, true
}

// terminateText returns a copy of a same-region message whose UTF-16 text fields each hold a NUL: a field with
// none gets its last halfword set to 0 (batch 82). Nothing else is touched.
func terminateText(body []byte, r Region, segs []seg) []byte {
	out := append([]byte(nil), body...)
	off := 0
	for _, s := range segs {
		n := s.size(r)
		if s.kind == kText && off+n <= len(out) && n >= 2 {
			field, hasNUL := out[off:off+n], false
			for i := 0; i+1 < n; i += 2 {
				if field[i] == 0 && field[i+1] == 0 {
					hasNUL = true
					break
				}
			}
			if !hasNUL {
				field[n-2], field[n-1] = 0, 0
			}
		}
		off += n
	}
	return out
}

// transcodeName handles 0x100ba: 52 bytes in both games; the sender name (UTF-8, a 24-byte field at +0x0c)
// has at most 4 characters for a Japanese console. To a US console it passes through.
func transcodeName(body []byte, from, to Region) ([]byte, bool) {
	const size, nameOff, nameLen = 52, 0x0c, 24
	if len(body) != size {
		return nil, false
	}
	out := append([]byte(nil), body...)
	if to == JP { // batch 167: whichever game it comes from
		truncUTF8(out[nameOff:nameOff+nameLen], 4)
	} else if f := out[nameOff : nameOff+nameLen]; bytes.IndexByte(f, 0) < 0 {
		f[len(f)-1] = 0 // batch 82: the name always ends in a NUL, whatever the sender put there
	}
	return out, true
}

// truncUTF8 cuts a UTF-8 field to maxChars characters: NUL from the start of character maxChars+1 to the
// end; if no NUL and no such boundary is reached, the last byte is set to NUL. A byte starts a character
// when (b & 0xC0) != 0x80.
func truncUTF8(field []byte, maxChars int) {
	chars := 0
	for i := 0; i < len(field); i++ {
		b := field[i]
		if b == 0 {
			return // already terminated within the limit
		}
		if b&0xC0 != 0x80 { // character start
			if chars == maxChars {
				for j := i; j < len(field); j++ {
					field[j] = 0
				}
				return
			}
			chars++
		}
	}
	field[len(field)-1] = 0 // no NUL found
}

// MessageSize is the on-the-wire size of a size-varying message id in region r (tests/tools).
func MessageSize(id uint32, r Region) (int, bool) {
	sp, ok := specs[id]
	if !ok {
		return 0, false
	}
	return sizeOf(sp.segs, r), true
}

// TeamPacketID and PacketSize are kept for the relay's end-to-end test.
const TeamPacketID uint32 = msgTeam

func PacketSize(r Region) int { n, _ := MessageSize(msgTeam, r); return n }

package replayvideo

import (
	"encoding/binary"
	"errors"
	"io"
)

var errMP4 = errors.New("not a complete MP4 file")

// checkMP4 walks the boxes of a file: it starts with ftyp, has moov and mdat, and the boxes end exactly where the file ends.
func checkMP4(f io.ReaderAt, size int64) error {
	var seen = map[string]bool{}
	for at, n := int64(0), 0; at < size; n++ {
		var h [16]byte
		if n > 10000 || size-at < 8 {
			return errMP4
		}
		if _, err := f.ReadAt(h[:8], at); err != nil {
			return errMP4
		}
		l, kind := int64(binary.BigEndian.Uint32(h[:4])), string(h[4:8])
		switch l {
		case 0:
			l = size - at
		case 1:
			if _, err := f.ReadAt(h[8:], at+8); err != nil {
				return errMP4
			}
			if l = int64(binary.BigEndian.Uint64(h[8:])); l < 16 {
				return errMP4
			}
		default:
			if l < 8 {
				return errMP4
			}
		}
		if n == 0 && kind != "ftyp" || l > size-at {
			return errMP4
		}
		seen[kind] = true
		at += l
	}
	if !seen["ftyp"] || !seen["moov"] || !seen["mdat"] {
		return errMP4
	}
	return nil
}

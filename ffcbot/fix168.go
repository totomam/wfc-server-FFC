package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"regexp"
)

// tokenFilter (batch 168) takes Discord's short-lived interaction and webhook tokens out of the log: the text of a network
// error holds the full address.
type tokenFilter struct{ w io.Writer }

var logToken = regexp.MustCompile(`(/(?:interactions|webhooks)/\d+/)[^/\s"?]+`)

func (f tokenFilter) Write(p []byte) (int, error) {
	if _, err := f.w.Write(logToken.ReplaceAll(p, []byte("${1}..."))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// stripImageMeta (batch 168) drops the texts and camera data (place, device, time) of a PNG or JPEG; the picture itself is
// copied as it is. Anything it can't read stays unchanged.
func stripImageMeta(data []byte, contentType string) []byte {
	switch contentType {
	case "image/png":
		return stripPNG(data)
	case "image/jpeg":
		return stripJPEG(data)
	}
	return data
}

func stripPNG(d []byte) []byte {
	const sig = 8
	if len(d) < sig {
		return d
	}
	out := bytes.Clone(d[:sig])
	for i := sig; i < len(d); {
		if len(d)-i < 12 {
			return d
		}
		n := int(binary.BigEndian.Uint32(d[i:]))
		if n < 0 || n > len(d)-i-12 {
			return d
		}
		kind := string(d[i+4 : i+8])
		switch kind {
		case "tEXt", "zTXt", "iTXt", "eXIf", "tIME":
		default:
			out = append(out, d[i:i+12+n]...)
		}
		i += 12 + n
		if kind == "IEND" {
			return out // nothing after the end
		}
	}
	return d
}

func stripJPEG(d []byte) []byte {
	if len(d) < 4 || d[0] != 0xff || d[1] != 0xd8 {
		return d
	}
	out := bytes.Clone(d[:2])
	for i := 2; i+4 <= len(d); {
		if d[i] != 0xff {
			return d
		}
		m := d[i+1]
		if m == 0xda { // the picture data follows
			return append(out, d[i:]...)
		}
		n := int(binary.BigEndian.Uint16(d[i+2:]))
		if n < 2 || i+2+n > len(d) {
			return d
		}
		// APP1 (EXIF, XMP), APP3 to APP13 and comments go; APP0 (JFIF), APP2 (colours) and APP14 (Adobe) stay.
		if !(m == 0xe1 || m >= 0xe3 && m <= 0xed || m == 0xef || m == 0xfe) {
			out = append(out, d[i:i+2+n]...)
		} else if o := exifOrientation(d[i+4 : i+2+n]); m == 0xe1 && o > 1 {
			out = append(out, orientationOnly(o)...) // batch 170: a photo stays the right way up
		}
		i += 2 + n
	}
	return d
}

// exifOrientation reads how a photo is turned (2 to 8) from an EXIF block; 0 = not said.
func exifOrientation(b []byte) byte {
	t, ok := bytes.CutPrefix(b, []byte("Exif\x00\x00"))
	if !ok || len(t) < 8 {
		return 0
	}
	var o binary.ByteOrder = binary.LittleEndian
	if string(t[:2]) == "MM" {
		o = binary.BigEndian
	}
	at := uint64(o.Uint32(t[4:]))
	if at+2 > uint64(len(t)) {
		return 0
	}
	dir := t[at:]
	n := int(o.Uint16(dir))
	for k := 0; k < n && 2+12*(k+1) <= len(dir); k++ {
		if e := dir[2+12*k:]; o.Uint16(e) == 0x0112 {
			if v := o.Uint16(e[8:]); v >= 1 && v <= 8 {
				return byte(v)
			}
			return 0
		}
	}
	return 0
}

// orientationOnly is an EXIF segment with nothing but the orientation.
func orientationOnly(v byte) []byte {
	b := []byte("\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00")
	return append(b, v, 0, 0, 0, 0, 0, 0)
}

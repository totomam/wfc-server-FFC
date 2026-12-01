// Package ffcetest writes a minimal served stage-0 package (manifest + a code part + a base-table part) for tests of
// the catalog's served-table check. Synthetic bytes only; the manifest is shaped like a real one but unsigned.
package ffcetest

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
)

func rec(t uint16, body []byte) []byte {
	b := binary.LittleEndian.AppendUint16(nil, t)
	b = binary.LittleEndian.AppendUint16(b, 0)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(body)))
	b = append(b, body...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// WritePackage writes <bootDir>/<game>[.<mode>].bin and its parts: a code part and a table part
// (u32 4 | "FFCB" + table). It returns the table's SHA-256 (hex) as the catalog would hold it.
func WritePackage(bootDir, game, mode string, table []byte) (string, error) {
	return WritePackageCounter(bootDir, game, mode, table, 1)
}

// WritePackageCounter is WritePackage with the manifest's package counter.
func WritePackageCounter(bootDir, game, mode string, table []byte, counter uint32) (string, error) {
	tab := append([]byte("FFCB"), table...)
	tpart := append(binary.LittleEndian.AppendUint32(nil, 4), tab...)
	parts := [][]byte{[]byte("code part, not a table"), tpart}
	var body []byte
	addr := uint32(0x021D7E00)
	if err := os.MkdirAll(filepath.Join(bootDir, "parts"), 0o755); err != nil {
		return "", err
	}
	for _, p := range parts {
		h := sha512.Sum512(p)
		b := binary.LittleEndian.AppendUint32(nil, addr)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(p)))
		b = binary.LittleEndian.AppendUint32(b, 0)
		body = append(body, rec(1, append(b, h[:32]...))...)
		addr += 0x1000
		if err := os.WriteFile(filepath.Join(bootDir, "parts", hex.EncodeToString(h[:8])+".bin"), p, 0o644); err != nil {
			return "", err
		}
	}
	h := []byte("FFCM")
	h = append(h, 2, 0)
	h = binary.LittleEndian.AppendUint16(h, uint16(len(parts)))
	h = binary.LittleEndian.AppendUint32(h, counter)
	h = binary.LittleEndian.AppendUint32(h, uint32(48+len(body)+64))
	h = append(h, game...)
	h = append(h, make([]byte, 28)...)
	m := append(append(h, body...), make([]byte, 64)...)
	name := game + ".bin"
	if mode != "" && mode != "default" {
		name = game + "." + mode + ".bin"
	}
	if err := os.WriteFile(filepath.Join(bootDir, name), m, 0o644); err != nil {
		return "", err
	}
	s := sha256.Sum256(tab)
	return hex.EncodeToString(s[:]), nil
}

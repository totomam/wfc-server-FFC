package ffccollect

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
)

// A minimal reader for MaxMind DB (.mmdb) files (format spec: maxmind.github.io/MaxMind-DB), enough to read
// country.iso_code from a country or city database such as DB-IP Lite or GeoLite2. The whole file is read into
// memory at start; lookups never touch the network or the disk. Only what the lookup needs is decoded.

var mmdbMarker = []byte("\xab\xcd\xefMaxMind.com")

// MMDB is an opened database.
type MMDB struct {
	b          []byte
	nodeCount  uint
	recordSize uint
	ipVersion  uint
	treeSize   uint
	dataStart  uint
	ipv4Start  uint
}

const mmdbMaxFile = 512 << 20

// OpenMMDB reads path (at most 512 MB).
func OpenMMDB(path string) (*MMDB, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > mmdbMaxFile {
		return nil, fmt.Errorf("%s: not a regular file of at most %d bytes", path, mmdbMaxFile)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseMMDB(b)
}

// ParseMMDB opens a database held in b.
func ParseMMDB(b []byte) (*MMDB, error) {
	i := bytes.LastIndex(b, mmdbMarker)
	if i < 0 {
		return nil, errors.New("mmdb: metadata marker not found")
	}
	r := &MMDB{b: b}
	metaStart := uint(i + len(mmdbMarker))
	v, _, err := r.decode(metaStart, metaStart, 0)
	if err != nil {
		return nil, fmt.Errorf("mmdb metadata: %w", err)
	}
	meta, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("mmdb: metadata is not a map")
	}
	r.nodeCount = asUint(meta["node_count"])
	r.recordSize = asUint(meta["record_size"])
	r.ipVersion = asUint(meta["ip_version"])
	if r.recordSize != 24 && r.recordSize != 28 && r.recordSize != 32 {
		return nil, fmt.Errorf("mmdb: unsupported record size %d", r.recordSize)
	}
	r.treeSize = r.nodeCount * r.recordSize * 2 / 8
	r.dataStart = r.treeSize + 16
	if r.dataStart > uint(len(b)) {
		return nil, errors.New("mmdb: search tree larger than the file")
	}
	if r.ipVersion == 6 {
		n := uint(0)
		for k := 0; k < 96 && n < r.nodeCount; k++ {
			n = r.record(n, 0)
		}
		r.ipv4Start = n
	}
	return r, nil
}

func asUint(v any) uint {
	if n, ok := v.(uint64); ok {
		return uint(n)
	}
	return 0
}

func (r *MMDB) record(node, bit uint) uint {
	b := r.b
	switch r.recordSize {
	case 24:
		o := node*6 + bit*3
		return uint(b[o])<<16 | uint(b[o+1])<<8 | uint(b[o+2])
	case 28:
		o := node * 7
		if bit == 0 {
			return uint(b[o+3]&0xF0)<<20 | uint(b[o])<<16 | uint(b[o+1])<<8 | uint(b[o+2])
		}
		return uint(b[o+3]&0x0F)<<24 | uint(b[o+4])<<16 | uint(b[o+5])<<8 | uint(b[o+6])
	default:
		o := node*8 + bit*4
		return uint(binary.BigEndian.Uint32(b[o : o+4]))
	}
}

// lookup returns the data record for ip (nil: not found).
func (r *MMDB) lookup(ip net.IP) (any, error) {
	var bits []byte
	start := uint(0)
	if v4 := ip.To4(); v4 != nil {
		bits = v4
		if r.ipVersion == 6 {
			start = r.ipv4Start
		}
	} else if r.ipVersion == 6 {
		bits = ip.To16()
	} else {
		return nil, nil
	}
	n := start
	for i := 0; i < len(bits)*8 && n < r.nodeCount; i++ {
		bit := uint(bits[i/8]>>(7-uint(i%8))) & 1
		n = r.record(n, bit) // n < nodeCount: its record lies inside the tree
	}
	if n <= r.nodeCount {
		return nil, nil
	}
	off := r.treeSize + (n - r.nodeCount)
	if off >= uint(len(r.b)) {
		return nil, errors.New("mmdb: data pointer out of range")
	}
	v, _, err := r.decode(off, r.dataStart, 0)
	return v, err
}

// Country: the ISO country code of ip, or "" (not found or unreadable).
func (r *MMDB) Country(ip net.IP) string {
	v, err := r.lookup(ip)
	if err != nil || v == nil {
		return ""
	}
	m, _ := v.(map[string]any)
	cm, _ := m["country"].(map[string]any)
	s, _ := cm["iso_code"].(string)
	return s
}

// decode one value at off; base is the section start pointers are relative to. depth bounds nesting.
func (r *MMDB) decode(off, base uint, depth int) (any, uint, error) {
	if depth > 32 {
		return nil, 0, errors.New("mmdb: too deeply nested")
	}
	b := r.b
	need := func(n uint) error {
		if off+n > uint(len(b)) {
			return errors.New("mmdb: truncated data")
		}
		return nil
	}
	if err := need(1); err != nil {
		return nil, 0, err
	}
	ctrl := b[off]
	off++
	typ := uint(ctrl >> 5)
	if typ == 1 { // pointer
		ss := uint(ctrl>>3) & 3
		v := uint(ctrl & 7)
		var p uint
		switch ss {
		case 0:
			if err := need(1); err != nil {
				return nil, 0, err
			}
			p = v<<8 | uint(b[off])
			off++
		case 1:
			if err := need(2); err != nil {
				return nil, 0, err
			}
			p = (v<<16 | uint(b[off])<<8 | uint(b[off+1])) + 2048
			off += 2
		case 2:
			if err := need(3); err != nil {
				return nil, 0, err
			}
			p = (v<<24 | uint(b[off])<<16 | uint(b[off+1])<<8 | uint(b[off+2])) + 526336
			off += 3
		default:
			if err := need(4); err != nil {
				return nil, 0, err
			}
			p = uint(binary.BigEndian.Uint32(b[off : off+4]))
			off += 4
		}
		val, _, err := r.decode(base+p, base, depth+1)
		return val, off, err
	}
	if typ == 0 { // extended
		if err := need(1); err != nil {
			return nil, 0, err
		}
		typ = 7 + uint(b[off])
		off++
	}
	size := uint(ctrl & 0x1f)
	switch size {
	case 29:
		if err := need(1); err != nil {
			return nil, 0, err
		}
		size = 29 + uint(b[off])
		off++
	case 30:
		if err := need(2); err != nil {
			return nil, 0, err
		}
		size = 285 + (uint(b[off])<<8 | uint(b[off+1]))
		off += 2
	case 31:
		if err := need(3); err != nil {
			return nil, 0, err
		}
		size = 65821 + (uint(b[off])<<16 | uint(b[off+1])<<8 | uint(b[off+2]))
		off += 3
	}
	switch typ {
	case 2, 4: // utf8 string, bytes
		if err := need(size); err != nil {
			return nil, 0, err
		}
		if typ == 2 {
			return string(b[off : off+size]), off + size, nil
		}
		return append([]byte(nil), b[off:off+size]...), off + size, nil
	case 3: // double
		if err := need(8); err != nil {
			return nil, 0, err
		}
		return math.Float64frombits(binary.BigEndian.Uint64(b[off : off+8])), off + 8, nil
	case 15: // float
		if err := need(4); err != nil {
			return nil, 0, err
		}
		return math.Float32frombits(binary.BigEndian.Uint32(b[off : off+4])), off + 4, nil
	case 5, 6, 9, 10, 8: // unsigned ints (and int32)
		if size > 16 {
			return nil, 0, errors.New("mmdb: integer too large")
		}
		if err := need(size); err != nil {
			return nil, 0, err
		}
		var n uint64
		for _, x := range b[off : off+size] {
			n = n<<8 | uint64(x)
		}
		return n, off + size, nil
	case 7: // map
		m := make(map[string]any, size)
		for i := uint(0); i < size; i++ {
			k, next, err := r.decode(off, base, depth+1)
			if err != nil {
				return nil, 0, err
			}
			ks, ok := k.(string)
			if !ok {
				return nil, 0, errors.New("mmdb: map key is not a string")
			}
			v, next2, err := r.decode(next, base, depth+1)
			if err != nil {
				return nil, 0, err
			}
			m[ks] = v
			off = next2
		}
		return m, off, nil
	case 11: // array
		a := make([]any, 0, min(size, 1024))
		for i := uint(0); i < size; i++ {
			v, next, err := r.decode(off, base, depth+1)
			if err != nil {
				return nil, 0, err
			}
			a = append(a, v)
			off = next
		}
		return a, off, nil
	case 14: // boolean
		return size != 0, off, nil
	}
	return nil, 0, fmt.Errorf("mmdb: unsupported type %d", typ)
}

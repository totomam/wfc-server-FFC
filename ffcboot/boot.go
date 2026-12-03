package ffcboot

import (
	"bufio"
	"bytes"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Stage-0 package upload (ffc-decomp docs/online/STAGE0.md phase 4, s125-online). The admin API hands over a SIGNED
// manifest + its parts for a mode; this package checks the manifest's format and bounds (a Go twin of
// tools/online_boot.py parse / stage-0 S0Check) and every part's length and SHA-512 against it, then writes
// boot/parts/<hex16>.bin (content-addressed) first and boot/<game>[.<mode>].bin last, each via temp file + rename, so
// a console fetching at the same time sees either the old manifest (whose parts are still there) or the complete new
// one. The signature is NOT checked here: the server never holds a key, the console verifies it.

var (
	Dir     = "./boot"    // nas.bootDir
	ModeDir = "./package" // modes.tsv lives here (nas.packageDir)
)

const (
	magic   = "FFCM"
	format  = 2 // stage-0 v1 (the released patch until v2 replaces it)
	format3 = 3 // stage-0 v2 (FFC-DECOMP s206-stage0v2, docs/online/STAGE0.md "wire format 3")
	hdrLen  = 48
	// FFC-DECOMP NET-12 (fix03): header words @28 flags, @32 mode_tag, @36 expires, @40 floor_min are stage-0's
	// business (signed; the server only stores them); 44..47 stay reserved = 0.
	hdrNet12    = 44
	sigLen      = 64
	ManifestMax = 16 * 1024 // stage-0 staging buffer
	maxRecords  = 32
	maxParts    = 8
	recPart     = 1
	recLabel    = 3
	// format 3: 256 records, 32 parts (PART body 48: + u8 role, u8 chunk_kb, u16 0 before the hash), KEY records
	// (body 40: u8 op 1 set / 2 revoke, u8 slot 0..3, 6 zero bytes, u8 pk[32]), key slots 0..3, flags @28 reserved = 0;
	// a CRITICAL (flags bit 0) record of an unknown type is refused (stage-0 refuses it too).
	maxRecords3 = 256
	maxParts3   = 32
	recKey      = 5
	recCritical = 1
	// stage-0 v2 items 20-21 (FFC-DECOMP s206-stage0v2 session 2): role 3 EARLY = an offline early set (or an erase
	// request) the console caches in its save flash ("FFCE" blob, 16 B .. 36 KB, no bss); at most one SITES / EXT /
	// EARLY part each (stage-0 refuses more). Self-repair sites travel inside the SITES part (module 0xFFFE): the server
	// does not parse parts.
	roleEarly = 3
	earlyMax  = 0x74000 - 0x6B000
	// format 3 = stage0.c S0Check exactly (review 2026-12-02: differential test parity_test.go against the C parser's
	// own verdicts): abi_min <= 2, primary class (even key slot) signs an expiry and no floor_min, floor_min <=
	// counter, record flags = bit 0 only, LABEL <= 64, KEY set only slots 2/3, parts word-aligned, non-data parts
	// (SITES / EXT / EARLY) no bss, >= 4 bytes, above the staging; an entry point is thumb code inside a data part;
	// a manifest without parts (key records only) is valid.
	abi3      = 2
	labelMax3 = 64
	modesFile = "modes.tsv"
	maxModes  = 4
)

// Package windows (mods/net_stage0, tools/online_boot.py WIN): every part (len + bss) lies inside one.
// FFC-DECOMP s144-online: main window top 0x02202C00 -> 0x02208C00 (+24 KB: the ROM hack's battle code parts at
// 0x021DC000-0x021E5900 + the whole package fit; stage0.h S0_WIN_HI).
var windows = [][2]uint32{{0x021D7E00, 0x02208C00}, {0x01FFFD40, 0x02000000}}

// Format 3 (stage-0 v2): the window grew 32 KB (top 0x02210C00) and its bottom 16 KB + slack is the download staging
// buffer, so parts start at 0x021DBF00 (stage0.h S0_PART_LO).
var windows3 = [][2]uint32{{0x021DBF00, 0x02210C00}, {0x01FFFD40, 0x02000000}}

var mu sync.Mutex

var ErrBoot = errors.New("boot upload")

func bad(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrBoot, fmt.Sprintf(f, a...)) }

type Part struct {
	Addr, Len, Bss uint32
	Role, ChunkKB  uint8    // format 3: 0 data / 1 SITES / 2 EXT / 3 EARLY; chunk size in KB (0 = 16)
	Hash           [32]byte // SHA-512 truncated
}

// Chunk is the "bootpart" chunk size of this part in bytes.
func (p Part) Chunk() int {
	if p.ChunkKB == 0 {
		return 16 * 1024
	}
	return int(p.ChunkKB) * 1024
}

// Name is the server file name of the part: hex of the first 8 SHA-512 bytes.
func (p Part) Name() string { return hex.EncodeToString(p.Hash[:8]) }

type Manifest struct {
	Format  uint8
	Counter uint32
	KeySlot uint8
	KeyOps  int // format 3 KEY records
	Label   string
	Parts   []Part
}

// Parse checks the header and walks every record (bounds only; unknown records are skipped like stage-0 does). Format 2
// (stage-0 v1) and format 3 (stage-0 v2) are both accepted; the console that asks decides which one it can load.
func Parse(m []byte) (*Manifest, error) {
	if len(m) < hdrLen+sigLen || len(m)%4 != 0 || len(m) > ManifestMax {
		return nil, bad("manifest length %d (48+64..16384, multiple of 4)", len(m))
	}
	f := m[4]
	if string(m[:4]) != magic || (f != format && f != format3) || string(m[16:20]) != "VDEE" ||
		!bytes.Equal(m[hdrNet12:hdrLen], make([]byte, hdrLen-hdrNet12)) {
		return nil, bad("manifest header (FFCM format 2/3, VDEE, reserved 44..47 = 0)")
	}
	le := binary.LittleEndian
	recMax, partMax, partLen, wins := maxRecords, maxParts, 44, windows
	if f == format3 {
		recMax, partMax, partLen, wins = maxRecords3, maxParts3, 48, windows3
		if m[5] > 3 || le.Uint32(m[28:]) != 0 {
			return nil, bad("format 3 header (key slot 0..3, flags @28 = 0)")
		}
		recovery, fmin := m[5]&1 == 1, le.Uint32(m[40:])
		if le.Uint32(m[20:]) > abi3 || (!recovery && fmin != 0) || fmin > le.Uint32(m[8:]) ||
			(!recovery && le.Uint32(m[36:]) == 0) {
			return nil, bad("format 3 header (abi_min <= 2; primary class: expiry, no floor_min; floor_min <= counter)")
		}
	} else if m[5] > 1 {
		return nil, bad("manifest header (format 2: key slot 0/1)")
	}
	nrec, counter, total := le.Uint16(m[6:]), le.Uint32(m[8:]), le.Uint32(m[12:])
	if int(total) != len(m) || nrec == 0 || int(nrec) > recMax {
		return nil, bad("manifest total_len/nrec")
	}
	out := &Manifest{Format: f, Counter: counter, KeySlot: m[5]}
	off, end := hdrLen, len(m)-sigLen
	roles := map[uint8]bool{}
	for i := 0; i < int(nrec); i++ {
		if off+8 > end {
			return nil, bad("record %d bounds", i)
		}
		t, fl, ln := le.Uint16(m[off:]), le.Uint16(m[off+2:]), int(le.Uint32(m[off+4:]))
		if ln < 0 || ln > end-off-8 {
			return nil, bad("record %d bounds", i)
		}
		body := m[off+8 : off+8+ln]
		if f == format3 && fl&^recCritical != 0 {
			return nil, bad("record %d flags 0x%x", i, fl)
		}
		switch {
		case t == recPart:
			if ln != partLen {
				return nil, bad("PART record length %d", ln)
			}
			p := Part{Addr: le.Uint32(body), Len: le.Uint32(body[4:]), Bss: le.Uint32(body[8:])}
			if f == format3 {
				p.Role, p.ChunkKB = body[12], body[13]
				if p.Role > roleEarly || p.ChunkKB > 16 || le.Uint16(body[14:]) != 0 {
					return nil, bad("PART record %d role / chunk size", i)
				}
				if p.Role != 0 {
					if roles[p.Role] {
						return nil, bad("PART record %d: a second part of role %d", i, p.Role)
					}
					roles[p.Role] = true
				}
				if p.Role == roleEarly && (p.Bss != 0 || p.Len < 16 || p.Len > earlyMax) {
					return nil, bad("PART record %d: EARLY part length / bss", i)
				}
				if p.Addr&3 != 0 || (p.Role != 0 && (p.Bss != 0 || p.Len < 4 || p.Addr < windows3[0][0])) {
					return nil, bad("PART record %d: alignment / non-data part (no bss, >= 4 bytes, main window)", i)
				}
			}
			copy(p.Hash[:], body[partLen-32:partLen])
			out.Parts = append(out.Parts, p)
		case t == recLabel:
			if f == format3 && ln > labelMax3 {
				return nil, bad("LABEL record %d longer than %d", i, labelMax3)
			}
			out.Label = string(body)
		case f == format3 && t == recKey:
			if ln != 40 || body[0] < 1 || body[0] > 2 || body[1] > 3 || !bytes.Equal(body[2:8], make([]byte, 6)) ||
				(body[0] == 1 && body[1] < 2) {
				return nil, bad("KEY record %d", i)
			}
			out.KeyOps++
		case f == format3 && fl&recCritical != 0:
			return nil, bad("record %d: unknown critical type %d", i, t)
		}
		off += 8 + (ln+3)&^3
	}
	if off != end {
		return nil, bad("trailing bytes before the signature")
	}
	if (f != format3 && len(out.Parts) == 0) || len(out.Parts) > partMax {
		return nil, bad("%d parts (format 2: 1..%d, format 3: 0..%d)", len(out.Parts), maxParts, maxParts3)
	}
	if out.KeyOps > 4 {
		return nil, bad("%d KEY records (max 4)", out.KeyOps)
	}
	type span struct{ lo, hi uint64 }
	var spans []span
	for i, p := range out.Parts {
		lo, hi := uint64(p.Addr), uint64(p.Addr)+uint64(p.Len)+uint64(p.Bss)
		in := false
		for _, w := range wins {
			in = in || (lo >= uint64(w[0]) && hi <= uint64(w[1]))
		}
		if !in || (p.Len == 0 && f != format3) {
			return nil, bad("part %d 0x%08x+%d+%d outside the package windows", i, p.Addr, p.Len, p.Bss)
		}
		for _, s := range spans {
			if lo < s.hi && s.lo < hi {
				return nil, bad("part %d overlaps another part", i)
			}
		}
		spans = append(spans, span{lo, hi})
	}
	if entry := le.Uint32(m[24:]); f == format3 && entry != 0 {
		ok := entry&1 == 1
		in := false
		for _, p := range out.Parts {
			in = in || (p.Role == 0 && entry&^1 >= p.Addr && uint64(entry&^1) < uint64(p.Addr)+uint64(p.Len))
		}
		if !ok || !in {
			return nil, bad("entry 0x%08x: not thumb code inside a data part", entry)
		}
	}
	return out, nil
}

func validName(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validDisplay(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, c := range s {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// ManifestPath: "" / "default" = the base file <game>.bin, else <game>.<mode>.bin (nas modeFile).
func ManifestPath(game, mode string) (string, error) {
	if game != "VDEE" {
		return "", bad("game")
	}
	if mode == "" || mode == "default" {
		return filepath.Join(Dir, game+".bin"), nil
	}
	if !validName(mode) {
		return "", bad("mode name (1..32 of a-z A-Z 0-9 _ -)")
	}
	return filepath.Join(Dir, game+"."+mode+".bin"), nil
}

func writeAtomic(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".up-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func hashOK(p Part, img []byte) bool {
	h := sha512.Sum512(img)
	return uint32(len(img)) == p.Len && bytes.Equal(h[:32], p.Hash[:])
}

type Result struct {
	File         string   `json:"file"`
	Counter      uint32   `json:"counter"`
	Label        string   `json:"label"`
	Parts        []string `json:"parts"`
	PartsWritten int      `json:"parts_written"`
	Bytes        int      `json:"bytes"`  // manifest + parts
	Listed       bool     `json:"listed"` // mode is in modes.tsv (served to Game Mode); always true for default
	Format       uint8    `json:"format"`
	// Warning (ops re-review 2026-12-03): set for a format-3 (stage-0 v2) manifest: v1 consoles see every listed mode
	// but cannot load format 3.
	Warning string `json:"warning,omitempty"`
}

// WarnFormat3 is Result.Warning for a format-3 upload.
const WarnFormat3 = "format 3 (stage-0 v2) manifest: stage-0 v1 consoles still see every listed mode but cannot load " +
	"this one (they refuse it and stay stock); serve it only once the players have the v2 patch"

// Install checks manifest + parts and writes them (parts first, manifest last). parts may be given in any order;
// a part the manifest names may be omitted when boot/parts already holds it with the right hash. Extra parts are
// refused. force=false refuses a counter <= the installed manifest's (consoles that hold it would say REPLAY).
// display != "" adds/updates the mode's modes.tsv row (Game Mode list).
func Install(game, mode, display string, manifest []byte, parts [][]byte, force bool) (*Result, error) {
	path, err := ManifestPath(game, mode)
	if err != nil {
		return nil, err
	}
	isDefault := mode == "" || mode == "default"
	if display != "" && !validDisplay(display) {
		return nil, bad("display name (1..20 printable ASCII)")
	}
	man, err := Parse(manifest)
	if err != nil {
		return nil, err
	}
	byName := map[string][]byte{}
	for i, img := range parts {
		h := sha512.Sum512(img)
		n := hex.EncodeToString(h[:8])
		if _, dup := byName[n]; dup {
			return nil, bad("uploaded part %d is a duplicate", i)
		}
		byName[n] = img
	}
	mu.Lock()
	defer mu.Unlock()
	if old, err := os.ReadFile(path); err == nil && !force {
		if om, err := Parse(old); err == nil && man.Counter <= om.Counter {
			return nil, bad("counter %d <= installed %d (consoles holding it refuse: REPLAY); raise it or force",
				man.Counter, om.Counter)
		}
	}
	res := &Result{File: filepath.Base(path), Counter: man.Counter, Label: man.Label, Bytes: len(manifest), Format: man.Format}
	if man.Format == format3 {
		res.Warning = WarnFormat3
	}
	write := map[string][]byte{}
	for i, p := range man.Parts {
		n := p.Name()
		res.Parts = append(res.Parts, n)
		if img, ok := byName[n]; ok {
			if !hashOK(p, img) {
				return nil, bad("part %d (%s): length/hash differs from the manifest", i, n)
			}
			delete(byName, n)
			if have, err := os.ReadFile(filepath.Join(Dir, "parts", n+".bin")); err != nil || !bytes.Equal(have, img) {
				write[n] = img
			}
			res.Bytes += len(img)
			continue
		}
		if _, done := write[n]; done {
			continue
		}
		have, err := os.ReadFile(filepath.Join(Dir, "parts", n+".bin"))
		if err != nil || !hashOK(p, have) {
			return nil, bad("part %d (%s) missing: not uploaded and not on the server", i, n)
		}
	}
	if len(byName) > 0 {
		return nil, bad("%d uploaded parts are not named by the manifest", len(byName))
	}
	names := make([]string, 0, len(write))
	for n := range write {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := writeAtomic(filepath.Join(Dir, "parts"), n+".bin", write[n]); err != nil {
			return nil, err
		}
	}
	res.PartsWritten = len(names)
	if err := writeAtomic(Dir, filepath.Base(path), manifest); err != nil {
		return nil, err
	}
	res.Listed = isDefault
	if isDefault && display != "" {
		if err := upsertMode("default", display); err != nil {
			return res, err
		}
	}
	if !isDefault {
		if display != "" {
			if err := upsertMode(mode, display); err != nil {
				return res, err // manifest is installed; only the list row failed
			}
		}
		res.Listed = modeListed(mode)
	}
	return res, nil
}

func readModeLines() ([]string, error) {
	f, err := os.Open(filepath.Join(ModeDir, modesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, strings.TrimRight(sc.Text(), "\r"))
	}
	return lines, sc.Err()
}

func modeOf(line string) string {
	if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
		return ""
	}
	p := strings.SplitN(line, "\t", 2)
	if len(p) != 2 {
		return ""
	}
	return strings.TrimSpace(p[0])
}

func modeListed(mode string) bool {
	lines, _ := readModeLines()
	n := 0
	for _, l := range lines {
		if m := modeOf(l); m != "" {
			if m == mode {
				return n < maxModes
			}
			n++
		}
	}
	return false
}

// DefaultDisplay names the base rule set in the Game Mode list when no "default" row was given (FFC-DECOMP s144).
const DefaultDisplay = "Standard"

// upsertMode replaces the mode's row (keeps its position) or appends one; refuses a 5th mode.
// FFC-DECOMP s144: a list with another mode always carries a "default" row (first): the package's Game Mode picker
// only offers listed modes, so without it a player who picked another mode could not pick the base rules again.
func upsertMode(mode, display string) error {
	lines, err := readModeLines()
	if err != nil {
		return err
	}
	hasDefault := false
	for _, l := range lines {
		if modeOf(l) == "default" {
			hasDefault = true
		}
	}
	if !hasDefault && mode != "default" {
		lines = append([]string{"default\t" + DefaultDisplay}, lines...)
	}
	row, n, found := mode+"\t"+display, 0, false
	for i, l := range lines {
		if m := modeOf(l); m != "" {
			n++
			if m == mode {
				lines[i], found = row, true
			}
		}
	}
	if !found {
		if n >= maxModes {
			return bad("modes.tsv already lists %d modes; manifest installed but not listed", maxModes)
		}
		lines = append(lines, row)
	}
	return writeAtomic(ModeDir, modesFile, []byte(strings.Join(lines, "\n")+"\n"))
}

type Installed struct {
	File    string   `json:"file"`
	Mode    string   `json:"mode"`
	Counter uint32   `json:"counter"`
	Label   string   `json:"label"`
	Bytes   int      `json:"bytes"`
	Parts   []string `json:"parts"`
	Missing []string `json:"missing"` // parts absent or with a wrong hash (the console would fail)
	Listed  bool     `json:"listed"`
}

// List reports every manifest in Dir (<game>.bin and <game>.<name>.bin; dated events included).
func List(game string) ([]Installed, error) {
	ents, err := os.ReadDir(Dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Installed{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Installed{}
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, game) || !strings.HasSuffix(n, ".bin") {
			continue
		}
		mode := strings.TrimSuffix(strings.TrimPrefix(n, game), ".bin")
		if mode != "" && (mode[0] != '.' || !validName(mode[1:])) {
			continue
		}
		mode = strings.TrimPrefix(mode, ".")
		data, err := os.ReadFile(filepath.Join(Dir, n))
		if err != nil {
			continue
		}
		it := Installed{File: n, Mode: mode, Bytes: len(data), Parts: []string{}, Missing: []string{}}
		if mode == "" {
			it.Mode, it.Listed = "default", true
		} else {
			it.Listed = modeListed(mode)
		}
		if m, err := Parse(data); err == nil {
			it.Counter, it.Label = m.Counter, m.Label
			for _, p := range m.Parts {
				it.Parts = append(it.Parts, p.Name())
				have, err := os.ReadFile(filepath.Join(Dir, "parts", p.Name()+".bin"))
				if err != nil || !hashOK(p, have) {
					it.Missing = append(it.Missing, p.Name())
				}
			}
		} else {
			it.Label = "INVALID: " + err.Error()
		}
		out = append(out, it)
	}
	return out, nil
}

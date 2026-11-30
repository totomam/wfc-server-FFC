// Package ffctable stores the live balance overlay ("FFCO" v1, ffc-decomp docs/sessions/s126-online/unsigned_table.md,
// s129-online). The data is unsigned: the server checks the wire format only (magic, version, n, length, CRC, file < 2);
// the console's signed package bounds-checks every row and ignores the whole overlay on any error.
package ffctable

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrTable = errors.New("table")

// Dir holds <game>.ffco (mode "" / "default") and <game>.<mode>.ffco, plus history/.
var Dir = "./balance"

const (
	HeaderLen = 16
	RowLen    = 8
	MaxRows   = 2000
)

func bad(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrTable, fmt.Sprintf(f, a...)) }

// Validate checks the wire format and returns the row count, serial and crc.
func Validate(b []byte) (rows int, serial, crc uint32, err error) {
	if len(b) < HeaderLen || string(b[:4]) != "FFCO" {
		return 0, 0, 0, bad("magic")
	}
	if binary.LittleEndian.Uint16(b[4:]) != 1 {
		return 0, 0, 0, bad("version")
	}
	n := int(binary.LittleEndian.Uint16(b[6:]))
	if n < 1 || n > MaxRows {
		return 0, 0, 0, bad("row count (1..%d)", MaxRows)
	}
	if len(b) != HeaderLen+RowLen*n {
		return 0, 0, 0, bad("length")
	}
	serial = binary.LittleEndian.Uint32(b[8:])
	crc = binary.LittleEndian.Uint32(b[12:])
	if crc32.ChecksumIEEE(b[HeaderLen:]) != crc {
		return 0, 0, 0, bad("crc")
	}
	for i := 0; i < n; i++ {
		if b[HeaderLen+RowLen*i] > 1 {
			return 0, 0, 0, bad("row %d: file", i)
		}
	}
	return n, serial, crc, nil
}

// ValidMode: 1..32 of a-z A-Z 0-9 _ - (same as the nas event / mode name rule).
func ValidMode(s string) bool {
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

// File: "" / "default" = <Dir>/<game>.ffco, else <Dir>/<game>.<mode>.ffco.
func File(game, mode string) (string, error) { return FileIn(Dir, game, mode) }

// FileIn is File for another directory (the balance editor can write to a scratch dir).
func FileIn(dir, game, mode string) (string, error) {
	if game == "" || strings.ContainsAny(game, "/\\.") {
		return "", bad("game")
	}
	if mode == "" || mode == "default" {
		return filepath.Join(dir, game+".ffco"), nil
	}
	if !ValidMode(mode) {
		return "", bad("mode name (1..32 of a-z A-Z 0-9 _ -)")
	}
	return filepath.Join(dir, game+"."+mode+".ffco"), nil
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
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
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// Result tells how an install went beyond the live file: the history copy is written first, and a failed history
// write doesn't stop the live change (HistoryOK false, HistoryErr = the reason, without paths).
type Result struct {
	History    string // the history entry's name (HistoryEntry.Name); "" when its write failed
	HistoryOK  bool
	HistoryErr string
}

// Warning is the text to show / log when the history copy failed, else "".
func (r Result) Warning() string {
	if r.HistoryOK {
		return ""
	}
	return "the live overlay was written but its history copy was not (" + r.HistoryErr + "): it cannot be rolled back to from the history"
}

// mu is the package-wide writer lock: every writer of an overlay directory (the admin table API through Install,
// the balance editor's publish / rollback / remove through InstallHeld) holds it around its read-check-write.
var mu sync.Mutex

// Lock takes the writer lock for a caller that reads and checks the live overlay before it writes with
// InstallHeld; Unlock releases it. Install / InstallIn take it themselves.
func Lock()   { mu.Lock() }
func Unlock() { mu.Unlock() }

var now = time.Now // history names; tests pin it

// Install validates data and writes it atomically, after a history copy. Empty data removes the file (= no
// overlay; history gets a "<file>.<time>-<n>.removed" note first).
func Install(game, mode string, data []byte) (Result, error) {
	return InstallIn(Dir, game, mode, data)
}

// errReason is err's text without the file paths os errors carry.
func errReason(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Op + ": " + le.Err.Error()
	}
	return err.Error()
}

var afterHistory func() // tests: runs between the history write and the live write

// InstallIn is Install for another directory; it takes the writer lock.
func InstallIn(dir, game, mode string, data []byte) (Result, error) {
	mu.Lock()
	defer mu.Unlock()
	return InstallHeld(dir, game, mode, data)
}

// InstallHeld is InstallIn for a caller that already holds Lock. The history copy is written BEFORE the live file, so every overlay
// players could have received is in the history. When the history write fails the live file is still written and
// the Result says so (err stays nil); when the live write fails, the new history entry is removed again.
func InstallHeld(dir, game, mode string, data []byte) (Result, error) {
	path, err := FileIn(dir, game, mode)
	if err != nil {
		return Result{}, err
	}
	if len(data) > 0 {
		if _, _, _, err := Validate(data); err != nil {
			return Result{}, err
		}
	}
	var res Result
	hist, herr := writeHistory(dir, filepath.Base(path), len(data) == 0, data)
	if herr != nil {
		res.HistoryErr = errReason(herr)
	} else {
		res.History, res.HistoryOK = filepath.Base(hist), true
	}
	if afterHistory != nil {
		afterHistory()
	}
	if len(data) == 0 {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	} else {
		err = writeAtomic(path, data)
	}
	if err != nil {
		if res.HistoryOK {
			_ = os.Remove(hist)
		}
		return Result{}, err
	}
	return res, nil
}

// writeHistory creates <dir>/history/<file>.<unix nanos>-<n>[.removed] with O_EXCL, n = 1, 2, ... on EEXIST, so two
// writers never share an entry, and writes data into it. Older names (<file>.<unix seconds>[-<k>]) stay readable.
func writeHistory(dir, base string, removed bool, data []byte) (string, error) {
	hdir := filepath.Join(dir, "history")
	if err := os.MkdirAll(hdir, 0o755); err != nil {
		return "", err
	}
	suffix := ""
	if removed {
		suffix = ".removed"
	}
	ns := now().UnixNano()
	for n := 1; n <= 1000; n++ {
		p := filepath.Join(hdir, fmt.Sprintf("%s.%d-%d%s", base, ns, n, suffix))
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(p)
			return "", err
		}
		return p, nil
	}
	return "", errors.New("history: no free entry name")
}

// HistoryEntry is one file in <dir>/history for a mode's overlay.
type HistoryEntry struct {
	Name    string    `json:"name"`
	Time    time.Time `json:"time"`
	Removed bool      `json:"removed"`
	Rows    int       `json:"rows"`
	Serial  uint32    `json:"serial"`
	CRC     string    `json:"crc"`
	Valid   bool      `json:"valid"`
}

// History lists the mode's history entries, newest first (invalid files are listed with Valid = false).
//
// History takes the package writer lock (Lock): a history copy is created and then written under that lock, so a
// reader never sees a partly written entry (review 6f3e3bb). Callers that already hold the lock use HistoryHeld.
func History(dir, game, mode string) ([]HistoryEntry, error) {
	Lock()
	defer Unlock()
	return historyHeld(dir, game, mode)
}

// HistoryHeld is History for a caller that holds Lock (the editor's publish computes the next serial inside it).
func HistoryHeld(dir, game, mode string) ([]HistoryEntry, error) { return historyHeld(dir, game, mode) }

func historyHeld(dir, game, mode string) ([]HistoryEntry, error) {
	path, err := FileIn(dir, game, mode)
	if err != nil {
		return nil, err
	}
	base := filepath.Base(path) + "."
	ents, err := os.ReadDir(filepath.Join(dir, "history"))
	if errors.Is(err, os.ErrNotExist) {
		return []HistoryEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []HistoryEntry{}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, base) {
			continue
		}
		rest := strings.TrimPrefix(name, base)
		he := HistoryEntry{Name: name}
		if strings.HasSuffix(rest, ".removed") {
			he.Removed = true
			rest = strings.TrimSuffix(rest, ".removed")
		}
		ts, seq, _ := strings.Cut(rest, "-")
		v, err := strconv.ParseInt(ts, 10, 64)
		if err != nil || !allDigits(ts) || (seq != "" && !allDigits(seq)) {
			continue
		}
		he.Time = histTime(ts, v)
		if !he.Removed {
			if b, err := os.ReadFile(filepath.Join(dir, "history", name)); err == nil {
				if n, s, c, err := Validate(b); err == nil {
					he.Rows, he.Serial, he.CRC, he.Valid = n, s, fmt.Sprintf("%08x", c), true
				}
			}
		} else {
			he.Valid = true
		}
		out = append(out, he)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.After(out[j].Time)
		}
		return histSeq(out[i].Name) > histSeq(out[j].Name)
	})
	return out, nil
}

// histTime: entry names hold unix seconds (older entries, up to 12 digits) or unix nanoseconds (newer ones).
func histTime(ts string, v int64) time.Time {
	if len(ts) > 12 {
		return time.Unix(0, v).UTC()
	}
	return time.Unix(v, 0).UTC()
}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

func histSeq(name string) int {
	name = strings.TrimSuffix(name, ".removed")
	i := strings.LastIndexByte(name, '.')
	_, seq, ok := strings.Cut(name[i+1:], "-")
	if !ok {
		return 1
	}
	n, _ := strconv.Atoi(seq)
	return n
}

// ReadHistory returns a history entry's bytes; name must be one History lists for the mode (no path tricks).
// It takes Lock, like History.
func ReadHistory(dir, game, mode, name string) ([]byte, error) {
	Lock()
	defer Unlock()
	list, err := historyHeld(dir, game, mode)
	if err != nil {
		return nil, err
	}
	for _, h := range list {
		if h.Name == name {
			return os.ReadFile(filepath.Join(dir, "history", name))
		}
	}
	return nil, bad("no such history entry")
}

type Installed struct {
	File   string `json:"file"`
	Mode   string `json:"mode"`
	Rows   int    `json:"rows"`
	Serial uint32 `json:"serial"`
	CRC    string `json:"crc"`
	Bytes  int    `json:"bytes"`
}

// List the game's installed overlays (invalid files are skipped), sorted by file name.
func List(game string) ([]Installed, error) { return ListIn(Dir, game) }

// ListIn is List for another directory.
func ListIn(dir, game string) ([]Installed, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Installed{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Installed{}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, game) || !strings.HasSuffix(name, ".ffco") {
			continue
		}
		mid := strings.TrimSuffix(strings.TrimPrefix(name, game), ".ffco")
		mode := "default"
		if mid != "" {
			if mid[0] != '.' || !ValidMode(mid[1:]) {
				continue
			}
			mode = mid[1:]
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		n, serial, crc, err := Validate(b)
		if err != nil {
			continue
		}
		out = append(out, Installed{name, mode, n, serial, fmt.Sprintf("%08x", crc), len(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}

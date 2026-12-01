package ffcedit

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"wwfc/ffcboot"
	"wwfc/ffctable"
)

// Catalog is a parsed <game>[.<mode>].base.json: the console's live values before any overlay, per record.
type Catalog struct {
	Format       int    `json:"format"`
	Game         string `json:"game"`
	SchemaSHA256 string `json:"schema_sha256"`
	Table        struct {
		Bytes  int    `json:"bytes"`
		CRC32  string `json:"crc32"`
		SHA256 string `json:"sha256"`
	} `json:"table"`
	Fields    map[string]map[string]catField `json:"fields"`
	Kinds     map[string]string              `json:"kinds"`
	Records   map[string][]*Record           `json:"records"`
	StatusIDs []int                          `json:"status_ids"`
	Package   struct {
		Counter       int    `json:"counter"`
		TailPoolBytes int    `json:"tail_pool_bytes"`
		Schema        string `json:"schema"`
	} `json:"package"`

	Path   string `json:"-"`
	fields [2]map[int]*Field
	recs   [2][]*Record
	status map[int64]bool
	// members[field] = the masked base values of that FK_MEM / FK_LOOK field over every creature that has it
	members map[int]map[uint32]bool
}

type catField struct {
	Name string `json:"name"`
	Min  int64  `json:"min"`
	Max  int64  `json:"max"`
}

// Field is one editable field: catalog name + range, built-in kind + width.
type Field struct {
	File  int    `json:"file"`
	Field int    `json:"field"`
	Name  string `json:"name"`
	Min   int64  `json:"min"`
	Max   int64  `json:"max"`
	Kind  int    `json:"kind"`
	Width int    `json:"-"`
}

// Record is one creature (file 0) or attack (file 1) with its base values (field number in decimal -> value).
type Record struct {
	ID   int              `json:"id"`
	Name string           `json:"name"`
	Base map[string]int64 `json:"base"`
	base map[int]int64
}

// Value returns the record's base value of field and whether the field resolves on the record.
func (r *Record) Value(field int) (int64, bool) {
	v, ok := r.base[field]
	return v, ok
}

// ParseCatalog decodes and checks a catalog: format 1, contiguous record ids, and every field's kind and range equal
// to the built-in pn_ovl.c v3 schema (a catalog for another schema is refused rather than half-applied).
func ParseCatalog(b []byte) (*Catalog, error) {
	c := &Catalog{}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	if c.Format != 1 {
		return nil, fmt.Errorf("catalog: format %d (want 1)", c.Format)
	}
	if c.Game == "" {
		return nil, errors.New("catalog: no game")
	}
	for f := 0; f < 2; f++ {
		fs := strconv.Itoa(f)
		c.fields[f] = map[int]*Field{}
		for k, cf := range c.Fields[fs] {
			n, err := strconv.Atoi(k)
			if err != nil || n < 0 || n > 255 {
				return nil, fmt.Errorf("catalog: file %d field %q", f, k)
			}
			s, ok := LookupSchema(f, n)
			if !ok {
				return nil, fmt.Errorf("catalog: file %d field 0x%02x is not in the server's schema v3", f, n)
			}
			kn, ok := KindNames[c.Kinds[fs+":"+k]]
			if !ok || kn != s.Kind || cf.Min != s.Min || cf.Max != s.Max {
				return nil, fmt.Errorf("catalog: file %d field 0x%02x kind/range differ from the server's schema v3 (catalog for another package version?)", f, n)
			}
			c.fields[f][n] = &Field{f, n, cf.Name, cf.Min, cf.Max, s.Kind, s.Width}
		}
		for i, r := range c.Records[fs] {
			if r == nil || r.ID != i {
				return nil, fmt.Errorf("catalog: file %d record %d has id %v (ids must be 0..n-1 in order)", f, i, r)
			}
			r.base = map[int]int64{}
			for k, v := range r.Base {
				n, err := strconv.Atoi(k)
				if err != nil || n < 0 || n > 255 {
					return nil, fmt.Errorf("catalog: file %d record %d field %q", f, i, k)
				}
				r.base[n] = v
			}
		}
		c.recs[f] = c.Records[fs]
	}
	c.status = map[int64]bool{}
	for _, s := range c.StatusIDs {
		c.status[int64(s)] = true
	}
	// s204-ai: package 103 took 4 KB of the table reservation for the CPU AI; the console's tail pool is now at most
	// MaxTailPoolBytes. A catalog made for the earlier layout (7,688 B) is capped here, so the editor never accepts an
	// overlay the console would refuse.
	if c.Package.TailPoolBytes > MaxTailPoolBytes {
		c.Package.TailPoolBytes = MaxTailPoolBytes
	}
	c.members = map[int]map[uint32]bool{}
	for n, fd := range c.fields[0] {
		if fd.Kind != KMem && fd.Kind != KLook {
			continue
		}
		m := map[uint32]bool{}
		for _, r := range c.recs[0] {
			if v, ok := r.base[n]; ok {
				m[mask(v, fd.Width)] = true
			}
		}
		c.members[n] = m
	}
	return c, nil
}

// MaxTailPoolBytes is the console's FK_STRUCT tail pool in package 103 (ffc-decomp mods/pkg_net, table reservation
// 42 KB: docs/online/PKG103.md "Memory budget"). Catalog tail_pool_bytes above it are capped to it.
const MaxTailPoolBytes = 3592 // 5,280 B pool above the table part minus the 1,688 B record cache (52 species at 5 moves, 68 B each)

// LoadCatalog reads and parses a catalog file.
func LoadCatalog(path string) (*Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := ParseCatalog(b)
	if err != nil {
		return nil, err
	}
	c.Path = path
	return c, nil
}

// FieldInfo returns the field of (file, field), nil if the catalog does not list it.
func (c *Catalog) FieldInfo(file, field int) *Field {
	if file < 0 || file > 1 {
		return nil
	}
	return c.fields[file][field]
}

// AllFields returns every field, sorted by file then field.
func (c *Catalog) AllFields() []*Field {
	var out []*Field
	for f := 0; f < 2; f++ {
		for _, fd := range c.fields[f] {
			out = append(out, fd)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Field < out[j].Field
	})
	return out
}

// Count is the record count of file.
func (c *Catalog) Count(file int) int { return len(c.recs[file]) }

// Rec returns record id of file, nil if there is none.
func (c *Catalog) Rec(file, id int) *Record {
	if file < 0 || file > 1 || id < 0 || id >= len(c.recs[file]) {
		return nil
	}
	return c.recs[file][id]
}

// StandardAttack: an attack record with the standard layout (pn_ovl.c ovl_atk), i.e. one whose base resolves fields.
func (c *Catalog) StandardAttack(id int64) bool {
	r := c.Rec(1, int(id))
	if id < 0 || id > 0xffff || r == nil {
		return false
	}
	return len(r.base) > 0
}

// StandardAttacks lists the standard attack ids.
func (c *Catalog) StandardAttacks() []int {
	var out []int
	for _, r := range c.recs[1] {
		if len(r.base) > 0 {
			out = append(out, r.ID)
		}
	}
	return out
}

// MemberValues lists the allowed values of a FK_MEM / FK_LOOK field (masked, sorted).
func (c *Catalog) MemberValues(field int) []uint32 {
	out := make([]uint32, 0, len(c.members[field]))
	for v := range c.members[field] {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// StatusOK: a status id the console accepts as ability_argument when the ability is 0x12.
func (c *Catalog) StatusOK(v int64) bool { return v >= 1 && c.status[v] }

// LookFields lists the appearance fields in schema order.
func LookFields() []int { return lookFields() }

// ---- catalog files ----

// CatalogFile: "" / "default" -> <dir>/<game>.base.json, else <dir>/<game>.<mode>.base.json.
func CatalogFile(dir, game, mode string) (string, error) {
	if game == "" || strings.ContainsAny(game, "/\\.") {
		return "", errors.New("game")
	}
	if mode == "" || mode == "default" {
		return filepath.Join(dir, game+".base.json"), nil
	}
	if !ffctable.ValidMode(mode) {
		return "", errors.New("mode name (1..32 of a-z A-Z 0-9 _ -)")
	}
	return filepath.Join(dir, game+"."+mode+".base.json"), nil
}

// CatalogModes lists the modes that have a catalog in dir ("default" first, then by name).
func CatalogModes(dir, game string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	def := false
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, game+".") || !strings.HasSuffix(n, ".base.json") {
			continue
		}
		mid := strings.TrimSuffix(strings.TrimPrefix(n, game), ".base.json")
		if mid == "" {
			def = true
		} else if mid[0] == '.' && ffctable.ValidMode(mid[1:]) && mid[1:] != "default" {
			out = append(out, mid[1:])
		}
	}
	sort.Strings(out)
	if def {
		out = append([]string{"default"}, out...)
	}
	return out
}

// Loader caches parsed catalogs by path, reloading a file when its size or mtime changes.
type Loader struct {
	mu    sync.Mutex
	cache map[string]loaded
}

type loaded struct {
	size int64
	mod  time.Time
	cat  *Catalog
	err  error
}

// ErrNoCatalog: no catalog file for the mode.
var ErrNoCatalog = errors.New("no catalog for this mode")

// Load returns the catalog of (dir, game, mode); ErrNoCatalog when the file does not exist.
func (l *Loader) Load(dir, game, mode string) (*Catalog, error) {
	path, err := CatalogFile(dir, game, mode)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoCatalog
	}
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cache == nil {
		l.cache = map[string]loaded{}
	}
	if e, ok := l.cache[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e.cat, e.err
	}
	c, err := LoadCatalog(path)
	l.cache[path] = loaded{st.Size(), st.ModTime(), c, err}
	return c, err
}

// ---- served table check ----

// ErrOtherPackage: the catalog does not describe the table the server serves for the mode.
var ErrOtherPackage = errors.New("catalog is for another package")

// TableSHA256 finds the base-table part of a mode's stage-0 manifest in bootDir (<game>[.<mode>].bin, parts/<hex16>.bin)
// and returns the SHA-256 of its table bytes. A table part is u32 off (4..8) | padding | "FFCB" table to the end.
func TableSHA256(bootDir, game, mode string) (string, error) {
	h, _, err := servedTable(bootDir, game, mode)
	return h, err
}

// servedTable: TableSHA256 plus the served manifest's package counter.
func servedTable(bootDir, game, mode string) (string, uint32, error) {
	name := game + ".bin"
	if mode != "" && mode != "default" {
		if !ffctable.ValidMode(mode) {
			return "", 0, errors.New("mode name")
		}
		name = game + "." + mode + ".bin"
	}
	m, err := os.ReadFile(filepath.Join(bootDir, name))
	if err != nil {
		return "", 0, fmt.Errorf("no package manifest served for this mode (%s)", name)
	}
	man, err := ffcboot.Parse(m)
	if err != nil {
		return "", 0, fmt.Errorf("package manifest %s: %v", name, err)
	}
	for _, p := range man.Parts {
		d, err := os.ReadFile(filepath.Join(bootDir, "parts", p.Name()+".bin"))
		if err != nil || len(d) < 8 {
			continue
		}
		off := binary.LittleEndian.Uint32(d)
		if off < 4 || off > 8 || int(off)+4 > len(d) || string(d[off:off+4]) != "FFCB" {
			continue
		}
		h := sha256.Sum256(d[off:])
		return hex.EncodeToString(h[:]), man.Counter, nil
	}
	return "", 0, fmt.Errorf("package manifest %s has no base-table part", name)
}

// CheckServed: nil when the catalog's table equals the table served for the mode, else why not
// (wrapping ErrOtherPackage when a table is served but differs).
// The catalog also names the package counter it was built for (its overlay schema): an older package can serve the
// SAME table bytes with an older schema (package 100 = schema v2 vs a v3 catalog for 103), and its consoles refuse any
// overlay that uses a newer field. So a served counter below the catalog's is refused too (review 2026-12-01).
func (c *Catalog) CheckServed(bootDir, mode string) error {
	h, counter, err := servedTable(bootDir, c.Game, mode)
	if err != nil {
		return err
	}
	if !strings.EqualFold(h, c.Table.SHA256) {
		return fmt.Errorf("%w (served table sha256 %.12s..., catalog %.12s...)", ErrOtherPackage, h, c.Table.SHA256)
	}
	if c.Package.Counter > 0 && int64(counter) < int64(c.Package.Counter) {
		return fmt.Errorf("%w (the catalog is for package %d or later, the server serves package %d: its consoles would "+
			"refuse rows of the newer overlay schema)", ErrOtherPackage, c.Package.Counter, counter)
	}
	return nil
}

package ffcedit

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"sort"
)

// Row is one overlay row: file 0 creature_defs / 1 attack_defs, field, record id, value.
type Row struct {
	File  int   `json:"file"`
	ID    int   `json:"id"`
	Field int   `json:"field"`
	Value int32 `json:"value"`
}

// RowError says which row (index in the overlay, -1 = the header) the console would refuse, and why.
type RowError struct {
	Row    int    `json:"row"`
	File   int    `json:"file"`
	ID     int    `json:"id"`
	Field  int    `json:"field"`
	Reason string `json:"reason"`
}

func (e *RowError) Error() string {
	if e.Row < 0 {
		return e.Reason
	}
	return fmt.Sprintf("row %d (file %d id %d field 0x%02x): %s", e.Row, e.File, e.ID, e.Field, e.Reason)
}

const (
	hdrLen = 16
	rowLen = 8
)

// ParseFFCO decodes an FFCO v1 file: header form (magic, version 1, 1..2000 rows, exact length, CRC) and the rows.
// Field / range / record rules are the catalog's (Catalog.Check).
func ParseFFCO(b []byte) (rows []Row, serial, crc uint32, err *RowError) {
	hdr := func(s string) *RowError { return &RowError{Row: -1, Reason: s} }
	if len(b) < hdrLen || string(b[:4]) != "FFCO" {
		return nil, 0, 0, hdr("bad magic (not an FFCO file)")
	}
	if binary.LittleEndian.Uint16(b[4:]) != 1 {
		return nil, 0, 0, hdr("version is not 1")
	}
	n := int(binary.LittleEndian.Uint16(b[6:]))
	if n < 1 || n > MaxRows {
		return nil, 0, 0, hdr(fmt.Sprintf("row count %d (1..%d)", n, MaxRows))
	}
	if len(b) != hdrLen+rowLen*n {
		return nil, 0, 0, hdr(fmt.Sprintf("length %d, want %d for %d rows", len(b), hdrLen+rowLen*n, n))
	}
	serial = binary.LittleEndian.Uint32(b[8:])
	crc = binary.LittleEndian.Uint32(b[12:])
	if crc32.ChecksumIEEE(b[hdrLen:]) != crc {
		return nil, 0, 0, hdr("CRC mismatch")
	}
	rows = make([]Row, n)
	for i := range rows {
		q := b[hdrLen+rowLen*i:]
		rows[i] = Row{int(q[0]), int(binary.LittleEndian.Uint16(q[2:])), int(q[1]), int32(binary.LittleEndian.Uint32(q[4:]))}
	}
	return rows, serial, crc, nil
}

// EncodeRows returns the 8-byte rows (as sent) and their CRC.
func EncodeRows(rows []Row) ([]byte, uint32) {
	b := make([]byte, 0, rowLen*len(rows))
	for _, r := range rows {
		b = append(b, byte(r.File), byte(r.Field))
		b = binary.LittleEndian.AppendUint16(b, uint16(r.ID))
		b = binary.LittleEndian.AppendUint32(b, uint32(r.Value))
	}
	return b, crc32.ChecksumIEEE(b)
}

// BuildFFCO encodes rows (in the given order) with serial.
func BuildFFCO(rows []Row, serial uint32) []byte {
	body, crc := EncodeRows(rows)
	b := []byte("FFCO\x01\x00")
	b = binary.LittleEndian.AppendUint16(b, uint16(len(rows)))
	b = binary.LittleEndian.AppendUint32(b, serial)
	b = binary.LittleEndian.AppendUint32(b, crc)
	return append(b, body...)
}

// SortRows orders rows by file, id, field (the editor's publish order).
func SortRows(rows []Row) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Field < b.Field
	})
}

// CheckFile is the console's PnOvlCheck: nil when the whole overlay would be applied, else the first refusal in
// the console's order (form, structure, rows, rebuilt move slots, cross rules).
func (c *Catalog) CheckFile(b []byte) (rows int, err *RowError) {
	rs, _, _, e := ParseFFCO(b)
	if e != nil {
		return 0, e
	}
	if errs := c.Check(rs, false); len(errs) > 0 {
		return 0, &errs[0]
	}
	return len(rs), nil
}

// Check validates rows against the catalog. all = false stops at the first refusal (the console's verdict);
// all = true keeps going and returns every problem found (for the editor; later phases skip rows already refused).
func (c *Catalog) Check(rows []Row, all bool) []RowError {
	v := &checker{c: c, rows: rows, all: all, bad: make([]bool, len(rows)), st: map[int]*structRec{}}
	if len(rows) < 1 || len(rows) > MaxRows {
		return []RowError{{Row: -1, Reason: fmt.Sprintf("row count %d (1..%d)", len(rows), MaxRows)}}
	}
	for _, phase := range []func() bool{v.form, v.structure, v.targets, v.structMoves, v.cross} {
		if !phase() && !all {
			break
		}
	}
	return v.errs
}

type structRec struct {
	first      int // index of the record's first structure row
	oc, c      int
	ally, enem bool
	slots      []int64 // base move slots (oc)
}

type checker struct {
	c    *Catalog
	rows []Row
	all  bool
	bad  []bool
	errs []RowError
	st   map[int]*structRec
	ord  []int // restructured ids in first-row order
}

// fail records a refusal for row i; returns false (so callers can `return v.fail(...)`).
func (v *checker) fail(i int, f string, a ...any) bool {
	r := v.rows[i]
	v.errs = append(v.errs, RowError{i, r.File, r.ID, r.Field, fmt.Sprintf(f, a...)})
	v.bad[i] = true
	return false
}

func (v *checker) name(file, field int) string {
	if fd := v.c.FieldInfo(file, field); fd != nil && fd.Name != "" {
		return fd.Name
	}
	return fmt.Sprintf("field 0x%02x", field)
}

// last is pn_ovl.c ovl_last: the value (file 0, field, id) will hold, the overlay's LAST row for it, else cur.
func (v *checker) last(id, field int, cur uint32) uint32 {
	for i := len(v.rows) - 1; i >= 0; i-- {
		q := v.rows[i]
		if q.File == 0 && q.Field == field && q.ID == id {
			return uint32(q.Value)
		}
	}
	return cur
}

func (v *checker) lastRow(id, field int) int {
	for i := len(v.rows) - 1; i >= 0; i-- {
		q := v.rows[i]
		if q.File == 0 && q.Field == field && q.ID == id {
			return i
		}
	}
	return -1
}

// creature returns the record when it resolves on the console (header + tail: the catalog lists its move count).
func (v *checker) creature(id int) *Record {
	r := v.c.Rec(0, id)
	if r == nil {
		return nil
	}
	if _, ok := r.base[FieldMoveCount]; !ok {
		return nil
	}
	return r
}

func baseU32(r *Record, field int) uint32 {
	x, _ := r.base[field]
	return uint32(x)
}

// form: ovl_form's per-row part (file, field known, value range).
func (v *checker) form() bool {
	ok := true
	for i, r := range v.rows {
		fd := v.c.FieldInfo(r.File, r.Field)
		switch {
		case r.File < 0 || r.File > 1:
			ok = v.fail(i, "file %d (0 creatures, 1 attacks)", r.File)
		case fd == nil:
			ok = v.fail(i, "unknown field 0x%02x", r.Field)
		case int64(r.Value) < fd.Min || int64(r.Value) > fd.Max:
			ok = v.fail(i, "%s = %d is out of range %d..%d", fd.Name, r.Value, fd.Min, fd.Max)
		}
		if !v.all && !ok {
			return false
		}
	}
	return ok
}

func isStruct(r Row) bool {
	return r.File == 0 && r.Field >= FieldMoveCount && r.Field <= FieldHasEnemy
}

// structure: ovl_struct / ovl_struct_one, every record with structure rows once (its first such row), pool budget.
func (v *checker) structure() bool {
	ok := true
	used := 0
	for i, q := range v.rows {
		if !isStruct(q) || v.bad[i] {
			continue
		}
		if _, seen := v.st[q.ID]; seen {
			continue
		}
		if !v.structOne(i, q.ID, &used) {
			ok = false
			if !v.all {
				return false
			}
		}
	}
	return ok
}

func (v *checker) structOne(i, id int, used *int) bool {
	r := v.creature(id)
	if r == nil {
		v.st[id] = nil
		return v.fail(i, "creature %d does not exist", id)
	}
	oc := int(baseU32(r, FieldMoveCount))
	if oc > 8 {
		v.st[id] = nil
		return v.fail(i, "creature %d has %d moves in the base data (max 8)", id, oc)
	}
	s := &structRec{first: i, oc: oc}
	for k := 0; k < oc; k++ {
		x, ok := r.base[FieldMoveSlot0+k]
		if !ok {
			v.st[id] = nil
			return v.fail(i, "creature %d: base move slot %d missing from the catalog", id, k)
		}
		s.slots = append(s.slots, x)
	}
	c := v.last(id, FieldMoveCount, uint32(oc))
	al := v.last(id, FieldHasAlly, b2u(baseU32(r, FieldHasAlly) != 0))
	en := v.last(id, FieldHasEnemy, b2u(baseU32(r, FieldHasEnemy) != 0))
	if c < 1 || c > maxStructMoves || al > 1 || en > 1 {
		v.st[id] = nil
		return v.fail(i, "move count %d (1..%d) / support flags %d %d (0/1)", int32(c), maxStructMoves, int32(al), int32(en))
	}
	s.c, s.ally, s.enem = int(c), al == 1, en == 1
	a4 := (s.c + 1) / 2 * 4
	need := 36 + 2*a4 + (s.c+3)/4*4
	if s.ally && baseU32(r, FieldHasAlly) == 0 {
		need += 4
	}
	if s.enem && baseU32(r, FieldHasEnemy) == 0 {
		need += 4
	}
	v.st[id] = s
	v.ord = append(v.ord, id)
	if *used+need > v.c.Package.TailPoolBytes {
		return v.fail(i, "structure changes need %d bytes of the console's tail pool, only %d available (fewer restructured species)",
			*used+need, v.c.Package.TailPoolBytes)
	}
	*used += need
	return true
}

func b2u(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

// targets: ovl_target with checks, every non-structure row.
func (v *checker) targets() bool {
	ok := true
	for i, q := range v.rows {
		if isStruct(q) || v.bad[i] {
			continue
		}
		if !v.target(i, q) {
			ok = false
			if !v.all {
				return false
			}
		}
	}
	return ok
}

func (v *checker) target(i int, q Row) bool {
	fd := v.c.FieldInfo(q.File, q.Field)
	if q.File == 1 {
		r := v.c.Rec(1, q.ID)
		if r == nil {
			return v.fail(i, "attack %d does not exist", q.ID)
		}
		if len(r.base) == 0 {
			return v.fail(i, "attack %d has no standard layout (not editable)", q.ID)
		}
		if _, ok := r.base[q.Field]; !ok {
			return v.fail(i, "%s does not exist on attack %d (fewer hits?)", fd.Name, q.ID)
		}
		return true
	}
	r := v.creature(q.ID)
	if r == nil {
		return v.fail(i, "creature %d does not exist", q.ID)
	}
	_, inBase := r.base[q.Field]
	s := v.st[q.ID]
	switch fd.Kind {
	case KHdr, KMem, KLook, KMref:
		if !inBase {
			return v.fail(i, "%s does not exist on creature %d", fd.Name, q.ID)
		}
		// FK_MEM only: an FK_LOOK row is checked through its record's final set (cross / ovl_look_ok), so a look row
		// a later row overrides may hold any value (pn_ovl.c ovl_target checks ovl_member for FK_MEM alone)
		if fd.Kind == KMem && !v.c.members[q.Field][mask(int64(q.Value), fd.Width)] {
			return v.fail(i, "%s = %d is not used by any species (only existing values can be swapped in)", fd.Name, q.Value)
		}
		if fd.Kind == KMref && q.Value != 0 && !v.c.StandardAttack(int64(q.Value)) {
			return v.fail(i, "%s = %d is not a standard move", fd.Name, q.Value)
		}
	case KSup:
		enemy, which := q.Field >= FieldEnemySup0, "ally"
		if enemy {
			which = "enemy"
		}
		present := inBase
		if s != nil {
			present = s.ally
			if enemy {
				present = s.enem
			}
		}
		if !present {
			return v.fail(i, "creature %d has no %s support (set has_%s_support = 1 first)", q.ID, which, which)
		}
	case KArr, KMove, KArr8:
		count := int(baseU32(r, FieldMoveCount))
		if s != nil {
			count = s.c
		}
		var k int
		switch {
		case fd.Kind == KMove:
			k = q.Field - FieldMoveSlot0
		case fd.Kind == KArr8:
			k = q.Field - FieldOrder0
		case q.Field < FieldAllySup0:
			k = q.Field - FieldLearn0
		default: // rank_hp: its own count, unchanged by structure
			if !inBase {
				return v.fail(i, "%s does not exist on creature %d", fd.Name, q.ID)
			}
			return true
		}
		if k >= count || (s == nil && !inBase) {
			return v.fail(i, "%s: creature %d has only %d moves", fd.Name, q.ID, count)
		}
		if fd.Kind == KMove && !v.c.StandardAttack(int64(q.Value)) {
			return v.fail(i, "%s = %d is not a standard move", fd.Name, q.Value)
		}
		if fd.Kind == KArr8 && uint32(q.Value) > uint32(count) {
			return v.fail(i, "%s = %d is above the move count %d", fd.Name, q.Value, count)
		}
	default:
		return v.fail(i, "field 0x%02x kind %d", q.Field, fd.Kind)
	}
	return true
}

// structMoves: ovl_struct_moves, every slot of a rebuilt tail must end with a standard move.
func (v *checker) structMoves() bool {
	ok := true
	for _, id := range v.ord {
		s := v.st[id]
		for k := 0; k < s.c; k++ {
			cur := uint32(0)
			if k < s.oc {
				cur = uint32(s.slots[k])
			}
			m := v.last(id, FieldMoveSlot0+k, cur)
			if v.c.StandardAttack(int64(m)) {
				continue
			}
			at := v.lastRow(id, FieldMoveSlot0+k)
			if at < 0 {
				at = s.first
			}
			if k >= s.oc && v.lastRow(id, FieldMoveSlot0+k) < 0 {
				v.fail(at, "creature %d: added move slot %d needs a move (set move_slot%d)", id, k, k)
			} else {
				v.fail(at, "creature %d: move slot %d = %d is not a standard move", id, k, int32(m))
			}
			ok = false
			if !v.all {
				return false
			}
		}
	}
	return ok
}

// cross: ovl_cross, NET-21 (ability 0x12 -> ability_argument is a live status id) and the appearance set rule.
func (v *checker) cross() bool {
	ok := true
	lookDone := map[int]bool{}
	ablDone := map[int]bool{}
	for i, q := range v.rows {
		if q.File != 0 || v.bad[i] {
			continue
		}
		fd := v.c.FieldInfo(0, q.Field)
		if fd == nil {
			continue
		}
		good := true
		if q.Field == FieldAbility || q.Field == FieldAbilityArg {
			if ablDone[q.ID] {
				continue
			}
			ablDone[q.ID] = true
			r := v.creature(q.ID)
			if r == nil {
				good = v.fail(i, "creature %d does not exist", q.ID)
			} else if v.last(q.ID, FieldAbility, baseU32(r, FieldAbility)&0xff) == abilityStatus {
				arg := v.last(q.ID, FieldAbilityArg, baseU32(r, FieldAbilityArg)&0xffff)
				if !v.c.StatusOK(int64(arg)) {
					good = v.fail(i, "ability 0x12 (start with a status) needs ability_argument = a status id (got %d)", int32(arg))
				}
			}
		} else if fd.Kind == KLook {
			if lookDone[q.ID] {
				continue
			}
			lookDone[q.ID] = true
			if !v.lookOK(q.ID) {
				good = v.fail(i, "creature %d: the appearance fields together must equal one existing species' appearance", q.ID)
			}
		}
		if !good {
			ok = false
			if !v.all {
				return false
			}
		}
	}
	return ok
}

// lookOK: ovl_look_ok, the record's final appearance set (rows, else base) equals one species' base set.
func (v *checker) lookOK(id int) bool {
	r := v.creature(id)
	if r == nil {
		return false
	}
	lf := lookFields()
	fin := make([]uint32, len(lf))
	for j, f := range lf {
		w := v.c.fields[0][f]
		b, ok := r.base[f]
		if w == nil || !ok {
			return false
		}
		fin[j] = mask(int64(v.last(id, f, mask(b, w.Width))), w.Width)
	}
	for _, s := range v.c.recs[0] {
		if _, ok := s.base[FieldMoveCount]; !ok {
			continue
		}
		match := true
		for j, f := range lf {
			b, ok := s.base[f]
			if !ok || mask(b, v.c.fields[0][f].Width) != fin[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// LookSpecies lists the creatures whose base has a full appearance set (the "looks like" choices).
func (c *Catalog) LookSpecies() []int {
	var out []int
	lf := lookFields()
	for _, s := range c.recs[0] {
		if _, ok := s.base[FieldMoveCount]; !ok {
			continue
		}
		full := true
		for _, f := range lf {
			if _, ok := s.base[f]; !ok || c.fields[0][f] == nil {
				full = false
				break
			}
		}
		if full {
			out = append(out, s.ID)
		}
	}
	return out
}

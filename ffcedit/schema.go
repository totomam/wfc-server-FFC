// Package ffcedit checks a live balance overlay ("FFCO" v1) the way the console does before it applies one, and
// builds overlays from an editor draft. The rules are a Go twin of the package's overlay core (ffc-decomp
// mods/pkg_net/lib/pn_ovl.c, schema v3 / s200): the console refuses the WHOLE overlay when any rule fails, so the
// server refuses it first and can say which row is at fault.
//
// The console checks rows against its live archives (stock data + the package's base table). The server has no
// archives: it uses a catalog file (not in git, built offline from the user's ROM) that lists, per record, every
// field value as the console reads it before the overlay. A field present in a record's `base` resolves on that
// record (the console can write it); an attack record with an empty base is not a standard-layout attack.
package ffcedit

// Field kinds (pn_ovl.c FK_*).
const (
	KHdr    = 0  // fixed record-header field
	KHitFP  = 1  // attack hit k FP cost (k < the attack's hit count)
	KHitDmg = 2  // attack hit k damage
	KTot    = 3  // attack total word (FP / damage)
	KEff    = 4  // attack effect byte (chance / turns)
	KArr    = 5  // creature tail u16 array slot k (learn rank, LP per rank)
	KMove   = 6  // move list slot k -> a standard-layout attack
	KSup    = 7  // support k (i8), needs the support to be present
	KMem    = 8  // header id: the value must already be used at that offset by some creature
	KMref   = 9  // header attack reference: 0 or a standard-layout attack
	KLook   = 10 // appearance: FK_MEM + the whole set must equal one species' set
	KArr8   = 11 // u8 move menu order slot k: value <= the move count
	KStruct = 12 // tail structure: move count, ally / enemy support present
)

// KindNames maps the catalog's kind strings to the kinds above.
var KindNames = map[string]int{
	"FK_HDR": KHdr, "FK_HIT_FP": KHitFP, "FK_HIT_DMG": KHitDmg, "FK_TOT": KTot, "FK_EFF": KEff, "FK_ARR": KArr,
	"FK_MOVE": KMove, "FK_SUP": KSup, "FK_MEM": KMem, "FK_MREF": KMref, "FK_LOOK": KLook, "FK_ARR8": KArr8,
	"FK_STRUCT": KStruct,
}

// schemaRow mirrors one g_ovl_schema row: fields field..field+n-1 of `file`, kind, byte width, value range.
type schemaRow struct {
	file, field, kind, w, n int
	min, max                int64
}

// schema is pn_ovl.c g_ovl_schema v3 (s200), in the same order (the look check walks FK_LOOK rows in this order).
// Offsets are not needed: the catalog already holds every value read at its offset.
var schema = []schemaRow{
	{0, 0x00, KHdr, 1, 1, 1, 6},
	{0, 0x01, KHdr, 1, 16, 0, 255},
	{0, 0x11, KHdr, 1, 3, 0, 100},
	{0, 0x14, KHdr, 1, 1, 0, 20},
	{0, 0x15, KHdr, 1, 1, 1, 3},
	{0, 0x16, KMref, 2, 1, 0, 0x7fff},
	{0, 0x17, KHdr, 2, 1, 0, 1000},
	{0, 0x18, KHdr, 4, 1, -0x80000000, 0x7fffffff},
	{0, 0x19, KMem, 1, 1, 0, 255},
	{0, 0x1a, KMem, 1, 4, 0, 255},
	{0, 0x1e, KMem, 2, 1, 0, 0xffff},
	{0, 0x1f, KMem, 2, 1, 0, 0xffff},
	{0, 0x20, KMove, 2, 8, 0, 0x7fff},
	{0, 0x28, KArr, 2, 8, 0, 20},
	{0, 0x30, KSup, 1, 4, -100, 100},
	{0, 0x34, KSup, 1, 4, -100, 100},
	{0, 0x38, KArr, 2, 20, 1, 999},
	{0, 0x4c, KHdr, 1, 8, 0, 255},
	{0, 0x54, KHdr, 1, 8, 0, 1},
	{0, 0x5c, KMem, 2, 2, 0, 0xffff},
	{0, 0x5e, KMem, 2, 1, 0, 0xffff},
	{0, 0x5f, KMem, 2, 1, 0, 0xffff},
	{0, 0x60, KMref, 2, 1, 0, 0x7fff},
	{0, 0x61, KHdr, 2, 1, 0, 0xffff},
	{0, 0x62, KMem, 2, 1, 0, 0xffff},
	{0, 0x63, KMem, 2, 1, 0, 0xffff},
	{0, 0x64, KArr8, 1, 5, 1, 5},
	{0, 0x69, KStruct, 4, 1, 1, 5},
	{0, 0x6a, KStruct, 4, 1, 0, 1},
	{0, 0x6b, KStruct, 4, 1, 0, 1},
	{0, 0x70, KLook, 2, 1, 0, 0xffff},
	{0, 0x71, KLook, 2, 5, 0, 0xffff},
	{0, 0x76, KLook, 2, 4, 0, 0xffff},
	{0, 0x7a, KLook, 2, 1, 0, 0xffff},
	{0, 0x7b, KLook, 4, 13, -0x80000000, 0x7fffffff},
	{1, 0x00, KHitFP, 2, 8, 0, 999},
	{1, 0x08, KHitDmg, 2, 8, 0, 9999},
	{1, 0x10, KTot, 2, 1, 0, 999},
	{1, 0x11, KTot, 2, 1, 0, 9999},
	{1, 0x12, KEff, 1, 1, 0, 100},
	{1, 0x13, KEff, 1, 1, 0, 9},
}

// Fixed field numbers the rules name.
const (
	FieldAbility    = 0x14
	FieldAbilityArg = 0x17
	FieldMoveSlot0  = 0x20
	FieldLearn0     = 0x28
	FieldAllySup0   = 0x30
	FieldEnemySup0  = 0x34
	FieldOrder0     = 0x64
	FieldMoveCount  = 0x69
	FieldHasAlly    = 0x6a
	FieldHasEnemy   = 0x6b
	abilityStatus   = 0x12 // PN_OVL_ABL_STATUS: ability_argument is a status id
	maxStructMoves  = 5    // PN_OVL_STRUCT_MAX_MOVES
	MaxRows         = 2000 // PN_OVL_MAX_ROWS
)

// SchemaField is the built-in schema entry of one (file, field).
type SchemaField struct {
	Kind, Width int
	Min, Max    int64
}

// LookupSchema returns the built-in pn_ovl.c entry of (file, field).
func LookupSchema(file, field int) (SchemaField, bool) {
	for _, s := range schema {
		if s.file == file && field >= s.field && field < s.field+s.n {
			return SchemaField{s.kind, s.w, s.min, s.max}, true
		}
	}
	return SchemaField{}, false
}

// lookFields lists the FK_LOOK fields in schema order (24 on v3).
func lookFields() []int {
	var out []int
	for _, s := range schema {
		if s.kind == KLook {
			for k := 0; k < s.n; k++ {
				out = append(out, s.field+k)
			}
		}
	}
	return out
}

func mask(v int64, w int) uint32 {
	switch w {
	case 1:
		return uint32(v) & 0xff
	case 2:
		return uint32(v) & 0xffff
	}
	return uint32(v)
}

// SchemaEntry is one built-in schema row: fields Field..Field+N-1 of File.
type SchemaEntry struct {
	File, Field, N, Kind, Width int
	Min, Max                    int64
}

// Schema returns the built-in pn_ovl.c v3 schema rows in order.
func Schema() []SchemaEntry {
	out := make([]SchemaEntry, len(schema))
	for i, s := range schema {
		out[i] = SchemaEntry{s.file, s.field, s.n, s.kind, s.w, s.min, s.max}
	}
	return out
}

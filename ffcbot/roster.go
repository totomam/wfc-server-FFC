package main

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
)

// The official vivosaur roster (batch 23, owner: "Make sure you have the official long and short names of every
// vivo"). data/vivosaurs.tsv, embedded: one line per vivosaur, "id<TAB>short name<TAB>long name<TAB>tier<TAB>form<TAB>row"
// after a header.
//   - names: the NA short and long names as stored in the ROM; each is unique (ignoring case) across both columns.
//   - id: the in-game number; a super evolution shares its base form's id, so row (unique) is the key.
//   - form: "base" or "super evolution of <short name>".
//   - tier: the community list "Tier List Vivosaur Placement Explanations" (as of 11/20/26), the seed of
//     vivosaur_tiers (store_batch23.go); the mods own the tier list after that.
//
// vivosaur_tiers is keyed by the short name; /tierlist, autocomplete and /mod tier-set take either name.

//go:embed data/vivosaurs.tsv
var rosterTSV string

// Vivosaur is one roster line.
type Vivosaur struct {
	Row   int
	ID    int
	Short string
	Long  string
	Tier  string // the seed tier
	Form  string // "base" or "super evolution of X"
}

// SuperEvolution: the form is a super evolution.
func (v Vivosaur) SuperEvolution() bool { return v.Form != "base" }

// Roster: the roster in file order, with a lookup by short or long name (lower case).
type Roster struct {
	List    []Vivosaur
	byName  map[string]int // lower(short or long) -> index in List
	byLoose map[string]int // looseVivoName(short or long) -> index in List, -1 when two vivosaurs share it
}

// ParseRoster reads the TSV; names must be plain (SanitizeVivoName), rows unique, names unique across both columns.
func ParseRoster(tsv string) (*Roster, error) {
	r := &Roster{byName: map[string]int{}, byLoose: map[string]int{}}
	rows := map[int]bool{}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(tsv, "\r\n", "\n"), "\n"), "\n")
	if len(lines) < 2 || lines[0] != "id\tshort name\tlong name\ttier\tform\trow" {
		return nil, fmt.Errorf("roster: unexpected header")
	}
	for n, line := range lines[1:] {
		f := strings.Split(line, "\t")
		if len(f) != 6 {
			return nil, fmt.Errorf("roster line %d: %d fields", n+2, len(f))
		}
		id, err1 := strconv.Atoi(f[0])
		row, err2 := strconv.Atoi(f[5])
		if err1 != nil || err2 != nil || id <= 0 || row <= 0 {
			return nil, fmt.Errorf("roster line %d: bad id or row", n+2)
		}
		v := Vivosaur{Row: row, ID: id, Short: f[1], Long: f[2], Tier: f[3], Form: f[4]}
		if rows[row] {
			return nil, fmt.Errorf("roster line %d: row %d twice", n+2, row)
		}
		rows[row] = true
		for _, name := range []string{v.Short, v.Long} {
			if name == "" || SanitizeVivoName(name) != name {
				return nil, fmt.Errorf("roster line %d: name %q", n+2, name)
			}
		}
		if v.Tier == "" || (v.Form != "base" && !strings.HasPrefix(v.Form, "super evolution of ")) {
			return nil, fmt.Errorf("roster line %d: tier or form", n+2)
		}
		k := len(r.List)
		for _, name := range []string{v.Short, v.Long} {
			if j, ok := r.byName[strings.ToLower(name)]; ok && j != k {
				return nil, fmt.Errorf("roster line %d: name %q twice", n+2, name)
			}
			r.byName[strings.ToLower(name)] = k
			loose := looseVivoName(name)
			if j, ok := r.byLoose[loose]; ok && j != k {
				r.byLoose[loose] = -1
			} else {
				r.byLoose[loose] = k
			}
		}
		r.List = append(r.List, v)
	}
	return r, nil
}

// looseVivoName: name in lower case without spaces and hyphens, so "trex" and "t rex" find T-Rex.
func looseVivoName(name string) string {
	return strings.NewReplacer("-", "", " ", "").Replace(strings.ToLower(name))
}

// Lookup: the vivosaur whose short or long name is name (ignoring case, spaces and hyphens).
func (r *Roster) Lookup(name string) (Vivosaur, bool) {
	if r == nil {
		return Vivosaur{}, false
	}
	name = SanitizeVivoName(name)
	k, ok := r.byName[strings.ToLower(name)]
	if !ok {
		k, ok = r.byLoose[looseVivoName(name)]
	}
	if !ok || k < 0 {
		return Vivosaur{}, false
	}
	return r.List[k], true
}

// Canonical: the short name of name when it is in the roster (either name), else name itself; known = in the roster.
func (r *Roster) Canonical(name string) (string, bool) {
	if v, ok := r.Lookup(name); ok {
		return v.Short, true
	}
	return name, false
}

// roster: the embedded roster (a bad file fails every test and the start).
var roster = mustRoster()

func mustRoster() *Roster {
	r, err := ParseRoster(rosterTSV)
	if err != nil {
		panic(err)
	}
	return r
}

// Canonicalize: Canonical without the flag.
func (r *Roster) Canonicalize(name string) string {
	n, _ := r.Canonical(name)
	return n
}

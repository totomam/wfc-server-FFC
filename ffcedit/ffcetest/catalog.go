package ffcetest

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"wwfc/ffcedit"
)

// CatalogJSON is a synthetic catalog (no game data, every built-in field): creatures 0 (no tail, does not resolve), 1 (2 moves, ally support),
// 2 (4 moves, no support), 3 (1 move, both supports); attacks 0 and 3 non-standard, 1 (1 hit) and 2 (2 hits).
func CatalogJSON(pool int) []byte {
	fields := map[string]map[string]any{"0": {}, "1": {}}
	kinds := map[string]string{}
	kname := map[int]string{}
	for k, v := range ffcedit.KindNames {
		kname[v] = k
	}
	for _, s := range ffcedit.Schema() {
		for k := 0; k < s.N; k++ {
			f := s.Field + k
			fields[strconv.Itoa(s.File)][strconv.Itoa(f)] = map[string]any{"name": fmt.Sprintf("f%d_%02x", s.File, f), "min": s.Min, "max": s.Max}
			kinds[fmt.Sprintf("%d:%d", s.File, f)] = kname[s.Kind]
		}
	}
	creature := func(id, moves, ally, enemy int) map[string]any {
		b := map[string]int64{}
		set := func(f int, v int64) { b[strconv.Itoa(f)] = v }
		for f := 0; f <= 0x13; f++ {
			set(f, 1+int64(id))
		}
		set(0x14, 0)
		set(0x15, 1)
		set(0x16, 0)
		set(0x17, 0)
		set(0x18, -1)
		for f := 0x19; f <= 0x1f; f++ {
			set(f, 10*int64(id))
		}
		for f := 0x4c; f <= 0x63; f++ {
			set(f, 0)
		}
		set(0x5f, 100+int64(id))
		set(0x60, 1)
		for f := 0x70; f <= 0x87; f++ {
			set(f, 1000*int64(id)+int64(f))
		}
		set(0x7b, -5*int64(id)) // signed i32 look value
		if moves >= 0 {
			for k := 0; k < moves; k++ {
				set(0x20+k, 1)
				set(0x28+k, 1)
				set(0x64+k, int64(k+1))
			}
			if ally == 1 {
				for k := 0; k < 4; k++ {
					set(0x30+k, -10)
				}
			}
			if enemy == 1 {
				for k := 0; k < 4; k++ {
					set(0x34+k, 10)
				}
			}
			for k := 0; k < 20; k++ {
				set(0x38+k, 100)
			}
			set(0x69, int64(moves))
			set(0x6a, int64(ally))
			set(0x6b, int64(enemy))
		}
		return map[string]any{"id": id, "name": fmt.Sprintf("C%d", id), "base": b}
	}
	attack := func(id, hits int) map[string]any {
		b := map[string]int64{}
		if hits > 0 {
			for k := 0; k < hits; k++ {
				b[strconv.Itoa(k)] = 10
				b[strconv.Itoa(8+k)] = 20
			}
			for f := 0x10; f <= 0x13; f++ {
				b[strconv.Itoa(f)] = 5
			}
		}
		return map[string]any{"id": id, "name": fmt.Sprintf("A%d", id), "base": b}
	}
	c := map[string]any{
		"format": 1, "game": "VDEE",
		"table":         map[string]any{"bytes": 4, "crc32": "00000000", "sha256": strings.Repeat("ab", 32)},
		"schema_sha256": "x",
		"fields":        fields, "kinds": kinds,
		"records": map[string]any{
			"0": []any{creature(0, -1, 0, 0), creature(1, 2, 1, 0), creature(2, 4, 0, 0), creature(3, 1, 1, 1)},
			"1": []any{attack(0, 0), attack(1, 1), attack(2, 2), attack(3, 0)},
		},
		"status_ids": []int{1, 2, 3},
		"package":    map[string]any{"counter": 1, "tail_pool_bytes": pool, "schema": "v3"},
	}
	b, _ := json.Marshal(c)
	return b
}

package sake

import (
	"strconv"
	"wwfc/database"
)

// dental2ds tbl_main_na value ranges (FFC decomp, branch claude/bonus-data-team-plaza-qupl5n,
// docs/sessions/s210-online/plaza_fields.md; code-read, not run in an emulator). A Team Plaza record is downloaded and
// shown, or battled, on OTHER players' consoles, and the game trusts it: a huge rev_id or after_id indexes a table
// with the raw 32-bit value (team info screen, likely crash), ai above 16 reads past the tactics table, and over-long
// names overflow fixed buffers. So the server refuses values a real save can't hold. These checks apply to
// CreateRecord/UpdateRecord input only: server-made boss/PvE records are written to the database directly.

func ffcIntIn(value string, lo, hi int) bool {
	v, err := strconv.Atoi(value)
	return err == nil && v >= lo && v <= hi
}

// isFFCPlayerLevel: player_level 1..20. Above 20 acts as 20; 0 reads a null pointer on the viewer's console.
func isFFCPlayerLevel(value string) bool { return ffcIntIn(value, 1, 20) }

// isFFCPlayerSymbol: player_symbol 1..200 (the in-game choices). Outside 1..721 the info screen asks for an image
// file that doesn't exist.
func isFFCPlayerSymbol(value string) bool { return ffcIntIn(value, 1, 200) }

// isFFCFormation: 0 or 1. How battle treats other values is not verified, so they are refused.
func isFFCFormation(value string) bool { return ffcIntIn(value, 0, 1) }

// isFFCTeamRank: team_rank is the strength of a team's three battle vivosaurs as the game adds it up, 0 for none (batch 132).
// 9999 is the highest value the game's own search asks for. The stock game reaches 1279 at most (decomp: every trio of Rank
// 20, with 255 fossil points); the balance package can go higher, and a record doesn't say which game it came from.
func isFFCTeamRank(value string) bool { return ffcIntIn(value, 0, 9999) }

// isFFCRevID: rev_id_1..5 is 0 (empty slot) or a vivosaur id 1..210, except 193..198. The team info screen uses the
// full 32-bit value as a table index; in battle 211..255 give a garbage vivosaur.
func isFFCRevID(value string) bool {
	v, err := strconv.Atoi(value)
	if err != nil {
		return false
	}
	return v == 0 || (v >= 1 && v <= 210 && (v < 193 || v > 198))
}

// ffcSlotRule: one per-vivosaur field rule, checked only when that slot's rev_id_N is not 0 (an empty slot's other
// fields are never read by the viewer's console).
type ffcSlotRule struct {
	suffix string
	ok     func(string) bool
}

// Part points (head/body/arm/leg _pt, after_pt): decomp gives 0..100 for a normal save, but the game keeps only the
// low 8 bits ("safe"), and a real stored record (owner's team, 2026-12-05) has 125 in every part. Refusing that
// would lock a real player's team out, so the server enforces the crash-safety bound 0..255 instead.
var ffcSlotRules = []ffcSlotRule{
	{"rank", func(v string) bool { return ffcIntIn(v, 0, 20) }},
	{"bp", func(v string) bool { return ffcIntIn(v, 0, 1000) }},
	{"head_id", func(v string) bool { return ffcIntIn(v, 0, 2) }},
	{"body_id", func(v string) bool { return ffcIntIn(v, 0, 2) }},
	{"arm_id", func(v string) bool { return ffcIntIn(v, 0, 2) }},
	{"leg_id", func(v string) bool { return ffcIntIn(v, 0, 2) }},
	{"head_pt", func(v string) bool { return ffcIntIn(v, 1, 255) }}, // head_pt 0 -> rank 0, garbage stats
	{"body_pt", func(v string) bool { return ffcIntIn(v, 0, 255) }},
	{"arm_pt", func(v string) bool { return ffcIntIn(v, 0, 255) }},
	{"leg_pt", func(v string) bool { return ffcIntIn(v, 0, 255) }},
	// after_id: 0 or a fossil-rock id up to 904 (only 900..904 change anything; 999..1023 read garbage and large
	// values likely crash the info screen). Any rock id is a legal save value, so 1..899 stays allowed.
	{"after_id", func(v string) bool { return ffcIntIn(v, 0, 904) }},
	{"after_pt", func(v string) bool { return ffcIntIn(v, 0, 255) }},
}

// checkFFCTblMainNaRecord checks the rules that depend on more than one field: each non-empty vivosaur slot's
// fields. fields is the whole record as it will be stored (create: the input; update: the stored record with the
// input applied). It returns the first offending field name, or "" if the record is fine. A slot field that is
// absent is skipped here (create's RequireAllFields refuses missing fields separately).
func checkFFCTblMainNaRecord(fields map[string]database.SakeField) string {
	for slot := 1; slot <= 5; slot++ {
		n := strconv.Itoa(slot)
		id, ok := fields["rev_id_"+n]
		if !ok || id.Value == "0" {
			continue
		}
		for _, rule := range ffcSlotRules {
			name := "rev" + n + "_" + rule.suffix
			if f, present := fields[name]; present && !rule.ok(f.Value) {
				return name
			}
		}
	}
	return ""
}

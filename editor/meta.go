package editor

import "wwfc/ffcedit"

// Page groups and risk notes per field (field numbers of the overlay schema v3; names come from the catalog).

func fieldGroup(file, f int) string {
	if file == 1 {
		if f >= 0x12 {
			return "effect"
		}
		return "cost & damage"
	}
	switch {
	case f >= 0x01 && f <= 0x13:
		return "stats"
	case f >= 0x38 && f <= 0x4b:
		return "LP"
	case f == 0x16 || f == 0x60 || (f >= 0x20 && f <= 0x2f) || (f >= 0x64 && f <= 0x68):
		return "moves"
	case f >= 0x30 && f <= 0x37:
		return "supports"
	case f == 0x14 || f == 0x17:
		return "abilities"
	case f >= 0x54 && f <= 0x5b:
		return "immunities"
	case f >= 0x4c && f <= 0x53:
		return "zone damage"
	case f >= 0x70 && f <= 0x87:
		return "appearance"
	case f >= 0x69 && f <= 0x6b:
		return "structure"
	}
	return "other"
}

// GroupOrder is the display order of the groups.
var GroupOrder = []string{"stats", "LP", "moves", "supports", "abilities", "immunities", "zone damage", "appearance",
	"structure", "other", "cost & damage", "effect"}

func fieldWarning(file, f int) string {
	if file != 0 {
		return ""
	}
	switch {
	case f == 0x14:
		return "Ability changes the battle logic of this vivosaur; test it in a real battle before publishing."
	case f == 0x17:
		return "The meaning of ability_argument depends on the ability (percent, status id, element...). Wrong values can break battles."
	case f == 0x16:
		return "Team skill: a different move changes what the whole team can do."
	case f == 0x60:
		return "Link move: used when vivosaurs link; check it in a battle."
	case f == 0x00:
		return "Element changes every type matchup of this vivosaur."
	case f == 0x15:
		return "Range changes which zones this vivosaur can hit."
	case f >= 0x69 && f <= 0x6b:
		return "Structure: the console rebuilds the move list. Added move slots need a move, removed supports drop their values."
	case f >= 0x70 && f <= 0x87:
		return "Appearance: only a whole existing species' look can be used (use 'Looks like')."
	case f == 0x1e || f == 0x1f || f == 0x5c || f == 0x5d:
		return "Name / dex number / evolution: menus, the fossilary and evolutions read these. Risky."
	case f == 0x62 || f == 0x63 || f == 0x5f:
		return "No known reader for this field: the effect is unknown."
	}
	return ""
}

var kindName = map[int]string{}

func init() {
	for k, v := range ffcedit.KindNames {
		kindName[v] = k
	}
}

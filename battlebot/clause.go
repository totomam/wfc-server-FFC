package battlebot

import "encoding/binary"

// Batch 115 (owner 2026-12-22): the bot follows the tournament's confusion clause: "You can only have one opponent vivosaur
// confused at a time. Because of that you should only use multi confuse moves if there is only one opponent left."
//   - a move that can confuse one target (side effects and random ailments count) only at the opponent that is already
//     confused, or while none is;
//   - a move that can confuse the whole team only against the last opponent;
//   - infection moves are banned in the tournament: never.
// The AI (ffc_replay) knows the rule only through FFC_SIM_CCLAUSE, which stops answering when the player breaks it, so the
// check is made here on its answer.

// Attack ids by what they can do (vivosaur_stats.json and the tournament's list agree).
var (
	confuseOne = idSet(78, 82, 159, 169, 173, 175, 178, 186, 191, 193, 204, 288, 289, 302, 303, 330, 396, 477, 489, 498, 529,
		534, 547, 573, 609, 612, 637, 783,
		426, 438, 528, 681, 690) // random ailment, one target
	confuseAll = idSet(114, 160, 170, 180, 187, 290, 511, 706, 715, 735, 736, 737, 761, 774, 784)
	infection  = idSet(423, 713)
)

const statusConfused = 1 << 6

func idSet(ids ...int) map[int]bool {
	m := map[int]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// Move is one attack of the AI's answer or of its list of legal commands.
type Move struct {
	Actor, Target [2]int // side, slot (1..3)
	Attack, Slot  int    // attack id, skill slot
	Shift, FPLeft int    // rotation first (0 = none), FP left afterwards
}

func pairOf(v any) (p [2]int, ok bool) {
	a, _ := v.([]any)
	if len(a) != 2 {
		return p, false
	}
	x, ok1 := a[0].(float64)
	y, ok2 := a[1].(float64)
	return [2]int{int(x), int(y)}, ok1 && ok2
}

func moveOf(l Line) (m Move, ok bool) {
	a, ok1 := pairOf(l["actor"])
	t, ok2 := pairOf(l["target"])
	m = Move{Actor: a, Target: t, Attack: l.Int("attack_id"), Slot: l.Int("skill_slot"), FPLeft: l.Int("fp_left")}
	if f, isNum := l["shift"].(float64); isNum {
		m.Shift = int(f)
	}
	return m, ok1 && ok2 && m.Attack >= 0 && m.Slot >= 0
}

// ChosenMove is the attack in a choose answer (ok = false: a rotation or an end turn, or not readable).
func ChosenMove(lines []Line) (Move, bool) {
	for _, l := range lines {
		if l.Type() == "choice" && l.Str("kind") == "attack" {
			return moveOf(l)
		}
	}
	return Move{}, false
}

// LegalMoves are the attacks the AI lists for side.
func LegalMoves(lines []Line, side int) (out []Move) {
	for _, l := range lines {
		if l.Type() != "legal" || l.Int("side") != side {
			continue
		}
		cs, _ := l["commands"].([]any)
		for _, c := range cs {
			if m, isMap := c.(map[string]any); isMap {
				if mv, ok := moveOf(Line(m)); ok && mv.Actor[0] == side {
					out = append(out, mv)
				}
			}
		}
	}
	return out
}

// Opponents reads side's living opponents from the answer's state: slot -> confused. ok = false: no readable state.
func Opponents(lines []Line, side int) (opp map[int]bool, ok bool) {
	for _, l := range lines {
		if l.Type() != "state" {
			continue
		}
		st, _ := l["state"].(map[string]any)
		vs, _ := st["vivosaurs"].([]any)
		if len(vs) != 2 {
			return nil, false
		}
		ls, _ := vs[1-side].([]any)
		opp = map[int]bool{}
		for _, v := range ls {
			m, _ := v.(map[string]any)
			w := Line(m)
			if w.Int("slot") > 0 && w.Int("lp") > 0 {
				opp[w.Int("slot")] = w.Int("status")&statusConfused != 0
			}
		}
		return opp, len(opp) > 0
	}
	return nil, false
}

// ClauseBreach says why m may not be used against these opponents ("" = it may). Moves at the own team are not checked.
func ClauseBreach(m Move, opp map[int]bool) string {
	switch {
	case infection[m.Attack]:
		return "infection is banned"
	case m.Target[0] == m.Actor[0]:
		return ""
	case confuseAll[m.Attack] && len(opp) > 1:
		return "it could confuse several opponents"
	case confuseOne[m.Attack]:
		for slot, confused := range opp {
			if confused && slot != m.Target[1] {
				return "another opponent is already confused"
			}
		}
	}
	return ""
}

// OtherMove picks the replacement the clause allows from the legal ones: without a rotation, at an opponent and with damage, the one that
// spends most FP (the first of equals).
func OtherMove(legal []Move, opp map[int]bool) (best Move, ok bool) {
	for _, m := range legal {
		if m.Shift != 0 || !Damaging(m) || ClauseBreach(m, opp) != "" {
			continue
		}
		if _, alive := opp[m.Target[1]]; !alive {
			continue
		}
		if !ok || m.FPLeft < best.FPLeft {
			best, ok = m, true
		}
	}
	return best, ok
}

// AttackMessage is the game's 0x100d7 for m, as the AI builds it.
func AttackMessage(m Move) []byte {
	b := binary.LittleEndian.AppendUint32(nil, 0x100d7)
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = binary.LittleEndian.AppendUint32(b, uint32(m.Actor[0]))
	b = binary.LittleEndian.AppendUint16(b, uint16(m.Actor[1]))
	b = binary.LittleEndian.AppendUint16(b, uint16(m.Actor[0]))
	b = binary.LittleEndian.AppendUint16(b, uint16(m.Target[1]))
	b = binary.LittleEndian.AppendUint16(b, uint16(m.Target[0]))
	return binary.LittleEndian.AppendUint32(b, uint32(m.Slot))
}

// Batch 117 (players 2026-12-22: "the bot is hardening vivosaurs that are about to die to poison"): a boost for a vivosaur
// that poison may take before its next turn is wasted.
var boosts = idSet(5, 10, 30, 83, 304, 309, 314, 319, 324, 342, 353, 354, 362, 363, 364, 408, 686, 687, 689)

const (
	statusPoisoned = 1 << 2 // the bits are the game's status families: 2 poison, 6 confusion
	// Poison takes 15 or 30% of the full LP a turn (50% after one rare move, not covered here).
	poisonPct = 30
)

// Fighter is one vivosaur in the answer's state.
type Fighter struct{ LP, MaxLP, Status int }

// OwnTeam reads side's own living vivosaurs from the answer's state, by slot.
func OwnTeam(lines []Line, side int) map[int]Fighter {
	for _, l := range lines {
		if l.Type() != "state" {
			continue
		}
		st, _ := l["state"].(map[string]any)
		vs, _ := st["vivosaurs"].([]any)
		if len(vs) != 2 {
			return nil
		}
		ls, _ := vs[side].([]any)
		own := map[int]Fighter{}
		for _, v := range ls {
			m, _ := v.(map[string]any)
			if w := Line(m); w.Int("slot") > 0 && w.Int("lp") > 0 {
				own[w.Int("slot")] = Fighter{w.Int("lp"), w.Int("max_lp"), w.Int("status")}
			}
		}
		return own
	}
	return nil
}

// Batch 153 (player 2026-12-25: "the bot used Rallying Cry on itself to clear itself of nothing"): the attacks that only take
// harmful effects away, from one vivosaur of the own team or from all of it. (691 and 692 heal LP as well: not here.)
var (
	cures     = idSet(464, 697)
	teamCures = idSet(199, 394)
)

// statusHarmful: poisoned, asleep, scared, enraged, confused, excited (bits 2-7). A cure takes only these away; it leaves boosts
// and the counter stance (bits 8-12) alone, whatever its text says (decomp, tested).
const statusHarmful = 0xfc

// WastedCure says why m is a cure with nothing to cure ("" = it is not).
func WastedCure(m Move, own map[int]Fighter) string {
	switch {
	case m.Target[0] != m.Actor[0]:
	case cures[m.Attack]:
		if f, ok := own[m.Target[1]]; ok && f.Status&statusHarmful == 0 {
			return "a cure for a vivosaur without a harmful effect"
		}
	case teamCures[m.Attack] && len(own) > 0:
		for _, f := range own {
			if f.Status&statusHarmful != 0 {
				return ""
			}
		}
		return "a cure for a team without a harmful effect"
	}
	return ""
}

// WastedBoost says why m is a boost for a vivosaur of the own team that may not live to use it ("" = it is not).
func WastedBoost(m Move, own map[int]Fighter) string {
	if !boosts[m.Attack] || m.Target[0] != m.Actor[0] {
		return ""
	}
	f, ok := own[m.Target[1]]
	if !ok || f.MaxLP <= 0 {
		return ""
	}
	if f.Status&statusPoisoned != 0 && 100*f.LP <= poisonPct*f.MaxLP {
		return "a boost for a vivosaur that is dying of poison"
	}
	return ""
}

// Batch 155 (all recorded bot battles, 2026-12-25): attacks that only cause a status and do no damage. While two or more opponents
// were left, the bot was clearly worse off after them than after an attack from a like position. Poison and the last opponent
// showed no loss, so poison moves are not in the list.
var statusOnly = idSet(41, 114, 132, 161, 170, 204, 211, 226, 238, 243, 260, 266, 270, 274, 282, 374, 379, 390, 403, 426, 438,
	528, 690, 702, 703, 706, 707, 709, 718, 732, 760, 761, 765, 775)

// noDamage are the other attacks on an opponent without damage: poison moves and Power Scale.
var noDamage = idSet(20, 52, 54, 71, 263, 278, 382, 383, 679, 701, 704, 705, 745)

const chargeAttack = 687 // Charge: the next attack does more, so a turn without an attack makes sense after it

// Charges reports whether m is Charge.
func Charges(m Move) bool { return m.Attack == chargeAttack }

// Damaging reports whether m is an attack on an opponent that does damage.
func Damaging(m Move) bool {
	return m.Target[0] != m.Actor[0] && !statusOnly[m.Attack] && !noDamage[m.Attack] && !infection[m.Attack]
}

// CanDamage reports whether legal has a damaging attack that the confusion clause allows.
func CanDamage(legal []Move, opp map[int]bool, clauseOff bool) bool {
	for _, m := range legal {
		if _, alive := opp[m.Target[1]]; alive && Damaging(m) && (clauseOff || ClauseBreach(m, opp) == "") {
			return true
		}
	}
	return false
}

// StatusOnly says why m is given up for a damaging attack ("" = it is not).
func StatusOnly(m Move, opp map[int]bool) string {
	if m.Target[0] == m.Actor[0] || !statusOnly[m.Attack] || len(opp) < 2 {
		return ""
	}
	return "a status without damage while several opponents are left"
}

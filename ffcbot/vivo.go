package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// /vivo name:<vivosaur> [page:<page>] (batch 25; page: batch 192; owner: "We don't need an individual vivo tierlist command, we need to have a stat
// command instead that can also include the tier"; "we should include even more info"; plan "Looks good"). Data:
// vivo_data.go (the game's data through the FFC decomp project), icons: vivo_emoji.go.
//   - Public, with the per-user cooldown of the other public answers. Autocomplete: the roster (204 dex vivosaurs, no
//     story duplicates) by short or long name, with the tier; the value is the short name.
//   - The card (an embed): "#<id> <Short> (<Long>)"; the tier (vivosaur_tiers, the mods' list), element, kind_text
//     ("Mid-Range / Large": the range and size); the stats at rank 20 with the default fossil (gold where legal, else
//     silver arms), each with the fossil's "+bonus"; the support effect (Own or Enemy AZ, ↑/↓ %); the crit chance; the
//     medal (gold rim with a gold fossil) as attachment://medal.png, 128 px nearest-neighbour.
//   - Buttons "vivo:<page>:<row>:<rank>:<fossil>": Stats, Skills, More (the rank and fossil carry across pages); on
//     the Stats and Skills pages a Rank select (every rank, 1 to 20: stats, support and skill power at that rank,
//     the fossil's bonus added flat as in the game) and a Fossil select (only with more than one legal fossil). The
//     bonus assumes a perfect clean ("· score 100"). A press by the
//     person who used /vivo turns the public card itself, for everybody. A press by somebody else answers with a private
//     copy, which then turns in place (respondPrivate, like /help), so nobody turns another person's card. The medal file is sent again each time (the old attachment is dropped).
//   - The main card's big image is the vivosaur's 3D model picture (attachment://model.png, vivo_data.go
//     VivoModelPNG); a row without one would show the medal only.
//   - Inferred data (FIELDS.md) is marked with "≈" only where it could mislead: the status immunities other than
//     Infection and Instant KO. Range multipliers are left out (positions inferred).

const (
	vivoPrefix    = "vivo:"
	vivoCredit    = "Stats from the game data (FFC decomp project)"
	vivoMedalFile = "medal.png"
	vivoModelFile = "model.png"
	vivoInferred  = "≈"
)

var vivoCommand = &discordgo.ApplicationCommand{Name: "vivo", Description: "Stats, skills and tier for any vivosaur",
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "name", Description: "The vivosaur (short or long name)",
			Required: true, Autocomplete: true, MaxLength: vivoNameMax},
		{Type: discordgo.ApplicationCommandOptionString, Name: "page", Description: "The page everyone sees first (Stats if you leave it out)",
			Choices: vivoPageChoices()},
	}}

// vivoPages: the card's pages, in the order of its buttons.
var vivoPages = []struct{ page, label string }{{"stats", "Stats"}, {"skills", "Skills"}, {"more", "More"}}

func vivoPageChoices() (c []*discordgo.ApplicationCommandOptionChoice) {
	for _, p := range vivoPages {
		c = append(c, &discordgo.ApplicationCommandOptionChoice{Name: p.label, Value: p.page})
	}
	return c
}

func init() { commands = append(commands, vivoCommand) }

// vivoRanks: the Rank select's choices: every rank, so each newly learned skill shows up at its own rank.
var vivoRanks = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

// vivoFossilScore: the cleaning score the card assumes (owner: "No fossil score picker, just assume 100"): a perfect
// clean, shown as "· score 100" on the fossil line.
const vivoFossilScore = 100

// VivoState: what a card shows: page ("stats", "skills", "more"), row, rank (1..20), fossil (a legal one).
type VivoState struct {
	Page   string
	Row    int
	Rank   int
	Fossil string
}

// ID: the custom id of action (a page or "rank" / "fossil") from this state.
func (s VivoState) ID(action string) string {
	return fmt.Sprintf("%s%s:%d:%d:%s", vivoPrefix, action, s.Row, s.Rank, s.Fossil)
}

// ParseVivoID: a component's state: "vivo:<action>:<row>:<rank>:<fossil>" plus a select's value. The selects are
// "rank" / "fossil" on the Stats page and "rank-skills" / "fossil-skills" on the Skills page (batch 26): a select
// re-renders the page it is on. False for a row not in the roster, a rank outside 1..20, a fossil the row can't
// hold or an unknown action.
func ParseVivoID(id string, values []string) (VivoState, *VivoData, bool) {
	f := strings.Split(strings.TrimPrefix(id, vivoPrefix), ":")
	if len(f) != 4 || !strings.HasPrefix(id, vivoPrefix) {
		return VivoState{}, nil, false
	}
	row, err1 := strconv.Atoi(f[1])
	rank, err2 := strconv.Atoi(f[2])
	st := VivoState{Page: f[0], Row: row, Rank: rank, Fossil: f[3]}
	switch f[0] {
	case "stats", "skills", "more":
	case "rank", "fossil", "rank-skills", "fossil-skills":
		if len(values) != 1 {
			return VivoState{}, nil, false
		}
		kind, page, _ := strings.Cut(f[0], "-")
		st.Page = "stats"
		if page != "" {
			st.Page = page
		}
		if kind == "rank" {
			st.Rank, err2 = strconv.Atoi(values[0])
		} else {
			st.Fossil = values[0]
		}
	default:
		return VivoState{}, nil, false
	}
	d := vivoByRow(row)
	if err1 != nil || err2 != nil || d == nil || st.Rank < 1 || st.Rank > 20 {
		return VivoState{}, nil, false
	}
	if _, ok := d.FossilOptions[st.Fossil]; !ok {
		return VivoState{}, nil, false
	}
	return st, d, true
}

// vivoElementColor: the embed's colour by element.
var vivoElementColor = map[string]int{"fire": 0xd9452b, "air": 0x3fae4a, "earth": 0xd4a20f, "water": 0x2f7fd8, "neutral": 0x9a9a9a,
	"legendary": 0x4a3b63}

// gameText: text from the game's data on one line, only Discord's emphasis characters escaped (the ROM's text is
// trusted; mod-typed text such as the tier note goes through escapeName).
func gameText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\*_`~|", r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// vivoTitle: "#<id> <Short> (<Long>)" (no "(Long)" when both are the same).
func vivoTitle(v Vivosaur) string {
	t := fmt.Sprintf("#%d %s", v.ID, v.Short)
	if !strings.EqualFold(v.Long, v.Short) {
		t += " (" + v.Long + ")"
	}
	return t
}

// fossilLabel: "Gold fossil", "Silver fossil (arms)".
func fossilLabel(f string) string {
	if part, ok := strings.CutPrefix(f, "silver_"); ok {
		return "Silver fossil (" + part + ")"
	}
	return fossilShort(f) + " fossil"
}

// fossilShort: "Gold", "Silver (arms)" (the select).
func fossilShort(f string) string {
	if f == "gold" {
		return "Gold"
	}
	if part, ok := strings.CutPrefix(f, "silver_"); ok {
		return "Silver (" + part + ")"
	}
	return f
}

// bonusText: "+100 LP, +5 Atk, ..." (the non-zero gains).
func bonusText(b VivoStats) string {
	var out []string
	for _, p := range []struct {
		n string
		v int
	}{{"LP", b.LP}, {"Atk", b.Atk}, {"Def", b.Def}, {"Acc", b.Acc}, {"Spd", b.Spd}} {
		if p.v != 0 {
			out = append(out, fmt.Sprintf("%+d %s", p.v, p.n))
		}
	}
	if len(out) == 0 {
		return "no bonus"
	}
	return strings.Join(out, ", ")
}

// titleCase: "fire" -> "Fire".
func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// withIcon: "<icon> label" (just the label without an icon).
func withIcon(icon, label string) string {
	if icon == "" {
		return label
	}
	return icon + " " + label
}

// supportText: "Atk ↑20%".
func supportText(icons VivoIcons, key, name string, v int) string {
	arrow := ""
	switch {
	case v > 0:
		arrow = "↑"
	case v < 0:
		arrow = "↓"
		v = -v
	}
	return withIcon(icons.Icon(key), fmt.Sprintf("%s %s%d%%", name, arrow, v))
}

// VivoStatsEmbed: the main card's text at a rank and fossil. tier = the tier-list row (nil: not listed; an
// empty Tier: it couldn't be read, so the card doesn't name one).
func VivoStatsEmbed(d *VivoData, v Vivosaur, st VivoState, tier *VivoTier, icons VivoIcons) *discordgo.MessageEmbed {
	var lines []string
	head := "Not on the tier list · "
	switch {
	case tier != nil && tier.Tier == "":
		head = ""
	case tier != nil:
		head = "**" + escapeName(tier.Tier) + "** tier · "
	}
	head += withIcon(icons.Icon(d.Element), titleCase(d.Element))
	if d.KindText != "" && strings.HasPrefix(d.KindText, d.RangeName) {
		head += " · " + d.KindText
	} else {
		head += " · " + d.RangeName
	}
	lines = append(lines, head)
	if tier != nil && tier.Tier != "" {
		lines = append(lines, "-# "+tierMeaning(tier.Tier))
	}
	total, bonus := d.StatsAt(st.Rank, st.Fossil, vivoFossilScore)
	lines = append(lines, withIcon(icons.Icon("rank"), fmt.Sprintf("**Rank %d** · %s · cleaning score %d", st.Rank, fossilLabel(st.Fossil), vivoFossilScore)))
	for _, s := range []struct {
		key, name string
		v, b      int
	}{{"lp", "LP", total.LP, bonus.LP}, {"atk", "Atk", total.Atk, bonus.Atk}, {"def", "Def", total.Def, bonus.Def},
		{"acc", "Acc", total.Acc, bonus.Acc}, {"spd", "Spd", total.Spd, bonus.Spd}} {
		l := fossilStatText(icons.Icon(s.key), s.name, s.v, s.b)
		lines = append(lines, l)
	}
	crit := withIcon(icons.Icon("crit"), fmt.Sprintf("Crit chance **%d%%**", d.Crit))
	if d.CritAdv != d.Crit {
		crit += fmt.Sprintf(" (%d%% with type advantage)", d.CritAdv)
	}
	lines = append(lines, crit)
	if az, own, ok := d.SupportAt(st.Rank); ok {
		zone := "Enemy AZ"
		if own {
			zone = "Own AZ"
		}
		lines = append(lines, "**Support effects: "+zone+"**",
			supportText(icons, "atk", "Atk", az.Atk), supportText(icons, "def", "Def", az.Def),
			supportText(icons, "acc", "Acc", az.Acc), supportText(icons, "spd", "Spd", az.Spd))
	} else {
		lines = append(lines, "**Support effects:** none")
	}
	if g := teamGroupsText(d); g != "" {
		lines = append(lines, g)
	}
	if tier != nil && tier.Note != "" {
		lines = append(lines, "-# Tier note: "+escapeName(tier.Note))
	}
	return vivoEmbed(d, v, st, strings.Join(lines, "\n"))
}

// tierMeaning: what a tier on the card says, for somebody who doesn't know the list.
func tierMeaning(tier string) string {
	if tier == "D*" {
		return "D\\*: rated without its Infection skill. Tiers go from S+ (strongest) to F."
	}
	return "Tiers go from S+ (strongest) to F, set by the mods."
}

// fossilStatText: one stat line, "LP **540** (440 + 100)": the total, then what it is made of: the stat without the
// fossil + the fossil's bonus (the same at every rank: the game adds it flat, vivo_data.go StatsAt).
func fossilStatText(icon, name string, total, bonus int) string {
	l := withIcon(icon, fmt.Sprintf("%s **%d**", name, total))
	if bonus != 0 {
		l += fmt.Sprintf(" (%d + %d)", total-bonus, bonus)
	}
	return l
}

// vivoEmbed: the frame every page shares (title, colour, medal, credit).
func vivoEmbed(d *VivoData, v Vivosaur, st VivoState, text string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{Title: vivoTitle(v), Description: truncRunes(text, 4000), Color: vivoElementColor[d.Element],
		Thumbnail: &discordgo.MessageEmbedThumbnail{URL: "attachment://" + vivoMedalFile},
		Footer:    &discordgo.MessageEmbedFooter{Text: vivoCredit}}
}

// vivoField: one top-down field (inline=false, phone-friendly), the value capped at Discord's 1024.
func vivoField(name, value string) *discordgo.MessageEmbedField {
	return &discordgo.MessageEmbedField{Name: truncRunes(name, 256), Value: truncRunes(value, 1024)}
}

// targetText: a skill's target in plain words (capitalised: it starts the line).
func targetText(s VivoSkill) string {
	switch s.Target.Side + "|" + s.Target.Count {
	case "enemy|one":
		return "1 enemy"
	case "own team|one":
		return "1 teammate"
	case "allies (not self)|allies":
		return "Allies"
	case "self|self":
		return "Self"
	case "enemy|both teams":
		return "Both teams"
	case "enemy|all (AZ+SZ)":
		return "All enemies (AZ+SZ)"
	case "own team|whole team":
		return "Whole team"
	case "enemy|random":
		return "Random enemies"
	}
	return titleCase(strings.TrimSpace(s.Target.Count + " " + s.Target.Side))
}

// skillEffectWords: the game's skill text in plainer words (exact matches; anything else is reformatted by
// skillEffectText).
var skillEffectWords = map[string]string{
	"Attack AZ and SZ simultaneously":        "", // the target already says it
	"Recover using ally LP":                  "takes LP from allies to heal itself",
	"Give LP to allies":                      "gives own LP to allies",
	"Eliminate all effects on a chosen ally": "clears its effects",
	"Eliminate all effects (team)":           "clears all effects",
	"Recover LP":                             "heals LP",
	"Recover LP (team)":                      "heals LP",
	"Recover LP & eliminate effects (team)":  "heals LP, clears effects",
	"Recover LP and eliminate effects":       "heals LP, clears effects",
	"Equalize FP":                            "evens out FP",
	"Randomly attack team several times":     "several random hits",
	"Use LP to inflict heavy damage":         "pays LP for heavy damage",
	"Steal LP equal to amount of damage":     "steals LP equal to the damage",
	"Inflict effects randomly":               "random effects",
	"Chance of Instant KO":                   "chance of instant KO",
	"Boost a stat randomly":                  "boosts a random stat",
	"Raise Defense":                          "Harden: raises Defense",
	"Greatly raise Defense":                  "Harden: greatly raises Defense",
	"Raise Attack":                           "Enflame: raises Attack",
	"Greatly raise Attack":                   "Enflame: greatly raises Attack",
	"Sharply boost next attack's damage":     "Charge: next attack much stronger",
}

var (
	skillPercentRe = regexp.MustCompile(`:\s*(\d+%)`)       // "Scare: 40%" -> "Scare 40%"
	skillJoinRe    = regexp.MustCompile(`(\d+%)\s+([A-Z])`) // "Poison 30% Rotate 80%" -> "Poison 30% · Rotate 80%"
)

// statusIconKeys: the game's status number -> its icon (ui_icons.go). A status with two strengths has two numbers and
// two icons; "gold" is the stronger one.
var statusIconKeys = map[int]string{
	2: "st_poison", 3: "st_poison_gold", 4: "st_venom", 5: "st_ensleep",
	6: "st_ensleep_gold", 7: "st_scare", 8: "st_scare_gold", 9: "st_enrage",
	10: "st_enrage_gold", 11: "st_confuse", 12: "st_confuse_gold", 13: "st_excite",
	14: "st_excite_gold", 15: "st_counter", 16: "st_counter_gold", 17: "st_enflame",
	18: "st_enflame_gold", 19: "st_harden", 20: "st_harden_gold", 21: "st_quicken",
	22: "st_quicken_gold", 23: "st_charge",
}

// statusIcon: text with the status's icon in front, or text alone (no icon uploaded, or no such status).
func statusIcon(status int, text string) string {
	if k := statusIconKeys[status]; k != "" {
		return iconText(k, text)
	}
	return text
}

// skillEffectText: what the skill does, in plain words ("" when the target says it all).
func skillEffectText(s VivoSkill) string {
	if s.Status != nil && s.Status.Name == "Charge" && s.Status.Param1 > 0 { // param1 25 = the next attack does 250%
		return fmt.Sprintf("Charge: next attack %d%%", s.Status.Param1*10)
	}
	d := strings.Join(strings.Fields(s.DescriptionPlain), " ")
	if w, ok := skillEffectWords[d]; ok {
		return w
	}
	d = strings.TrimSuffix(d, " (team)")
	d = skillPercentRe.ReplaceAllString(d, " $1")
	d = skillJoinRe.ReplaceAllString(d, "$1 · $2")
	d = strings.Replace(d, "Evasion rate", "Quicken: evasion", 1)
	d = strings.Replace(d, "Counter ", "Counter: ", 1)
	if strings.HasPrefix(d, "Steal ") && strings.Contains(d, "FP") { // "Steal 100 FP 50%" -> "steals 100 FP (50%)"
		if i := strings.LastIndex(d, " "); i > 0 && strings.HasSuffix(d, "%") {
			d = "steals " + strings.TrimPrefix(d[:i], "Steal ") + " (" + d[i+1:] + ")"
		}
	}
	return d
}

// Team skills (batch 26, the decomp's team-skill rules; owner: "The groups just have a number not a name").
//   - Shown power (src/ov002/StdDinoBattle_Run5.cpp:305-311, DinoBattle_GetTeamSkillDamageScale.c):
//     min(9999, floor((power + Attack) x factor)), factor by how many of your vivosaurs still stand, the user
//     counted: 3 -> 4096, 2 -> 2458, 1 -> 1229 (/4096). Fixed point as the game: ((x << 12) * f + 0x800) >> 12,
//     then >> 12. Attack = the battle Attack at the card's rank and fossil (score 100), no supports, no element.
//   - Team groups: group N is bit N-1 of creature_defs +0x5C (the pack's "teams" labels below); shown as numbers
//     only, never names. A team skill works when all three vivosaurs share a group.

// teamFactors: the fixed-point factor for 3, 2 and 1 vivosaurs standing.
var teamFactors = [3]int64{4096, 2458, 1229}

// TeamShownPower: the team skill's shown power with standing (1..3) vivosaurs left.
func TeamShownPower(power, atk, standing int) int {
	if standing < 1 || standing > 3 {
		standing = 3
	}
	x := int64(power+atk) << 12
	v := ((x*teamFactors[3-standing] + 0x800) >> 12) >> 12
	if v > 9999 {
		v = 9999
	}
	return int(v)
}

// teamGroupOf: the pack's team labels -> the group number (bit + 1) of creature_defs +0x5C.
var teamGroupOf = map[string]int{"fire": 1, "air": 2, "earth": 3, "water": 4, "neutral": 5, "violent": 6, "group7": 7, "group8": 8,
	"group9": 9, "group10": 10, "group11": 11, "group12": 12, "group13": 13, "group14": 14, "group15": 15, "japanese": 16, "group17": 17,
	"group18": 18, "group19": 19, "cenozoic": 20, "group21": 21, "boney": 22, "zombie": 23, "poisonous": 24, "rotate": 25, "group26": 26,
	"group27": 27, "group28": 28, "group29": 29, "dinaurians": 30, "feathered": 31, "group32": 32}

// TeamGroups: the row's team groups as sorted numbers.
func (d *VivoData) TeamGroups() []int {
	var out []int
	for _, t := range d.Teams {
		if n := teamGroupOf[t]; n > 0 {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

// teamSkillField: "Team: Name"; "280 FP · Power 174 / 104 / 52 (3 / 2 / 1 standing)", the target and effect line
// (the team groups are on the stats card, teamGroupsText).
func teamSkillField(d *VivoData, s VivoSkill, atk int) *discordgo.MessageEmbedField {
	f := skillField(s, "Team", atk)
	if skillDamages(s) {
		first, rest, _ := strings.Cut(f.Value, "\n")
		first = fmt.Sprintf("%d FP · Power %d / %d / %d (3 / 2 / 1 standing)", s.FP, TeamShownPower(s.Power, atk, 3),
			TeamShownPower(s.Power, atk, 2), TeamShownPower(s.Power, atk, 1))
		f.Value = first + "\n" + rest
	}
	return f
}

// teamGroupsHint: what the numbers are for.
const teamGroupsHint = "\n-# A team skill works when all 3 vivosaurs share a group."

// teamGroupsText: "**Team groups:** 1, 6" and the hint for the stats card ("" for a vivosaur in no group).
func teamGroupsText(d *VivoData) string {
	var ns []string
	for _, g := range d.TeamGroups() {
		ns = append(ns, strconv.Itoa(g))
	}
	if len(ns) == 0 {
		return ""
	}
	return "**Team groups:** " + strings.Join(ns, ", ") + teamGroupsHint
}

// skillDamages: the skill deals damage: it targets enemies and its attack_defs damage value (power, read by the
// game's ComputeDamage) is at least 1. Base power 1 counts (Tyrant's Roar: power 1 + Attack, all enemies); power 0
// enemy skills only inflict a status or move FP/LP (Equalize FP, Infection, spite blast, team status), and skills on
// allies or self (heals, buffs) never show a power. This matches the data's shown_power_rank20 exactly (batch 26,
// owner: "Fix the powers not being shown at lower levels").
func skillDamages(s VivoSkill) bool { return s.Target.Side == "enemy" && s.Power >= 1 }

// skillField: one skill as a field: "Name" and two short lines: "200 FP · Power 176"
// (damaging skills only, skillDamages), then "1 enemy · Scare 40%" (target, effect, "Counterable" for damaging skills that can be countered). atk = the Attack at the card's
// rank and fossil: the power shown is the skill's power + that Attack, as the game's info panel shows it (batch 26,
// owner: "have the number accurate to whatever level is selected"; at rank 20 with the default fossil it equals the
// data's shown_power_rank20; team skills get no team multiplier, as before).
func skillField(s VivoSkill, label string, atk int) *discordgo.MessageEmbedField {
	name := gameText(s.Name)
	if label != "" {
		name = label + ": " + name
	}
	first := fmt.Sprintf("%d FP", s.FP)
	if skillDamages(s) {
		first += fmt.Sprintf(" · Power %d", s.Power+atk)
	}
	second := []string{targetText(s)}
	if e := skillEffectText(s); e != "" {
		e = gameText(e)
		if s.Status != nil { // the text starts with the status ("Scare 50%")
			e = statusIcon(s.Status.ID, e)
		}
		second = append(second, e)
	}
	if skillDamages(s) && s.Counterable {
		second = append(second, "Counterable")
	}
	return vivoField(name, first+"\n"+strings.Join(second, " · "))
}

// VivoSkillsEmbed: the Skills page, one field per skill unlocked at the card's rank (FP and power, then target and
// effect), the team skill, and the link skill when it isn't the first skill (it never is in this data).
func VivoSkillsEmbed(d *VivoData, v Vivosaur, st VivoState) *discordgo.MessageEmbed {
	e := vivoEmbed(d, v, st, "")
	total, _ := d.StatsAt(st.Rank, st.Fossil, vivoFossilScore)
	var later []string
	for _, s := range d.Skills {
		if s.LearnRank > st.Rank { // batch 26 (owner: "Hide skill that aren't unlocked"): the game's rule,
			later = append(later, strconv.Itoa(s.LearnRank)) // DinoBattle_CountUnlockedSkills: unlocked when learn level <= rank
			continue
		}
		e.Fields = append(e.Fields, skillField(s, "", total.Atk))
	}
	if len(later) > 0 {
		e.Description = "-# More skills at rank " + strings.Join(slices.Compact(later), ", ") + "."
	}
	if d.TeamSkill != nil && d.TeamSkill.Name != "" {
		e.Fields = append(e.Fields, teamSkillField(d, *d.TeamSkill, total.Atk))
	}
	if d.LinkSkill != nil && d.LinkSkill.Name != "" && (len(d.Skills) == 0 || d.LinkSkill.ID != d.Skills[0].ID) {
		e.Fields = append(e.Fields, skillField(*d.LinkSkill, "Link", total.Atk))
	}
	e.Footer.Text = fmt.Sprintf("Rank %d · %s · %s", st.Rank, fossilLabel(st.Fossil), vivoCredit)
	return e
}

// growthWords: the growth rate of a stat in words (0 acts as 1).
var growthWords = map[int]string{0: "steady", 1: "steady", 2: "early", 3: "late", 4: "in steps"}

// vivoConfirmedImmune: the immunity flags the decomp confirmed (the others are inferred).
var vivoConfirmedImmune = map[string]bool{"infection": true, "instant_ko": true}

// startStatusWords: an ability that starts battles with a status (the data has no description for them).
var startStatusWords = map[string]string{"Sleep": "enters battle asleep", "Harden": "enters battle hardened (raised Defense)",
	"Quicken": "enters battle quickened (raised evasion)", "Counter": "enters battle ready to counter",
	"Enflame": "enters battle enflamed (raised Attack)"}

// startStatusText: the words for a start status ("enters battle with X" for any other).
func startStatusText(status string) string {
	if w, ok := startStatusWords[status]; ok {
		return w
	}
	return "enters battle with " + gameText(status)
}

// firstSentences: at most n sentences of s.
func firstSentences(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	count := 0
	for i := 0; i < len(s); i++ {
		if (s[i] == '.' || s[i] == '!' || s[i] == '?') && (i+1 == len(s) || s[i+1] == ' ') {
			if count++; count == n {
				return s[:i+1]
			}
		}
	}
	return s
}

// VivoMoreEmbed: the More page as short fields: Ability, Super evolution, Growth, Immune to (if any), Era · Diet ·
// Length, How to get, Dex (at most 2 sentences).
func VivoMoreEmbed(d *VivoData, v Vivosaur, st VivoState, icons VivoIcons) *discordgo.MessageEmbed {
	e := vivoEmbed(d, v, st, "")
	add := func(name, value string) {
		if value != "" {
			e.Fields = append(e.Fields, vivoField(name, value))
		}
	}
	ability := "None"
	switch {
	case d.Ability.Key == "nothing" || d.Ability.Name == "":
	case d.Ability.Description != "":
		ability = gameText(d.Ability.Name) + ": " + gameText(d.Ability.Description)
	case d.Ability.StartStatus != nil:
		ability = gameText(d.Ability.Name) + ": " + statusIcon(d.Ability.StartStatus.ID, startStatusText(d.Ability.StartStatus.Name)) + "."
	default:
		ability = gameText(d.Ability.Name)
	}
	add("Ability", ability)
	evo := "None"
	if se := d.SuperEvolution; se != nil {
		switch {
		case se.IntoRow > 0 && rosterShortByRow(se.IntoRow) != "":
			evo = "→ " + gameText(rosterShortByRow(se.IntoRow)) + " (gold fossil)"
		case se.FromRow > 0 && rosterShortByRow(se.FromRow) != "":
			evo = "from " + gameText(rosterShortByRow(se.FromRow)) + " (gold fossil)"
		}
	}
	add("Super evolution", evo)
	var gr []string
	for _, s := range []struct{ k, n string }{{"atk", "Atk"}, {"def", "Def"}, {"acc", "Acc"}, {"spd", "Spd"}} {
		gr = append(gr, withIcon(icons.Icon(s.k), s.n+" "+growthWords[d.GrowthRate[s.k]]))
	}
	add("Growth", strings.Join(gr, " · "))
	marked := false
	if len(d.Immune) > 0 {
		var im []string
		for _, s := range d.Immune {
			w := titleCase(strings.ReplaceAll(s, "_", " "))
			if s == "instant_ko" {
				w = "Instant KO"
			}
			if !vivoConfirmedImmune[s] {
				w += vivoInferred
				marked = true
			}
			im = append(im, w)
		}
		add("Immune to", strings.Join(im, ", "))
	}
	var names, vals []string
	if d.Dex.Era != "" && d.Dex.Era != "No time period" {
		names, vals = append(names, "Era"), append(vals, gameText(d.Dex.Era))
	}
	if d.Dex.Diet != "" && d.Dex.Diet != "unknown" {
		names, vals = append(names, "Diet"), append(vals, titleCase(d.Dex.Diet))
	}
	if l := strings.TrimSpace(d.Dex.Museum.Fields["Length"]); l != "" && !strings.HasPrefix(l, "?") {
		names, vals = append(names, "Length"), append(vals, gameText(l))
	}
	if len(names) > 0 {
		add(strings.Join(names, " · "), strings.Join(vals, " · "))
	}
	add("How to get", gameText(strings.Join(strings.Fields(d.Dex.Obtain), " ")))
	add("Dex", gameText(firstSentences(d.Dex.Description, 2)))
	if marked {
		e.Footer.Text = vivoInferred + " = read from the game data, not yet confirmed · " + vivoCredit
	}
	return e
}

// VivoComponents: the buttons (the current page greyed out; each carries the rank and fossil, so they survive a page
// change) and, on the Stats and Skills pages, the Rank and Fossil (more than one legal fossil) selects.
func VivoComponents(d *VivoData, st VivoState) []discordgo.MessageComponent {
	var btns []discordgo.MessageComponent
	for _, p := range vivoPages {
		btns = append(btns, discordgo.Button{Label: p.label, Style: discordgo.SecondaryButton, CustomID: st.ID(p.page), Disabled: p.page == st.Page})
	}
	out := []discordgo.MessageComponent{discordgo.ActionsRow{Components: btns}}
	if st.Page != "stats" && st.Page != "skills" {
		return out
	}
	sel := func(kind string) string { // the selects re-render the page they are on
		if st.Page == "skills" {
			return st.ID(kind + "-skills")
		}
		return st.ID(kind)
	}
	var ranks []discordgo.SelectMenuOption
	for _, r := range vivoRanks {
		ranks = append(ranks, discordgo.SelectMenuOption{Label: fmt.Sprintf("Rank %d", r), Value: strconv.Itoa(r), Default: r == st.Rank})
	}
	out = append(out, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
		CustomID: sel("rank"), Placeholder: "Rank ▾", Options: ranks}}})
	if fs := d.Fossils(); len(fs) > 1 {
		var opts []discordgo.SelectMenuOption
		for _, f := range fs {
			_, bonus := d.StatsAt(20, f, vivoFossilScore)
			opts = append(opts, discordgo.SelectMenuOption{Label: fossilShort(f), Value: f, Description: bonusText(bonus), Default: f == st.Fossil})
		}
		out = append(out, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
			CustomID: sel("fossil"), Placeholder: "Fossil ▾", Options: opts}}})
	}
	return out
}

// VivoCard: the page of st as an embed, its components and its files: the medal (gold rim with a gold fossil) and,
// on the stats page, the model picture as the big image when the row has one (VivoModelPNG).
func VivoCard(d *VivoData, v Vivosaur, st VivoState, tier *VivoTier, icons VivoIcons) (*discordgo.MessageEmbed, []discordgo.MessageComponent, []*discordgo.File, error) {
	var e *discordgo.MessageEmbed
	switch st.Page {
	case "skills":
		e = VivoSkillsEmbed(d, v, st)
	case "more":
		e = VivoMoreEmbed(d, v, st, icons)
	default:
		st.Page = "stats"
		e = VivoStatsEmbed(d, v, st, tier, icons)
	}
	medal, err := VivoMedalPNG(d.Row, st.Fossil == "gold")
	if err != nil {
		return nil, nil, nil, err
	}
	files := []*discordgo.File{{Name: vivoMedalFile, ContentType: "image/png", Reader: bytes.NewReader(medal)}}
	if model, ok := VivoModelPNG(d.Row); ok && st.Page == "stats" {
		e.Image = &discordgo.MessageEmbedImage{URL: "attachment://" + vivoModelFile}
		files = append(files, &discordgo.File{Name: vivoModelFile, ContentType: "image/png", Reader: bytes.NewReader(model)})
	}
	return e, VivoComponents(d, st), files, nil
}

// vivoTier: the vivosaur's row on the tier list (nil: not listed; an empty one: the database didn't answer in time).
func (b *Bot) vivoTier(short string) *VivoTier {
	if b.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), tierPickTimeout)
	defer cancel()
	t, ok, err := b.store.VivoTierByName(ctx, short)
	if err != nil {
		log.Printf("vivo tier: %v", err)
	}
	if err != nil {
		return &VivoTier{}
	}
	if !ok {
		return nil
	}
	return &t
}

// cmdVivo: /vivo name:<vivosaur> [page:<page>], the public card, on the page asked for.
func (b *Bot) cmdVivo(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	raw := SanitizeVivoName(optString(opts, "name"))
	d, v, ok := VivoByName(raw)
	if !ok || d == nil { // a part of a name that fits only one
		ctx, cancel := context.WithTimeout(context.Background(), tierPickTimeout)
		if one := b.vivoNameChoices(ctx, raw); len(one) == 1 {
			d, v, ok = VivoByName(fmt.Sprint(one[0].Value))
		}
		cancel()
	}
	if !ok || d == nil {
		b.replyEphemeral(i, "No vivosaur called **"+escapeName(raw)+"**. Start typing its short or long name and pick one from the list.")
		return
	}
	st := VivoState{Page: "stats", Row: v.Row, Rank: 20, Fossil: d.DefaultFossil}
	if page := optString(opts, "page"); slices.ContainsFunc(vivoPages, func(p struct{ page, label string }) bool { return p.page == page }) {
		st.Page = page
	}
	e, comps, files, err := VivoCard(d, v, st, b.vivoTier(v.Short), b.vivoIcons())
	if err != nil {
		log.Printf("vivo card: %v", err)
		b.replyEphemeral(i, "Couldn't draw that card. Try again.")
		return
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Embeds: []*discordgo.MessageEmbed{e}, Components: comps, Files: files,
			AllowedMentions: noMentions()}}); err != nil {
		log.Printf("vivo reply: %v", err)
		return
	}
	b.stickyPosted(i.ChannelID)
}

// onVivoComponent: a button or select on a card. A private card and the presser's own public card turn; on another
// person's public card (or one whose owner Discord doesn't name) the presser gets a private copy.
func (b *Bot) onVivoComponent(i *discordgo.InteractionCreate, id string) {
	st, d, ok := ParseVivoID(id, i.MessageComponentData().Values)
	if !ok {
		b.replyEphemeral(i, "This card is out of date. Use `/vivo` again.")
		return
	}
	var v Vivosaur
	for _, r := range roster.List {
		if r.Row == st.Row {
			v = r
		}
	}
	var tier *VivoTier
	if st.Page == "stats" {
		tier = b.vivoTier(v.Short)
	}
	e, comps, files, err := VivoCard(d, v, st, tier, b.vivoIcons())
	if err != nil {
		log.Printf("vivo card: %v", err)
		b.replyEphemeral(i, "Couldn't draw that card. Try again.")
		return
	}
	data := &discordgo.InteractionResponseData{Embeds: []*discordgo.MessageEmbed{e}, Components: comps, Files: files}
	own := !fromEphemeral(i) && messageOwner(i, "") == i.Member.User.ID
	if own || fromEphemeral(i) {
		data.Attachments = &[]*discordgo.MessageAttachment{} // drop the old files; the new ones are added
	}
	if own {
		data.AllowedMentions = noMentions()
		err = b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseUpdateMessage, Data: data})
	} else {
		err = b.respondPrivate(i, data)
	}
	if err != nil {
		log.Printf("vivo card: %v", err)
	}
}

// vivoNameChoices: autocomplete of /vivo name: the roster by short or long name (prefix matches first), with the
// tier when listed; the value is the short name.
func (b *Bot) vivoNameChoices(ctx context.Context, typed string) []*discordgo.ApplicationCommandOptionChoice {
	tiers := map[string]string{}
	if b.store != nil {
		rows, err := b.store.VivoTiers(ctx)
		if err != nil {
			log.Printf("vivo autocomplete: %v", err)
		}
		for _, r := range rows {
			tiers[strings.ToLower(r.Name)] = r.Tier
		}
	}
	names := make([]string, 0, len(roster.List))
	shown, alt := map[string]string{}, map[string]string{}
	for _, v := range roster.List {
		names = append(names, v.Short)
		label := v.Short
		if !strings.EqualFold(v.Long, v.Short) {
			label += " (" + v.Long + ")"
			alt[v.Short] = v.Long
		}
		label += fmt.Sprintf(" · #%d", v.ID)
		if t := tiers[strings.ToLower(v.Short)]; t != "" {
			label += " · " + t + " tier"
		}
		shown[v.Short] = label
	}
	return VivoMatches(names, shown, alt, typed)
}

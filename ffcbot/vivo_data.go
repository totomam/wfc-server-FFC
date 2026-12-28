package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"sync"
)

// The vivosaur stat data for /vivo (batch 25, owner: "we need to have a stat command instead that can also include
// the tier"; "we should include even more info"). Everything comes from the game's ROM through the FFC decomp project
// (vivo_pack): data/vivo/vivosaur_stats.json (one object per creature_defs row 1..210; FIELDS.md in the pack says
// which fields are confirmed and which inferred), the 13 icons and the 32x32 medal pictures (medal/<row>.png,
// medal_gold/<row>.png). All embedded with go:embed.
//   - The roster (roster.go) is the list of dex vivosaurs (204); rows 193..198 of the JSON are story duplicates and are
//     never shown. At start every roster row must have its JSON row with the same id and short name (a bad file
//     fails every test and the start, like the roster).
//   - The tier is NOT the JSON's: /vivo reads vivosaur_tiers (the mods edit it).

//go:embed data/vivo/vivosaur_stats.json
var vivoStatsJSON []byte

//go:embed data/vivo/icons/*.png data/vivo/medal/*.png data/vivo/medal_gold/*.png
var vivoArt embed.FS

// vivoModels: data/model/<row>.png, the 3D model pictures the decomp rendered (about 45 degrees from the side, 18
// from above, transparent background), downscaled offline from 512 to 256 px with a 2x2 box average, one per dex
// row (the story duplicates are not embedded). The super evolutions (rows 150-179) are the decomp's fixed re-renders.
//
//go:embed data/model/*.png
var vivoModels embed.FS

// VivoModelPNG: the row's model picture (220x180 PNG); false for a row without one.
func VivoModelPNG(row int) ([]byte, bool) {
	b, err := vivoModels.ReadFile(fmt.Sprintf("data/model/%d.png", row))
	return b, err == nil
}

// VivoStats: LP, Attack, Defense, Accuracy, Speed.
type VivoStats struct {
	LP  int `json:"lp"`
	Atk int `json:"atk"`
	Def int `json:"def"`
	Acc int `json:"acc"`
	Spd int `json:"spd"`
}

// Plus: s + o, stat by stat.
func (s VivoStats) Plus(o VivoStats) VivoStats {
	return VivoStats{s.LP + o.LP, s.Atk + o.Atk, s.Def + o.Def, s.Acc + o.Acc, s.Spd + o.Spd}
}

// Minus: s - o, stat by stat.
func (s VivoStats) Minus(o VivoStats) VivoStats {
	return VivoStats{s.LP - o.LP, s.Atk - o.Atk, s.Def - o.Def, s.Acc - o.Acc, s.Spd - o.Spd}
}

// VivoAZ: a support effect, signed % on Attack, Defense, Accuracy, Speed.
type VivoAZ struct {
	Atk int `json:"atk"`
	Def int `json:"def"`
	Acc int `json:"acc"`
	Spd int `json:"spd"`
}

// VivoSkill: one skill (also the team and link skill).
type VivoSkill struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	LearnRank int    `json:"learn_rank"`
	FP        int    `json:"fp"`
	Power     int    `json:"power"`
	Effect    string `json:"effect"`
	Target    struct {
		Side  string `json:"side"`
		Count string `json:"count"`
	} `json:"target"`
	Status *struct {
		ID     int    `json:"id"` // the game's status number (statusIconKeys)
		Name   string `json:"name"`
		Chance int    `json:"chance"`
		Param1 int    `json:"param1"` // Charge: next attack's damage in tenths (25 = 250%)
	} `json:"status"`
	Counterable      bool   `json:"counterable"`
	AutoCounterable  bool   `json:"auto_counterable"`
	DescriptionPlain string `json:"description_plain"`
	ShownPowerRank20 int    `json:"shown_power_rank20"` // power + rank-20 Attack with the default fossil (0 = none)
}

// VivoData: one creature row (only the fields /vivo uses).
type VivoData struct {
	Row         int    `json:"row"`
	ID          int    `json:"id"`
	Short       string `json:"short_name"`
	Name        string `json:"name"`
	StoryDup    bool   `json:"story_duplicate"`
	Element     string `json:"element"`
	RangeName   string `json:"range_name"`
	KindText    string `json:"kind_text"`
	StatsByRank []struct {
		Rank int `json:"rank"`
		VivoStats
	} `json:"stats_by_rank"`
	GrowthRate    map[string]int       `json:"growth_rate"`
	Rank20        VivoStats            `json:"rank20"`
	FossilOptions map[string]VivoStats `json:"super_fossil_options"`
	DefaultFossil string               `json:"default_fossil"`
	Crit          int                  `json:"crit_rate"`
	CritAdv       int                  `json:"crit_rate_with_type_advantage"`
	Immune        []string             `json:"immune"`
	OwnAZ         *VivoAZ              `json:"own_az"`
	EnemyAZ       *VivoAZ              `json:"enemy_az"`
	SupportByRank [][4]int             `json:"support_by_rank"`
	Ability       struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Description string `json:"description"`
		StartStatus *struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"start_status"`
	} `json:"ability"`
	Teams     []string    `json:"teams"` // the team-group flags (+0x5C) as the pack's labels; TeamGroups gives the numbers
	Skills    []VivoSkill `json:"skills"`
	TeamSkill *VivoSkill  `json:"team_skill"`
	LinkSkill *VivoSkill  `json:"link_skill"`
	Dex       struct {
		Description string `json:"description"`
		Era         string `json:"era"`
		Diet        string `json:"diet"`
		Obtain      string `json:"obtain"`
		Museum      struct {
			Description string            `json:"description"`
			Fields      map[string]string `json:"fields"`
		} `json:"museum"`
	} `json:"dex"`
	SuperEvolution *struct {
		IntoRow int    `json:"evolves_into_row"`
		FromRow int    `json:"evolves_from_row"`
		Item    string `json:"item"`
	} `json:"super_evolution"`
}

// vivoFossilOrder: the fossils in select order.
var vivoFossilOrder = []string{"gold", "silver_head", "silver_body", "silver_arms", "silver_legs"}

// Fossils: the legal super fossils of the row, in vivoFossilOrder.
func (d *VivoData) Fossils() []string {
	var out []string
	for _, f := range vivoFossilOrder {
		if _, ok := d.FossilOptions[f]; ok {
			out = append(out, f)
		}
	}
	return out
}

// StatsAt: the stats at rank (1..20) with fossil ("" = the default fossil) cleaned to score (1..100), and the
// fossil's bonus. Game rule (decomp, confirmed in code): the stats of the current rank are built first
// (DinoMain_FillFieldsFromResource), then the super fossil's bonus is added flat (DinoMain_Update122 ->
// DinoMain_AddFields, src/main/DinoMain_UpdateValue.c); rank is never an input, so the same bonus applies at every
// rank (a super revival starts at rank 1 with it). Per stat, bonus = trunc(score * table / 100). The JSON's
// super_fossil_options hold the rank-20 stats at score 100, so table = option - rank20.
func (d *VivoData) StatsAt(rank int, fossil string, score int) (total, bonus VivoStats) {
	if score < 0 || score > 100 {
		score = 100
	}
	if rank < 1 || rank > len(d.StatsByRank) {
		rank = len(d.StatsByRank)
	}
	if fossil == "" {
		fossil = d.DefaultFossil
	}
	base := d.StatsByRank[rank-1].VivoStats
	if opt, ok := d.FossilOptions[fossil]; ok {
		t := opt.Minus(d.Rank20)
		sc := func(v int) int { return score * v / 100 } // trunc: every table value is >= 0
		bonus = VivoStats{sc(t.LP), sc(t.Atk), sc(t.Def), sc(t.Acc), sc(t.Spd)}
	}
	return base.Plus(bonus), bonus
}

// SupportAt: the support effect at rank (own = Own AZ, else Enemy AZ); ok = it has one.
func (d *VivoData) SupportAt(rank int) (az VivoAZ, own, ok bool) {
	src := d.OwnAZ
	own = true
	if src == nil {
		src, own = d.EnemyAZ, false
	}
	if src == nil {
		return VivoAZ{}, false, false
	}
	az = *src
	if rank >= 1 && rank < 20 && len(d.SupportByRank) == 20 {
		v := d.SupportByRank[rank-1]
		az = VivoAZ{v[0], v[1], v[2], v[3]}
	}
	return az, own, true
}

// vivoDex: the dex rows by creature row (story duplicates included; the roster decides what is shown).
var vivoDex = mustVivoDex()

func mustVivoDex() map[int]*VivoData {
	m, err := parseVivoDex(vivoStatsJSON, roster)
	if err != nil {
		panic(err)
	}
	return m
}

// parseVivoDex reads the JSON and checks it against the roster: every roster row present, not a story duplicate, same
// id and short name, 20 ranks, a legal default fossil, 20 support ranks when it has a support effect.
func parseVivoDex(raw []byte, r *Roster) (map[int]*VivoData, error) {
	var rows []*VivoData
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("vivo stats: %w", err)
	}
	m := map[int]*VivoData{}
	for _, d := range rows {
		if d == nil || d.Row <= 0 || m[d.Row] != nil {
			return nil, fmt.Errorf("vivo stats: bad or repeated row")
		}
		m[d.Row] = d
	}
	for _, v := range r.List {
		d := m[v.Row]
		switch {
		case d == nil:
			return nil, fmt.Errorf("vivo stats: row %d (%s) missing", v.Row, v.Short)
		case d.StoryDup || d.ID != v.ID || d.Short != v.Short:
			return nil, fmt.Errorf("vivo stats: row %d is %d %q, roster says %d %q", v.Row, d.ID, d.Short, v.ID, v.Short)
		case len(d.StatsByRank) != 20 || d.StatsByRank[19].VivoStats != d.Rank20:
			return nil, fmt.Errorf("vivo stats: row %d ranks", v.Row)
		case d.FossilOptions[d.DefaultFossil] == (VivoStats{}):
			return nil, fmt.Errorf("vivo stats: row %d default fossil %q", v.Row, d.DefaultFossil)
		case (d.OwnAZ != nil || d.EnemyAZ != nil) && len(d.SupportByRank) != 20:
			return nil, fmt.Errorf("vivo stats: row %d support ranks", v.Row)
		}
		for k, s := range d.StatsByRank {
			if s.Rank != k+1 {
				return nil, fmt.Errorf("vivo stats: row %d rank order", v.Row)
			}
		}
	}
	return m, nil
}

// VivoByName: the dex row of a roster vivosaur (short or long name).
func VivoByName(name string) (*VivoData, Vivosaur, bool) {
	v, ok := roster.Lookup(name)
	if !ok {
		return nil, Vivosaur{}, false
	}
	return vivoDex[v.Row], v, true
}

// vivoByRow: the dex row of a roster row (nil for story duplicates and unknown rows).
func vivoByRow(row int) *VivoData {
	for _, v := range roster.List {
		if v.Row == row {
			return vivoDex[row]
		}
	}
	return nil
}

// rosterShortByRow: the short name of a creature row ("" when unknown).
func rosterShortByRow(row int) string {
	for _, v := range roster.List {
		if v.Row == row {
			return v.Short
		}
	}
	return ""
}

// vivoMedalSize: the medal thumbnail's side (32x32 in the game, nearest-neighbour x4 so Discord keeps it sharp).
const vivoMedalSize = 128

var vivoMedalCache sync.Map // "<row>:<gold>" -> []byte

// VivoMedalPNG: the row's medal (gold rim or silver), upscaled to 128x128 with nearest-neighbour, as PNG.
func VivoMedalPNG(row int, gold bool) ([]byte, error) {
	key := fmt.Sprintf("%d:%v", row, gold)
	if b, ok := vivoMedalCache.Load(key); ok {
		return b.([]byte), nil
	}
	dir := "medal"
	if gold {
		dir = "medal_gold"
	}
	b, err := scaledPNG(fmt.Sprintf("data/vivo/%s/%d.png", dir, row), vivoMedalSize)
	if err != nil {
		return nil, err
	}
	vivoMedalCache.Store(key, b)
	return b, nil
}

// scaledPNG: an embedded PNG scaled by nearest-neighbour: to exactly side x side for a square picture whose side
// divides it, else by the largest whole factor that fits.
func scaledPNG(path string, side int) ([]byte, error) {
	raw, err := vivoArt.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return scalePNG(path, raw, side)
}

// scalePNG: scaledPNG of a PNG already read (path names it in errors).
func scalePNG(path string, raw []byte, side int) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	sb := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, sb.Dx(), sb.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, sb.Min, draw.Src)
	f := side / max(sb.Dx(), sb.Dy())
	if f < 1 {
		f = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, sb.Dx()*f, sb.Dy()*f))
	for y := 0; y < dst.Bounds().Dy(); y++ {
		for x := 0; x < dst.Bounds().Dx(); x++ {
			dst.SetRGBA(x, y, rgba.RGBAAt(x/f, y/f))
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

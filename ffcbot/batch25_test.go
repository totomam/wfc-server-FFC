package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

// Batch 25 (owner: "we need to have a stat command instead that can also include the tier"; "we should include even
// more info"): /vivo, its pages and selects, the medal, the icon emojis and their fallback.

// The owner's example (Chelon ?statblock): Blitzigon at rank 20 with the gold fossil.
func TestBatch25Blitzigon(t *testing.T) {
	d, v, ok := VivoByName("blitzigon")
	if !ok || d.Row != 159 || v.ID != 121 {
		t.Fatal(ok, v)
	}
	total, bonus := d.StatsAt(20, "gold", 100)
	if total != (VivoStats{540, 86, 41, 38, 12}) || bonus != (VivoStats{100, 5, 5, 5, 5}) {
		t.Fatal(total, bonus)
	}
	az, own, ok := d.SupportAt(20)
	if !ok || !own || az != (VivoAZ{20, -10, 80, -40}) || d.RangeName != "Mid-Range" || d.Crit != 20 || d.DefaultFossil != "gold" {
		t.Fatal(az, own, d.RangeName, d.Crit)
	}
	e := VivoStatsEmbed(d, v, VivoState{Page: "stats", Row: 159, Rank: 20, Fossil: "gold"}, &VivoTier{Name: "Blitzigon", Tier: "B"}, nil)
	want := "**B** tier · Air · Mid-Range / Large\n-# Tiers go from S+ (strongest) to F, set by the mods.\n" +
		"**Rank 20** · Gold fossil · cleaning score 100\n" +
		"LP **540** (440 + 100)\nAtk **86** (81 + 5)\nDef **41** (36 + 5)\nAcc **38** (33 + 5)\nSpd **12** (7 + 5)\nCrit chance **20%**\n" +
		"**Support effects: Own AZ**\nAtk ↑20%\nDef ↓10%\nAcc ↑80%\nSpd ↓40%\n" +
		"**Team groups:** 2, 6, 7, 8, 15, 17, 25, 26, 29" + teamGroupsHint
	if e.Title != "#121 Blitzigon" || e.Description != want || e.Thumbnail.URL != "attachment://medal.png" || e.Footer.Text != vivoCredit {
		t.Fatalf("%q\n%s", e.Title, e.Description)
	}
	// Lower ranks: the stats and the support effect of that rank, the fossil's bonus still added.
	total, _ = d.StatsAt(1, "gold", 100)
	if az, _, _ := d.SupportAt(1); total != (VivoStats{157, 27, 13, 33, 10}) || az != (VivoAZ{6, -3, 24, -12}) {
		t.Fatal(total, az)
	}
	// The bonus is flat at every rank (game code: stats of the rank first, then DinoMain_AddFields), shown the same way.
	e = VivoStatsEmbed(d, v, VivoState{Page: "stats", Row: 159, Rank: 1, Fossil: "gold"}, nil, nil)
	if !strings.Contains(e.Description, "**Rank 1** · Gold fossil · cleaning score 100\nLP **157** (57 + 100)\nAtk **27** (22 + 5)\nDef **13** (8 + 5)\nAcc **33** (28 + 5)\nSpd **10** (5 + 5)\n") ||
		strings.Contains(e.Description, "≈") {
		t.Fatal(e.Description)
	}
	// The cleaning score scales it: trunc(score x table / 100) per stat (the card assumes 100).
	if total, bonus := d.StatsAt(20, "gold", 70); bonus != (VivoStats{70, 3, 3, 3, 3}) || total != (VivoStats{510, 84, 39, 36, 10}) {
		t.Fatal(total, bonus)
	}
	if _, bonus := d.StatsAt(5, "gold", 50); bonus != (VivoStats{50, 2, 2, 2, 2}) {
		t.Fatal(bonus)
	}
	if rex, _, _ := VivoByName("T-Rex"); true {
		if _, bonus := rex.StatsAt(1, "silver_arms", 70); bonus != (VivoStats{14, 7, 0, 0, 0}) {
			t.Fatal(bonus)
		}
	}
	if s := fossilStatText("", "Spd", 12, 5); s != "Spd **12** (7 + 5)" {
		t.Fatal(s)
	}
	if s := fossilStatText("", "Def", 36, 0); s != "Def **36**" {
		t.Fatal(s)
	}
	// T-Rex: four silver fossils, silver arms by default; the long name in the title.
	d, v, _ = VivoByName("Tyrannosaurus")
	e = VivoStatsEmbed(d, v, VivoState{Page: "stats", Row: 1, Rank: 20, Fossil: d.DefaultFossil}, nil, nil)
	if e.Title != "#1 T-Rex (Tyrannosaurus)" || !strings.Contains(e.Description, "Not on the tier list · Fire · Close-Range / Large\n**Rank 20** · Silver fossil (arms) · cleaning score 100\nLP **620** (600 + 20)\nAtk **109** (99 + 10)\nDef **50**\n") {
		t.Fatal(e.Description)
	}
}

// Every dex vivosaur renders every page at every offered rank and fossil, within Discord's limits.
func TestBatch25AllCards(t *testing.T) {
	if len(vivoDex) != 210 || len(roster.List) != 204 {
		t.Fatal(len(vivoDex), len(roster.List))
	}
	icons := VivoIcons{}
	for k := range vivoIconKeys {
		icons[k] = "<:" + vivoEmojiName(k) + ":123456789012345678>"
	}
	for _, v := range roster.List {
		d := vivoByRow(v.Row)
		if d == nil || d.StoryDup || d.Row >= 193 && d.Row <= 198 {
			t.Fatal(v)
		}
		for _, page := range []string{"stats", "skills", "more"} {
			for _, rank := range vivoRanks {
				for _, f := range d.Fossils() {
					for _, ic := range []VivoIcons{nil, icons} {
						st := VivoState{Page: page, Row: v.Row, Rank: rank, Fossil: f}
						e, comps, files, err := VivoCard(d, v, st, &VivoTier{Name: v.Short, Tier: "S+", Note: strings.Repeat("n", vivoNoteMax)}, ic)
						if err != nil || len(files) == 0 {
							t.Fatal(v.Short, err)
						}
						vivoEmbedLimits(t, v.Short+" "+page, e)
						if len(comps) > 5 {
							t.Fatal(len(comps))
						}
						for _, c := range comps {
							for _, x := range c.(discordgo.ActionsRow).Components {
								id := ""
								switch y := x.(type) {
								case discordgo.Button:
									id = y.CustomID
								case discordgo.SelectMenu:
									id = y.CustomID
									if len(y.Options) > 25 {
										t.Fatal(y.Options)
									}
								}
								if len(id) > 100 {
									t.Fatal(id)
								}
							}
						}
					}
				}
			}
		}
	}
	// The More page names a super evolution both ways; Skills shows the team skill; inferred immunities are marked.
	d, v, _ := VivoByName("Chasmo")
	if m := embedText(VivoMoreEmbed(d, v, VivoState{}, nil)); !strings.Contains(m, "[Super evolution]\n→ Blitzigon (gold fossil)\n") {
		t.Fatal(m)
	}
	d, v, _ = VivoByName("Zombie Tyrannosaurus")
	if m := embedText(VivoMoreEmbed(d, v, VivoState{}, nil)); !strings.Contains(m, "[Immune to]\nSleep≈, Scare≈, Infection\n") ||
		!strings.Contains(m, "≈ = read from the game data") || !strings.Contains(m, "[Ability]\nResurrect: ") {
		t.Fatal(m)
	}
	starts := 0 // abilities that start with a status have no description in the data
	for _, v := range roster.List {
		if d := vivoByRow(v.Row); d.Ability.Key == "startWithAStatus" {
			starts++
			if m := embedText(VivoMoreEmbed(d, v, VivoState{}, nil)); !strings.Contains(m, "[Ability]\n"+d.Ability.Name+": enters battle ") || strings.Contains(m, "null") || strings.Contains(m, ": .") ||
				!strings.HasSuffix(strings.SplitN(strings.SplitN(m, "[Ability]\n", 2)[1], "\n", 2)[0], ".") {
				t.Fatal(m)
			}
		}
	}
	if starts == 0 {
		t.Fatal("no start-with-a-status ability")
	}
}

func vivoEmbedLimits(t *testing.T, name string, e *discordgo.MessageEmbed) {
	t.Helper()
	n := utf8.RuneCountInString(e.Title) + utf8.RuneCountInString(e.Description)
	if e.Footer != nil {
		n += utf8.RuneCountInString(e.Footer.Text)
	}
	for _, f := range e.Fields {
		n += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
		if utf8.RuneCountInString(f.Value) > 1024 {
			t.Fatalf("%s: field over 1024", name)
		}
	}
	if utf8.RuneCountInString(e.Title) > 256 || utf8.RuneCountInString(e.Description) > 4096 || n > 6000 || (e.Description == "" && len(e.Fields) == 0) || len(e.Fields) > 25 {
		t.Fatalf("%s: %d characters", name, n)
	}
}

// Autocomplete by either name; the story duplicates (rows 193..198) are never offered twice or as their own entry.
func TestBatch25Autocomplete(t *testing.T) {
	b, _, _ := b17Bot(t)
	ctx := context.Background()
	cs := b.vivoNameChoices(ctx, "tyranno")
	if len(cs) == 0 || cs[0].Value != "T-Rex" || cs[0].Name != "T-Rex (Tyrannosaurus) · #1" {
		t.Fatal(cs)
	}
	if cs := b.vivoNameChoices(ctx, "blitz"); len(cs) != 1 || cs[0].Value != "Blitzigon" || cs[0].Name != "Blitzigon · #121" {
		t.Fatal(cs)
	}
	// The six story duplicates share their names with dex rows: each is offered once, as the dex row.
	for _, typed := range []string{"pachrino", "dilopho", "shoni", "t-rex", "dimorph", "zino", "therizinosaurus"} {
		n := 0
		for _, c := range b.vivoNameChoices(ctx, typed) {
			v, _ := roster.Lookup(fmt.Sprint(c.Value))
			if v.Row >= 193 && v.Row <= 198 {
				t.Fatal(typed, v.Row)
			}
			if strings.EqualFold(fmt.Sprint(c.Value), typed) || strings.EqualFold(v.Long, typed) {
				n++
			}
		}
		if n != 1 {
			t.Fatal(typed, n)
		}
	}
	if len(b.vivoNameChoices(ctx, "")) != 25 {
		t.Fatal("25 at most")
	}
	// Through onInteraction: the /vivo name option.
	b2, fd, _ := b17Bot(t)
	b2.onInteraction(b2.s, autocomplete22(testMain, member("1"), "vivo", focused(strOpt("name", "tyrannosaurus l"))))
	if cs := choicesOf(t, fd.take()); fmt.Sprint(cs) != "[[T-Rex Lord (Tyrannosaurus Lord) · #1 T-Rex Lord]]" {
		t.Fatal(cs)
	}
}

// /vivo in a channel: public, the medal as a file, the buttons and selects; the cooldown; an unknown name.
func TestBatch25Command(t *testing.T) {
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "vivo", strOpt("name", "BLITZIGON")))
	calls := fd.take()
	out := sentText(calls)
	for _, w := range []string{`"title":"#121 Blitzigon"`, `"url":"attachment://medal.png"`, `filename="medal.png"`, `"parse":[]`,
		`"custom_id":"vivo:skills:159:20:gold"`, `"custom_id":"vivo:more:159:20:gold"`, `"custom_id":"vivo:rank:159:20:gold"`, `LP **540** (440 + 100)`} {
		if !strings.Contains(out, w) {
			t.Fatal(w, out)
		}
	}
	if strings.Contains(out, `"flags":64`) || strings.Contains(out, "vivo:fossil:") { // gold only: no Fossil select
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("1"), "vivo", strOpt("name", "T-Rex")))
	if out := sentText(fd.take()); !strings.Contains(out, "You just used /vivo") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("2"), "vivo", strOpt("name", "T-Rex")))
	if out := sentText(fd.take()); !strings.Contains(out, `"custom_id":"vivo:fossil:1:20:silver_arms"`) || !strings.Contains(out, `"label":"Silver (legs)"`) ||
		!strings.Contains(out, `"description":"+20 LP, +5 Def, +5 Spd"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("3"), "vivo", strOpt("name", "Tyranosaurus")))
	if out := sentText(fd.take()); !strings.Contains(out, "No vivosaur called **Tyranosaurus**") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// A story duplicate's id is not a dex row.
	if _, _, ok := ParseVivoID("vivo:stats:196:20:gold", nil); ok {
		t.Fatal("story duplicate")
	}
}

// The buttons and selects: from the public card a private card; from a private card the same card turns (and the
// old medal is dropped); bad ids answer privately.
func TestBatch25Selects(t *testing.T) {
	for id, want := range map[string]VivoState{
		"vivo:skills:1:20:silver_arms": {Page: "skills", Row: 1, Rank: 20, Fossil: "silver_arms"},
		"vivo:more:159:5:gold":         {Page: "more", Row: 159, Rank: 5, Fossil: "gold"},
	} {
		if st, _, ok := ParseVivoID(id, nil); !ok || st != want {
			t.Fatal(id, st)
		}
	}
	if st, _, ok := ParseVivoID("vivo:rank:1:20:silver_arms", []string{"10"}); !ok || st != (VivoState{"stats", 1, 10, "silver_arms"}) {
		t.Fatal(st)
	}
	if st, _, ok := ParseVivoID("vivo:fossil:1:10:silver_arms", []string{"silver_legs"}); !ok || st != (VivoState{"stats", 1, 10, "silver_legs"}) {
		t.Fatal(st)
	}
	for _, bad := range []struct {
		id string
		v  []string
	}{{"vivo:stats:159:20:silver_arms", nil}, {"vivo:stats:159:21:gold", nil}, {"vivo:stats:999:20:gold", nil}, {"vivo:rank:159:20:gold", nil},
		{"vivo:rank:159:20:gold", []string{"0"}}, {"vivo:fossil:159:20:gold", []string{"silver_head"}}, {"vivo:fossil:1:20:silver_arms", []string{"gold"}}, {"vivo:x:159:20:gold", nil}, {"vivo:stats:159:20", nil}} {
		if _, _, ok := ParseVivoID(bad.id, bad.v); ok {
			t.Error(bad)
		}
	}
	b, fd, _ := b17Bot(t)
	// Public card -> Rank 10: it turns to the rank-10 stats, for everybody.
	b.onInteraction(b.s, selectMenu(testMain, member("5"), "vivo:rank:1:20:silver_arms", false, "10"))
	out := sentText(fd.take())
	d, _, _ := VivoByName("T-Rex")
	total, _ := d.StatsAt(10, "silver_arms", 100)
	if !strings.Contains(out, `"type":7`) || strings.Contains(out, `"flags":64`) || !strings.Contains(out, "**Rank 10**") ||
		!strings.Contains(out, fmt.Sprintf("LP **%d** (%d + 20)", total.LP, total.LP-20)) || !strings.Contains(out, `"value":"12"`) || !strings.Contains(out, `"value":"10","description":"","default":true`) ||
		!strings.Contains(out, `"attachments":[]`) {
		t.Fatal(out)
	}
	// On the private card -> Gold fossil (Daspleto: gold or any silver): the card turns, the old medal dropped, the
	// gold medal sent.
	b.onInteraction(b.s, selectMenu(testMain, member("5"), "vivo:fossil:2:10:silver_arms", true, "gold"))
	out = sentText(fd.take())
	gm, _ := VivoMedalPNG(2, true)
	if !strings.Contains(out, `"type":7`) || !strings.Contains(out, `"attachments":[]`) || !strings.Contains(out, "**Rank 10** · Gold fossil") ||
		!strings.Contains(out, "+100") || !strings.Contains(out, `filename="medal.png"`) || !strings.Contains(out, string(gm)) {
		t.Fatal(out)
	}
	// Skills and More from the public card.
	b.onInteraction(b.s, button(testMain, member("5"), "vivo:skills:159:20:gold"))
	out = sentText(fd.take())
	for _, w := range []string{`"name":"Blitzigon Blade","value":"120 FP · Power 124\n1 enemy · Counterable"`,
		`"name":"Blitzigon Beam","value":"200 FP · Power 146\n1 enemy · Rotate 80%"`,
		`"name":"Blitzigon Bore","value":"350 FP · Power 174\n1 enemy · Excite 100% · Counterable"`,
		`"name":"Harden","value":"15 FP\n1 teammate · Harden: raises Defense"`,
		`"name":"Team: Blitz Cleave","value":"810 FP · Power 250 / 150 / 75 (3 / 2 / 1 standing)\nAll enemies (AZ+SZ)"`,
		"Rank 20 · Gold fossil · Stats from the game data", `"custom_id":"vivo:rank-skills:159:20:gold"`, `"type":7`, `"disabled":true`} {
		if !strings.Contains(out, w) {
			t.Fatal(w, out)
		}
	}
	if strings.Contains(out, "Link skill") || strings.Contains(out, "vivo:rank:") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("5"), "vivo:more:159:20:gold"))
	out = sentText(fd.take())
	for _, w := range []string{`"name":"Ability","value":"None"`, `"name":"Super evolution","value":"from Chasmo (gold fossil)"`,
		`"name":"Growth","value":"Atk steady · Def early · Acc steady · Spd early"`, `"name":"Diet · Length","value":"Herbivore · 46 ft."`,
		`"name":"How to get","value":"Super revive"`, `"name":"Dex","value":"Blitzigon is a super evolver`} {
		if !strings.Contains(out, w) {
			t.Fatal(w, out)
		}
	}
	b.onInteraction(b.s, button(testMain, member("5"), "vivo:more:159:20:silver_arms"))
	if out := sentText(fd.take()); !strings.Contains(out, "out of date") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
}

// The medal: 32x32 in the game, 128x128 on the card (nearest-neighbour: every 4x4 block is one colour).
func TestBatch25Medal(t *testing.T) {
	for _, gold := range []bool{false, true} {
		raw, err := VivoMedalPNG(159, gold)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 {
			t.Fatal(err, img.Bounds())
		}
		for y := 0; y < 128; y += 4 {
			for x := 0; x < 128; x += 4 {
				if img.At(x, y) != img.At(x+3, y+3) {
					t.Fatal("not nearest-neighbour at", x, y)
				}
			}
		}
	}
	a, _ := VivoMedalPNG(1, false)
	g, _ := VivoMedalPNG(1, true)
	if bytes.Equal(a, g) {
		t.Fatal("gold and silver medals are the same")
	}
	for k, f := range vivoIconKeys { // the emoji pictures: 16 px -> 128, 17 px -> 119
		raw, err := scaledPNG("data/vivo/icons/"+f+".png", 128)
		if err != nil {
			t.Fatal(k, err)
		}
		img, _ := png.Decode(bytes.NewReader(raw))
		if s := img.Bounds().Dx(); s != 128 && s != 119 {
			t.Fatal(k, s)
		}
	}
}

// emojiDiscord: a fake Discord for the application emoji calls.
type emojiDiscord struct {
	mu      sync.Mutex
	list    string // GET answer ("" = 403)
	failOn  string // an emoji name whose creation fails
	created []string
}

func (f *emojiDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	resp := func(code int, s string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(s)), Request: r}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasSuffix(r.URL.Path, "/applications/777/emojis") {
		return resp(200, `{}`)
	}
	if r.Method == "GET" {
		if f.list == "" {
			return resp(403, `{"message":"Missing Access","code":50001}`)
		}
		return resp(200, f.list)
	}
	var p discordgo.EmojiParams
	_ = json.Unmarshal(body, &p)
	if p.Name == f.failOn || !strings.HasPrefix(p.Image, "data:image/png;base64,") {
		return resp(403, `{"message":"Missing Permissions","code":50013}`)
	}
	f.created = append(f.created, p.Name)
	return resp(201, fmt.Sprintf(`{"id":"9%d","name":%q}`, len(f.created), p.Name))
}

// The icon emojis: created only when missing (idempotent), used on the card; any failure = the plain labels.
func TestBatch25Emojis(t *testing.T) {
	newBot := func(fe *emojiDiscord) *Bot {
		b, _, _ := b17Bot(t)
		b.s.Client = &http.Client{Transport: fe}
		b.s.MaxRestRetries = 0
		cfg := *b.cfg()
		cfg.AppID = "777"
		b.cfgp.Store(&cfg)
		return b
	}
	ctx := context.Background()
	// Listing refused: plain labels, nothing created.
	fe := &emojiDiscord{}
	b := newBot(fe)
	b.prepareVivoEmojis(ctx)
	if b.vivoIcons() != nil || len(fe.created) != 0 {
		t.Fatal(b.vivoIcons(), fe.created)
	}
	// Two exist: the eleven others are created; the card uses them all.
	fe = &emojiDiscord{list: `{"items":[{"id":"501","name":"ffc_lp"},{"id":"502","name":"ffc_air"},{"id":"503","name":"other"}]}`}
	b = newBot(fe)
	b.prepareVivoEmojis(ctx)
	ic := b.vivoIcons()
	if len(fe.created) != 11 || len(ic) != 13 || !strings.Contains(ic.Icon("crit"), "ffc_crit") || ic.Icon("lp") != "<:ffc_lp:501>" || ic.Icon("air") != "<:ffc_air:502>" || !strings.HasPrefix(ic.Icon("spd"), "<:ffc_spd:9") {
		t.Fatal(fe.created, ic)
	}
	d, v, _ := VivoByName("Blitzigon")
	e := VivoStatsEmbed(d, v, VivoState{Page: "stats", Row: 159, Rank: 20, Fossil: "gold"}, nil, ic)
	if !strings.Contains(e.Description, "<:ffc_air:502> Air") || !strings.Contains(e.Description, "<:ffc_lp:501> LP **540** (440 + 100)") || strings.Contains(e.Description, "❤") {
		t.Fatal(e.Description)
	}
	// All 13 exist: nothing created.
	var items []string
	for k := range vivoIconKeys {
		items = append(items, fmt.Sprintf(`{"id":"6%d","name":"%s"}`, len(items), vivoEmojiName(k)))
	}
	fe = &emojiDiscord{list: `{"items":[` + strings.Join(items, ",") + `]}`}
	b = newBot(fe)
	b.prepareVivoEmojis(ctx)
	if len(fe.created) != 0 || len(b.vivoIcons()) != 13 {
		t.Fatal(fe.created)
	}
	// One creation refused (missing permission): plain labels, the card still complete.
	fe = &emojiDiscord{list: `{"items":[]}`, failOn: "ffc_rank"}
	b = newBot(fe)
	b.prepareVivoEmojis(ctx)
	if b.vivoIcons() != nil {
		t.Fatal(b.vivoIcons())
	}
	e = VivoStatsEmbed(d, v, VivoState{Page: "stats", Row: 159, Rank: 20, Fossil: "gold"}, nil, b.vivoIcons())
	if !strings.Contains(e.Description, "· Air ·") || !strings.Contains(e.Description, "\nLP **540**") || strings.Contains(e.Description, "<:") {
		t.Fatal(e.Description)
	}
	// An incomplete set is never used half.
	if (VivoIcons{"lp": "<:ffc_lp:1>"}).Icon("lp") != "" {
		t.Fatal("partial set used")
	}
}

// The help: /vivo has one home; /tierlist points to it; no "vivosaur:" option left.
func TestBatch25Help(t *testing.T) {
	s := HelpTopic(nil, HelpTierList)
	if !strings.Contains(s, "`/vivo`: stats, skills and tier for any vivosaur") || !strings.Contains(s, "For one vivosaur, use `/vivo`") ||
		!strings.Contains(s, "select **Skills**") {
		t.Fatal(s)
	}
	if len(tierlistCommand.Options) != 0 || vivoCommand.Options[0].Name != "name" || !vivoCommand.Options[0].Autocomplete || !cooldownCommands["vivo"] {
		t.Fatal("commands")
	}
	if !strings.Contains(tierImageCaption, "`/vivo`") {
		t.Fatal(tierImageCaption)
	}
}

// The model picture (batch 25 addition): the main card's big image for every dex row, all distinct, 220x180 since batch 180; the private-card update sends both files again.
func TestBatch25Model(t *testing.T) {
	seen := map[string]int{}
	for _, v := range roster.List {
		raw, ok := VivoModelPNG(v.Row)
		if !ok {
			t.Fatal("no model picture", v.Row, v.Short)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Size() != image.Pt(220, 180) {
			t.Fatal(v.Row, err, img.Bounds())
		}
		if r, dup := seen[string(raw)]; dup {
			t.Fatalf("rows %d and %d share one picture", r, v.Row)
		}
		seen[string(raw)] = v.Row
	}
	for row := 193; row <= 198; row++ { // story duplicates: not embedded
		if _, ok := VivoModelPNG(row); ok {
			t.Fatal("story duplicate embedded", row)
		}
	}
	names := func(fs []*discordgo.File) (out []string) {
		for _, f := range fs {
			out = append(out, f.Name)
		}
		return out
	}
	for _, c := range []struct {
		row  int
		page string
		want string
	}{{122, "stats", "[medal.png model.png]"}, {1, "stats", "[medal.png model.png]"}, {177, "stats", "[medal.png model.png]"},
		{159, "stats", "[medal.png model.png]"}, {150, "stats", "[medal.png model.png]"}, {1, "skills", "[medal.png]"}, {1, "more", "[medal.png]"}} {
		d := vivoByRow(c.row)
		var v Vivosaur
		for _, r := range roster.List {
			if r.Row == c.row {
				v = r
			}
		}
		e, _, fs, err := VivoCard(d, v, VivoState{Page: c.page, Row: c.row, Rank: 20, Fossil: d.DefaultFossil}, nil, nil)
		if err != nil || fmt.Sprint(names(fs)) != c.want || (e.Image != nil) != strings.Contains(c.want, "model") ||
			e.Thumbnail.URL != "attachment://medal.png" || (e.Image != nil && e.Image.URL != "attachment://model.png") {
			t.Fatal(c, names(fs), e.Image)
		}
	}
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, slash(testMain, member("1"), "vivo", strOpt("name", "Chasmo")))
	if out := sentText(fd.take()); !strings.Contains(out, `"image":{"url":"attachment://model.png"}`) || !strings.Contains(out, `filename="model.png"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("2"), "vivo", strOpt("name", "Blitzigon")))
	blitz, _ := VivoModelPNG(159)
	if out := sentText(fd.take()); !strings.Contains(out, `"image":{"url":"attachment://model.png"}`) || !strings.Contains(out, `filename="model.png"`) ||
		!strings.Contains(out, string(blitz)) || !strings.Contains(out, `filename="medal.png"`) {
		t.Fatal(out)
	}
	// The private card turns: both files sent again, the old ones dropped.
	b.onInteraction(b.s, selectMenu(testMain, member("3"), "vivo:fossil:1:20:silver_arms", true, "silver_legs"))
	out := sentText(fd.take())
	model, _ := VivoModelPNG(1)
	if !strings.Contains(out, `"type":7`) || !strings.Contains(out, `"attachments":[]`) || !strings.Contains(out, `filename="medal.png"`) ||
		!strings.Contains(out, `filename="model.png"`) || !strings.Contains(out, string(model)) || !strings.Contains(out, "attachment://model.png") {
		t.Fatal(out)
	}
}

// embedText: an embed as text: title, description, "[field name]\nvalue" per field, footer.
func embedText(e *discordgo.MessageEmbed) string {
	var b strings.Builder
	b.WriteString(e.Title + "\n" + e.Description + "\n")
	for _, f := range e.Fields {
		b.WriteString("[" + f.Name + "]\n" + f.Value + "\n")
	}
	if e.Footer != nil {
		b.WriteString(e.Footer.Text)
	}
	return b.String()
}

// isEmoji: a rune in the Unicode emoji ranges (pictographs, symbols and dingbats, flags, the emoji variation
// selector and joiner). Arrows (↑ ↓ →), "·" and "≈" are punctuation, not emoji.
func isEmoji(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF, r >= 0x2600 && r <= 0x27BF, r >= 0x2B00 && r <= 0x2BFF, r >= 0x2300 && r <= 0x23FF,
		r == 0xFE0F, r == 0x200D, r == 0x20E3, r == 0x00A9, r == 0x00AE, r == 0x2122, r >= 0x1F1E6 && r <= 0x1F1FF:
		return true
	}
	return false
}

// Batch 26 (owner: "Can you reformat the skills and other pages to be much cleaner?"; "No emojis, they are cringe. Use
// only in game elements"): Skills and More as short top-down fields within the limits; no Unicode emoji on any page,
// only the game's icons as application emojis (or plain words).
func TestBatch26Pages(t *testing.T) {
	icons := VivoIcons{}
	for k := range vivoIconKeys {
		icons[k] = "<:" + vivoEmojiName(k) + ":123456789012345678>"
	}
	custom := regexp.MustCompile(`<:ffc_[a-z]+:\d+>`)
	for _, v := range roster.List {
		d := vivoByRow(v.Row)
		for _, ic := range []VivoIcons{nil, icons} {
			for _, page := range []string{"stats", "skills", "more"} {
				for _, rank := range vivoRanks {
					st := VivoState{Page: page, Row: v.Row, Rank: rank, Fossil: d.DefaultFossil}
					e, comps, _, err := VivoCard(d, v, st, &VivoTier{Name: v.Short, Tier: "A", Note: "note"}, ic)
					if err != nil {
						t.Fatal(err)
					}
					vivoEmbedLimits(t, v.Short+" "+page, e)
					if page != "stats" {
						if e.Description != "" && (page != "skills" || !strings.HasPrefix(e.Description, "-# More skills at rank ")) || e.Image != nil || len(e.Fields) == 0 || e.Thumbnail.URL != "attachment://medal.png" {
							t.Fatal(v.Short, page, e.Description, e.Image)
						}
						for _, f := range e.Fields {
							if f.Inline || f.Name == "" || f.Value == "" || utf8.RuneCountInString(f.Name) > 256 ||
								utf8.RuneCountInString(custom.ReplaceAllString(f.Value, "I")) > 200 || strings.Count(f.Value, "\n") > 2 {
								t.Fatalf("%s %s: field %q = %q", v.Short, page, f.Name, f.Value)
							}
						}
					}
					all := custom.ReplaceAllString(embedText(e), "")
					b, _ := json.Marshal(comps)
					all += string(b)
					for _, r := range all {
						if isEmoji(r) {
							t.Fatalf("%s %s: emoji %q in %s", v.Short, page, r, all)
						}
					}
				}
			}
		}
	}
	if !isEmoji('😱') || !isEmoji('⭐') || !isEmoji('❤') || !isEmoji('⚔') || isEmoji('→') || isEmoji('↑') || isEmoji('·') || isEmoji('≈') {
		t.Fatal("isEmoji")
	}
	// The ≈ footnote only when something marked is shown; the silver part names carry ≈ only on the Stats fossil line.
	d, v, _ := VivoByName("T-Rex")
	if m := embedText(VivoMoreEmbed(d, v, VivoState{}, nil)); strings.Contains(m, "≈") {
		t.Fatal(m)
	}
	if fossilShort("silver_arms") != "Silver (arms)" || fossilShort("gold") != "Gold" {
		t.Fatal(fossilShort("silver_arms"))
	}
	// Plain words for the game's skill text.
	for in, want := range map[string]string{"Recover using ally LP": "takes LP from allies to heal itself", "Scare: 40% (team)": "Scare 40%",
		"Poison: 30% Rotate: 80%": "Poison 30% · Rotate 80%", "Steal 100 FP: 50%": "steals 100 FP (50%)", "Evasion rate: 30%": "Quicken: evasion 30%",
		"Counter: 50%": "Counter: 50%", "Attack AZ and SZ simultaneously": ""} {
		if got := skillEffectText(VivoSkill{DescriptionPlain: in}); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	// Charge!: param1 25 = the next attack does 250% (paleo.gg agrees), never "Charge 25%".
	charges := 0
	for _, v := range roster.List {
		for _, sk := range vivoByRow(v.Row).Skills {
			if sk.Status != nil && sk.Status.Name == "Charge" {
				charges++
				if f := skillField(sk, "", 50); !strings.Contains(f.Value, "Self · Charge: next attack 250%") || strings.Contains(f.Value, "25%") {
					t.Fatal(v.Short, f.Value)
				}
			}
		}
	}
	if charges != 7 {
		t.Fatal(charges)
	}
	// The ten start-with-a-status abilities: a clean line from the start status.
	for name, want := range map[string]string{"Nigo": "Sleepy: enters battle asleep.", "Tanstro": "Sleepy: enters battle asleep.",
		"Parapu": "Harden Plus: enters battle hardened (raised Defense).", "Gaudry": "Harden Plus: enters battle hardened (raised Defense).",
		"Anomalo": "Quicken Plus: enters battle quickened (raised evasion).", "Terata": "Quicken Plus: enters battle quickened (raised evasion).",
		"Dikelo": "Quicken Plus: enters battle quickened (raised evasion).", "Radox": "Counter Plus: enters battle ready to counter.",
		"Desmo": "Counter Plus: enters battle ready to counter.", "Tonzilla": "Enflame Plus S: enters battle enflamed (raised Attack)."} {
		d, v, _ := VivoByName(name)
		if m := embedText(VivoMoreEmbed(d, v, VivoState{}, nil)); !strings.Contains(m, "[Ability]\n"+want+"\n") {
			t.Fatal(name, m)
		}
	}
	if s := firstSentences("One. Two! Three? Four.", 2); s != "One. Two!" {
		t.Fatal(s)
	}
}

// Batch 26 (owner: "Instead of giving the stat at rank 20 why not just have the number accurate to whatever level is
// selected?"): one power per skill at the card's rank and fossil; the rank and fossil carry across the pages; the
// Rank and Fossil selects on the Skills page re-render Skills.
func TestBatch26SkillPower(t *testing.T) {
	d, v, _ := VivoByName("T-Rex")
	field := func(rank int, fossil, name string) string {
		e := VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: 1, Rank: rank, Fossil: fossil})
		for _, f := range e.Fields {
			if strings.HasPrefix(f.Name, name) {
				return f.Value + "|" + e.Footer.Text
			}
		}
		return ""
	}
	if f := field(20, "silver_arms", "Scare Tactics"); !strings.HasPrefix(f, "200 FP · Power 176\n1 enemy · Scare 40% · Counterable|Rank 20 · Silver fossil (arms) · Stats from") {
		t.Fatal(f)
	}
	r1, _ := d.StatsAt(1, "silver_arms", 100)
	if f := field(3, "silver_arms", "Scare Tactics"); !strings.Contains(f, "|Rank 3 · ") || r1.Atk != d.StatsByRank[0].Atk+10 {
		t.Fatal(f, r1)
	}
	// Exact powers (skill power + Attack at the rank with the fossil), every damaging skill incl. base-1 Tyrant's Roar
	// and the team skill: T-Rex (silver arms, +10 Atk) at ranks 1, 5, 12; Blitzigon (gold, +5) at rank 1.
	pages := func(name string, rank int) string {
		d, v, _ := VivoByName(name)
		var out []string
		for _, f := range VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: v.Row, Rank: rank, Fossil: d.DefaultFossil}).Fields {
			out = append(out, f.Name+" = "+strings.SplitN(f.Value, "\n", 2)[0])
		}
		return strings.Join(out, "|")
	}
	for _, c := range []struct {
		name string
		rank int
		want string
	}{
		{"T-Rex", 1, "Tyrant's Roar = 100 FP · Power 38|Team: Tyrant's Breath = 280 FP · Power 102 / 61 / 30 (3 / 2 / 1 standing)"},
		{"T-Rex", 5, "Tyrant's Roar = 100 FP · Power 55|Scare Tactics = 200 FP · Power 121|Frightful Assault = 300 FP · Power 144|" +
			"Team: Tyrant's Breath = 280 FP · Power 119 / 71 / 35 (3 / 2 / 1 standing)"},
		{"T-Rex", 12, "Tyrant's Roar = 100 FP · Power 74|Scare Tactics = 200 FP · Power 140|Frightful Assault = 300 FP · Power 163|" +
			"Law of the Jungle = 50 FP|Team: Tyrant's Breath = 280 FP · Power 138 / 82 / 41 (3 / 2 / 1 standing)"},
		{"T-Rex", 20, "Tyrant's Roar = 100 FP · Power 110|Scare Tactics = 200 FP · Power 176|Frightful Assault = 300 FP · Power 199|" +
			"Law of the Jungle = 50 FP|Team: Tyrant's Breath = 280 FP · Power 174 / 104 / 52 (3 / 2 / 1 standing)"},
		{"Blitzigon", 1, "Blitzigon Blade = 120 FP · Power 65|Team: Blitz Cleave = 810 FP · Power 191 / 114 / 57 (3 / 2 / 1 standing)"},
	} {
		if got := pages(c.name, c.rank); got != c.want {
			t.Errorf("%s R%d:\n got %s\nwant %s", c.name, c.rank, got, c.want)
		}
	}
	// The eight base-power-1 attacks (the c32f149 regression: "Power > 1" hid them): Power and the counter tag.
	for name, skill := range map[string]string{"T-Rex": "Tyrant's Roar", "Z-Rex": "Zombie Roar", "B-Rex": "Boney Roar", "O-Raptor": "O-Sonic",
		"Perso": "Clear the Path", "E-Raptor": "E-Rip", "Dunkle": "Dunkle Down", "Tophis": "Tophis Hiss"} {
		d, v, _ := VivoByName(name)
		found := false
		all := append([]VivoSkill(nil), d.Skills...)
		if d.TeamSkill != nil {
			all = append(all, *d.TeamSkill) // O-Sonic is O-Raptor's team skill
		}
		for _, s := range all {
			if s.Name != skill {
				continue
			}
			found = true
			tot, _ := d.StatsAt(20, d.DefaultFossil, 100)
			f := skillField(s, "", tot.Atk)
			if s.Power != 1 || !skillDamages(s) || !strings.Contains(f.Value, fmt.Sprintf(" · Power %d\n", s.ShownPowerRank20)) ||
				strings.Contains(f.Value, "Counterable") != s.Counterable {
				t.Fatal(name, skill, f.Value)
			}
		}
		if !found {
			t.Fatal(name, skill, v.Short)
		}
	}
	// Every row, every rank: each unlocked damaging skill shows a Power, each non-damaging one none; damaging = the
	// data has a shown power.
	for _, v := range roster.List {
		d := vivoByRow(v.Row)
		all := append([]VivoSkill(nil), d.Skills...)
		if d.TeamSkill != nil {
			all = append(all, *d.TeamSkill)
		}
		for _, s := range all {
			if skillDamages(s) != (s.ShownPowerRank20 > 0) {
				t.Fatal(v.Short, s.Name, s.Power, s.Target.Side)
			}
		}
		for _, rank := range vivoRanks {
			e := VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: v.Row, Rank: rank, Fossil: d.DefaultFossil})
			tot, _ := d.StatsAt(rank, d.DefaultFossil, 100)
			k := 0
			for _, s := range all {
				if s.LearnRank > rank {
					continue
				}
				f := e.Fields[k]
				k++
				has := strings.Contains(f.Value, " · Power ")
				want := fmt.Sprintf(" · Power %d\n", s.Power+tot.Atk)
				if strings.HasPrefix(f.Name, "Team: ") { // batch 26: the team skill shows 3 / 2 / 1 standing
					want = fmt.Sprintf(" · Power %d / ", TeamShownPower(s.Power, tot.Atk, 3))
				}
				if has != skillDamages(s) || (has && !strings.Contains(f.Value, want)) {
					t.Fatalf("%s R%d %s: %q", v.Short, rank, s.Name, f.Value)
				}
			}
			if k != len(e.Fields) || k == 0 {
				t.Fatal(v.Short, rank, k, len(e.Fields))
			}
		}
	}
	if f := field(20, "silver_legs", "Scare Tactics"); !strings.HasPrefix(f, "200 FP · Power 166\n") { // legs: no Atk bonus
		t.Fatal(f)
	}
	// At rank 20 with the default fossil the power is the data's shown_power_rank20, for every skill of every row.
	for _, v := range roster.List {
		d := vivoByRow(v.Row)
		tot, _ := d.StatsAt(20, d.DefaultFossil, 100)
		all := append([]VivoSkill(nil), d.Skills...)
		if d.TeamSkill != nil {
			all = append(all, *d.TeamSkill)
		}
		for _, s := range all {
			if skillDamages(s) && s.Power+tot.Atk != s.ShownPowerRank20 {
				t.Fatal(v.Short, s.Name, s.Power+tot.Atk, s.ShownPowerRank20)
			}
		}
	}
	// Rank 5 on the Skills page (public card): a private Skills card at rank 5, its selects still Skills selects.
	b, fd, _ := b17Bot(t)
	b.onInteraction(b.s, selectMenu(testMain, member("5"), "vivo:rank-skills:1:20:silver_arms", false, "5"))
	out := sentText(fd.take())
	r5, _ := d.StatsAt(5, "silver_arms", 100)
	if !strings.Contains(out, `"name":"Scare Tactics","value":"`+fmt.Sprintf("200 FP · Power %d", 67+r5.Atk)) || !strings.Contains(out, "Rank 5 · Silver fossil (arms)") ||
		!strings.Contains(out, `"custom_id":"vivo:rank-skills:1:5:silver_arms"`) || !strings.Contains(out, `"custom_id":"vivo:fossil-skills:1:5:silver_arms"`) ||
		strings.Contains(out, "Support effects") || strings.Contains(out, "model.png") {
		t.Fatal(out)
	}
	// On the private card: Fossil -> legs re-renders Skills; then Stats keeps rank 5 and legs; then Skills again.
	b.onInteraction(b.s, selectMenu(testMain, member("5"), "vivo:fossil-skills:1:5:silver_arms", true, "silver_legs"))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "Rank 5 · Silver fossil (legs)") || strings.Contains(out, "Support effects") {
		t.Fatal(out)
	}
	st, _, ok := ParseVivoID("vivo:fossil-skills:1:5:silver_arms", []string{"silver_legs"})
	if !ok || st != (VivoState{"skills", 1, 5, "silver_legs"}) {
		t.Fatal(st)
	}
	stats := VivoComponents(d, st)[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	if stats != "vivo:stats:1:5:silver_legs" {
		t.Fatal(stats)
	}
	b.onInteraction(b.s, button(testMain, member("5"), stats))
	out = sentText(fd.take())
	if !strings.Contains(out, "**Rank 5** · Silver fossil (legs)") || !strings.Contains(out, `"custom_id":"vivo:skills:1:5:silver_legs"`) ||
		!strings.Contains(out, `"custom_id":"vivo:rank:1:5:silver_legs"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("5"), "vivo:skills:1:5:silver_legs"))
	if out := sentText(fd.take()); !strings.Contains(out, "Rank 5 · Silver fossil (legs)") {
		t.Fatal(out)
	}
	// Only the skills unlocked at the rank (the game: learn level <= rank); the team skill is not rank-gated.
	names := func(rank int) string {
		var out []string
		for _, f := range VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: 1, Rank: rank, Fossil: "silver_arms"}).Fields {
			out = append(out, f.Name)
		}
		return strings.Join(out, "|")
	}
	if n := names(5); n != "Tyrant's Roar|Scare Tactics|Frightful Assault|Team: Tyrant's Breath" {
		t.Fatal(n)
	}
	if n := names(20); n != "Tyrant's Roar|Scare Tactics|Frightful Assault|Law of the Jungle|Team: Tyrant's Breath" {
		t.Fatal(n)
	}
	if n := names(1); n != "Tyrant's Roar|Team: Tyrant's Breath" {
		t.Fatal(n)
	}
	for _, v := range roster.List { // every row has a skill at rank 1, and all of them at rank 20
		d := vivoByRow(v.Row)
		one := 0
		for _, s := range d.Skills {
			if s.LearnRank <= 1 {
				one++
			}
		}
		if one == 0 || len(VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: v.Row, Rank: 20, Fossil: d.DefaultFossil}).Fields) < len(d.Skills) {
			t.Fatal(v.Short)
		}
	}
	// More has no selects.
	for _, c := range VivoComponents(d, VivoState{"more", 1, 5, "silver_legs"}) {
		for _, x := range c.(discordgo.ActionsRow).Components {
			if _, isSel := x.(discordgo.SelectMenu); isSel {
				t.Fatal("select on More")
			}
		}
	}
	for _, bad := range []string{"vivo:rank-more:1:5:gold", "vivo:rank-stats:1:5:gold"} {
		if _, _, ok := ParseVivoID(bad, []string{"5"}); ok {
			t.Fatal(bad)
		}
	}
}

// Batch 26 (the decomp's team-skill rules; owner: "The groups just have a number not a name"): the team skill's power
// with 3 / 2 / 1 vivosaurs standing (the game's fixed point), and the team groups as numbers.
func TestBatch26TeamSkills(t *testing.T) {
	// The decomp's worked examples, at the rank and fossil that give that Attack.
	for _, c := range []struct {
		name, fossil string
		atk          int
		want         string
	}{
		{"T-Rex", "silver_body", 99, "280 FP · Power 164 / 98 / 49 (3 / 2 / 1 standing)"},
		{"T-Rex", "silver_arms", 109, "280 FP · Power 174 / 104 / 52 (3 / 2 / 1 standing)"},
		{"Blitzigon", "gold", 86, "810 FP · Power 250 / 150 / 75 (3 / 2 / 1 standing)"},
	} {
		d, v, _ := VivoByName(c.name)
		if tot, _ := d.StatsAt(20, c.fossil, 100); tot.Atk != c.atk {
			t.Fatal(c.name, tot.Atk)
		}
		e := VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: v.Row, Rank: 20, Fossil: c.fossil})
		team := e.Fields[len(e.Fields)-1]
		if !strings.HasPrefix(team.Name, "Team: ") || strings.SplitN(team.Value, "\n", 2)[0] != c.want {
			t.Fatalf("%s: %q", c.name, team.Value)
		}
	}
	if TeamShownPower(9000, 5000, 3) != 9999 || TeamShownPower(100, 0, 2) != 60 || TeamShownPower(100, 0, 1) != 30 {
		t.Fatal(TeamShownPower(100, 0, 2), TeamShownPower(100, 0, 1))
	}
	if d, v, _ := VivoByName("T-Rex"); !strings.HasSuffix(VivoStatsEmbed(d, v, VivoState{Page: "stats", Row: 1, Rank: 20, Fossil: "silver_arms"}, nil, nil).Description,
		"\n**Team groups:** 1, 6"+teamGroupsHint) {
		t.Fatal("T-Rex groups")
	}
	// The groups match the decomp's team_groups.tsv for every dex row; names never shown.
	raw, err := os.ReadFile("testdata/team_groups.tsv")
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n")[1:] {
		f := strings.Split(line, "\t")
		row, _ := strconv.Atoi(f[0])
		want[row] = strings.ReplaceAll(f[3], ",", ", ")
	}
	longest := ""
	for _, v := range roster.List {
		d := vivoByRow(v.Row)
		var ns []string
		for _, g := range d.TeamGroups() {
			ns = append(ns, strconv.Itoa(g))
		}
		if got := strings.Join(ns, ", "); got != want[v.Row] {
			t.Fatalf("row %d: %q, want %q", v.Row, got, want[v.Row])
		}
		// On the stats card, as numbers only; no line for a vivosaur in no group.
		card := VivoStatsEmbed(d, v, VivoState{Page: "stats", Row: v.Row, Rank: 20, Fossil: d.DefaultFossil}, nil, nil).Description
		if line := "\n**Team groups:** " + want[v.Row]; want[v.Row] == "" && strings.Contains(card, "Team groups") ||
			want[v.Row] != "" && !strings.HasSuffix(card, line+teamGroupsHint) {
			t.Fatalf("row %d: %q", v.Row, card)
		}
		if d.TeamSkill == nil {
			continue
		}
		for _, rank := range vivoRanks {
			for _, f := range d.Fossils() {
				e := VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: v.Row, Rank: rank, Fossil: f})
				team := e.Fields[len(e.Fields)-1]
				if !strings.HasPrefix(team.Name, "Team: ") || strings.Count(team.Value, "\n") > 1 || strings.Contains(team.Value, "Team groups") || utf8.RuneCountInString(team.Value) > 200 {
					t.Fatalf("%s R%d %s: %q", v.Short, rank, f, team.Value)
				}
				if len(team.Value) > len(longest) {
					longest = team.Value
				}
			}
		}
	}
	t.Logf("longest team field (%d characters):\n%s", utf8.RuneCountInString(longest), longest)
}

// The status icons on /vivo: every status in the data has an icon with art, the right one goes in front of the
// status, and without the uploaded icons the text is unchanged.
func TestVivoStatusIcons(t *testing.T) {
	t.Cleanup(func() { uiIconSet.Store(nil) })
	uiIconSet.Store(nil)
	icons := map[string]string{}
	for id, k := range statusIconKeys {
		if uiIconPNG(k) == nil {
			t.Fatalf("status %d: no art for %s", id, k)
		}
		icons[k] = "<:ffc_" + k + ":1234567890123456789>"
	}
	page := func(v Vivosaur, page string) string {
		d, st := vivoByRow(v.Row), VivoState{Page: page, Row: v.Row, Rank: 20, Fossil: "gold"}
		e := VivoMoreEmbed(d, v, st, nil)
		if page == "skills" {
			e = VivoSkillsEmbed(d, v, st)
		}
		var out []string
		for _, f := range e.Fields {
			if utf8.RuneCountInString(f.Value) > 1000 {
				t.Fatalf("%s: a field of %d characters", v.Short, utf8.RuneCountInString(f.Value))
			}
			out = append(out, f.Name, f.Value)
		}
		return strings.Join(out, "\n")
	}
	// strip: the text without the icons.
	strip := func(s string) string {
		for _, ic := range icons {
			s = strings.ReplaceAll(s, ic+" ", "")
		}
		return s
	}
	for _, v := range roster.List {
		d := vivoByRow(v.Row)
		skills := append([]VivoSkill{}, d.Skills...)
		if d.TeamSkill != nil {
			skills = append(skills, *d.TeamSkill)
		}
		n := 0
		for _, s := range skills {
			if s.Status != nil {
				n++
				if statusIconKeys[s.Status.ID] == "" {
					t.Fatalf("%s %s: status %d has no icon", v.Short, s.Name, s.Status.ID)
				}
			}
		}
		if a := d.Ability.StartStatus; a != nil && statusIconKeys[a.ID] == "" {
			t.Fatalf("%s: start status %d has no icon", v.Short, a.ID)
		}
		uiIconSet.Store(nil)
		plainSkills, plainMore := page(v, "skills"), page(v, "more")
		uiIconSet.Store(&icons)
		withSkills, withMore := page(v, "skills"), page(v, "more")
		if strings.Contains(plainSkills, "<:") || strip(withSkills) != plainSkills || strip(withMore) != plainMore ||
			strings.Count(withSkills, "<:ffc_st_") != n {
			t.Fatalf("%s (%d statuses):\n%s\n%s", v.Short, n, withSkills, withMore)
		}
	}
	g, _, _ := VivoByName("Gorgo")
	out := ""
	for _, v := range roster.List {
		if v.Row == g.Row {
			out = page(v, "skills")
		}
	}
	if !strings.Contains(out, "Nightmare Combo\n300 FP · Power 164\n1 enemy · <:ffc_st_scare:1234567890123456789> Scare 50% · Counterable") {
		t.Fatal(out)
	}
}

// The Rank select offers every rank, and at each one the Skills page shows exactly the skills learned by then.
func TestVivoEveryRank(t *testing.T) {
	if len(vivoRanks) != 20 || vivoRanks[0] != 1 || vivoRanks[19] != 20 {
		t.Fatal(vivoRanks)
	}
	for _, v := range roster.List {
		d := vivoByRow(v.Row)
		for _, rank := range vivoRanks {
			var want, got []string
			for _, s := range d.Skills {
				if s.LearnRank <= rank {
					want = append(want, gameText(s.Name))
				}
			}
			for _, f := range VivoSkillsEmbed(d, v, VivoState{Page: "skills", Row: v.Row, Rank: rank, Fossil: d.DefaultFossil}).Fields {
				if !strings.HasPrefix(f.Name, "Team: ") {
					got = append(got, f.Name)
				}
			}
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("%s rank %d: %v, want %v", v.Short, rank, got, want)
			}
		}
	}
}

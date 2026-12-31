package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 17c: mod and tournament tooling (pure parts and the parts that need no database).

func nyLoc17(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestParseWhen(t *testing.T) {
	loc := nyLoc17(t)
	now := time.Date(2026, 12, 12, 15, 7, 0, 0, loc) // a Saturday, 3:07 PM
	for raw, want := range map[string]time.Time{
		"2026-12-20 18:00":          time.Date(2026, 12, 20, 18, 0, 0, 0, loc),
		"2026-12-20 18:00 ET":       time.Date(2026, 12, 20, 18, 0, 0, 0, loc),
		"in 1 hour":                 time.Date(2026, 12, 12, 16, 7, 0, 0, loc),
		"in 90 min":                 time.Date(2026, 12, 12, 16, 37, 0, 0, loc),
		"in 2 days":                 time.Date(2026, 12, 14, 15, 7, 0, 0, loc),
		"tonight":                   time.Date(2026, 12, 12, 20, 0, 0, 0, loc),
		"Tonight 9:30pm":            time.Date(2026, 12, 12, 21, 30, 0, 0, loc),
		"tomorrow":                  time.Date(2026, 12, 13, 20, 0, 0, 0, loc),
		"tomorrow 7 pm":             time.Date(2026, 12, 13, 19, 0, 0, 0, loc),
		"tomorrow at 11am":          time.Date(2026, 12, 13, 11, 0, 0, 0, loc),
		"saturday 2pm":              time.Date(2026, 12, 19, 14, 0, 0, 0, loc), // today's 2 PM has passed: next week
		"saturday 8 PM":             time.Date(2026, 12, 12, 20, 0, 0, 0, loc),
		"next sunday 2 pm":          time.Date(2026, 12, 13, 14, 0, 0, 0, loc),
		"fri 8":                     time.Date(2026, 12, 18, 20, 0, 0, 0, loc), // a bare hour is PM
		"9:30pm":                    time.Date(2026, 12, 12, 21, 30, 0, 0, loc),
		"10am":                      time.Date(2026, 12, 13, 10, 0, 0, 0, loc), // passed today: tomorrow
		"12pm":                      time.Date(2026, 12, 13, 12, 0, 0, 0, loc),
		"today 6 pm eastern":        time.Date(2026, 12, 12, 18, 0, 0, 0, loc),
		"  TOMORROW   8:15 PM  ET ": time.Date(2026, 12, 13, 20, 15, 0, 0, loc),
	} {
		got, ok := ParseWhen(raw, now, loc)
		if !ok || !got.Equal(want) {
			t.Errorf("%q: %v %v, want %v", raw, got, ok, want)
		}
	}
	for _, bad := range []string{"", "soon", "2026-13-01 10:00", "tonight 9am", "13pm", "tomorrow 25:00", "in many hours", "funday 2pm"} {
		if _, ok := ParseWhen(bad, now, loc); ok {
			t.Errorf("%q should not parse", bad)
		}
	}
	// Across the DST change: "tomorrow 8 PM" is 8 PM local on both sides.
	dst := time.Date(2026, 11, 1, 1, 30, 0, 0, loc)
	if got, _ := ParseWhen("tomorrow", dst.Add(-24*time.Hour), loc); got.Hour() != 20 {
		t.Fatal(got)
	}
}

func TestWhenPresets(t *testing.T) {
	loc := nyLoc17(t)
	now := time.Date(2026, 12, 12, 15, 7, 0, 0, loc) // Saturday 3:07 PM
	ps := WhenPresets(now, loc)
	var labels []string
	seen := map[int64]bool{}
	for _, p := range ps {
		labels = append(labels, p.Label)
		if !p.At.After(now) || seen[p.At.Unix()] {
			t.Fatalf("%s at %v", p.Label, p.At)
		}
		seen[p.At.Unix()] = true
		// Every preset reads back from its canonical value.
		if back, ok := ParseWhen(p.At.In(loc).Format(whenLayout), now, loc); !ok || !back.Equal(p.At) {
			t.Fatal(p.Label, back)
		}
	}
	if got := strings.Join(labels, ","); got != "In 1 hour,In 2 hours,Tonight 8 PM ET,Tomorrow 8 PM ET,Friday 8 PM ET,Saturday 2 PM ET,Sunday 2 PM ET" {
		t.Fatal(got) // Saturday 8 PM is tonight: not twice; Sunday 2 PM is not tomorrow 8 PM, so both stay
	}
	if ps[0].At != time.Date(2026, 12, 12, 16, 10, 0, 0, loc) {
		t.Fatal(ps[0].At) // rounded up to 5 minutes
	}
	if ps[5].At.Day() != 19 {
		t.Fatal(ps[5].At) // today's 2 PM has passed: next Saturday
	}
	// Late evening: no "tonight".
	late := WhenPresets(time.Date(2026, 12, 12, 19, 45, 0, 0, loc), loc)
	for _, p := range late {
		if p.Label == "Tonight 8 PM ET" {
			t.Fatal("tonight offered at 7:45 PM")
		}
	}
	cs := WhenChoices("sat", now, loc) // "sat" alone reads as Saturday 8 PM (tonight), then the matching preset
	if len(cs) != 2 || cs[0][1] != "2026-12-12 20:00" || !strings.HasPrefix(cs[1][0], "Saturday 2 PM ET · Sat Dec 19, 2:00 PM ET") || cs[1][1] != "2026-12-19 14:00" {
		t.Fatal(cs)
	}
	cs = WhenChoices("tomorrow 6pm", now, loc)
	if cs[0][1] != "2026-12-13 18:00" || !strings.Contains(cs[0][0], "→ Sun Dec 13, 6:00 PM ET") || len(cs) != 1+len(ps) {
		t.Fatal(cs)
	}
	if !strings.HasPrefix(WhenConfirm(now), "<t:") || !strings.Contains(WhenConfirm(now), ":R>") {
		t.Fatal(WhenConfirm(now))
	}
}

func autocomplete(guild string, m *discordgo.Member, name string, opts ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.InteractionCreate {
	i := slash(guild, m, name, opts...)
	i.Type = discordgo.InteractionApplicationCommandAutocomplete
	return i
}

// typedInt: an integer option while it is being typed (Discord sends the partial text as a string).
func typedInt(name, v string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionInteger, Value: v}
}

func focused(o *discordgo.ApplicationCommandInteractionDataOption) *discordgo.ApplicationCommandInteractionDataOption {
	o.Focused = true
	return o
}

// choicesOf: the autocomplete answer's choices (name -> value).
func choicesOf(t *testing.T, calls []discordCall) [][2]string {
	t.Helper()
	if len(calls) != 1 {
		t.Fatal(sentText(calls))
	}
	var resp struct {
		Type discordgo.InteractionResponseType `json:"type"`
		Data struct {
			Choices []struct {
				Name  string `json:"name"`
				Value any    `json:"value"`
			} `json:"choices"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(calls[0].Body), &resp); err != nil || resp.Type != discordgo.InteractionApplicationCommandAutocompleteResult {
		t.Fatal(calls[0].Body, err)
	}
	var out [][2]string
	for _, c := range resp.Data.Choices {
		out = append(out, [2]string{c.Name, strings.TrimSuffix(strings.TrimSuffix(jsonString(c.Value), "\""), "\"")})
	}
	return out
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return strings.Trim(string(b), `"`)
}

func TestPickersRestoreAndUnlink(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	pickerCache.mu.Lock()
	pickerCache.reviews = nil
	pickerCache.mu.Unlock()
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, `{"reviews":[{"ref":"R-12","id":12,"ingame_name":"Nate","friend_code":"123456789012",
		"created_at":"2026-12-11T20:00:00Z","candidates":[{"throwaway_profile_id":900001,"ingame_name":"NATE","profile_created_at":"2026-12-01T10:00:00Z"},
		{"throwaway_profile_id":900002,"has_played":true,"battle_sessions":2,"profile_created_at":"2026-12-02T10:00:00Z"}]},
		{"ref":"R-13","id":13,"ingame_name":"Zed","friend_code":"111122223333","created_at":"2026-12-11T21:00:00Z","candidates":[]}]}`)
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, autocomplete(testMain, mod, "restore", subOpt("resolve", focused(strOpt("request", "")))))
	cs := choicesOf(t, fd.take())
	if len(cs) != 2 || cs[0][1] != "R-12" || !strings.Contains(cs[0][0], "R-12 · Nate · 2 new saves · asked") {
		t.Fatal(cs)
	}
	for _, c := range cs {
		if strings.Contains(c[0], "1234") || strings.Contains(c[0], "5678") {
			t.Fatal("friend code in a picker:", c)
		}
	}
	b.onInteraction(b.s, autocomplete(testMain, mod, "restore", subOpt("resolve", focused(strOpt("request", "zed")))))
	if cs := choicesOf(t, fd.take()); len(cs) != 1 || cs[0][1] != "R-13" {
		t.Fatal(cs)
	}
	// Candidates of the R-code already typed; one game-server request for all of the above (cached 30 s).
	b.onInteraction(b.s, autocomplete(testMain, mod, "restore", subOpt("resolve", strOpt("request", "R-12"), focused(typedInt("save", "")))))
	cs = choicesOf(t, fd.take())
	if len(cs) != 2 || cs[0][1] != "900001" || !strings.Contains(cs[0][0], "save 900001 · NATE · created Dec 1") ||
		!strings.Contains(cs[1][0], "has played: can't be picked") || !strings.Contains(cs[1][0], "2 battles") {
		t.Fatal(cs)
	}
	if r := fs.take(); len(r) != 1 {
		t.Fatal(r)
	}
	// Not a mod: no suggestions, and the game server isn't asked (batch 21: an offshoot's mods are mods too).
	for _, who := range []*discordgo.InteractionCreate{
		autocomplete(testMain, member("1"), "restore", subOpt("dismiss", focused(strOpt("request", "")))),
		autocomplete(testOff, member("1"), "restore", subOpt("dismiss", focused(strOpt("request", "")))),
		autocomplete(testMain, member("1"), "match", subOpt("void", focused(typedInt("match", "")))),
		autocomplete(testMain, member("1"), "tournament-admin", subOpt("create", focused(strOpt("signup_deadline", "")))),
	} {
		b.onInteraction(b.s, who)
		if cs := choicesOf(t, fd.take()); len(cs) != 0 {
			t.Fatal(cs)
		}
	}
	// /unlink: your own profiles, the friend code as the value.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"},
		{"profile_id":6,"discord_id":"111","name":"Alt","friend_code":"210987654321"}]}`)
	b.onInteraction(b.s, autocomplete(testMain, member("111"), "unlink", focused(strOpt("friend_code", "alt"))))
	if cs := choicesOf(t, fd.take()); len(cs) != 1 || cs[0][1] != "210987654321" || cs[0][0] != "Alt · 210987 654321" {
		t.Fatal(cs)
	}
	if r := fs.take(); len(r) != 1 || !strings.Contains(r[0], "discord_id=111") && !strings.Contains(r[0], "profiles") {
		t.Fatal(r)
	}
	// Tournament dates: presets for this server's mods.
	b.onInteraction(b.s, autocomplete(testOff, member("1", testModRole), "tournament-admin", subOpt("create", focused(strOpt("signup_deadline", "")))))
	if cs := choicesOf(t, fd.take()); len(cs) < 5 || !strings.HasPrefix(cs[0][0], "In 1 hour · ") || len(cs[0][1]) != len(whenLayout) {
		t.Fatal(cs)
	}
}

func TestPickerTexts(t *testing.T) {
	loc := nyLoc17(t)
	at := time.Date(2026, 12, 11, 20, 15, 0, 0, loc)
	m := &Match{ID: 123, A: "1", B: "2", StartedAt: at, Report: Report{State: StateFinal, Outcome: Score{3, 2, 1}.Claim()}}
	if got := MatchChoiceName(m, "Alice", "Bob", loc); got != "#123 · Alice vs Bob · Fri Dec 11, 8:15 PM ET · final 3–2 (1 D)" {
		t.Fatal(got)
	}
	now := at.Add(time.Hour)
	m.Report.FinalAt = at
	if !canVoidNow(m, now) || canVoidNow(m, at.Add(8*24*time.Hour)) || m.Report.State != StateFinal {
		t.Fatal("void check changed the match or is wrong")
	}
	ms := []*TMatch{
		{Key: 0, Bracket: BracketWinners, Round: 1, A: "1", B: "2", State: TMDone, AWins: 2, BWins: 1, Winner: "1", DecidedBy: "play"},
		{Key: 1, Bracket: BracketWinners, Round: 1, A: "3", B: ByeID, State: TMDone, Winner: "3", DecidedBy: "bye"},
		{Key: 2, Bracket: BracketWinners, Round: 2, A: "1", B: "3", State: TMPlayable},
		{Key: 3, Bracket: BracketLosers, Round: 1, A: "2", B: "", State: TMWaiting},
	}
	ps := pickableSets(ms)
	if len(ps) != 2 || ps[0].Key != 2 || ps[1].Key != 0 {
		t.Fatal(ps)
	}
	if got := SetChoiceName(ps[1], "Alice", "Bob"); got != "Set 1 · Winners R1 · Alice vs Bob · done 2–1 (a correction)" {
		t.Fatal(got)
	}
	if got := SetChoiceName(ps[0], "Alice", "Cat"); got != "Set 3 · Winners R2 · Alice vs Cat · open" {
		t.Fatal(got)
	}
	for in, want := range map[string]string{"123": "123", "<@123>": "123", "<@!123>": "123", "Bob": "", "": ""} {
		if got := optPlayerID([]*discordgo.ApplicationCommandInteractionDataOption{strOpt("player", in)}, "player"); got != want {
			t.Fatal(in, got)
		}
	}
	if got := optPlayerID([]*discordgo.ApplicationCommandInteractionDataOption{userOpt("player", "77")}, "player"); got != "77" {
		t.Fatal(got)
	}
	long := choice(strings.Repeat("é", 150), 1)
	if len([]rune(long.Name)) != 100 {
		t.Fatal(len([]rune(long.Name)))
	}
	b := &Bot{names: map[string]nameEntry{"g:5": {name: "Cached"}}, ignOf: map[string]string{"6": "IGN"}}
	if b.quickName("g", "5") != "Cached" || b.quickName("g", "6") != "IGN" || b.quickName("g", "123456789") != "player …6789" {
		t.Fatal(b.quickName("g", "5"), b.quickName("g", "6"), b.quickName("g", "123456789"))
	}
}

func TestCorrectionEffect(t *testing.T) {
	at := time.Date(2026, 12, 10, 20, 0, 0, 0, time.UTC)
	fin := func(id int64, a, b string, sc Score, k int) *Match {
		return &Match{ID: id, A: a, B: b, StartedAt: at.Add(time.Duration(k) * time.Hour), Report: Report{State: StateFinal, Outcome: sc.Claim(), FinalAt: at.Add(time.Duration(k) * time.Hour)}}
	}
	finals := []*Match{fin(1, "a", "b", Score{2, 0, 0}, 0), fin(2, "b", "c", Score{2, 1, 0}, 1), fin(3, "c", "d", Score{0, 2, 0}, 2)}
	// Voiding match 1 moves a and b, and through b's rating the later match with c (and so c, not d's own result... d too).
	cp := *finals[0]
	if !cp.Report.Void("m", at.Add(3*time.Hour)) {
		t.Fatal("void")
	}
	ch := CorrectionEffect(finals, &cp, defaultServerDay)
	got := map[string][2]int{}
	for _, c := range ch {
		got[c.ID] = [2]int{c.Before, c.After}
	}
	if got["a"] != [2]int{1020, 1000} || got["b"][1] == got["b"][0] || len(ch) < 3 {
		t.Fatal(ch)
	}
	if abs(ch[0].After-ch[0].Before) < abs(ch[len(ch)-1].After-ch[len(ch)-1].Before) {
		t.Fatal("not biggest first", ch)
	}
	// Setting the same score changes nothing.
	same := *finals[2]
	same.Report.SetScore(Score{0, 2, 0}.Claim(), "m", at)
	if ch := CorrectionEffect(finals, &same, defaultServerDay); len(ch) != 0 {
		t.Fatal(ch)
	}
	// A pending match that becomes final enters the replay.
	open := &Match{ID: 4, A: "e", B: "f", StartedAt: at.Add(5 * time.Hour), Report: Report{State: StatePending}}
	open.Report.SetScore(Score{1, 0, 0}.Claim(), "m", at)
	if ch := CorrectionEffect(finals, open, defaultServerDay); len(ch) != 2 || ch[0].Before != 1000 {
		t.Fatal(ch)
	}
	text := CorrectionPreviewText("**Void?**", []RatingChange{{"1", 1032, 1018}, {"2", 990, 1004}}, true)
	if !strings.Contains(text, "This changes 2 players' ratings: <@1> 1032→1018, <@2> 990→1004.") || !strings.Contains(text, "tournament") ||
		!strings.HasSuffix(text, "Nothing changes until you select **Yes**.") {
		t.Fatal(text)
	}
	var many []RatingChange
	for k := 0; k < 15; k++ {
		many = append(many, RatingChange{strconv.Itoa(k), 1000, 1001})
	}
	if text := CorrectionPreviewText("h", many, false); !strings.Contains(text, "<@0> 1000→1001, <@1> 1000→1001 and 13 others.") || strings.Contains(text, "tournament") {
		t.Fatal(text)
	}
	if text := CorrectionPreviewText("h", nil, false); !strings.Contains(text, "No player's rating changes.") {
		t.Fatal(text)
	}
	now := time.Unix(1765000000, 0)
	for _, kind := range []string{CorrSetScore, CorrVoid} {
		comps := CorrectionButtons(kind, "42", 123, Score{3, 2, 1}.Claim(), now)
		id := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
		k, mod, when, mid, claim, ok := parseCorrection(id)
		if !ok || k != kind || mod != "42" || !when.Equal(now) || mid != 123 || len(id) > 100 {
			t.Fatal(id)
		}
		if kind == CorrSetScore && claim != "s3-2-1" {
			t.Fatal(claim)
		}
	}
	for _, bad := range []string{"x17:cf:", "x17:cf:q:1:2:3:x", "x17:cf:v:42:a:1:-", "x17:cf:v::1:2:-"} {
		if _, _, _, _, _, ok := parseCorrection(bad); ok {
			t.Fatal(bad)
		}
	}
}

func TestBatch17cConfigAndStillIn(t *testing.T) {
	var c Config
	if c.TournamentRoleName() != DefaultTournamentRole || !c.ThreadsOn() || len(c.validateBatch17C()) != 0 {
		t.Fatal("defaults")
	}
	off := false
	c.TournamentRole, c.TournamentThreads = "OFF", &off
	if c.TournamentRoleName() != "" || c.ThreadsOn() {
		t.Fatal("off")
	}
	for _, bad := range []string{"@everyone", "FFC Level 3", ChampionRoleName, strings.Repeat("x", 101)} {
		c.TournamentRole = bad
		if len(c.validateBatch17C()) != 1 {
			t.Fatal(bad)
		}
	}
	c.TournamentRole = "Playing now"
	if c.TournamentRoleName() != "Playing now" {
		t.Fatal(c.TournamentRoleName())
	}
	ps := []TPlayer{{ID: "1"}, {ID: "2"}, {ID: "3"}, {ID: "4", Dropped: true}, {ID: tombstonePrefix + "x"}}
	tr := &Tournament{State: TStateRunning, Format: FormatSwiss}
	if got := StillIn(tr, ps, nil); len(got) != 3 || got["4"] {
		t.Fatal(got)
	}
	tr.Format = FormatDoubleElim
	ms := []*TMatch{{A: "1", B: "2", State: TMDone, Winner: "1"}, {A: "1", B: "3", State: TMPlayable}, {A: "2", B: "", State: TMWaiting},
		{A: "3", B: "2", State: TMDone, NotNeeded: true}}
	if got := StillIn(tr, ps, ms); len(got) != 3 || !got["1"] || !got["2"] || !got["3"] {
		t.Fatal(got)
	}
	ms[2].State = TMDone // 2 lost in the losers bracket too
	if got := StillIn(tr, ps, ms); len(got) != 2 || got["2"] {
		t.Fatal(got)
	}
	tr.State = TStateFinished
	if got := StillIn(tr, ps, ms); len(got) != 0 {
		t.Fatal(got)
	}
	if got := ThreadName(&Tournament{Name: strings.Repeat("Cup ", 40)}, &TMatch{Key: 2}); len([]rune(got)) != 100 || !strings.HasPrefix(got, "Set 3 · Cup") {
		t.Fatal(got)
	}
}

func TestProgressLine(t *testing.T) {
	tr := &Tournament{ID: 7, Name: "Winter Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateSignup, CheckInMinutes: 15}
	if got := ProgressLine(tr, nil); got != "**Sign-ups** → Check-in → Rounds → Finals" {
		t.Fatal(got)
	}
	tr.State = TStateCheckIn
	if got := ProgressLine(tr, nil); got != "Sign-ups → **Check-in** → Rounds → Finals" {
		t.Fatal(got)
	}
	ms := NewDoubleElim(8, false)
	ResolveDoubleElim(ms, []string{"1", "2", "3", "4", "5", "6", "7", "8"}, nil)
	tr.State = TStateRunning
	if got := ProgressLine(tr, ms); got != "Sign-ups → Check-in → **Round 1 of 3** → Finals" {
		t.Fatal(got)
	}
	for _, m := range ms {
		if m.Bracket == BracketWinners {
			m.State, m.Winner = TMDone, m.A
		}
	}
	if got := ProgressLine(tr, ms); got != "Sign-ups → Check-in → 3 rounds → **Losers bracket** → Finals" {
		t.Fatal(got)
	}
	for _, m := range ms {
		if m.Bracket == BracketLosers {
			m.State = TMDone
		}
		if m.Bracket == BracketFinal {
			m.A, m.B, m.State = "1", "5", TMPlayable
		}
	}
	if got := ProgressLine(tr, ms); got != "Sign-ups → Check-in → 3 rounds → **Finals**" {
		t.Fatal(got)
	}
	tr.State = TStateFinished
	if got := ProgressLine(tr, ms); got != "Sign-ups → Check-in → 3 rounds → Finals → **Finished**" {
		t.Fatal(got)
	}
	sw := &Tournament{Format: FormatSwiss, State: TStateRunning, Round: 2, SwissRounds: 4}
	if got := ProgressLine(sw, nil); got != "Sign-ups → **Round 2 of 4** → Final standings" {
		t.Fatal(got)
	}
	sw.State = TStateCancelled
	if got := ProgressLine(sw, nil); got != "Sign-ups → 4 rounds → Final standings → **Cancelled**" {
		t.Fatal(got)
	}
	if got := withProgress("head\n```\nx\n```", "p"); got != "head\np\n```\nx\n```" {
		t.Fatal(got)
	}
	if got := withProgress("head", "p"); got != "head\np" {
		t.Fatal(got)
	}
}

func TestTournamentExport(t *testing.T) {
	at := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	tr := &Tournament{ID: 12, Name: "Winter Cup!", Format: FormatSwiss, BestOf: 3, State: TStateFinished, Round: 2, SwissRounds: 2,
		CreatedAt: at, StartedAt: at, FinishedAt: at.Add(time.Hour), Champion: "1"}
	ps := []TPlayer{{ID: "1", Seed: 1, Rating: 1032.4}, {ID: "2", Seed: 2, Rating: 990}, {ID: "3", Seed: 3, Rating: 980, Dropped: true}}
	ms := []*TMatch{
		{Key: 0, Bracket: BracketSwiss, Round: 1, A: "1", B: "2", State: TMDone, AWins: 2, BWins: 1, Winner: "1", Loser: "2", DecidedBy: "play"},
		{Key: 1, Bracket: BracketSwiss, Round: 1, A: "3", B: ByeID, State: TMDone, Winner: "3", DecidedBy: "bye"},
		{Key: 2, Bracket: BracketSwiss, Round: 2, A: "1", B: "3", State: TMDone, Winner: "1", Loser: "3", Forfeit: true, DecidedBy: "forfeit"},
	}
	st := SwissStandings([]string{"1", "2", "3"}, map[string]float64{"1": 1032, "2": 990, "3": 980}, ms)
	e := BuildExport(tr, ps, ms, st, map[string]string{"1": "Alice", "2": "=cmd()", "3": "Cat"})
	if len(e.Sets) != 2 || e.Sets[1].Number != 3 || !e.Sets[1].Forfeit || e.Players[0].Rating != 1032 || len(e.Standings) != 3 ||
		e.Standings[0].Name != "Alice" || e.Tournament.Progress != "Sign-ups → 2 rounds → Final standings → Finished" {
		t.Fatalf("%+v", e)
	}
	js, _ := json.Marshal(e)
	if !strings.Contains(string(js), `"champion":"1"`) || !strings.Contains(string(js), `"finished_at":"2026-12-12T21:00:00Z"`) {
		t.Fatal(string(js))
	}
	csvText := string(ExportSetsCSV(e))
	lines := strings.Split(strings.TrimSpace(csvText), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "tournament,set,round,") || !strings.Contains(lines[1], "Winter Cup!,1,Round 1,1,Alice,2,'=cmd(),2,1,1,Alice,done,false,play") {
		t.Fatal(csvText)
	}
	if got := exportFileName(tr, "csv"); got != "winter-cup-12.csv" {
		t.Fatal(got)
	}
	if got := exportFileName(&Tournament{ID: 3, Name: "🏆"}, "json"); got != "tournament-3.json" {
		t.Fatal(got)
	}
}

func TestEventStatusAndText(t *testing.T) {
	S, A, C, X := discordgo.GuildScheduledEventStatusScheduled, discordgo.GuildScheduledEventStatusActive,
		discordgo.GuildScheduledEventStatusCompleted, discordgo.GuildScheduledEventStatusCanceled
	for _, c := range []struct {
		state    string
		cur, out discordgo.GuildScheduledEventStatus
	}{{TStateSignup, S, S}, {TStateCheckIn, S, S}, {TStateRunning, S, A}, {TStateFinished, A, C}, {TStateCancelled, S, X}, {TStateCancelled, A, C}} {
		if got := EventStatusFor(c.state, c.cur); got != c.out {
			t.Fatal(c, got)
		}
	}
	tr := &Tournament{Name: "Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateSignup}
	d := EventDescription(tr, nil, "tch")
	if !strings.Contains(d, "Double elimination · best of 3") || !strings.Contains(d, "Sign up button in <#tch>") || !strings.Contains(d, "Stage: Sign-ups → Rounds → Finals") ||
		strings.Contains(d, "**") {
		t.Fatal(d)
	}
	dl := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	tr.SignupDeadline = dl
	if !EventStart(tr, TEvent{}).Equal(dl) || !EventStart(tr, TEvent{StartsAt: dl.Add(time.Hour)}).Equal(dl.Add(time.Hour)) {
		t.Fatal("start")
	}
}

func TestDashboardTexts(t *testing.T) {
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	var d DashData
	d.Now = now
	if got := DashboardText(d); got != DashEmptyText || len(DashboardButtons(d)) != 0 { // batch 43: the empty state
		t.Fatal(got)
	}
	for k := 0; k < 30; k++ {
		d.Disputes = append(d.Disputes, &Match{ID: int64(100 + k), A: "1", B: "2", Report: Report{State: StateDisputed, DisputedAt: now.Add(-time.Duration(k) * 6 * time.Hour)}})
	}
	d.Disputes[1].Report.DisputedBy = "1"
	d.Names = map[string]string{"1": "Nate", "2": "Tyra"}
	tr := &Tournament{ID: 4, Name: "Cup"}
	d.Sets = DashSets(tr, []*TMatch{{Key: 0, State: TMPlayable, Flagged: true, A: "1", B: "2"}, {Key: 1, State: TMPlayable, NoShowFlagged: true},
		{Key: 2, State: TMPlayable, TieFlagged: true, AWins: 2, BWins: 2, A: "1", B: "2"}, {Key: 3, State: TMDone, Flagged: true}})
	if len(d.Sets) != 3 || d.Sets[0].Why != "time ran out" || d.Sets[1].Kind != "noshow" || d.Sets[2].Why != "tied 2–2" {
		t.Fatal(d.Sets)
	}
	d.Integrity = &IntegrityReport{Sessions: 40, Pairs: []IntegrityRow{{}, {}}, Bursts: []IntegrityRow{{}}}
	text := DashboardText(d)
	for _, want := range []string{"**Mod dashboard · 33 things need you**", "**Scores to decide**", "… and 20 more", "· waiting over 2 days",
		"**Tournament sets to decide**", "Cup: Nate vs Tyra · tied 2–2", "**Neither player showed up**",
		"**Unusual matches this week** (only to look at)", "2 pairs played each other unusually often", "1 player gave many scores within minutes",
		"Nate says the game score vs Tyra is wrong · <t:1797084000:R>", "Nate and Tyra gave different scores · <t:1797105600:R>"} {
		if !strings.Contains(text, want) {
			t.Fatal(want, "\n", text)
		}
	}
	for _, bad := range []string{"#1", "R-", "Integrity", "Updated", "privately", "(0)", "None."} {
		if strings.Contains(text, bad) {
			t.Fatal(bad, "\n", text)
		}
	}
	rows := DashboardButtons(d)
	n := 0
	for _, r := range rows {
		n += len(r.(discordgo.ActionsRow).Components)
	}
	// Batch 52 (bot audit UX-6): buttons only for the lines shown.
	if len(rows) != 3 || n != 14 {
		t.Fatal(len(rows), n)
	}
	if bt := rows[0].(discordgo.ActionsRow).Components[0].(discordgo.Button); bt.Label != "Decide score: Nate vs Tyra" || bt.CustomID != b17Prefix+"dd:100" {
		t.Fatal(bt)
	}
	// Unusual matches alone need nobody: nothing can clear them.
	if s := DashboardText(DashData{Now: now, Integrity: d.Integrity}); !strings.HasPrefix(s, DashEmptyText+"\n\n**Unusual matches this week**") {
		t.Fatal(s)
	}
	d = DashData{Now: now, Integrity: &IntegrityReport{Sessions: 1}} // nothing flagged: the empty state
	if DashboardText(d) != DashEmptyText {
		t.Fatal(DashboardText(d))
	}
}

func TestDataPolicy(t *testing.T) {
	p := DataPolicyText()
	for _, want := range []string{"15 minutes", "after 1 year", "login history 2 years", "/ffc/privacy", "device IDs kept", "ownership checks**: kept", "after **Delete my data…**", "can't read it", "never sends any", "IP addresses",
		"Playtime", "Restore requests", "mod log", "(deleted player)"} {
		if !strings.Contains(p, want) {
			t.Fatal(want)
		}
	}
	// Only periods the code has: no invented ones.
	for _, bad := range []string{"6 months", "deleted after 7"} {
		if strings.Contains(p, bad) {
			t.Fatal(bad)
		}
	}
	// Batch 20: the policy is its own /help topic; Your data points to it.
	if data := HelpTopic(nil, HelpData); !strings.HasPrefix(data, "**Your profile, settings and data**") || !strings.Contains(data, "What it keeps, and for how long: the button below") ||
		HelpTopic(nil, HelpPolicy) != p {
		t.Fatal(data)
	}
}

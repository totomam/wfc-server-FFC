package main

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 57: the pure parts (texts, buttons, parsing) and the permission checks that need no database.

// b57Texts: every fixed text a mod sees from this batch (for the wording checks).
func b57Texts() []string {
	out := []string{LookupStartText, UndoHint, UndoChangedText, UndoOwnText, UndoNotFound, undoExpiredText, HowToModIntro}
	for _, t := range modToolsText {
		out = append(out, t)
	}
	for _, t := range helpPostTopics {
		out = append(out, t)
	}
	for _, o := range modToolsOptions {
		out = append(out, o.Label, o.Desc)
	}
	for _, v := range []string{"undo", "lookup", "board", "pairs", "wrong", "move"} {
		title, ans, ok := HowToModAnswer(v, "")
		if !ok {
			panic(v)
		}
		out = append(out, title, ans)
	}
	return out
}

func TestBatch57Wording(t *testing.T) {
	for _, s := range b57Texts() {
		low := strings.ToLower(s)
		for _, bad := range []string{"press", "tap ", "head mod", "void", " dm", "ip address", "location"} {
			if strings.Contains(low, bad) {
				t.Errorf("%q in %q", bad, s)
			}
		}
		if strings.Contains(low, "click") && !strings.Contains(low, "right-click") {
			t.Errorf("click in %q", s)
		}
		if e := emojiOf(s); e != "" {
			t.Errorf("emoji %q in %q", e, s)
		}
		if strings.Count(s, "\n") > 4 {
			t.Errorf("over 5 lines: %q", s)
		}
	}
	// M69: a How to mod topic for each new tool, all in one menu; the menu still fits Discord.
	for _, v := range []string{"undo", "lookup", "board", "pairs"} {
		if _, _, ok := HowToModAnswer(v, ""); !ok {
			t.Fatal("no How to mod topic", v)
		}
	}
	if len(howToModTopics) > 25 {
		t.Fatal("How to mod menu over 25")
	}
	if _, a, _ := HowToModAnswer("lookup", ""); !strings.Contains(a, "Apps → "+LookupMenuName) || !strings.Contains(a, "`/mod player lookup`") {
		t.Fatal(a)
	}
	if _, a, _ := HowToModAnswer("undo", ""); !strings.Contains(a, "**Undo**") || !strings.Contains(a, "24 hours") {
		t.Fatal(a)
	}
	if !strings.Contains(HelpTopic(nil, HelpMods), "**Undo** for 24 hours") || !strings.Contains(HelpTopic(nil, HelpMods), "`/mod player`") {
		t.Fatal(HelpTopic(nil, HelpMods))
	}
}

// U25: every /mod description starts with the situation ("Player can't unlink: …"), fits Discord, and every
// subcommand and group has one from the batch 57 list.
func TestBatch57ModDescriptions(t *testing.T) {
	if len(modCommand.Description) > 100 || modCommand.Description != modDescriptions57[""] {
		t.Fatal(modCommand.Description)
	}
	seen := 0
	var walk func(prefix string, os []*discordgo.ApplicationCommandOption)
	walk = func(prefix string, os []*discordgo.ApplicationCommandOption) {
		for _, o := range os {
			if o.Type != discordgo.ApplicationCommandOptionSubCommand && o.Type != discordgo.ApplicationCommandOptionSubCommandGroup {
				continue
			}
			key := strings.TrimSpace(prefix + " " + o.Name)
			want, ok := modDescriptions57[key]
			if prefix == playerGroup { // their own (tools57.go), situation first too
				want, ok = o.Description, true
			}
			if !ok || o.Description != want || len(o.Description) > 100 || o.Description == "" {
				t.Errorf("/mod %s: %q", key, o.Description)
			}
			if !strings.Contains(o.Description, ": ") && !strings.Contains(o.Description, "?") {
				t.Errorf("/mod %s doesn't start with the situation: %q", key, o.Description)
			}
			seen++
			if o.Type == discordgo.ApplicationCommandOptionSubCommandGroup {
				walk(o.Name, o.Options)
			}
		}
	}
	walk("", modCommand.Options)
	if seen < 40 {
		t.Fatal("only", seen)
	}
	// The old standalone command lists keep their own descriptions (copies were changed, not the shared options).
	for _, o := range matchCommand.Options {
		if strings.HasPrefix(o.Description, "Match missing") || strings.HasPrefix(o.Description, "Score or tier is wrong") {
			t.Fatal("shared option changed", o.Name)
		}
	}
	// /mod player: lookup has the member and the name-or-code options.
	var player *discordgo.ApplicationCommandOption
	for _, o := range modCommand.Options {
		if o.Name == playerGroup {
			player = o
		}
	}
	if player == nil || len(player.Options) != 3 || len(player.Options[0].Options) != 2 || player.Options[0].Options[0].Required {
		t.Fatal("/mod player layout")
	}
}

func TestBatch57Undoable(t *testing.T) {
	for _, k := range []string{ActCancel, ActScore, ActDecide, ActCancelPair, ActAllowPair, ActRemovePair, ActSamePerson, ActNotSame,
		ActBoardRemove, ActTierSet, ActTierRemove} {
		if !Undoable(k) {
			t.Fatal(k)
		}
	}
	for _, k := range []string{ActUndo, ActUnlink, ActTransfer, ActEnter, ActTierImage, ActErrorEdit, ActSetup, ActRestore, ActTournament} {
		if Undoable(k) {
			t.Fatal(k)
		}
	}
	row := UndoRow(42)[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if row.Label != "Undo" || row.CustomID != "x57:u:42" {
		t.Fatal(row)
	}
	bs := UndoButtons(42, "9")[0].(discordgo.ActionsRow).Components
	if bs[0].(discordgo.Button).CustomID != "x57:uy:42:9" || bs[1].(discordgo.Button).Label != "Keep it" || bs[1].(discordgo.Button).CustomID != "x57:uk:9" {
		t.Fatal(bs)
	}
}

func TestBatch57UndoPreviewHead(t *testing.T) {
	m := &Match{ID: 12, A: "1", B: "2"}
	final := Report{State: StateFinal, Outcome: sc(3, 1, 0)}
	a := ModAction{Kind: ActCancel, Summary: "<@9> cancelled match `#12` (<@1> vs <@2>) in **Main**.", A: "1", B: "2",
		Before: &ActSnap{Matches: []matchSnap{{ID: 12, Report: final}}}, After: &ActSnap{Matches: []matchSnap{{ID: 12, Report: Report{State: StateVoid}}}}}
	if h := UndoPreviewHead(a, []*Match{m}); !strings.HasPrefix(h, "**Undo this?** <@9> cancelled match `#12`") ||
		!strings.Contains(h, "Match `#12` goes back to: final, ") {
		t.Fatal(h)
	}
	a.Before.Matches[0].Report = Report{State: StatePending}
	if h := UndoPreviewHead(a, []*Match{m}); !strings.Contains(h, "goes back to: waiting for scores.") {
		t.Fatal(h)
	}
	if h := UndoPreviewHead(ModAction{Kind: ActCancelPair, Summary: "x"}, []*Match{m, m}); !strings.Contains(h, "2 matches go back to how they were") {
		t.Fatal(h)
	}
	for kind, want := range map[string]string{ActAllowPair: "no longer allowed", ActRemovePair: "allowed again", ActSamePerson: "no longer marked as one player",
		ActNotSame: "marked as one player again"} {
		if h := UndoPreviewHead(ModAction{Kind: kind, A: "1", B: "2", Summary: "x"}, nil); !strings.Contains(h, want) {
			t.Fatal(kind, h)
		}
	}
	exp := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
	if h := UndoPreviewHead(ModAction{Kind: ActBoardRemove, A: "1", Summary: "x", Before: &ActSnap{Board: &LFBEntry{DiscordID: "1", ExpiresAt: exp}}}, nil); !strings.Contains(h, "<@1> goes back on the Looking for a battle board until "+ts(exp, "t")) {
		t.Fatal(h)
	}
	if h := UndoPreviewHead(ModAction{Kind: ActTierSet, Target: "Tyra", Summary: "x", Before: tierSnap(&VivoTier{Name: "Tyra", Tier: "A"})}, nil); !strings.Contains(h, "**Tyra** goes back to tier **A**.") {
		t.Fatal(h)
	}
	if h := UndoPreviewHead(ModAction{Kind: ActTierSet, Target: "Newbie", Summary: "x", Before: tierSnap(nil)}, nil); !strings.Contains(h, "**Newbie** comes off the tier list.") {
		t.Fatal(h)
	}
}

func TestBatch57LookupCard(t *testing.T) {
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	d := LookupData{ID: "111", Name: "Nate", Home: "**FFC Main**", Now: now,
		Games:  []Profile{{ProfileID: 5, Name: "Toto", FriendCode: "123456789012"}, {ProfileID: 6, Name: "Alt", FriendCode: "210987654321", Banned: true}},
		Rating: &PlayerRating{Rating: 1032.4, Rated: 12, Wins: 8, Losses: 4}, Open: 1, Disag: 1,
		Recent:  []*Match{{ID: 12, A: "111", B: "222", StartedAt: now.Add(-time.Hour), Report: Report{State: StateFinal, Outcome: sc(3, 1, 0)}}},
		OneWith: []string{"333"}, AllowedWith: []string{"444"}, OnBoard: true, Names: map[string]string{"222": "Tyra", "333": "Bo", "444": "Cy"}}
	text := LookupText(d)
	for _, want := range []string{"**Nate** · <@111> · home server **FFC Main**", "Games: **Toto** `123456 789012`, **Alt** `210987 654321` · game ban: yes",
		"Rating 1032 · 12 rated matches (8–4–0) · open: 1 match waiting for a score, 1 score for a mod to decide",
		"Last matches: `#12` vs Tyra · final 3–1 · ", "Marks: one player with Bo · allowed pair with Cy · on the Looking for a battle board"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q missing in\n%s", want, text)
		}
	}
	if n := strings.Count(text, "\n") + 1; n > 5 {
		t.Fatal(n, "lines")
	}
	// Never an IP address or a location.
	if regexp.MustCompile(`\d+\.\d+\.\d+\.\d+`).MatchString(text) || strings.Contains(strings.ToLower(text), "location") {
		t.Fatal(text)
	}
	rows := LookupButtons(d, "9")
	if len(rows) != 2 {
		t.Fatal(len(rows))
	}
	r0 := rows[0].(discordgo.ActionsRow).Components
	if len(r0) != 3 || r0[0].(discordgo.Button).CustomID != "x57:mv:111:9" || r0[1].(discordgo.Button).Label != "Pairs (2)" ||
		r0[1].(discordgo.Button).CustomID != "x57:pl:0:111:9" || r0[2].(discordgo.Button).CustomID != "x57:br:111:9" {
		t.Fatal(r0)
	}
	menu := rows[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if menu.CustomID != "x57:gu:111:9" || len(menu.Options) != 3 || menu.Options[2].Value != unlinkAll || menu.Placeholder != "Unlink a game…" {
		t.Fatal(menu)
	}
	// A mod's own card: the note, no buttons.
	d.Self = true
	if !strings.Contains(LookupText(d), "you: another mod acts on your account") || LookupButtons(d, "111") != nil {
		t.Fatal("own card")
	}
	empty := LookupText(LookupData{ID: "5", Name: "New"})
	for _, want := range []string{"Games: none linked (so the bot can't see a game ban)", "No rated match yet", "Last matches: none", "Marks: none"} {
		if !strings.Contains(empty, want) {
			t.Fatal(want, empty)
		}
	}
	if !strings.Contains(LookupText(LookupData{ID: "5", Name: "x", GamesErr: true}), "Games: the game server didn't answer") {
		t.Fatal("games error")
	}
}

// M11: by friend code (spaces or dashes), or a part of a name; one row per Discord account.
func TestBatch57FindPlayers(t *testing.T) {
	ps := []Profile{{DiscordID: "1", Name: "Toto", FriendCode: "123456789012"}, {DiscordID: "1", Name: "Toto2", FriendCode: "111111111111"},
		{DiscordID: "2", Name: "Tyra", IGN: "TYRA", FriendCode: "210987654321"}, {DiscordID: "3", LBName: "Totoro", FriendCode: "999999999999"}}
	if f := FindPlayers(ps, "1234 5678-9012", 6); len(f) != 1 || f[0].DiscordID != "1" {
		t.Fatal(f)
	}
	if f := FindPlayers(ps, "toto", 6); len(f) != 2 || f[0].DiscordID != "1" || f[1].DiscordID != "3" {
		t.Fatal(f)
	}
	if f := FindPlayers(ps, "toto", 1); len(f) != 1 {
		t.Fatal(f)
	}
	if f := FindPlayers(ps, "nobody", 6); len(f) != 0 {
		t.Fatal(f)
	}
}

func TestBatch57PairsList(t *testing.T) {
	at := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	var ps []PairMark
	for k := 0; k < 7; k++ {
		kind := "a"
		if k%2 == 1 {
			kind = "s"
		}
		ps = append(ps, PairMark{Kind: kind, A: "1" + strings.Repeat("0", k), B: "2" + strings.Repeat("0", k), By: "9", At: at})
	}
	names := map[string]string{"1": "Nate", "2": "Tyra"}
	text, page := PairsText(ps, 0, names, "")
	if page != 0 || !strings.HasPrefix(text, "**Allowed and same-person pairs** · 7 (page 1 of 2)") || !strings.Contains(text, "1. Allowed: Nate + Tyra · by <@9> ") ||
		!strings.Contains(text, "2. One player: ") || strings.Count(text, "\n") != 4 {
		t.Fatal(text)
	}
	rows := PairsButtons(ps, 0, "", "9", names)
	if len(rows) != 3 || len(rows[1].(discordgo.ActionsRow).Components) != 1 {
		t.Fatal(len(rows))
	}
	for _, r := range rows {
		if n := len(r.(discordgo.ActionsRow).Components); n > 3 {
			t.Fatal("over 3 a row")
		}
	}
	first := rows[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if first.Label != "Remove Nate + Tyra" || first.CustomID != "x57:pr:a:1:2:9" {
		t.Fatal(first)
	}
	nav := rows[2].(discordgo.ActionsRow).Components
	if nav[0].(discordgo.Button).Label != "Prev" || !nav[0].(discordgo.Button).Disabled || nav[1].(discordgo.Button).CustomID != "x57:pl:1:-:9" {
		t.Fatal(nav)
	}
	if text, page := PairsText(ps, 9, names, "Removed."); page != 1 || !strings.HasPrefix(text, "Removed.\n5. ") || strings.Count(text, "\n") != 3 {
		t.Fatal(text)
	}
	if text, _ := PairsText(nil, 0, nil, ""); !strings.Contains(text, "None yet") {
		t.Fatal(text)
	}
}

func TestBatch57BoardList(t *testing.T) {
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	var es []LFBEntry
	names := map[string]string{}
	for k, id := range []string{"1", "2", "3", "4", "5", "6"} {
		es = append(es, LFBEntry{DiscordID: id, FriendCode: "123456789012", Since: now.Add(-time.Duration(k) * time.Minute), Tier: "A tier"})
		names[id] = "P" + id
	}
	text := BoardListText(es, names, "")
	if !strings.HasPrefix(text, "**Looking for a battle** · 6 players") || !strings.Contains(text, "• **P1** · `123456 789012` · wants: A tier") ||
		!strings.Contains(text, "…and 3 more") || strings.Count(text, "\n") != 4 {
		t.Fatal(text)
	}
	rows := BoardButtons(es, names, "2") // the mod's own entry gets no button
	var ids []string
	for _, r := range rows {
		for _, c := range r.(discordgo.ActionsRow).Components {
			ids = append(ids, c.(discordgo.Button).CustomID)
		}
	}
	if strings.Join(ids, ",") != "x57:br:1:2,x57:br:3:2" {
		t.Fatal(ids)
	}
	if BoardListText(es[:1], names, "Took <@2> off the board.") != "Took <@2> off the board.\n"+strings.TrimSuffix(LFBLine(es[0], "P1"), "\n") {
		t.Fatal("head replaces the title")
	}
	if !strings.Contains(BoardListText(nil, nil, ""), "Nobody is on the board right now.") {
		t.Fatal("empty board")
	}
}

func TestBatch57ModLogList(t *testing.T) {
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	as := []ModAction{
		{ID: 5, Kind: ActCancel, At: now.Add(-time.Hour), Summary: "<@9> cancelled match `#12`.", Before: &ActSnap{}},
		{ID: 4, Kind: ActUnlink, At: now.Add(-time.Hour), Summary: "<@9> unlinked 1 game of <@1>."},
		{ID: 3, Kind: ActTierSet, At: now.Add(-25 * time.Hour), Summary: "old", Before: &ActSnap{}},
		{ID: 2, Kind: ActAllowPair, At: now.Add(-time.Hour), Summary: "done", Before: &ActSnap{}, UndoneAt: now},
	}
	text := ModLogText(as)
	if !strings.HasPrefix(text, "**Mod log** · newest first\n1. ") || !strings.Contains(text, "4. "+ts(now.Add(-time.Hour), "R")+" done (undone)") {
		t.Fatal(text)
	}
	rows := ModLogButtons(as, now)
	if len(rows) != 1 || len(rows[0].(discordgo.ActionsRow).Components) != 1 {
		t.Fatal(rows)
	}
	if bt := rows[0].(discordgo.ActionsRow).Components[0].(discordgo.Button); bt.Label != "Undo 1" || bt.CustomID != "x57:u:5" {
		t.Fatal(bt)
	}
	if !strings.Contains(ModLogText(nil), "No mod action saved yet.") {
		t.Fatal("empty log")
	}
}

func TestBatch57FixForm(t *testing.T) {
	if s, ok := ParseFixForm("3", " 1 ", ""); !ok || s != (Score{A: 3, B: 1}) {
		t.Fatal(s, ok)
	}
	if s, ok := ParseFixForm("2", "2", "1"); !ok || s.D != 1 {
		t.Fatal(s)
	}
	for _, bad := range [][3]string{{"0", "0", ""}, {"x", "1", ""}, {"-1", "2", ""}, {"21", "0", ""}, {"", "1", ""}} {
		if _, ok := ParseFixForm(bad[0], bad[1], bad[2]); ok {
			t.Fatal(bad)
		}
	}
}

// M0: the Mod tools menu is the dashboard's last row; with the busiest dashboard it still fits Discord's 5 rows.
func TestBatch57ModToolsMenu(t *testing.T) {
	menu := ModToolsMenu().(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if menu.CustomID != "x57:mt" || len(menu.Options) != len(modToolsOptions) || len(menu.Options) > 25 || !strings.Contains(menu.Placeholder, "What do you want to do?") {
		t.Fatal(menu)
	}
	var labels []string
	for _, o := range menu.Options {
		labels = append(labels, o.Label)
		if len(o.Label) > 100 || len(o.Description) > 100 {
			t.Fatal(o)
		}
	}
	for _, want := range []string{"Fix a score", "Cancel a match", "Look up a player", "Looking for a battle board", "Pairs", "Tournament", "Tier list",
		"Help texts", "Bot posts and channels", "Bot activity", "Mod log"} {
		if !strings.Contains(strings.Join(labels, "|"), want) {
			t.Fatal(want)
		}
	}
	now := time.Now()
	d := DashData{Now: now}
	for k := 0; k < 40; k++ {
		d.Disputes = append(d.Disputes, &Match{ID: int64(100 + k), A: "1", B: "2", Report: Report{State: StateDisputed, DisputedAt: now}})
	}
	for k := 0; k < 12; k++ {
		d.Reviews = append(d.Reviews, RestoreReview{ID: int64(k + 1), CreatedAt: now})
	}
	comps := DashboardComponents(d)
	if len(comps) > 5 {
		t.Fatal(len(comps), "rows")
	}
	if _, ok := comps[len(comps)-1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); !ok {
		t.Fatal("last row is not the menu")
	}
	if ids := customIDsOf(comps); ids[len(ids)-1] != "x57:mt=11" {
		t.Fatal(ids)
	}
	empty := DashboardComponents(DashData{})
	if len(empty) != 2 {
		t.Fatal("empty dashboard: How to mod and the menu")
	}
}

// M68: a Post this help button only under the answers that have a player help; the post mentions only the player.
func TestBatch57HelpPost(t *testing.T) {
	for _, v := range []string{"connect", "link", "restore", "unlink"} {
		p := HowToModPage(v, "")
		if len(p.Components) != 2 {
			t.Fatal(v)
		}
		bt := p.Components[1].(discordgo.ActionsRow).Components[0].(discordgo.Button)
		if bt.Label != "Post this help for a player" || bt.CustomID != "x57:hp:"+v {
			t.Fatal(bt)
		}
	}
	for _, v := range []string{"", "scores", "undo"} {
		if len(HowToModPage(v, "").Components) != 1 {
			t.Fatal(v)
		}
	}
	b, _, _ := restoreTestBot(t)
	g := b.guild(testMain)
	for _, v := range []string{"connect", "link", "restore", "unlink"} {
		m := b.HelpPostMessage(g, v, "555")
		if !strings.HasPrefix(m.Content, "<@555> ") || strings.Count(m.Content, "<@") != 1 || m.AllowedMentions == nil ||
			len(m.AllowedMentions.Users) != 1 || m.AllowedMentions.Users[0] != "555" || len(m.AllowedMentions.Parse) != 0 {
			t.Fatal(v, m.Content)
		}
		if (v == "connect") != (len(m.Components) == 1) { // the system menu its text names
			t.Fatal(v, "menu")
		}
		if (v == "unlink") != (len(m.Embeds) == 0) {
			t.Fatal(v, "embed")
		}
		for _, e := range m.Embeds {
			if strings.Contains(e.Title+e.Description, "<@") {
				t.Fatal(v, "second mention")
			}
		}
	}
}

// Permissions: a player gets "Only mods can do that." for every batch 57 tool (menu, buttons, forms, /mod player);
// a button carrying another mod's id is refused.
func TestBatch57Permissions(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	player := member("1")
	for _, id := range []string{"x57:u:5", "x57:uy:5:1", "x57:mt", "x57:lu:1", "x57:br:2:1", "x57:pr:a:2:3:1", "x57:pl:0:-:1", "x57:hp:connect",
		"x57:mv:2:1", "x57:gu:2:1"} {
		b.onInteraction(b.s, button(testMain, player, id))
		if out := sentText(fd.take()); !strings.Contains(out, "Only mods can do that.") {
			t.Fatal(id, out)
		}
	}
	b.onInteraction(b.s, modal(testMain, player, "x57:lm:1", map[string]string{"q": "toto"}))
	if out := sentText(fd.take()); !strings.Contains(out, "Only mods can do that.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, menu(testMain, player, LookupMenuName, discordgo.UserApplicationCommand, "2", nil))
	if out := sentText(fd.take()); !strings.Contains(out, "Only mods can do that.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, player, "mod", groupOpt(playerGroup, subOpt("pairs"))))
	if out := sentText(fd.take()); !strings.Contains(out, "Only mods can do that.") {
		t.Fatal(out)
	}
	// Another mod's buttons.
	mod := member("9", testModRole)
	for _, id := range []string{"x57:uy:5:8", "x57:uk:8", "x57:br:2:8", "x57:pr:a:2:3:8", "x57:mv:2:8", "x57:lu:8", "x57:hu:connect:8"} {
		b.onInteraction(b.s, button(testMain, mod, id))
		if out := sentText(fd.take()); !strings.Contains(out, NotYourButtonText) {
			t.Fatal(id, out)
		}
	}
	// Broken ids.
	for _, id := range []string{"x57:nope", "x57:uy:5", "x57:br:9", "x57:pr:a:2:9"} {
		b.onInteraction(b.s, button(testMain, mod, id))
		if out := sentText(fd.take()); !strings.Contains(out, StaleButtonText) {
			t.Fatal(id, out)
		}
	}
	// Own account: no move to or from yourself.
	b.onInteraction(b.s, button(testMain, mod, "x57:mv:9:9"))
	if out := sentText(fd.take()); !strings.Contains(out, OwnTransferText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:ms:2:9", true, "9"))
	if out := sentText(fd.take()); !strings.Contains(out, OwnTransferText) {
		t.Fatal(out)
	}
}

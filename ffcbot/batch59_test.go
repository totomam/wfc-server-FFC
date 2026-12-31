package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 59 unit tests: the create / edit card and its forms, the tournament card, the players card, the set card,
// My next set, Tournament news, the bracket as plain lines, the undo lines, the command layout and permissions.

// b59Rows: the rows of comps and the labels / ids of every component in them.
func b59Rows(t *testing.T, comps []discordgo.MessageComponent) (rows [][]string) {
	t.Helper()
	if len(comps) > 5 {
		t.Fatalf("%d rows", len(comps))
	}
	for _, c := range comps {
		row, ok := c.(discordgo.ActionsRow)
		if !ok {
			t.Fatalf("not a row: %T", c)
		}
		if len(row.Components) > 3 {
			if _, sel := row.Components[0].(discordgo.SelectMenu); !sel {
				t.Fatalf("more than 3 buttons in a row: %d", len(row.Components))
			}
		}
		var out []string
		for _, x := range row.Components {
			switch v := x.(type) {
			case discordgo.Button:
				if len(v.CustomID) > 100 || len([]rune(v.Label)) > 80 {
					t.Fatalf("too long: %q %q", v.Label, v.CustomID)
				}
				out = append(out, v.Label+"="+v.CustomID+v.URL)
			case discordgo.SelectMenu:
				if len(v.Options) > 25 || len(v.CustomID) > 100 {
					t.Fatalf("menu %s: %d options", v.CustomID, len(v.Options))
				}
				out = append(out, "menu:"+v.Placeholder+"="+v.CustomID)
			}
		}
		rows = append(rows, out)
	}
	return rows
}

// b59Plain: the wording rules: 5 lines at most, no "press/click/tap", no Unicode emoji, never "void".
func b59Plain(t *testing.T, text string) {
	t.Helper()
	if n := strings.Count(text, "\n") + 1; n > 5 {
		t.Fatalf("%d lines: %s", n, text)
	}
	low := strings.ToLower(text)
	for _, w := range []string{"press", "click", " tap", "void", "head mod", "elo"} {
		if strings.Contains(low, w) {
			t.Fatalf("%q in %s", w, text)
		}
	}
	for _, r := range text {
		if r >= 0x1F000 || (r >= 0x2600 && r <= 0x27BF && r != '✓') {
			t.Fatalf("emoji %U in %s", r, text)
		}
	}
}

func TestBatch59DraftCard(t *testing.T) {
	loc := nyLoc17(t)
	now := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	d := tDraft{Mod: "9", Conf: DefaultConf("Winter Cup")}
	text, comps := DraftCard(d, 4, now, loc, "")
	b59Plain(t, text)
	for _, want := range []string{"**New tournament: Winter Cup**", "Double elimination · best of 3 · no sign-up deadline (you start it)",
		"Sets: no time limit · check-in: none · Ready time: off", "grand final played again if the losers-bracket player wins it", "not rated"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q missing: %s", want, text)
		}
	}
	rows := b59Rows(t, comps)
	if len(rows) != 5 || rows[3][0] != "menu:Tier limit=x59:dl:4:9" || rows[0][0] != "menu:Format=x59:df:4:9" || rows[1][0] != "menu:Best of=x59:db:4:9" || rows[2][0] != "menu:Sign-ups close…=x59:dd:4:9" ||
		strings.Join(rows[4], "|") != "Create=x59:dc:4:9|Name and times…=x59:dt:4:9|More options…=x59:dm:4:9" {
		t.Fatal(rows)
	}
	dd := comps[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if dd.Options[0].Value != "none" || !dd.Options[0].Default || dd.Options[len(dd.Options)-1].Value != "type" || !strings.HasPrefix(dd.Options[1].Value, "p:") {
		t.Fatal(dd.Options)
	}
	// An edit: Save changes, the players stay; a deadline that isn't a preset is listed and picked.
	d.TID, d.Players = 7, 12
	d.Conf.Format, d.Conf.BestOf, d.Conf.Deadline, d.Conf.RoundHours = FormatSwiss, 5, now.Add(50*time.Hour+7*time.Minute), 24
	text, comps = DraftCard(d, 5, now, loc, "-# That time has passed. Pick another.")
	b59Plain(t, text)
	if !strings.Contains(text, "**Edit tournament: Winter Cup** (12 players stay signed up)") || !strings.Contains(text, "Swiss · best of 5 · sign-ups close <t:") ||
		!strings.Contains(text, "Sets: 24 hours each") || !strings.Contains(text, "Swiss rounds: chosen by the number of players") || !strings.HasSuffix(text, "Pick another.") {
		t.Fatal(text)
	}
	if rows := b59Rows(t, comps); rows[4][0] != "Save changes=x59:dc:5:9" {
		t.Fatal(rows)
	}
	dd = comps[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if !dd.Options[1].Default || dd.Options[1].Value != fmt.Sprintf("p:%d", d.Conf.Deadline.Unix()) || dd.Options[0].Default {
		t.Fatal(dd.Options[:2])
	}
	for _, o := range comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu).Options {
		if o.Default != (o.Value == FormatSwiss) {
			t.Fatal(o)
		}
	}
}

func TestBatch59Forms(t *testing.T) {
	loc := nyLoc17(t)
	now := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	c := DefaultConf("Cup")
	got, msg := ParseMoreForm(c, "24", "30", "15", "")
	if msg != "" || got.RoundHours != 24 || got.CheckIn != 30 || got.NoShow != 15 || got.SwissRounds != 0 {
		t.Fatal(got, msg)
	}
	for _, bad := range [][4]string{{"721", "0", "0", ""}, {"1", "x", "0", ""}, {"1", "0", "1441", ""}, {"1", "0", "0", "16"}, {"-1", "0", "0", ""}} {
		if out, msg := ParseMoreForm(c, bad[0], bad[1], bad[2], bad[3]); msg == "" || out != c {
			t.Fatal(bad, out, msg)
		}
	}
	f := MoreForm(tDraft{Mod: "9", Conf: got}, 3)
	if f.CustomID != "x59:dmm:3:9" || len(f.Components) != 4 {
		t.Fatal(f.CustomID, len(f.Components))
	}
	for _, r := range f.Components {
		in := r.(discordgo.ActionsRow).Components[0].(discordgo.TextInput)
		if len([]rune(in.Label)) > 45 {
			t.Fatal(in.Label)
		}
	}
	got, msg = ParseTimesForm(c, " Winter Cup ", "saturday 8pm", "", now, loc)
	if msg != "" || got.Name != "Winter Cup" || got.Deadline.IsZero() || !got.Deadline.After(now) || !got.StartsAt.IsZero() {
		t.Fatal(got, msg)
	}
	if _, msg := ParseTimesForm(c, "", "", "", now, loc); msg != "The name can't be empty." {
		t.Fatal(msg)
	}
	if _, msg := ParseTimesForm(c, "Cup", "yesterday 9pm", "", now, loc); !strings.Contains(msg, "must be a future time") {
		t.Fatal(msg)
	}
	// An edit keeps a deadline that passed when the form gives it back unchanged.
	past := c
	past.Deadline = now.Add(-time.Hour).Truncate(time.Minute)
	if out, msg := ParseTimesForm(past, "Cup", whenValue(past.Deadline, loc), "", now, loc); msg != "" || !sameTime(out.Deadline, past.Deadline) {
		t.Fatal(out, msg)
	}
	tf := TimesForm(tDraft{Mod: "9", Conf: past}, 2, loc)
	if tf.CustomID != "x59:dtm:2:9" || tf.Components[1].(discordgo.ActionsRow).Components[0].(discordgo.TextInput).Value != whenValue(past.Deadline, loc) {
		t.Fatal(tf)
	}
	b := c
	b.BestOf, b.Name, b.Deadline = 5, "Cup 2", now.Add(time.Hour)
	ch := strings.Join(ConfChanges(c, b), ", ")
	if !strings.Contains(ch, "name: Cup 2") || !strings.Contains(ch, "best of 3 → 5") || !strings.Contains(ch, "sign-ups close: <t:") || len(ConfChanges(c, c)) != 0 {
		t.Fatal(ch)
	}
	if !SameConf(c, c) || SameConf(c, b) {
		t.Fatal("SameConf")
	}
	// The JSON of an undo snapshot comes back the same (times to the second).
	js, _ := json.Marshal(ActSnap{TConf: &b})
	var back ActSnap
	if err := json.Unmarshal(js, &back); err != nil || back.TConf == nil || !SameConf(*back.TConf, b) {
		t.Fatal(string(js), err)
	}
}

func b59Tour(state string) *Tournament {
	return &Tournament{ID: 7, GuildID: testOff, Name: "Winter Cup", Format: FormatDoubleElim, BestOf: 3, State: state, Round: 1, Seeding: "elo"}
}

func TestBatch59TournamentCard(t *testing.T) {
	now := time.Now()
	name := func(id string) string { return "P" + id }
	text, comps := TCard(TCardData{Mod: "9", Now: now, Name: name}, "")
	b59Plain(t, text)
	if rows := b59Rows(t, comps); !strings.Contains(text, "No tournament here right now.") || rows[0][0] != "New tournament=x59:new:9" {
		t.Fatal(text, rows)
	}
	ps := []TPlayer{{ID: "1"}, {ID: "2", CheckedIn: true}, {ID: "3"}}
	text, comps = TCard(TCardData{T: b59Tour(TStateSignup), Players: ps, Mod: "9", Now: now, Name: name}, "")
	b59Plain(t, text)
	rows := b59Rows(t, comps)
	if !strings.Contains(text, "**Winter Cup** · sign-ups open · 3 players") || strings.Join(rows[0], "|") != "Start…=x59:st:7:9|Edit=x59:ed:7:9|Players (3)=x59:pl:7:9" ||
		rows[1][0] != "Cancel tournament…=x59:cx:7:9" {
		t.Fatal(text, rows)
	}
	ci := b59Tour(TStateCheckIn)
	ci.CheckInEnds = now.Add(10 * time.Minute)
	text, comps = TCard(TCardData{T: ci, Players: ps, Mod: "9", Now: now, Name: name}, "-# A note.")
	b59Plain(t, text)
	if rows := b59Rows(t, comps); !strings.Contains(text, "check-in · 1 of 3 checked in, ends <t:") || rows[0][0] != "Start now…=x59:st:7:9" || !strings.HasSuffix(text, "A note.") {
		t.Fatal(text, rows)
	}
	sw := b59Tour(TStateRunning)
	sw.Format, sw.Round = FormatSwiss, 2
	ms := []*TMatch{
		{Key: 0, Bracket: BracketSwiss, Round: 1, A: "1", B: "2", State: TMDone, Winner: "1"},
		{Key: 1, Bracket: BracketSwiss, Round: 2, A: "1", B: "3", State: TMPlayable},
		{Key: 2, Bracket: BracketSwiss, Round: 2, A: "2", B: "4", State: TMPlayable, Flagged: true},
		{Key: 3, Bracket: BracketSwiss, Round: 2, A: "5", B: ByeID, State: TMDone},
	}
	ps = append(ps, TPlayer{ID: "4"}, TPlayer{ID: "5", Dropped: true})
	text, comps = TCard(TCardData{T: sw, Players: ps, Sets: ms, Mod: "9", Now: now, Name: name}, "")
	b59Plain(t, text)
	rows = b59Rows(t, comps)
	sets := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if !strings.Contains(text, "**Winter Cup** · running · round 2") || !strings.Contains(text, "2 sets being played · 1 waiting on the mods") ||
		len(sets.Options) != 2 || sets.Options[0].Value != "2" || sets.Options[0].Description != "Round 2 · time ran out" || sets.CustomID != "x59:sp:7:9" ||
		rows[1][0] != "menu:Change a result…=x59:sd:7:9" || strings.Join(rows[2], "|") != "Edit=x59:ed:7:9|Players (5)=x59:pl:7:9" ||
		strings.Join(rows[3], "|") != "Next round…=x59:nr:7:9|Cancel tournament…=x59:cx:7:9" {
		t.Fatal(text, rows, sets.Options)
	}
	if fp := comps[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); len(fp.Options) != 1 || fp.Options[0].Value != "0" {
		t.Fatal(fp.Options) // the decided set, not the bye
	}
	de := b59Tour(TStateRunning)
	if _, comps := TCard(TCardData{T: de, Players: ps, Sets: ms, Mod: "9", Now: now, Name: name}, ""); strings.Contains(fmt.Sprint(b59Rows(t, comps)), "Next round") {
		t.Fatal("double elimination has no Next round")
	}
}

func TestBatch59PlayersCard(t *testing.T) {
	name := func(id string) string { return "P" + id }
	ps := []TPlayer{{ID: "1"}, {ID: "2", CheckedIn: true}}
	text, comps := PlayersCard(b59Tour(TStateSignup), ps, name, "9", "")
	b59Plain(t, text)
	rows := b59Rows(t, comps)
	if text != "**Winter Cup: players** (2)\nP1, P2" || len(rows) != 3 || rows[0][0] != "menu:Add a player…=x59:pa:7:9" ||
		rows[1][0] != "menu:Remove a player…=x59:pd:7:9" || strings.Join(rows[2], "|") != "Seeds…=x59:sl:7:9|Back=x59:ct:7:9" {
		t.Fatal(text, rows)
	}
	if comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu).MenuType != discordgo.UserSelectMenu {
		t.Fatal("add is a member pick")
	}
	text, comps = PlayersCard(b59Tour(TStateCheckIn), ps, name, "9", "Added **P3**.")
	b59Plain(t, text)
	rows = b59Rows(t, comps)
	pc := comps[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if !strings.Contains(text, "Checked in (1): P2\nNot yet (1): P1") || len(rows) != 4 || pc.CustomID != "x59:pc:7:9" || len(pc.Options) != 1 || pc.Options[0].Value != "1" {
		t.Fatal(text, rows)
	}
	if msg := playerChangeRefusal(ps, "9", "9"); !strings.Contains(msg, "That's you") {
		t.Fatal(msg)
	}
	if msg := playerChangeRefusal(ps, "1", "2"); !strings.Contains(msg, "You play in this tournament") {
		t.Fatal(msg)
	}
	if msg := playerChangeRefusal(ps, "9", "2"); msg != "" {
		t.Fatal(msg)
	}
}

func TestBatch59SetCard(t *testing.T) {
	if got := fmt.Sprint(SetScores(1), SetScores(3), SetScores(5)); got != "[[1 0]] [[2 0] [2 1]] [[3 0] [3 1] [3 2]]" {
		t.Fatal(got)
	}
	tr := b59Tour(TStateRunning)
	m := &TMatch{Key: 2, Bracket: BracketWinners, Round: 1, A: "1", B: "2", State: TMPlayable, AWins: 1, Flagged: true, Deadline: time.Now().Add(-time.Hour)}
	text, comps := SetCard(tr, m, "Nate", "Tyra", "9", "")
	b59Plain(t, text)
	rows := b59Rows(t, comps)
	if !strings.Contains(text, "**Winter Cup · set 3: Nate vs Tyra**") || !strings.Contains(text, "Winners round 1 · best of 3 · so far 1–0 · time ran out") ||
		!strings.Contains(text, "Play by <t:") || len(rows) != 3 ||
		strings.Join(rows[0], "|") != "Nate 2–0=x59:sr:7:2:2:0:9|Nate 2–1=x59:sr:7:2:2:1:9" ||
		strings.Join(rows[1], "|") != "Tyra 2–0=x59:sr:7:2:0:2:9|Tyra 2–1=x59:sr:7:2:1:2:9" ||
		strings.Join(rows[2], "|") != "+24 hours=x59:sx:7:2:9|Nudge=x59:sn:7:2:9|Remove a player…=x59:sf:7:2:9" {
		t.Fatal(text, rows)
	}
	tr.BestOf = 5
	_, comps = SetCard(tr, m, "Nate", "Tyra", "9", "Done.")
	if rows := b59Rows(t, comps); len(rows[0]) != 3 || rows[1][2] != "Tyra 3–2=x59:sr:7:2:2:3:9" {
		t.Fatal(rows)
	}
	tr.BestOf = 1
	m.Deadline = time.Time{}
	text, comps = SetCard(tr, m, "Nate", "Tyra", "9", "")
	if rows := b59Rows(t, comps); len(rows) != 2 || strings.Join(rows[0], "|") != "Nate 1–0=x59:sr:7:2:1:0:9|Tyra 1–0=x59:sr:7:2:0:1:9" || !strings.Contains(text, "No time limit.") {
		t.Fatal(rows, text)
	}
	tr.BestOf = 3
	text, comps = SetScorePrompt(tr, m, "Nate", "Tyra", 1, 2, "9", nil)
	b59Plain(t, text)
	if rows := b59Rows(t, comps); text != "**Winter Cup set 3: Tyra wins 2–1 against Nate?** The bracket moves on at once: the next sets are posted." ||
		strings.Join(rows[0], "|") != "Yes, Tyra 2–1=x59:sy:7:2:1:2:9|Don't change it=x59:k:9" {
		t.Fatal(text, rows)
	}
	nt := NudgeText(tr, &TMatch{Key: 2, A: "1", B: "2", Deadline: time.Unix(2000000000, 0)})
	b59Plain(t, nt)
	if !strings.HasPrefix(nt, "<@1> <@2> a reminder from the mods: please play set 3 of **Winter Cup**. Play by <t:2000000000:f>.") {
		t.Fatal(nt)
	}
}

// M43: a set given more time has no no-show rule (and the pairing post doesn't ask for Ready by a time).
func TestBatch59MoreTimeNoShow(t *testing.T) {
	now := time.Now()
	m := &TMatch{Key: 0, A: "1", B: "2", State: TMPlayable, PlayableAt: now.Add(-time.Hour), ReadyA: true}
	if NoShowAction(m, now, 15, false) != ClaimA {
		t.Fatal("no-show")
	}
	m.MoreTime = 24
	if NoShowAction(m, now, 15, false) != "" {
		t.Fatal("more time: no no-show")
	}
	tr := b59Tour(TStateRunning)
	tr.NoShowMinutes = 15
	m.ReadyA = false
	if txt := PairingText(tr, m, nil); strings.Contains(txt, "Select **Ready** by") {
		t.Fatal(txt)
	}
	m.MoreTime = 0
	if txt := PairingText(tr, m, nil); !strings.Contains(txt, "Select **Ready** by") {
		t.Fatal(txt)
	}
}

func TestBatch59NextSet(t *testing.T) {
	tr := b59Tour(TStateRunning)
	ps := []TPlayer{{ID: "1"}, {ID: "2"}, {ID: "3"}, {ID: "4", Dropped: true}}
	ms := NewDoubleElim(4, false)
	ResolveDoubleElim(ms, []string{"1", "2", "3", "4"}, map[string]bool{"4": true})
	m, why := NextSet(tr, ps, ms, "2")
	if m == nil || m.Key != 1 || why != "" {
		t.Fatal(m, why)
	}
	m.Deadline, m.BWins, m.ReadyA = time.Unix(2000000000, 0), 1, true
	text := NextSetText(tr, m, "2", "Tyra", "123456789012")
	b59Plain(t, text)
	if !strings.Contains(text, "**Your next set: Winter Cup set 2** · Winners round 1 · best of 3") || !strings.Contains(text, "vs **Tyra** · friend code `123456 789012`") ||
		!strings.Contains(text, "Play by <t:2000000000:f>") || !strings.Contains(text, "So far: you 0–1.") || !strings.Contains(text, "You selected **Ready**.") {
		t.Fatal(text)
	}
	// Player 1 won by the forfeit: the next set waits for the winner of set 2.
	m, _ = NextSet(tr, ps, ms, "1")
	if m == nil || m.State != TMWaiting {
		t.Fatal(m)
	}
	if text := NextSetText(tr, m, "1", "", ""); !strings.Contains(text, "vs the winner of set 2 (not played yet).") {
		t.Fatal(text)
	}
	for _, c := range []struct {
		player, state, want string
	}{{"9", TStateRunning, "You're not playing in **Winter Cup**."}, {"4", TStateRunning, "You left **Winter Cup**."},
		{"1", TStateSignup, "hasn't started yet"}, {"1", TStateCancelled, "is over"}} {
		tr.State = c.state
		if m, why := NextSet(tr, ps, ms, c.player); m != nil || !strings.Contains(why, c.want) {
			t.Fatal(c, why)
		}
	}
	tr.State, tr.Champion = TStateFinished, "1"
	if _, why := NextSet(tr, ps, ms, "1"); why != "You won **Winter Cup**!" {
		t.Fatal(why)
	}
	// Swiss: between rounds.
	sw := b59Tour(TStateRunning)
	sw.Format = FormatSwiss
	if _, why := NextSet(sw, ps, []*TMatch{{Key: 0, Bracket: BracketSwiss, Round: 1, A: "1", B: "2", State: TMDone}}, "1"); !strings.Contains(why, "next round is posted") {
		t.Fatal(why)
	}
}

func TestBatch59NewsAndPostButtons(t *testing.T) {
	text, comps := NewsReply(false, "5")
	b59Plain(t, text)
	if rows := b59Rows(t, comps); !strings.Contains(text, "Tournament news is off") || rows[0][0] != "Turn on=x59:tnon:5" {
		t.Fatal(text, rows)
	}
	text, comps = NewsReply(true, "5")
	if rows := b59Rows(t, comps); !strings.Contains(text, "Tournament news is on") || !strings.Contains(text, "Never a DM") || rows[0][0] != "Turn off=x59:tnoff:5" {
		t.Fatal(text, rows)
	}
	for state, want := range map[string]string{
		TStateSignup:    "Sign up=x17:sj:7|Leave=x17:sl:7|Tournament news=x59:tn",
		TStateCheckIn:   "Leave=x17:sl:7|Tournament news=x59:tn",
		TStateRunning:   "My next set=x59:ns:7|Tournament news=x59:tn",
		TStateFinished:  "",
		TStateCancelled: "",
	} {
		got := ""
		if bs := SignupButtons(b59Tour(state)); len(bs) > 0 {
			got = strings.Join(b59Rows(t, bs)[0], "|")
		}
		if got != want {
			t.Fatal(state, got)
		}
	}
	v := settingsView{User: "5", NewsHere: true, RankUsed: true}
	text, comps = SettingsCard(v)
	b59Plain(t, text)
	if rows := b59Rows(t, comps); !strings.Contains(text, "Tournament news: off") || len(rows[0]) != 3 || rows[0][2] != "Get tournament news=ux:st:tnon:5" {
		t.Fatal(text, rows)
	}
	v.NewsOn = true
	if _, comps := SettingsCard(v); b59Rows(t, comps)[0][2] != "Stop tournament news=ux:st:tnoff:5" {
		t.Fatal(comps)
	}
	if text, _ := SettingsCard(settingsView{User: "5"}); strings.Contains(text, "Tournament news") {
		t.Fatal(text)
	}
}

// U21: the bracket post is plain lines (no fixed-width block) within 2000 characters, keeping the round being
// played; the grid stays (export).
func TestBatch59BracketPlainLines(t *testing.T) {
	names := map[string]string{}
	var seeds []string
	for k := 1; k <= 64; k++ {
		id := fmt.Sprint(k)
		names[id] = fmt.Sprintf("Player name %02d long", k)
		seeds = append(seeds, id)
	}
	tr := b59Tour(TStateRunning)
	tr.Name = "Winter *Cup*"
	ms := NewDoubleElim(64, true)
	ResolveDoubleElim(ms, seeds, nil)
	for _, m := range ms { // winners round 1 played, round 2 being played
		if m.Bracket == BracketWinners && m.Round == 1 {
			SetResult(m, 2, 1, "play")
		}
	}
	ResolveDoubleElim(ms, seeds, nil)
	txt := withProgress(TournamentText(tr, ms, nil, names), ProgressLine(tr, ms))
	if len([]rune(txt)) > 2000 || strings.Contains(txt, "```") || !strings.Contains(txt, "**Winners round 2**") ||
		!strings.Contains(txt, "**Winter \\*Cup\\*** · Double elimination · best of 3 · not rated · running") || !strings.Contains(txt, "`#33` Player name 01 long vs ") {
		t.Fatal(len(txt), txt)
	}
	small := NewDoubleElim(4, false)
	ResolveDoubleElim(small, []string{"1", "2", "3", "4"}, nil)
	SetResult(small[0], 2, 0, "play")
	ResolveDoubleElim(small, []string{"1", "2", "3", "4"}, nil)
	txt = TournamentText(tr, small, nil, names)
	if !strings.Contains(txt, "**Winners round 1**\n`#1` **Player name 01 long** 2–0 Player name 04 long\n`#2` Player name 02 long vs Player name 03 long") ||
		!strings.Contains(txt, "**Grand final**") {
		t.Fatal(txt)
	}
	sw := b59Tour(TStateRunning)
	sw.Format = FormatSwiss
	st := []Standing{{ID: "1", Points: 2, Battles: 3}, {ID: "2", Points: 1, Buchholz: 2}}
	if txt := TournamentText(sw, nil, st, names); !strings.Contains(txt, "**Standings** (points · battles won; tied players: their own set first)\n1. Player name 01 long · 2 · 3") {
		t.Fatal(txt)
	}
	if grid := TournamentGrid(tr, small, nil, names, 1800); strings.Count(grid, "```") != 2 || !strings.Contains(grid, "Winners R1") {
		t.Fatal(grid)
	}
	if grid := TournamentGrid(tr, ms, nil, names, 0); strings.Contains(grid, "rounds cut") || strings.Count(grid, "#") < len(ms)-1 {
		t.Fatal("the export's grid is whole")
	}
}

func TestBatch59UndoLinesAndKinds(t *testing.T) {
	for _, k := range []string{ActTEdit, ActTAdd, ActTRemove, ActTCheckIn, ActTMoreTime} {
		if !Undoable(k) {
			t.Fatal(k)
		}
	}
	if Undoable(ActTournament) {
		t.Fatal("nudges and created tournaments have no Undo button")
	}
	c := DefaultConf("Cup")
	for _, x := range []struct {
		a    ModAction
		want string
	}{
		{ModAction{Kind: ActTEdit, Before: &ActSnap{TConf: &c}}, "The settings go back to: **Cup** · Double elimination · best of 3"},
		{ModAction{Kind: ActTAdd, A: "5", Before: &ActSnap{TP: &TPlayerSnap{}}}, "<@5> comes off the tournament's list again."},
		{ModAction{Kind: ActTRemove, A: "5", Before: &ActSnap{TP: &TPlayerSnap{In: true}}}, "<@5> goes back on the tournament's list."},
		{ModAction{Kind: ActTCheckIn, A: "5", Before: &ActSnap{TP: &TPlayerSnap{}}}, "<@5> isn't checked in any more."},
		{ModAction{Kind: ActTMoreTime, Before: &ActSnap{TSet: &TSetSnap{Key: 2}}}, "Set 3 goes back to no time limit."},
		{ModAction{Kind: ActTMoreTime, Before: &ActSnap{TSet: &TSetSnap{Key: 2, Deadline: time.Unix(2000000000, 0)}}}, "Set 3's deadline goes back to <t:2000000000:f>."},
	} {
		if got := UndoPreviewHead(x.a, nil); !strings.Contains(got, x.want) {
			t.Fatal(got)
		}
	}
	if !sameTime(time.Unix(10, 400), time.Unix(10, 0)) || sameTime(time.Unix(10, 0), time.Unix(12, 0)) || sameTime(time.Time{}, time.Unix(1, 0)) {
		t.Fatal("sameTime")
	}
}

// The command layout: /tournament next-set, /mod tournament manage, create with only the name required.
func TestBatch59Commands(t *testing.T) {
	has := func(opts []*discordgo.ApplicationCommandOption, name string) *discordgo.ApplicationCommandOption {
		for _, o := range opts {
			if o.Name == name {
				return o
			}
		}
		return nil
	}
	if has(tournamentCommand.Options, "next-set") == nil {
		t.Fatal("next-set")
	}
	grp := has(modCommand.Options, "tournament")
	if grp == nil || has(grp.Options, "manage") == nil || len(has(grp.Options, "manage").Description) > 100 {
		t.Fatal("manage")
	}
	create := has(grp.Options, "create")
	for _, o := range create.Options {
		if o.Required != (o.Name == "name") {
			t.Fatal(o.Name, o.Required)
		}
	}
	if !strings.HasPrefix(create.Description, "New tournament: type the name") {
		t.Fatal(create.Description)
	}
}

// Permissions: a player can't use the mods' components; another mod's card isn't yours; broken ids are out of date;
// a player's own buttons (Tournament news) are theirs only.
func TestBatch59Permissions(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	mod := member(testMod, testModRole)
	for _, c := range []struct {
		who  *discordgo.Member
		id   string
		want string
	}{
		{member("5"), "x59:c:5", "Only this server's mods can do that."},
		{member("5"), "x59:sr:7:0:2:0:5", "Only this server's mods can do that."},
		{mod, "x59:c:777", NotYourButtonText},
		{mod, "x59:sy:7:0:2:0:777", NotYourButtonText},
		{mod, "x59:zz:" + testMod, StaleButtonText},
		{mod, "x59:sr:7:0:2:" + testMod, StaleButtonText},
		{mod, "x59:sr:x:0:2:0:" + testMod, StaleButtonText},
		{mod, "x59:sr:7:-1:2:0:" + testMod, StaleButtonText},
		{member("5"), "x59:tnon:6", NotYourButtonText},
		{member("5"), "x59:ns:abc", StaleButtonText},
	} {
		b.onInteraction(b.s, button(testMain, c.who, c.id))
		if out := sentText(fd.take()); !strings.Contains(out, c.want) {
			t.Fatal(c.id, out)
		}
	}
	// A stale draft card (unknown key, or after a restart).
	b.onInteraction(b.s, button(testMain, mod, "x59:dc:99:"+testMod))
	if out := sentText(fd.take()); !strings.Contains(out, "This card is out of date.") {
		t.Fatal(out)
	}
	// Mod tools → Tournament is for mods (the menu itself is checked by batch 57).
	b.onInteraction(b.s, selectMenu(testMain, member("5"), "x57:go:tournament", true))
	if out := sentText(fd.take()); !strings.Contains(out, "Only") {
		t.Fatal(out)
	}
}

// The draft store: someone else's card and old cards are refused; put keeps the made time.
func TestBatch59DraftStore(t *testing.T) {
	var s b59State
	now := time.Now()
	k := s.add(tDraft{Mod: "9", Conf: DefaultConf("A")}, now)
	if _, ok := s.get(k, "8", now); ok {
		t.Fatal("other mod")
	}
	d, ok := s.get(k, "9", now)
	if !ok {
		t.Fatal("own")
	}
	d.Conf.Name = "B"
	s.put(k, d)
	if d, _ := s.get(k, "9", now.Add(time.Minute)); d.Conf.Name != "B" || !d.Made.Equal(now) {
		t.Fatal(d)
	}
	if _, ok := s.get(k, "9", now.Add(draftTTL+time.Second)); ok {
		t.Fatal("old")
	}
	s.drop(k)
	if _, ok := s.get(k, "9", now); ok {
		t.Fatal("dropped")
	}
	if _, ok := s.nudge("1:2", now); !ok {
		t.Fatal("first nudge")
	}
	if at, ok := s.nudge("1:2", now.Add(time.Minute)); ok || !at.Equal(now) {
		t.Fatal("second nudge")
	}
	if _, ok := s.nudge("1:2", now.Add(nudgeGap)); !ok {
		t.Fatal("after the gap")
	}
}

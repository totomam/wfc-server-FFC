package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 55 (owner-approved "Do now" items of the 2026-12-17 audit): safer buttons. Database tests are in
// batch55_db_test.go (…Postgres, FFCBOT_TEST_PG).

// b55YesPrefixes: the "Yes" buttons of the batch 55 prompts.
var b55YesPrefixes = []string{"x17:mq:", "x17:ts:", "x17:tc:", "x17:tf:", "x17:lv:", "x17:ul:"}

// b55YesID: the last Yes button of a batch 55 prompt in calls ("" = none).
func b55YesID(calls []discordCall) string {
	yes := ""
	for _, id := range customIDs(calls) {
		for _, p := range b55YesPrefixes {
			if strings.HasPrefix(id, p) {
				yes = id
			}
		}
		if strings.HasPrefix(id, "rep:") && strings.HasSuffix(id, ":disputeok") {
			yes = id
		}
	}
	return yes
}

// b55Do runs i, which must answer with a batch 55 prompt (its calls are dropped), and selects its Yes as the same
// member: the press's calls stay in the fake Discord for the caller's next take.
func b55Do(t *testing.T, b *Bot, take func() []discordCall, i *discordgo.InteractionCreate) {
	t.Helper()
	b.onInteraction(b.s, i)
	calls := take()
	yes := b55YesID(calls)
	if yes == "" {
		t.Fatal("no prompt:", sentText(calls))
	}
	b.onInteraction(b.s, button(i.GuildID, i.Member, yes))
}

// b55Calls: what the bot sent, with Discord's JSON escapes of < > & undone.
func b55Calls(calls []discordCall) string { return sent17(calls) }

// lines: how many lines a reply has.
func b55Lines(s string) int { return strings.Count(s, "\n") + 1 }

// WR-W82: the delete-my-data card has a grey "Keep my data" that deletes nothing; only its owner can press it.
func TestBatch55KeepMyData(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	b.onInteraction(b.s, slash(testMain, member("3"), "settings", &discordgo.ApplicationCommandInteractionDataOption{
		Name: "forget_me", Type: discordgo.ApplicationCommandOptionBoolean, Value: true}))
	out := b55Calls(fd.take())
	if !strings.Contains(out, `"label":"Keep my data","style":2,"disabled":false,"custom_id":"forget:3:no"`) || !strings.Contains(out, "forget:3:yes") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("4"), "forget:3:no"))
	if out := b55Calls(fd.take()); !strings.Contains(out, "That button isn't yours.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b31Prompt(testMain, member("3"), "forget:3:no"))
	calls := fd.take()
	if cb := callsTo(calls, "POST", "/interactions/i2/tok2/callback"); len(cb) != 1 || !strings.Contains(cb[0].Body, `"type":7`) ||
		!strings.Contains(cb[0].Body, "Nothing was deleted.") || !strings.Contains(cb[0].Body, `"components":[]`) {
		t.Fatal(b55Calls(calls))
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal("the game server was asked:", r)
	}
}

// U8: the battle post has Agree and Report score only (Didn't finish is on the card; a tournament set keeps it);
// "Ask for a rematch" instead of "Rematch?".
func TestBatch55BattlePostButtons(t *testing.T) {
	m := &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, Report: Report{State: StatePending, EndedAt: t0}}
	m.Report.Answer(ClaimA, sc(3, 1, 0), t0)
	m.Report.Answer(ClaimB, sc(1, 3, 0), t0)
	row := BattleButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow)
	if len(row.Components) != 3 {
		t.Fatal(row.Components)
	}
	for _, c := range row.Components {
		if c.(discordgo.Button).Label == "Didn't finish" {
			t.Fatal(row.Components)
		}
	}
	if bt := RematchButton(7).(discordgo.ActionsRow).Components[0].(discordgo.Button); bt.Label != "Ask for a rematch" || bt.CustomID != "rematch:7" {
		t.Fatal(bt)
	}
	// U9: the modded ROM's button stays "Score is wrong" (batch 53); its press now asks first (DisputePromptText).
	m.Report = Report{State: StateFinal, Outcome: sc(2, 0, 0), FinalBy: FinalByModded, FinalAt: t0}
	if bt := BattleButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components[0].(discordgo.Button); bt.Label != "Score is wrong" || bt.CustomID != "rep:7:dispute" {
		t.Fatal(bt)
	}
	if p := DisputePromptText(m); !strings.HasPrefix(p, "**Send match `#7` to the mods?**") || !strings.Contains(p, "modded ROM score stays") {
		t.Fatal(p)
	}
}

// U10: when the other player answered something else, the card says what they said first, with That's right.
func TestBatch55ReportCardTheirAnswerFirst(t *testing.T) {
	m := &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, Report: Report{State: StatePending, EndedAt: t0}}
	// Nobody answered: the plain card.
	text, comps := ResultPickerFor(m, ClaimA, "", "Tyra")
	if plain, pc := ResultPickerTier(m, ""); text != plain || len(comps) != len(pc) {
		t.Fatal(text)
	}
	m.Report.Answer(ClaimB, ClaimWithTier(sc(3, 1, 1), "A"), t0) // Tyra (B) says A won 3–1 with a draw, A tier
	text, comps = ResultPickerFor(m, ClaimA, "A", "Tyra")
	if !strings.HasPrefix(text, "**Tyra says: you won 3–1, 1 draw · A tier.**\nRight? Select **That's right**.") || b55Lines(text) > 5 ||
		strings.Contains(text, "Who won?") {
		t.Fatal(text)
	}
	first := comps[0].(discordgo.ActionsRow).Components
	if len(comps) != 3 || len(first) != 1 || first[0].(discordgo.Button).Label != "That's right" || first[0].(discordgo.Button).CustomID != "ux:q:7:agree:A:"+m.Report.ClaimB {
		t.Fatal(comps)
	}
	if n := len(comps[1].(discordgo.ActionsRow).Components); n != 4 {
		t.Fatal("pick row", n)
	}
	// B's own card (their answer is theirs), a tournament set, and a draw / a loss / didn't finish as read by A.
	if _, c := ResultPickerFor(m, ClaimB, "A", "Nate"); len(c) != 2 {
		t.Fatal("own answer: no That's right")
	}
	for claim, want := range map[string]string{sc(1, 3, 0): "you lost 1–3", sc(2, 2, 0): "a draw 2–2", ClaimDNF: "it didn't finish"} {
		if got := saysText(ClaimA, claim); got != want {
			t.Fatal(got, want)
		}
	}
	if got := saysText(ClaimB, sc(3, 1, 0)); got != "you lost 1–3" {
		t.Fatal(got)
	}
	m.TID = 3
	if _, c := ResultPickerFor(m, ClaimA, "", "Tyra"); len(c) != 2 {
		t.Fatal("tournament set")
	}
}

// U5: the score-disagreement prompt says what it does; the keep button is never "Cancel".
func TestBatch55SettlePrompt(t *testing.T) {
	m := &Match{ID: 12, A: "111", B: "222", Report: Report{State: StateDisputed, ClaimA: sc(3, 1, 0), ClaimB: sc(1, 3, 0)}}
	if h := SettlePromptHead(m, ClaimB); h != "**Is <@222>'s score right: <@111> 1–3 <@222>?** It becomes final." {
		t.Fatal(h)
	}
	if h := SettlePromptHead(m, StateVoid); !strings.HasPrefix(h, "**Cancel match `#12` (<@111> vs <@222>)?**") {
		t.Fatal(h)
	}
	m.Report.DisputedBy = "222"
	if h := SettlePromptHead(m, ClaimA); !strings.HasPrefix(h, "**Is the modded ROM score right: <@111> 3–1 <@222>?**") {
		t.Fatal(h)
	}
	for pick, labels := range map[string][2]string{ClaimA: {"Yes, it's right", "Don't change it"}, StateVoid: {"Yes, cancel the match", "Keep the match"}} {
		row := SettleButtons(12, pick, "4242")[0].(discordgo.ActionsRow).Components
		yes, keep := row[0].(discordgo.Button), row[1].(discordgo.Button)
		if yes.Label != labels[0] || keep.Label != labels[1] || yes.CustomID != "x17:mq:12:"+pick+":4242" || keep.CustomID != "x17:mx:4242" ||
			keep.Style != discordgo.SecondaryButton {
			t.Fatal(row)
		}
	}
	if text := CorrectionPreviewText(SettlePromptHead(m, StateVoid), []RatingChange{{"1", 1000, 990}}, true); b55Lines(text) > 5 {
		t.Fatal(text)
	}
}

// U5, U14: the tournament prompts (start, check-in, cancel, a player leaving after sign-ups closed).
func TestBatch55TournamentPrompts(t *testing.T) {
	ps := []TPlayer{{ID: "1"}, {ID: "2", CheckedIn: true}, {ID: "3", CheckedIn: true}}
	tr := &Tournament{ID: 5, Name: "Winter *Cup*", State: TStateSignup, Round: 2}
	for _, c := range []struct {
		state   string
		checkin int
		text    string
		yes     string
	}{
		{TStateSignup, 0, "**Start Winter \\*Cup\\* with 3 players?** Sign-ups close and the bracket is posted.", "Start"},
		{TStateSignup, 15, "**Open check-in for Winter \\*Cup\\*?** 3 players signed up. Check-in runs 15 minutes, then it starts.", "Open check-in"},
		{TStateCheckIn, 15, "**Start Winter \\*Cup\\* now with 2 checked-in players?** Players who didn't check in are left out.", "Start"},
	} {
		tr.State, tr.CheckInMinutes = c.state, c.checkin
		if text, yes := StartPrompt(tr, ps); text != c.text || yes != c.yes {
			t.Fatal(text, yes)
		}
	}
	if text, yes := StartPrompt(tr, ps[:2]); yes != "" || text != "Fewer than 2 players have checked in." {
		t.Fatal(text)
	}
	tr.State = TStateRunning
	if s := CancelPromptText(tr, 16); s != "**Cancel Winter \\*Cup\\*?** 16 players, round 2. This can't be undone." {
		t.Fatal(s)
	}
	if s := LeavePromptText(tr); s != "**Leave Winter \\*Cup\\*?** You lose your remaining sets." {
		t.Fatal(s)
	}
	tr.State = TStateCheckIn
	if s := LeavePromptText(tr); !strings.Contains(s, "can't join again") {
		t.Fatal(s)
	}
	if msg := forfeitRefusal(ps, "2", "3"); !strings.Contains(msg, "another mod has to remove players") {
		t.Fatal(msg)
	}
	if forfeitRefusal(ps, "9", "3") != "" || !strings.Contains(forfeitRefusal(ps, "9", "7"), "isn't in this tournament") {
		t.Fatal("forfeit checks")
	}
	// U14: one Leave (drop stays as the same thing); the mod commands say they ask first.
	for _, o := range tournamentCommand.Options {
		if (o.Name == "leave" && !strings.Contains(o.Description, "after the start")) || (o.Name == "drop" && o.Description != "Same as /tournament leave") {
			t.Fatal(o.Name, o.Description)
		}
	}
	for _, o := range tournamentAdminCommand.Options {
		if (o.Name == "start" || o.Name == "cancel" || o.Name == "forfeit") && !strings.Contains(o.Description, "asks first") {
			t.Fatal(o.Name, o.Description)
		}
	}
}

// Every batch 55 confirm re-checks who presses it: the asker only (a mod still a mod), players their own prompt;
// a broken id is "out of date"; the keep buttons change nothing.
func TestBatch55ConfirmButtonsChecked(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	mod, other, player := member(testMod, testModRole), member("777", testModRole), member("1001")
	for _, c := range []struct {
		m    *discordgo.Member
		id   string
		want string
	}{
		{player, "x17:mq:31:a:1001", "Only mods"},
		{player, "x17:tc:5:1001", "Only this server's mods"},
		{player, "x17:ul:1001:0:1001", "Only mods"},
		{other, "x17:mq:31:a:" + testMod, "That button isn't yours."},
		{other, "x17:tc:5:" + testMod, "That button isn't yours."},
		{other, "x17:ts:5:signup:" + testMod, "That button isn't yours."},
		{other, "x17:tf:5:1001:" + testMod, "That button isn't yours."},
		{other, "x17:ul:1001:5:" + testMod, "That button isn't yours."},
		{other, "x17:cp:1:2:" + testMod, "That button isn't yours."},
		{member("1002"), "x17:lv:5:1001", "That button isn't yours."},
		{mod, "x17:tc:x:" + testMod, "This button is out of date."},
		{mod, "x17:mq:31:zz:" + testMod, "This button is out of date."},
		{mod, "x17:mq:31:a", "This button is out of date."},
		{mod, "x17:tk:" + testMod, "Nothing changed."},
		{mod, "x17:mx:" + testMod, "Nothing changed."},
		{mod, "x17:uk:" + testMod, "Nothing changed."},
		{player, "x17:ls:1001", "You're still in."},
		{player, "rep:7:disputekeep", "Nothing was sent. The score stays."},
	} {
		b.onInteraction(b.s, button(testMain, c.m, c.id))
		if out := b55Calls(fd.take()); !strings.Contains(out, c.want) {
			t.Fatal(c.id, out)
		}
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal("the game server was asked:", r)
	}
}

// U5, U26 (wording audit M65): /mod unlink-player names a game (picked from that player's list, or "All their
// games"), asks first, and only the asker's Yes unlinks.
func TestBatch55UnlinkPlayerConfirm(t *testing.T) {
	for _, c := range modCommand.Options {
		if c.Name != "unlink-player" {
			continue
		}
		if fc := c.Options[1]; fc.Name != "friend_code" || !fc.Required || !fc.Autocomplete {
			t.Fatalf("%+v", fc)
		}
	}
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `,` +
		b31Profile("1900000007", "Second", "210987654321") + `]}`}
	b, fd := b31Bot(t, api)
	b.onInteraction(b.s, b31Slash(t, testMod, b31Owner, ""))
	if out := b55Calls(fd.take()); !strings.Contains(out, "Pick the game from the list") || len(api.got()) != 0 {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b31Slash(t, testMod, b31Owner, "all"))
	calls := fd.take()
	yes := b55YesID(calls)
	if out := b55Calls(calls); !strings.Contains(out, "**Unlink all 2 games of <@"+b31Owner+">?**") || yes != "x17:ul:"+b31Owner+":0:"+testMod ||
		!strings.Contains(out, `"label":"Don't unlink"`) || len(api.got()) != 0 {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("777", testModRole), yes))
	if out := b55Calls(fd.take()); !strings.Contains(out, "That button isn't yours.") || len(api.got()) != 0 {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member(testMod, testModRole), "x17:uk:"+testMod))
	if out := b55Calls(fd.take()); !strings.Contains(out, "Nothing changed.") || len(api.got()) != 0 {
		t.Fatal(out)
	}
	// One game by its friend code: its prompt names it; Yes unlinks that one only.
	b.onInteraction(b.s, b31Slash(t, testMod, b31Owner, "2109 8765 4321"))
	calls = fd.take()
	if out := b55Calls(calls); !strings.Contains(out, "**Unlink Second (210987 654321) from <@"+b31Owner+">?**") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member(testMod, testModRole), b55YesID(calls)))
	if r, u := b31Reply(t, fd.take()), api.got(); r != "Unlinked 1 game from <@"+b31Owner+">." || len(u) != 1 || u[0]["profile_id"] != float64(1900000007) {
		t.Fatal(r, u)
	}
	// The list: the player's games, then "All their games (2)".
	games := []*discordgo.ApplicationCommandOptionChoice{choice("Toto · 123456 789012", "123456789012"), choice("Second · 210987 654321", "210987654321")}
	if out := UnlinkPlayerChoices(games, ""); len(out) != 3 || out[2].Name != "All their games (2)" || out[2].Value != unlinkAll {
		t.Fatal(out)
	}
	if out := UnlinkPlayerChoices(games[:1], ""); len(out) != 1 {
		t.Fatal(out)
	}
}

// U16 (wording audit M43): after "same person", a button opens the cancel-pair preview (only for that mod).
func TestBatch55SamePersonNextStep(t *testing.T) {
	if r := SamePersonReply("1", "2", true, true); strings.Contains(r, "/mod rating cancel-pair") || !strings.Contains(r, "**Cancel their recent matches**") {
		t.Fatal(r)
	}
	bt := SamePersonButtons("1", "2", testMod)[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if bt.Label != "Cancel their recent matches" || bt.CustomID != "x17:cp:1:2:"+testMod {
		t.Fatal(bt)
	}
	b, fd, _ := restoreTestBot(t)
	b.onInteraction(b.s, button(testMain, member(testMod, testModRole), bt.CustomID)) // no database here: the refusal, the button gone
	out := b55Calls(fd.take())
	if !strings.Contains(out, `"type":6`) || !strings.Contains(out, "Couldn't read the matches.") || !strings.Contains(out, `"components":[]`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member(testMod, testModRole), "x17:cp:"+testMod+":2:"+testMod))
	if out := b55Calls(fd.take()); !strings.Contains(out, OwnMatchText) {
		t.Fatal("own pair:", out)
	}
}

// U26: /mod match enter's time offers past times; each value reads back as that time.
func TestBatch55PastTimes(t *testing.T) {
	loc := b55NY(t)
	now := time.Date(2026, 12, 17, 22, 7, 0, 0, loc)
	cs := PastWhenChoices("", now, loc)
	if len(cs) != 8 || !strings.HasPrefix(cs[0][0], "30 minutes ago · ") || cs[0][1] != "2026-12-17 21:35" || cs[6][0] != "Yesterday 8 PM ET · Wed Dec 16, 8:00 PM ET" {
		t.Fatal(cs)
	}
	for _, c := range cs {
		at, ok := ParseWhen(c[1], now, loc)
		if !ok || at.After(now) {
			t.Fatal(c)
		}
	}
	if cs := PastWhenChoices("2026-12-17 18:30", now, loc); cs[0][1] != "2026-12-17 18:30" {
		t.Fatal(cs)
	}
	// Batch 58 (WR-M39): "yesterday" now reads as a time too (8 PM), first, then the two presets.
	if cs := PastWhenChoices("yesterday", now, loc); len(cs) != 3 || cs[0][1] != "2026-12-16 20:00" {
		t.Fatal(cs)
	}
	for _, sub := range matchCommand.Options {
		for _, o := range sub.Options {
			if sub.Name == "enter" && o.Name == "time" && !o.Autocomplete {
				t.Fatal("enter time: no list")
			}
		}
	}
}

func b55NY(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// U20: names, not mentions, inside the weekly highlights card.
func TestBatch55HighlightsNames(t *testing.T) {
	w := WeekStats{Active: "1", ActiveN: 3, UpsetW: "1", UpsetL: "2", UpsetGap: 120, NewPlayers: []string{"2"}}
	names := map[string]string{"1": "Nate", "2": "Tyra"}
	e := HighlightsEmbedNames(w, func(id string) string { return names[id] })
	if strings.Contains(e.Description, "<@") || !strings.Contains(e.Description, "**Biggest upset:** Nate beat Tyra") || !strings.Contains(e.Description, "**New players:** Tyra") {
		t.Fatal(e.Description)
	}
	if e := HighlightsEmbed(w); !strings.Contains(e.Description, "<@1>") {
		t.Fatal(e.Description)
	}
}

// U22 (and P7): Discord times instead of "Eastern": the battle post's short time, the daily reset in help, the busiest
// time in the weekly post.
func TestBatch55Times(t *testing.T) {
	m := &Match{ID: 7, A: "1", B: "2", StartedAt: t0, DurationS: 600}
	if h := battleHead(m); !strings.Contains(h, fmt.Sprintf("<t:%d:t>", t0.Unix())) {
		t.Fatal(h)
	}
	if s := HelpTopic(&GuildConfig{}, HelpRating); strings.Contains(s, "Eastern") || !strings.Contains(s, "(new day at <t:") {
		t.Fatal(s)
	}
	loc := b55NY(t)
	now := time.Date(2026, 12, 17, 22, 7, 0, 0, loc)
	from, to := time.Date(2026, 12, 18, 21, 0, 0, 0, loc), time.Date(2026, 12, 18, 23, 0, 0, 0, loc)
	if s := BestTimeLocal(21, now); s != fmt.Sprintf("<t:%d:t>–<t:%d:t>", from.Unix(), to.Unix()) {
		t.Fatal(s)
	}
	if s := DailyResetText(now); s != fmt.Sprintf("new day at <t:%d:t>", time.Date(2026, 12, 18, 6, 0, 0, 0, loc).Unix()) {
		t.Fatal(s)
	}
}

// U24: the leaderboard pager says Prev / Next (no ◀ ▶).
func TestBatch55PagerWords(t *testing.T) {
	out := fmt.Sprint(BoardComponents(BoardQuery{Scope: "global", Sort: "rating", Page: 2, Owner: "1"}, 100))
	if !strings.Contains(out, "Prev") || !strings.Contains(out, "Next") || strings.ContainsAny(out, "◀▶") {
		t.Fatal(out)
	}
}

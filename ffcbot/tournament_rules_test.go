package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The settings of More options (tournament_rules.go).

func option8(t *testing.T, name string) *tOption {
	t.Helper()
	for _, o := range tOptions {
		if o.label == name {
			return o
		}
	}
	t.Fatal(name)
	return nil
}

func TestTournamentOptions(t *testing.T) {
	names := map[string]bool{}
	for n, o := range tOptions {
		if names[o.label] || len([]rune(o.label)) > 45 || o.desc == "" || len([]rune(o.desc)) > 60 || len(o.choices) < 2 {
			t.Error(o.label, o.desc)
		}
		names[o.label] = true
		c := DefaultConf("Cup")
		if rulesText(c, false) != "" || !o.valid(o.usual()) {
			t.Fatal(o.label, rulesText(c, false), o.usual())
		}
		for _, ch := range o.choices {
			x := c
			o.put(&x, ch.v)
			if o.value(&x) != ch.v || o.text(ch.v) != ch.label || !o.valid(ch.v) {
				t.Errorf("%s: %q gives %q", o.label, ch.v, o.value(&x))
			}
			if want := map[bool]int{true: 0, false: 1}[ch.v == o.usual()]; len(ConfChanges(c, x)) != want {
				t.Error(o.label, ch.v, ConfChanges(c, x))
			}
			// The undo of that edit, after another one.
			y := x
			y.BestOf = 5
			if back := undoneConf(y, c, x); back.BestOf != 5 || o.value(&back) != o.usual() {
				t.Error(o.label, ch.v, back)
			}
			text, comps := optionPage(tDraft{Mod: "9", Conf: x}, 123456, n)
			b59Plain(t, text)
			b59Rows(t, comps)
		}
	}
	for _, f := range []string{FormatDoubleElim, FormatSwiss, FormatRoundRobin} {
		for _, started := range []bool{false, true} {
			c := DefaultConf("Cup")
			c.Format = f
			text, comps := MorePage(tDraft{Mod: "9", Conf: c, Started: started}, 123456, "-# A note.")
			b59Plain(t, text)
			all := fmt.Sprint(b59Rows(t, comps))
			for _, x := range comps {
				if m, ok := x.(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); ok {
					for _, o := range m.Options {
						all += o.Label + "|"
					}
				}
			}
			for name, want := range map[string]bool{"Time for each set: 5 days": true, "Most players": !started, "Second grand final: Yes": f == FormatDoubleElim, "Swiss rounds": f == FormatSwiss,
				"Equal points: The sets between them": f != FormatDoubleElim, "Who starts it: A mod": !started} {
				if strings.Contains(all, name) != want {
					t.Errorf("%s, started %v: %q in %s", f, started, name, all)
				}
			}
		}
	}
}

func TestTypedOptions(t *testing.T) {
	for _, c := range []struct{ option, in, want string }{
		{"Time for each set", "5 days", "120"}, {"Time for each set", " 36H ", "36"}, {"Time for each set", "36", "36"}, {"Time for each set", "2 weeks", "336"},
		{"Time for each set", "90 min", ""}, {"Time for each set", "31 days", ""}, {"Time for each set", "soon", ""}, {"Time for each set", "-5", ""}, {"Time for each set", "", ""},
		{"Time for each set", "0", "0"}, {"Ready time", "2 hours", "120"}, {"Ready time", "45", "45"}, {"Ready time", "2 days", ""},
		{"Most players", "12", "12"}, {"Most players", "1", ""}, {"Most players", "12 days", ""}, {"More time from a mod", "0", ""}, {"More time from a mod", "2d", "48"},
	} {
		if got, ok := option8(t, c.option).typed(c.in); ok != (c.want != "") || ok && got != c.want {
			t.Errorf("%s %q: %q %v", c.option, c.in, got, ok)
		}
	}
	for h, want := range map[int]string{1: "1 hour", 24: "24 hours", 36: "36 hours", 48: "2 days", 120: "5 days"} {
		if hoursText(h) != want {
			t.Error(h, hoursText(h))
		}
	}
}

// What isn't usual is on the card and, when players need it, on the sign-up post.
func TestRulesShown(t *testing.T) {
	tr := b59Tour(TStateSignup)
	tr.RoundHours = 72
	tr.Rules = TRules{OneFinal: true, FinalBestOf: 5, MaxPlayers: 16, TimeOut: TimeOutMods, ExtraHours: 48, AutoStart: true, Threads: ThreadsNone, Remind: RemindPing}
	at := time.Unix(2000000000, 0)
	card, comps := TCard(TCardData{T: tr, Mod: "9", Now: t0, StartsAt: at}, "-# A note.")
	b59Plain(t, card)
	b59Rows(t, comps)
	post := TournamentText(tr, nil, nil, nil) + "\n" + ScheduleLine(tr, at)
	for _, want := range []string{"best of 3, grand final best of 5", "3 days", "one grand final", " mod decides when the time is up", "t most 16 players"} {
		if !strings.Contains(card, want) || !strings.Contains(post, want) {
			t.Errorf("%q in\n%s\n%s", want, card, post)
		}
	}
	for _, want := range []string{"more time from a mod: 2 days", "reminder with a ping", "no threads", "(by itself)"} {
		if !strings.Contains(card, want) || strings.Contains(post, want) {
			t.Errorf("%q in\n%s\n%s", want, card, post)
		}
	}
	if !strings.Contains(post, "until it starts") || strings.Contains(post, "a mod starts") {
		t.Error(post)
	}
	// The grand final is a best of 5, the other sets aren't.
	for br, want := range map[string]int{BracketWinners: 3, BracketFinal: 5, BracketReset: 5} {
		m := &TMatch{Bracket: br, Round: 1, A: "1", B: "2", State: TMPlayable, Deadline: at, PlayableAt: t0}
		if txt := PairingText(tr, m, nil); !strings.Contains(txt, fmt.Sprintf("· best of %d", want)) || !strings.Contains(txt, "or a mod decides the set.") {
			t.Error(br, txt)
		}
		if _, comps := SetCard(tr, m, "A", "B", "9", ""); len(comps[0].(discordgo.ActionsRow).Components) != Need(want) || !strings.Contains(fmt.Sprint(comps), "+2 days") {
			t.Error(br, comps)
		}
	}
	if s := StandingsOf(&Tournament{Format: FormatSwiss, Rules: TRules{Ties: TiesRating}}, []TPlayer{{ID: "a", Rating: 1000}, {ID: "b", Rating: 1100}, {ID: "c", Rating: 900}}, []*TMatch{
		{Key: 0, Bracket: BracketSwiss, Round: 1, A: "a", B: "b", State: TMDone, Winner: "a", Loser: "b", AWins: 2},
		{Key: 1, Bracket: BracketSwiss, Round: 2, A: "b", B: "c", State: TMDone, Winner: "b", Loser: "c", AWins: 2}}); s[0].ID != "b" {
		t.Error(s)
	}
}

func TestReminderSettings(t *testing.T) {
	m := &TMatch{State: TMPlayable, PlayableAt: t0, Deadline: t0.Add(48 * time.Hour)}
	at := func(r TRules, h int) int {
		return (&Tournament{Rules: r}).reminderStep(m, t0.Add(time.Duration(h)*time.Hour))
	}
	if at(TRules{}, 23) != 0 || at(TRules{}, 24) != 1 || at(TRules{}, 47) != 2 || at(TRules{Remind: RemindOff}, 47) != 0 || at(TRules{RemindHours: 6}, 41) != 1 || at(TRules{RemindHours: 6}, 42) != 2 {
		t.Fatal("steps")
	}
	if at(TRules{RemindHours: 72}, 1) != 0 || at(TRules{RemindHours: 72}, 24) != 2 { // longer than the set: not before half the time
		t.Fatal("a long lead")
	}
}

// Real database: starts by itself once, with check-in too; a full tournament; time-out by a mod; the ping; no threads.
func TestTournamentRulesPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	mod := member("9", testModRole)
	now := b.now()
	b.now = func() time.Time { return now }
	make8 := func(name string, f func(c *TConfSnap)) *Tournament {
		t.Helper()
		b.onInteraction(b.s, tCreate(b, testOff, mod, tConf(name, FormatDoubleElim, 3, f)))
		tr, _ := s.ActiveTournament(ctx, testOff)
		if tr == nil {
			t.Fatal(sent17(rd.take()))
		}
		return tr
	}
	tr := make8("Cup", func(c *TConfSnap) {
		c.StartsAt, c.RoundHours = now.Add(time.Hour), 10
		c.Rules = TRules{AutoStart: true, MaxPlayers: 2, TimeOut: TimeOutMods, Threads: ThreadsNone, Remind: RemindPing, RemindHours: 2, ExtraHours: 48}
	})
	if tr.Rules.MaxPlayers != 2 || !tr.Rules.AutoStart {
		t.Fatalf("%+v", tr.Rules)
	}
	_, _ = s.AddPlayer(ctx, tr.ID, "1002", 1000)
	join := func(id string) string {
		rd.take()
		b.onInteraction(b.s, button(testOff, member(id), fmt.Sprintf("x17:sj:%d", tr.ID)))
		return sent17(rd.take())
	}
	if out := join("1001"); !strings.Contains(out, "You're in **Cup**") || !strings.Contains(out, "Signed up (2 of 2)") || !strings.Contains(out, "· full") || strings.Contains(out, fmt.Sprintf("x17:sj:%d", tr.ID)) {
		t.Fatal(out)
	}
	if out := join("1003"); !strings.Contains(out, "**Cup** is full: 2 players.") {
		t.Fatal(out)
	}
	if out := join("1001"); !strings.Contains(out, "already in") {
		t.Fatal(out)
	}
	tick := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		rd.take()
		b.tournamentTick(ctx)
		return sent17(rd.take())
	}
	if out := tick(); strings.Contains(out, "started") {
		t.Fatal(out)
	}
	now = now.Add(time.Hour + time.Second)
	if out := tick(); !strings.Contains(out, "**Cup** started by itself with 2 players.") || strings.Contains(out, "should start now") || strings.Contains(out, "/threads") {
		t.Fatal(out)
	}
	ms, _ := s.TMatches(ctx, tr.ID)
	if ms[0].State != TMPlayable || ms[0].MsgChannel != "tch" {
		t.Fatalf("%+v", ms[0])
	}
	now = now.Add(8 * time.Hour)
	if out := tick(); !strings.Contains(out, "please play set 1 of **Cup**") || !strings.Contains(out, `"users":["`) {
		t.Fatal(out)
	}
	if out := tick(); strings.Contains(out, "please play") {
		t.Fatal("twice", out)
	}
	ms, _ = s.TMatches(ctx, tr.ID)
	ms[0].ReadyA = true
	_ = s.SaveTMatches(ctx, tr.ID, ms)
	now = now.Add(3 * time.Hour)
	if out := tick(); !strings.Contains(out, "ran out of time. Only <@"+ms[0].A+"> was ready.") || !strings.Contains(out, "x17:dt:") {
		t.Fatal(out)
	}
	if ms, _ = s.TMatches(ctx, tr.ID); ms[0].State != TMPlayable || !ms[0].Flagged {
		t.Fatalf("%+v", ms[0])
	}
	b.onInteraction(b.s, button(testOff, mod, fmt.Sprintf("x59:sx:%d:0:9", tr.ID)))
	if ms, _ = s.TMatches(ctx, tr.ID); !sameTime(ms[0].Deadline, now.Add(48*time.Hour)) || ms[0].MoreTime != 48 {
		t.Fatalf("%+v", ms[0])
	}
	// Undo the start: back in sign-ups, and it doesn't start again by itself.
	as, _ := s.RecentModActions(ctx, 10)
	for _, a := range as {
		if a.Kind == ActTState {
			b.onInteraction(b.s, button(testOff, mod, fmt.Sprintf("x57:uy:%d:9", a.ID)))
			break
		}
	}
	tick()
	if cur, _ := s.Tournament(ctx, tr.ID); cur.State != TStateSignup || cur.Rules != tr.Rules {
		t.Fatalf("%+v", cur)
	}
	b.onInteraction(b.s, button(testOff, mod, fmt.Sprintf("x17:tc:%d:9", tr.ID)))
	// With check-in it opens that much earlier; without enough players the mods hear why, once.
	tr = make8("Cup 2", func(c *TConfSnap) {
		c.StartsAt, c.CheckIn, c.Rules.AutoStart = now.Add(2*time.Hour), 30, true
	})
	now = now.Add(91 * time.Minute)
	if out := tick(); !strings.Contains(out, "**Cup 2** didn't start by itself with 0 players: it needs at least 2 players.") || !strings.Contains(out, "x57:go:tournament") {
		t.Fatal(out)
	}
	if out := tick(); strings.Contains(out, "didn't start") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, mod, fmt.Sprintf("x17:tc:%d:9", tr.ID)))
	tr = make8("Cup 3", func(c *TConfSnap) { c.Deadline, c.CheckIn, c.Rules.AutoStart = now.Add(time.Hour), 30, true })
	_, _ = s.AddPlayer(ctx, tr.ID, "1001", 1000)
	_, _ = s.AddPlayer(ctx, tr.ID, "1002", 1000)
	now = now.Add(61 * time.Minute)
	if out := tick(); !strings.Contains(out, "Check-in for **Cup 3** opened by itself.") || strings.Contains(out, "have closed") {
		t.Fatal(out)
	}
	if cur, _ := s.Tournament(ctx, tr.ID); cur.State != TStateCheckIn {
		t.Fatal(cur.State)
	}
}

// Another order for equal points and one grand final, changed on the card after the end: the champion follows, and Undo puts it back.
func TestRulesAfterTheEndPostgres(t *testing.T) {
	c := cup198(t, FormatDoubleElim)
	c.play(nil) // the player from the losers bracket won the first grand final
	end := results198(c.state())
	gf := (*TMatch)(nil)
	for _, m := range c.state().Ms {
		if m.Bracket == BracketFinal {
			gf = m
		}
	}
	conf := confOf(c.tr, time.Time{})
	conf.Rules.OneFinal = true
	key := c.b.b59.add(tDraft{Mod: "9", Guild: testOff, TID: c.tr.ID, Conf: conf, Started: true}, c.b.now())
	c.press(fmt.Sprintf("x59:dc:%d:9", key))
	if out := sent17(c.press(fmt.Sprintf("x59:dc:%d:9", key))); !strings.Contains(out, "second grand final: yes → no") || c.reload().Champion != gf.Winner {
		t.Fatal(out)
	}
	st := c.state()
	check198(t, "one grand final", st)
	if st.T.State != TStateFinished || st.T.Champion != gf.Winner || !st.T.Rules.OneFinal {
		t.Fatal(dump198(st))
	}
	c.undo()
	c.same("undone", end)
	if c.tr.Rules.OneFinal {
		t.Fatal("the rule stayed")
	}
}

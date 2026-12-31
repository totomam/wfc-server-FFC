package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// A result that can't change any more says so, or names what a mod can really do.
func TestRollbackHelp(t *testing.T) {
	none := func(int) bool { return false }
	ms := NewDoubleElim(4, false)
	ResolveDoubleElim(ms, []string{"1", "2", "3", "4"}, nil)
	next := Dependents(ms, 0)
	SetResult(ms[0], 2, 0, "play")
	SetResult(ms[1], 2, 0, "play")
	ResolveDoubleElim(ms, []string{"1", "2", "3", "4"}, nil)
	SetResult(ms[next[0]], 2, 0, "play")
	if ok, _ := CanRollback(ms, 0, false, none); ok {
		t.Fatal("a later set was played")
	}
	if s := RollbackHelp(ms, 0, false, none); !strings.Contains(s, "`/mod match cancel`") || !strings.Contains(s, keyList(next[:1])) {
		t.Error(s)
	}
	ms[next[0]].DecidedBy = DecidedNoShow
	if s := RollbackHelp(ms, 0, false, none); strings.Contains(s, "cancel") || !strings.Contains(s, "can't change any more") {
		t.Error(s)
	}
	if s := RollbackHelp(ms, 0, true, none); !strings.Contains(s, "The next round is already posted") {
		t.Error(s)
	}
}

// Players with the same rating are drawn, the same way each time for one tournament; the rating still goes first.
func TestSeedTies(t *testing.T) {
	var ps []TPlayer
	for k := range 12 {
		ps = append(ps, TPlayer{ID: fmt.Sprintf("%02d", k), Rating: 1000})
	}
	ps[7].Rating = 1100
	order := func(tr *Tournament, in []TPlayer) (out []string) {
		for _, p := range SeedPlayers(in, "elo", seedRand(tr)) {
			out = append(out, p.ID)
		}
		return
	}
	a, b := &Tournament{ID: 1, CreatedAt: t0}, &Tournament{ID: 2, CreatedAt: t0.Add(time.Hour)}
	first := order(a, ps)
	other := slices.Clone(ps)
	slices.Reverse(other)
	if first[0] != "07" || slices.IsSorted(first[1:]) || !slices.Equal(first, order(a, other)) || slices.Equal(first, order(b, ps)) {
		t.Fatal(first, order(b, ps))
	}
	// A full tie in the standings goes by the seed, not the id.
	if st := SwissStandings([]string{"9", "1", "5"}, nil, nil); st[0].ID != "9" || st[2].ID != "5" {
		t.Fatal(st)
	}
	if st := RoundRobinStandings([]string{"9", "1", "5"}, nil, nil); st[0].ID != "9" || st[2].ID != "5" {
		t.Fatal(st)
	}
}

func TestScheduleLine(t *testing.T) {
	at := time.Unix(2000000000, 0)
	tr := &Tournament{State: TStateSignup}
	if s := ScheduleLine(tr, time.Time{}); s != "Sign-ups are open until a mod starts it · no time limit per set." {
		t.Error(s)
	}
	tr.SignupDeadline, tr.RoundHours, tr.CheckInMinutes = at, 48, 30
	if s := ScheduleLine(tr, at.Add(time.Hour)); s != "Sign-ups close <t:2000000000:f> · starts <t:2000003600:f> · 30 minutes to check in before the start · 48 hours per set." {
		t.Error(s)
	}
	tr.SignupsOver = true
	if s := ScheduleLine(tr, time.Time{}); !strings.HasPrefix(s, "Sign-ups closed <t:2000000000:f> · then a mod starts it") {
		t.Error(s)
	}
}

// Small double eliminations have no lines about byes meeting byes, or about a second grand final nobody needs yet.
func TestSmallBracketLines(t *testing.T) {
	for n := 2; n <= 5; n++ {
		ids := []string{"a", "b", "c", "d", "e"}[:n]
		ms := NewDoubleElim(n, true)
		ResolveDoubleElim(ms, ids, nil)
		tr := &Tournament{Name: "Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateRunning}
		names := map[string]string{"a": "Ann", "b": "Bob", "c": "Cy", "d": "Di", "e": "Ed"}
		e := TournamentEmbed(tr, ms, nil, names, nil)
		all := TournamentText(tr, ms, nil, names) + TournamentGrid(tr, ms, nil, names, 0)
		for _, f := range e.Fields {
			all += f.Name + f.Value
		}
		for _, bad := range []string{"bye vs", "bye · bye", "vs bye", "(bye)        vs  ?", "reset"} {
			if strings.Contains(all, bad) {
				t.Errorf("%d players: %q in\n%s", n, bad, all)
			}
		}
		if !strings.Contains(all, "Grand final") {
			t.Error(all)
		}
	}
}

func TestPairingTexts197(t *testing.T) {
	tr := &Tournament{ID: 1, Name: "Cup", Format: FormatSwiss, BestOf: 3, State: TStateRunning}
	m := &TMatch{Key: 2, Bracket: BracketSwiss, Round: 1, A: "1", B: "2", State: TMPlayable, PlayableAt: t0}
	if s := PairingText(tr, m, nil); strings.Contains(s, "Select **Ready**") || !strings.Contains(s, "First to 2 battle wins") || !strings.Contains(s, "Only battles started after") {
		t.Error(s)
	}
	m.Deadline = t0.Add(time.Hour)
	if s := PairingText(tr, m, nil); !strings.Contains(s, "or a ready opponent wins the set") {
		t.Error(s)
	}
	m.AWins, m.BWins = 2, 2
	if s := PairingText(tr, m, nil); !strings.Contains(s, "The next win takes the set.") || strings.Contains(s, "ready opponent") {
		t.Error(s)
	}
	off := *tr
	off.State = TStateCancelled
	if s := PairingText(&off, m, nil); !strings.HasSuffix(s, "The tournament was cancelled. This set won't be played.") {
		t.Error(s)
	}
	m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, "1", "2", true, "deadline"
	if s := PairingText(tr, m, nil); !strings.Contains(s, "<@1> wins the set: time ran out") {
		t.Error(s)
	}
	// More time: never a first deadline.
	open := &TMatch{State: TMPlayable, PlayableAt: t0}
	if s := moreTimeLabel(tr, open); s != "" {
		t.Error(s)
	}
	quick := *tr
	quick.NoShowMinutes = 10
	if s := moreTimeLabel(&quick, open); s != "No Ready time" {
		t.Error(s)
	}
	undo := ModAction{Kind: ActTMoreTime, Before: &ActSnap{TSet: &TSetSnap{Key: 2}}, After: &ActSnap{TSet: &TSetSnap{Key: 2, MoreTime: 24}}}
	if s := UndoTournamentLine(undo); !strings.HasPrefix(s, "Set 3's Ready time counts again.") {
		t.Error(s)
	}
}

func TestWhenExampleAndExport(t *testing.T) {
	loc := nyLoc17(t)
	now := time.Date(2026, 12, 31, 22, 0, 0, 0, loc)
	if at, ok := ParseWhen(whenExample(now, loc), now, loc); !ok || !at.After(now) || whenExample(now, loc) != "2027-01-07 20:00" {
		t.Error(whenExample(now, loc))
	}
	tr := &Tournament{Name: "Winter_Cup", Format: FormatDoubleElim, BestOf: 1, State: TStateFinished, Champion: "1"}
	ms := NewDoubleElim(2, false)
	ResolveDoubleElim(ms, []string{"1", "2"}, nil)
	if s := exportGrid(tr, ms, nil, map[string]string{"1": "Ann_x", "2": "Bob"}); strings.ContainsAny(s, "\\<*`") || !strings.HasPrefix(s, "Winter_Cup · ") || !strings.Contains(s, "\nChampion: Ann_x\n") {
		t.Error(s)
	}
}

func TestFindErrorCodes3DS(t *testing.T) {
	known := func(c string) bool { _, _, ok := LookupErrorIn(ErrorTable, c); return ok }
	if got := FindErrorCodes("I get 003-2002, my code is 052110 123456, then 86420", known, 5); !slices.Equal(got, []string{"003-2002", "86420"}) {
		t.Error(got)
	}
}

// The tournament role keeps the name a server gave it, until the name in the config changes. A note for the mod queue is posted
// once when the mod log is the same channel.
func TestTournamentRoleNamePostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	tr := b17Start(t, b, rd, s, FormatSwiss)
	rd.take()
	name := b.cfg().TournamentRoleName()
	for _, c := range []struct {
		given string
		edits int
	}{{"Cup players", 0}, {name, 1}} {
		cfg := *b.cfg()
		cfg.TournamentRole = "Cup players" // the fake server's role is called "In tournament"
		b.cfgp.Store(&cfg)
		if err := s.SetMeta(ctx, "tournament_role_name:"+testOff, c.given); err != nil {
			t.Fatal(err)
		}
		if id := b.tournamentRole(ctx, tr, false); id != "role17" {
			t.Fatal(id)
		}
		if n := countCalls(rd.take(), "PATCH", "/roles/"); n != c.edits {
			t.Errorf("%q: %d renames", c.given, n)
		}
	}
	cfg := *b.cfg()
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[1].ModQueueChannel, cfg.Guilds[1].LogChannel = "mods", "mods"
	b.cfgp.Store(&cfg)
	b.reloadGuilds(ctx)
	rd.take()
	b.modQueueNote(ctx, testOff, "one note")
	if n := strings.Count(sent17(rd.take()), "one note"); n != 1 {
		t.Error(n)
	}
}

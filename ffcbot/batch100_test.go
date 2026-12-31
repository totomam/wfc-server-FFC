package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 100: no minute of a week gives a menu with the same time twice (Discord refuses it).
func TestWhenPresetsNoRepeats(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	for m, start := 0, time.Date(2026, 12, 21, 0, 0, 0, 0, loc); m < 7*24*60; m++ {
		seen := map[int64]string{}
		for _, p := range WhenPresets(start.Add(time.Duration(m)*time.Minute), loc) {
			if was, dup := seen[p.At.Unix()]; dup {
				t.Fatalf("%v: %q and %q", start.Add(time.Duration(m)*time.Minute), was, p.Label)
			}
			seen[p.At.Unix()] = p.Label
		}
	}
}

// A round robin isn't over while a set of an earlier round is open again.
func TestRoundRobinWaitsForReopenedSet(t *testing.T) {
	ms := NewRoundRobin([]string{"a", "b", "c", "d"})
	for _, m := range ms {
		m.State, m.Winner, m.Loser = TMDone, m.A, m.B
	}
	last := RoundRobinRounds(ms)
	if _, over := AdvanceRoundRobin(ms, last, nil, 4); !over {
		t.Fatal("all played, not over")
	}
	ms[0].State, ms[0].Winner, ms[0].Loser = TMPlayable, "", ""
	if _, over := AdvanceRoundRobin(ms, last, nil, 4); over {
		t.Fatal("over with an open set")
	}
	if open, _ := NextRoundOpen(&Tournament{Format: FormatRoundRobin, Round: last}, ms); open != "#1" {
		t.Fatalf("open sets %q", open)
	}
}

func TestWithoutSignup(t *testing.T) {
	rows := withoutSignup(SignupButtons(&Tournament{ID: 7, State: TStateSignup}))
	var labels []string
	for _, c := range rows[0].(discordgo.ActionsRow).Components {
		labels = append(labels, c.(discordgo.Button).Label)
	}
	if got := strings.Join(labels, ","); strings.Contains(got, "Sign up") || !strings.Contains(got, "Leave") {
		t.Fatal(got)
	}
}

// A lock that stays taken ends the process; one that is only busy doesn't.
func TestWatchLock(t *testing.T) {
	exits := make(chan struct{}, 1)
	old := lockExit
	lockExit = func() { exits <- struct{}{} }
	b := &Bot{}
	b.mu.Lock()
	time.AfterFunc(50*time.Millisecond, b.mu.Unlock)
	done := make(chan struct{})
	go func() { b.watchLock(400 * time.Millisecond); close(done) }()
	select {
	case <-exits:
		t.Fatal("restarted for a short wait")
	case <-time.After(300 * time.Millisecond):
	}
	b.mu.Lock()
	select {
	case <-exits:
	case <-time.After(3 * time.Second):
		t.Fatal("a stuck lock went unnoticed")
	}
	<-done
	b.mu.Unlock()
	lockExit = old
}

// cup100 plays a 4-player double elimination to its end; report makes a session for a set, changed runs a change of it.
type cup100 struct {
	t   *testing.T
	b   *Bot
	rd  *routeDiscord17c
	s   *Store
	tr  *Tournament
	id  int64
	fin *Match // the session that decided the final set
}

func (c *cup100) reload() *Tournament {
	c.tr, _ = c.s.Tournament(context.Background(), c.tr.ID)
	return c.tr
}

func (c *cup100) report(set *TMatch, state, out string, ago time.Duration) *Match {
	c.t.Helper()
	ctx := context.Background()
	c.id++
	m := &Match{ID: c.id, A: set.A, B: set.B, APID: 5, BPID: 6, StartedAt: time.Now().Add(-ago), EndedAt: time.Now().Add(-ago + 10*time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: state, Outcome: out}
	if _, err := c.s.InsertMatch(ctx, m); err != nil {
		c.t.Fatal(err)
	}
	if err := c.s.SaveReport(ctx, m); err != nil {
		c.t.Fatal(err)
	}
	if err := c.s.SetMatchTournament(ctx, m.ID, c.tr.ID, set.Key, false); err != nil {
		c.t.Fatal(err)
	}
	m.TID, m.TKey = c.tr.ID, set.Key
	return m
}

func (c *cup100) changed(m *Match, byMod bool) string {
	c.t.Helper()
	c.rd.take()
	if err := c.s.SaveReport(context.Background(), m); err != nil {
		c.t.Fatal(err)
	}
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	c.b.onTournamentSession(context.Background(), m, byMod)
	return sent17(c.rd.take())
}

func (c *cup100) play(beforeFinal func(set *TMatch)) {
	c.t.Helper()
	for n := 0; n < 12 && c.reload().State == TStateRunning; n++ {
		ms, _ := c.s.TMatches(context.Background(), c.tr.ID)
		open := 0
		var next *TMatch
		for _, m := range ms {
			if m.State != TMDone && !m.NotNeeded {
				open++
			}
			if m.State == TMPlayable && next == nil {
				next = m
			}
		}
		if next == nil {
			break
		}
		if open <= 2 && beforeFinal != nil {
			beforeFinal(next)
		}
		out := sc(2, 0, 0)
		if next.Bracket == BracketFinal { // the losers-bracket player wins it, so the second grand final is the last set
			out = sc(0, 2, 0)
		}
		c.fin = c.report(next, StateFinal, out, time.Hour)
		c.changed(c.fin, false)
	}
	if c.reload().State != TStateFinished || c.tr.Champion == "" {
		c.t.Fatalf("%s %q", c.tr.State, c.tr.Champion)
	}
}

func newCup100(t *testing.T) *cup100 {
	b, rd, _, s := b17cBot(t)
	return &cup100{t: t, b: b, rd: rd, s: s, tr: b17Start(t, b, rd, s, FormatDoubleElim), id: 8100}
}

// flip turns the deciding session around: the other player of the final won.
func (c *cup100) flip() (other string) {
	if c.fin.Report.Outcome == sc(2, 0, 0) {
		c.fin.Report.Outcome = sc(0, 2, 0)
		return c.fin.B
	}
	c.fin.Report.Outcome = sc(2, 0, 0)
	return c.fin.A
}

// A mod's correction changes the champion at any time after the end (owner 2026-12-31; it was 24 hours).
func TestChampionCorrectionPostgres(t *testing.T) {
	c := newCup100(t)
	c.play(nil)
	champion, ended := c.tr.Champion, c.tr.FinishedAt
	if out := c.changed(c.fin, true); c.reload().Champion != champion || !c.tr.FinishedAt.Equal(ended) || strings.Contains(out, "wins **") || strings.Contains(out, "Correction") {
		t.Fatalf("nothing changed, but: %s %s\n%s", c.tr.State, c.tr.Champion, out)
	}
	other := c.flip()
	out := c.changed(c.fin, true)
	if c.reload().State != TStateFinished || c.tr.Champion != other || !c.tr.FinishedAt.Equal(ended) || !strings.Contains(out, "Correction") {
		t.Fatalf("%s champion %s, want %s\n%s", c.tr.State, c.tr.Champion, other, out)
	}
	c.tr.FinishedAt = time.Now().Add(-25 * time.Hour)
	if err := c.s.SaveTournament(context.Background(), c.tr); err != nil {
		t.Fatal(err)
	}
	other = c.flip()
	c.changed(c.fin, true)
	if c.reload().State != TStateFinished || c.tr.Champion != other { // batch 198: any time
		t.Fatalf("not corrected after 24 hours: %s %s", c.tr.State, c.tr.Champion)
	}
}

// A report that comes in after the end changes nothing; the mods are told (builder's review of v1).
func TestLateReportKeepsChampionPostgres(t *testing.T) {
	c := newCup100(t)
	var early *Match
	c.play(func(set *TMatch) { early = c.report(set, StateWaiting, "", 3*time.Hour) })
	champion := c.tr.Champion
	early.Report.State, early.Report.FinalBy, early.Report.Outcome = StateFinal, "timeout", sc(2, 0, 0)
	if champion == early.A {
		early.Report.Outcome = sc(0, 2, 0)
	}
	out := c.changed(early, false)
	if c.reload().State != TStateFinished || c.tr.Champion != champion || strings.Contains(out, "Correction") {
		t.Fatalf("a late report made it %s %s\n%s", c.tr.State, c.tr.Champion, out)
	}
	if !strings.Contains(out, "came in after the tournament ended") {
		t.Fatal("the mods were not told:", out)
	}
}

// A final that is cancelled and restored doesn't congratulate again or start the 24 hours again, also after a restart.
func TestReopenedFinalKeepsItsEndPostgres(t *testing.T) {
	c := newCup100(t)
	c.play(nil)
	champion, ended := c.tr.Champion, c.tr.FinishedAt
	c.fin.Report.State = StateVoid
	c.changed(c.fin, true)
	if c.reload().State != TStateRunning || c.tr.Champion != "" {
		t.Fatalf("cancelled final: %s %q", c.tr.State, c.tr.Champion)
	}
	c.fin.Report.State = StateFinal
	out := c.changed(c.fin, true)
	if c.reload().State != TStateFinished || c.tr.Champion != champion || !c.tr.FinishedAt.Equal(ended) || strings.Contains(out, "Congratulations") {
		t.Fatalf("restored final: %s %s ended %v, was %v\n%s", c.tr.State, c.tr.Champion, c.tr.FinishedAt, ended, out)
	}
}

// Correcting an older tournament leaves the role with the champion of a newer one (builder's review of v1).
func TestCorrectionLeavesNewerChampionPostgres(t *testing.T) {
	c := newCup100(t)
	c.play(nil)
	ctx := context.Background()
	nt := &Tournament{GuildID: c.tr.GuildID, Name: "Newer Cup", Format: FormatDoubleElim, BestOf: 3, CreatedBy: "9"}
	if err := c.s.CreateTournament(ctx, nt); err != nil {
		t.Fatal(err)
	}
	nt.State, nt.Champion, nt.FinishedAt = TStateFinished, "1999", c.tr.FinishedAt.Add(time.Minute)
	if err := c.s.SaveTournament(ctx, nt); err != nil {
		t.Fatal(err)
	}
	other := c.flip()
	c.rd.take()
	if err := c.s.SaveReport(ctx, c.fin); err != nil {
		t.Fatal(err)
	}
	c.b.mu.Lock()
	c.b.onTournamentSession(ctx, c.fin, true)
	c.b.mu.Unlock()
	calls := c.rd.take()
	if c.reload().Champion != other || !strings.Contains(sent17(calls), "Correction") {
		t.Fatalf("champion %s, want %s\n%s", c.tr.Champion, other, sent17(calls))
	}
	if gs := c.b.guildSettings(c.tr.GuildID); gs.ChampionHolder == other {
		t.Fatal("the role moved to the older tournament's champion")
	}
}

// A deleted or moved account is also changed in the saved end, so nobody "becomes" champion by it (builder's review of v2).
func TestSavedChampionFollowsAccountPostgres(t *testing.T) {
	for _, forget := range []bool{true, false} {
		c := newCup100(t)
		c.play(nil)
		ctx := context.Background()
		champion, to := c.tr.Champion, "1998"
		if forget {
			to = NewTombstone()
		}
		at := c.b.firstFinish(ctx, c.tr.ID).at
		if err := c.s.RewriteMember(ctx, champion, to, forget); err != nil {
			t.Fatal(err)
		}
		if f := c.b.firstFinish(ctx, c.tr.ID); f == nil || f.champion != to || !f.at.Equal(at) {
			t.Fatalf("forget %v: %+v, want %s", forget, f, to)
		}
		var left int
		if err := c.s.pool.QueryRow(ctx, `SELECT count(*) FROM meta WHERE position($1 in value) > 0 AND starts_with(key, $2)`, "|"+champion, finishPrefix).Scan(&left); err != nil || left != 0 {
			t.Fatalf("forget %v: %d rows still name the account (%v)", forget, left, err)
		}
		m, err := c.s.Match(ctx, c.fin.ID)
		if err != nil || m == nil {
			t.Fatal(err)
		}
		if out := c.changed(m, true); c.reload().Champion != to || strings.Contains(out, "Correction") || strings.Contains(out, "Congratulations") {
			t.Fatalf("forget %v: champion %s, want %s\n%s", forget, c.tr.Champion, to, out)
		}
	}
}

// A tournament that ended before its end was saved is corrected like any other (builder's review of v2).
func TestCorrectionWithoutSavedEndPostgres(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		c := newCup100(t)
		c.play(nil)
		ended := c.tr.FinishedAt
		if _, err := c.s.pool.Exec(context.Background(), `DELETE FROM meta WHERE key = $1`, finishKey(c.tr.ID)); err != nil {
			t.Fatal(err)
		}
		if reopen { // the final is cancelled first and decided later
			c.fin.Report.State = StateVoid
			c.changed(c.fin, true)
			c.fin.Report.State = StateFinal
		}
		other := c.flip()
		out := c.changed(c.fin, true)
		if c.reload().Champion != other || !c.tr.FinishedAt.Equal(ended) || strings.Contains(out, "Congratulations") || !strings.Contains(out, "Correction") {
			t.Fatalf("reopen %v: %s, want %s, ended %v, was %v\n%s", reopen, c.tr.Champion, other, c.tr.FinishedAt, ended, out)
		}
	}
}

func openKeys(ms []*TMatch) (out string) {
	for _, m := range ms {
		if m.State == TMPlayable {
			out += fmt.Sprint(m.Key, " ")
		}
	}
	return out
}

// The mods are told once when sign-ups close, and the post loses its Sign up button.
func TestSignupsClosedPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	b.onInteraction(b.s, slash(testOff, member("9", testModRole), "tournament-admin", subOpt("create", strOpt("name", "Winter Cup"), strOpt("format", FormatDoubleElim), intOpt("best_of", 3))))
	tr, err := s.ActiveTournament(ctx, testOff)
	if err != nil || tr == nil {
		t.Fatal(err)
	}
	tr.SignupDeadline = time.Now().Add(time.Hour)
	if err := s.UpdateTournamentSettings(ctx, tr); err != nil {
		t.Fatal(err)
	}
	rd.take()
	b.signupsClosed(ctx)
	if out := sent17(rd.take()); strings.Contains(out, "have closed") {
		t.Fatal("too early", out)
	}
	tr.SignupDeadline = time.Now().Add(-time.Minute)
	if err := s.UpdateTournamentSettings(ctx, tr); err != nil {
		t.Fatal(err)
	}
	b.signupsClosed(ctx)
	out := sent17(rd.take())
	if !strings.Contains(out, "Sign-ups for **Winter Cup** have closed with 0 players") || strings.Contains(out, `"label":"Sign up"`) {
		t.Fatal(out)
	}
	b.signupsClosed(ctx)
	if out := sent17(rd.take()); out != "" && strings.Contains(out, "have closed") {
		t.Fatal("told twice", out)
	}
}

// A mod's "one player" mark survives forget_me (owner 2026-12-22); a transfer still moves it.
func TestSamePersonSurvivesForgetPostgres(t *testing.T) {
	_, _, _, s := b17cBot(t)
	ctx := context.Background()
	if _, err := s.MarkSamePerson(ctx, "661", "662", "777", time.Now()); err != nil {
		t.Fatal(err)
	}
	defer s.pool.Exec(ctx, `DELETE FROM rating_same_person WHERE a IN ('661','662','663') OR b IN ('661','662','663')`) //nolint:errcheck
	if err := s.RewriteMember(ctx, "661", NewTombstone(), true); err != nil {
		t.Fatal(err)
	}
	if sp, _ := s.SamePersonPairs(ctx); !sp[pairKey("661", "662")] {
		t.Fatal("the mark is gone")
	}
	if err := s.RewriteMember(ctx, "661", "663", false); err != nil {
		t.Fatal(err)
	}
	if sp, _ := s.SamePersonPairs(ctx); sp[pairKey("661", "662")] || !sp[pairKey("662", "663")] {
		t.Fatal("not moved by a transfer")
	}
}

// A banned game can't be unlinked by its player.
func TestBannedGameStaysLinked(t *testing.T) {
	if got := (&Bot{}).unlinkProfile(context.Background(), "1", &Profile{ProfileID: 5, Banned: true}, 1); got != BannedUnlinkText {
		t.Fatal(got)
	}
}

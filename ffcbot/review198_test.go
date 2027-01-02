package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Batch 198, after the review of results, contests and ratings.

// An answer counts only for the contest its button was shown with.
func TestContestAnswerOnlyForTheOneShownPostgres(t *testing.T) {
	b, fd, s, serve, _ := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9001, 1, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	press := func(user, id string) string {
		b.onInteraction(b.s, privatePress(member(user), "card", id))
		return b55Calls(fd.take())
	}
	get := func() Report {
		m, err := s.Match(ctx, 9003)
		if err != nil {
			t.Fatal(err)
		}
		return m.Report
	}
	b.startContest(9003, ClaimB, "s1-2-0")
	if out := press("111", "ux:ans:9003"); !strings.Contains(out, "rep:9003:cyes0") {
		t.Fatal(out)
	}
	press("222", "rep:9003:cno0")
	b.startContest(9003, ClaimB, "s0-3-0")
	was := get()
	for _, id := range []string{"rep:9003:cyes0", "rep:9003:cno0", "rep:9003:cyes"} { // the card from before
		out := press("111", id)
		if get() != was || !strings.Contains(out, "Nothing was saved") || !strings.Contains(out, "0–3") || !strings.Contains(out, "rep:9003:cyes1") {
			t.Fatalf("%s: %+v %s", id, get(), out)
		}
	}
	// The one who contests presses an old Take it back: the newer contest stays, with its own button.
	if out := press("222", "rep:9003:cno0"); get() != was || !strings.Contains(out, "Take it back") || !strings.Contains(out, "rep:9003:cno1") {
		t.Fatal(out)
	}
	if out := press("111", "rep:9003:cyes1"); !strings.Contains(out, "The result was changed") || get().Outcome != "s0-3-0" {
		t.Fatal(out)
	}
	// An old Take it back is no answer to the other player's contest.
	b.startContest(9001, ClaimA, "s0-1-0")
	press("111", "rep:9001:cno0")
	b.startContest(9001, ClaimB, "s0-2-0")
	press("111", "rep:9001:cno0")
	if m, _ := s.Match(ctx, 9001); !m.Report.ContestOpen() || m.Report.ContestBy != "222" {
		t.Fatalf("%+v", m.Report)
	}
	for _, id := range []string{"rep:9001:cyesx", "rep:9001:cno-1"} {
		if out := press("111", id); !strings.Contains(out, StaleButtonText) {
			t.Fatal(id, out)
		}
	}
}

// contestedRated: a rated match of 111 and 222 whose contest is with the mods.
func contestedRated(t *testing.T, b *Bot, s *Store, id int64) *Match {
	t.Helper()
	ctx := context.Background()
	b57Final(t, b, s, id, "111", "222", sc(2, 1, 0))
	m, err := s.Match(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	m.Report.FinalBy, m.Report.FinalAt = FinalByServer, b.now()
	if !m.Report.Contest(ClaimB, "222", sc(1, 2, 0), b.now()) || !m.Report.ContestToMods(ContestNo, b.now()) {
		t.Fatalf("%+v", m.Report)
	}
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	b.replay(ctx)
	if m, _ = s.Match(ctx, id); !m.Rated || !m.Frozen {
		t.Fatalf("a contested match counts: %+v", m)
	}
	return m
}

// Undo of a decision on a contest: the preview says what happens, and the match is rated as it was, also when the pair used up its
// day in between.
func TestUndoContestDecisionPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	contestedRated(t, b, s, 5801)
	if out, undo := b.applySetScore(testMod, testMain, true, 5801, ClaimDNF); undo == 0 {
		t.Fatal(out)
	}
	a := lastAction(t, s)
	for k := int64(0); k < PairDailyRated; k++ {
		b57Final(t, b, s, 5802+k, "111", "222", sc(1, 0, 0))
	}
	ratings := func() (out [2]int) {
		rs, err := s.Ratings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return [2]int{Shown(rs["111"].Rating), Shown(rs["222"].Rating)}
	}
	before := ratings()
	fd.take()
	b.onInteraction(b.s, button(testMain, member(testMod, testModRole), fmt.Sprintf("x57:u:%d", a.ID)))
	preview := sent17(fd.take())
	if msg := b.undoDo(b.guild(testMain), testMod, a.ID); !strings.HasPrefix(msg, "Undone.") {
		t.Fatal(msg)
	}
	m, _ := s.Match(ctx, 5801)
	if !m.Report.Contested() || !m.Rated || m.Capped || !m.Frozen {
		t.Fatalf("not as it was: %+v", m)
	}
	after := ratings()
	if after == before {
		t.Fatal("the test needs a change")
	}
	if want := fmt.Sprintf("<@111> %d→%d, <@222> %d→%d", before[0], after[0], before[1], after[1]); !strings.Contains(preview, want) &&
		!strings.Contains(preview, fmt.Sprintf("<@222> %d→%d, <@111> %d→%d", before[1], after[1], before[0], after[0])) {
		t.Fatalf("want %s in %s", want, preview)
	}
}

// "Take out their recent matches" takes a contested one too, and Undo puts it back.
func TestVoidPairTakesContestedPostgres(t *testing.T) {
	b, _, _, s := b57Bot(t)
	ctx := context.Background()
	contestedRated(t, b, s, 5811)
	b57Final(t, b, s, 5812, "222", "111", sc(1, 0, 0))
	b57Final(t, b, s, 5813, "111", "333", sc(1, 0, 0))
	ms, err := b.pairVoidable(ctx, "111", "222")
	if err != nil || len(ms) != 2 || ms[0].ID != 5811 || ms[1].ID != 5812 {
		t.Fatal(ms, err)
	}
	if out, _ := b.applyVoidPair(testMod, testMain, true, "111", "222"); !strings.Contains(out, "Took out 2 matches") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 5811); m.Report.Outcome != ClaimDNF || m.Rated {
		t.Fatalf("%+v", m)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, lastAction(t, s).ID); !strings.HasPrefix(msg, "Undone.") {
		t.Fatal(msg)
	}
	if m, _ := s.Match(ctx, 5811); !m.Report.Contested() || !m.Rated {
		t.Fatalf("%+v", m)
	}
}

// watchPosts calls edit before every post edit reaches the fake Discord.
type watchPosts struct {
	http.RoundTripper
	edit func(path string)
}

func (w watchPosts) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPatch {
		w.edit(r.URL.Path)
	}
	return w.RoundTripper.RoundTrip(r)
}

// The set has its result before other matches' posts are edited; what a stop left behind is counted at the start, once.
func TestSetResultSurvivesAStopPostgres(t *testing.T) {
	c := newCup100(t)
	ctx := context.Background()
	open := func() *TMatch {
		for _, m := range c.state().Ms {
			if m.State == TMPlayable {
				return m
			}
		}
		t.Fatal("no open set")
		return nil
	}
	set := open()
	// Another match of the same player, later, so its numbers follow the set's match.
	other := &Match{ID: 8001, A: set.A, B: "777", StartedAt: time.Now().Add(-30 * time.Minute), EndedAt: time.Now().Add(-20 * time.Minute), DurationS: 600}
	other.Report = Report{EndedAt: other.EndedAt, State: StateFinal, Outcome: sc(1, 0, 0), FinalBy: "players", FinalAt: time.Now()}
	if _, err := c.s.InsertMatch(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := c.s.SaveReport(ctx, other); err != nil {
		t.Fatal(err)
	}
	_ = c.s.AddPost(ctx, Post{MatchID: 8001, GuildID: testOff, Kind: "battle", ChannelID: "offb", MessageID: "other"})
	c.b.replay(ctx)
	m := c.report(set, StateFinal, sc(2, 0, 0), time.Hour)
	if err := c.s.SetMatchTournament(ctx, m.ID, c.tr.ID, set.Key, true); err != nil { // rated
		t.Fatal(err)
	}
	m, _ = c.s.Match(ctx, m.ID)
	var states []string
	rt := c.b.s.Client.Transport
	c.b.s.Client.Transport = watchPosts{rt, func(path string) {
		if strings.HasSuffix(path, "/messages/other") {
			ms, _ := c.s.TMatches(ctx, c.tr.ID)
			states = append(states, ms[set.Key].State)
		}
	}}
	c.b.mu.Lock()
	c.b.afterChange(ctx, m, StatePending)
	c.b.mu.Unlock()
	c.b.s.Client.Transport = rt
	if !slices.Equal(states, []string{TMDone}) {
		t.Fatal("the set when the other post was edited:", states)
	}

	// Stopped after the match was saved: the set doesn't know it.
	set = open()
	c.report(set, StateFinal, sc(2, 1, 0), time.Hour)
	c.rd.take()
	c.b.recountOpenSets()
	if got := c.state().Ms[set.Key]; got.State != TMDone || got.Winner != set.A || got.AWins != 2 || got.BWins != 1 {
		t.Fatalf("%+v", got)
	}
	// Part of a set, and nothing to count: no message twice.
	set = open()
	c.report(set, StateFinal, sc(1, 0, 0), time.Hour)
	c.b.recountOpenSets()
	if got := c.state().Ms[set.Key]; got.State != TMPlayable || got.AWins != 1 {
		t.Fatalf("%+v", got)
	}
	c.rd.take()
	c.b.recountOpenSets()
	if out := sent17(c.rd.take()); strings.Contains(out, "/messages") {
		t.Fatal(out)
	}
}

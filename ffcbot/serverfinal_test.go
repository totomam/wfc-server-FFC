package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func finalsMode(b *Bot, mode string) {
	c := *b.cfg()
	c.ServerFinals = mode
	b.cfgp.Store(&c)
}

func TestServerFinalReport(t *testing.T) {
	r := Report{EndedAt: t0, State: StatePending}
	if r.ServerFinal("x", t0) || !r.ServerFinal("s2-0-0", t0) || r.State != StateFinal || r.FinalBy != FinalByServer || r.ServerFinal("s2-1-0", t0) {
		t.Errorf("%+v", r)
	}
	r = Report{EndedAt: t0, State: StatePending}
	r.Answer(ClaimA, "s1-0-0", t0)
	if r.ServerFinal("s2-0-0", t0.Add(ReportWindow)) || r.FinalBy != "timeout" { // the one answer counted first
		t.Errorf("%+v", r)
	}
	c := &Config{Batch177: Batch177{ServerFinals: "maybe"}}
	if len(c.validateBatch177()) != 1 {
		t.Error("a wrong server_finals is accepted")
	}
}

// Knockouts only: final without a press. An answer that fits agrees; any other one, a give-up or an unclear battle leaves the
// match open.
func TestServerFinalPostgres(t *testing.T) {
	for _, c := range []struct {
		name, mode, answer string
		games              []string
		want               string // the outcome, "" = still open
	}{
		{"clear", "on", "", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 6, "ko", "02:15"), result(3, 9003, 3, 5, 6, 5, "ko", "02:15")}, "s2-1-0"},
		{"off", "off", "", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15")}, ""},
		{"nothing proven yet", "", "", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15")}, ""},
		{"same answer", "on", "s1-0-0", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15")}, "s1-0-0"},
		{"I won", "on", "s1-0-0/B", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 5, "ko", "02:15")}, "s2-0-0"},
		{"another answer", "on", "s0-2-0", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15")}, ""},
		{"didn't finish", "on", ClaimDNF, []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15")}, ""},
		{"a give-up", "on", "", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 5, "giveup", "02:15")}, ""},
		{"unclear", "on", "", []string{result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 0, "incomplete", "02:15")}, ""},
		{"a timeout", "on", "", []string{result(1, 9003, 1, 5, 6, 5, "timeout", "02:15")}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, fd, s, serve, now := serverResultsBot(t)
			ctx := context.Background()
			finalsMode(b, c.mode)
			m, err := s.Match(ctx, 9003)
			if err != nil {
				t.Fatal(err)
			}
			if c.answer != "" {
				m.Report.Answer(ClaimA, c.answer, now.Add(-time.Hour))
				if err := s.SaveReport(ctx, m); err != nil {
					t.Fatal(err)
				}
			}
			serve(c.games...)
			b.pollBattles()
			b.pollServerResults()
			fd.take()
			if m, err = s.Match(ctx, 9003); err != nil {
				t.Fatal(err)
			}
			if c.want == "" {
				if !m.Report.Open() {
					t.Fatalf("%+v", m.Report)
				}
				return
			}
			if m.Report.State != StateFinal || m.Report.Outcome != c.want || m.Report.FinalBy != FinalByServer || !m.Rated {
				t.Fatalf("%+v rated %v", m.Report, m.Rated)
			}
			if n, _ := s.EventCounts(ctx, time.Now().Add(-time.Minute)); n[EventServerFinal] != 1 || n[EventFinal] != 1 {
				t.Error(n)
			}
			if _, card := BattlePost(m, "Nate", "Tyra"); card == nil || !strings.Contains(card.Description, "Score from the game server.") {
				t.Error(card)
			}
			// One more battle of the same session: the score follows.
			serve(result(8, 9003, 8, 5, 6, 5, "ko", "02:20"))
			b.pollServerResults()
			sc, _ := ParseClaim(c.want)
			sc.A++
			if m, err = s.Match(ctx, 9003); err != nil || m.Report.Outcome != sc.Claim() || m.Report.FinalBy != FinalByServer {
				t.Errorf("later battle: %+v %v", m.Report, err)
			}
		})
	}
}

// "auto": ten decided matches with the server's score and none with another one. Its own finals don't count for it.
func TestServerFinalsAutoPostgres(t *testing.T) {
	b, _, s, _, now := serverResultsBot(t)
	ctx := context.Background()
	add := func(id int64, by, outcome, check string) {
		t.Helper()
		m := &Match{ID: id, A: "111", B: "222", APID: 5, BPID: 6, StartedAt: now.Add(-time.Hour), EndedAt: *now, DurationS: 900}
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
		m.Report = Report{State: StateFinal, Outcome: outcome, FinalBy: by, FinalAt: *now}
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
		m.ServerSaw = "2-0-0-0-0-0"
		if err := s.SetServerCheck(ctx, m, check); err != nil {
			t.Fatal(err)
		}
	}
	for k := range 9 {
		add(int64(100+k), "players", "s2-0-0", "agree")
	}
	for k := range 5 {
		add(int64(200+k), FinalByServer, "s2-0-0", "agree")
		add(int64(300+k), "players", "s2-0-0", "none")
	}
	if b.serverFinalsOn(ctx) {
		t.Fatal("on with 9")
	}
	add(110, "timeout", "s2-0-0", "agree")
	if !b.serverFinalsOn(ctx) {
		t.Fatal("not on with 10")
	}
	add(400, "players", "s0-2-0", "differ")
	if b.serverFinalsOn(ctx) {
		t.Fatal("on after a different one")
	}
	if finalsMode(b, ServerFinalsOn); !b.serverFinalsOn(ctx) {
		t.Fatal("the config doesn't decide")
	}
	finalsMode(b, ServerFinalsAuto)
	m, _ := s.Match(ctx, 400)
	m.ServerSaw = "2-0-0-0-0-0"
	m.Report.SetScore("s2-0-0", "9", *now) // a mod decides: the server was right
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := s.SetServerCheck(ctx, m, "agree"); err != nil {
		t.Fatal(err)
	}
	if !b.serverFinalsOn(ctx) {
		t.Fatal("not on after the mod's decision")
	}
	if _, err := s.pool.Exec(ctx, `UPDATE matches SET state = 'void', disputed_by = '111', server_shown = '2-0-0-0-0-0' WHERE id = 200`); err != nil {
		t.Fatal(err)
	}
	if b.serverFinalsOn(ctx) {
		t.Fatal("on after a contested one was cancelled")
	}
}

// "That's wrong": either player, within 24 hours, once. The mods get it with what the server saw; the rating and the XP stay
// until a mod decides, and follow the decision.
func TestContestServerScorePostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	if err := s.AddPost(ctx, Post{MatchID: 9003, GuildID: testMain, Kind: "battle", ChannelID: "70", MessageID: "80"}); err != nil {
		t.Fatal(err)
	}
	get := func() *Match {
		t.Helper()
		m, err := s.Match(ctx, 9003)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	xp := func() int {
		t.Helper()
		x, err := s.RatedSessionXP(ctx, time.Time{}, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return x["111"]
	}
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	if out := sent17(fd.take()); !strings.Contains(out, "Select **That's wrong** by") || !strings.Contains(out, `"label":"That's wrong"`) || !strings.Contains(out, "rep:9003:dispute") {
		t.Fatal(out)
	}
	first, firstXP := get(), xp()
	press := func(user, id string) string {
		b.onInteraction(b.s, button(testMain, member(user), id))
		return sent17(fd.take())
	}
	if out := press("333", "rep:9003:dispute"); !strings.Contains(out, "This isn't your match") {
		t.Fatal(out)
	}
	if out := press("222", "rep:9003:dispute"); !strings.Contains(out, "The game server score stays until they decide") || get().Report.State != StateFinal {
		t.Fatal(out)
	}
	b.onInteraction(b.s, b31Prompt(testMain, member("222"), "rep:9003:disputeok"))
	out := sent17(fd.take())
	m := get()
	if !strings.Contains(out, "Sent to the mods.") || !strings.Contains(out, "says the game server score is wrong: waiting for a mod") {
		t.Fatal(out)
	}
	if n, err := s.EventCounts(ctx, time.Time{}); err != nil || n[EventDisputed] != 1 {
		t.Fatal("counted twice:", n, err)
	}
	if q := ModQueueText(m); !strings.Contains(q, "• The game server score: <@111> 2–0 <@222>") || !strings.Contains(q, "<@222> says it's wrong.") ||
		!strings.Contains(q, "The game server saw <@111> 2–0 <@222>") || !strings.Contains(q, "Is the game server score right?") {
		t.Fatal(q)
	}
	if !m.Report.Contested() || m.Report.DisputedBy != "222" || !m.Rated || m.DeltaA != first.DeltaA || m.AfterA != first.AfterA || xp() != firstXP || firstXP == 0 {
		t.Fatalf("contested: %+v rated %v %d xp %d/%d", m.Report, m.Rated, m.DeltaA, xp(), firstXP)
	}
	b.mu.Lock()
	b.replay(ctx)
	b.mu.Unlock()
	if m := get(); !m.Rated || m.DeltaA != first.DeltaA {
		t.Fatal("a replay took the rating away")
	}
	for _, u := range []string{"111", "222"} { // once
		if out := press(u, "rep:9003:dispute"); !strings.Contains(out, "The mods already have this match") {
			t.Fatal(out)
		}
	}
	// A mod keeps it: the same numbers, and no button any more.
	g := b.guild(testMain)
	if _, msg := b.settleDispute(g, "9", 9003, ClaimA); msg != "" {
		t.Fatal(msg)
	}
	if m := get(); m.Report.State != StateFinal || m.Report.FinalBy != "mod:9" || m.Report.Outcome != "s2-0-0" || m.DeltaA != first.DeltaA || len(BattleButtons(m, "a", "b")) != 0 {
		t.Fatalf("kept: %+v", m.Report)
	}
	if out := press("111", "rep:9003:dispute"); !strings.Contains(out, "A mod already decided this match.") {
		t.Fatal(out)
	}
}

// A mod corrects a contested score, or cancels the match: the rating follows, and "auto" stops.
func TestContestDecidedPostgres(t *testing.T) {
	for _, void := range []bool{false, true} {
		b, fd, s, serve, now := serverResultsBot(t)
		ctx := context.Background()
		finalsMode(b, "on")
		serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"))
		b.pollBattles()
		b.pollServerResults()
		b.onInteraction(b.s, b31Prompt(testMain, member("222"), "rep:9003:disputeok"))
		m, _ := s.Match(ctx, 9003)
		prev := m.Report.State
		if prev != StateDisputed {
			t.Fatal(prev, sent17(fd.take()))
		}
		if void {
			b.settleDispute(b.guild(testMain), "9", 9003, StateVoid)
		} else {
			m.Report.SetScore("s0-1-0", "9", *now)
			if err := s.SaveReport(ctx, m); err != nil {
				t.Fatal(err)
			}
			b.mu.Lock()
			b.afterChangeForce(ctx, m, prev, true)
			b.mu.Unlock()
			b.checkServerResults()
		}
		m, _ = s.Match(ctx, 9003)
		if void && (m.Rated || m.DeltaA != 0) || !void && (!m.Rated || m.DeltaA >= 0) {
			t.Errorf("void %v: rated %v %d", void, m.Rated, m.DeltaA)
		}
		if _, differ, err := s.ServerProof(ctx); err != nil || differ == 0 {
			t.Errorf("void %v: %d differ %v", void, differ, err)
		}
	}
}

// After 24 hours the button goes.
func TestContestWindowPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	if err := s.AddPost(ctx, Post{MatchID: 9003, GuildID: testMain, Kind: "battle", ChannelID: "70", MessageID: "80"}); err != nil {
		t.Fatal(err)
	}
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	fd.take()
	at := now.Add(AutoDisputeWindow)
	b.tickAutoWindows(at.Add(-time.Minute))
	if out := sent17(fd.take()); out != "" {
		t.Fatal(out)
	}
	b.tickAutoWindows(at)
	if out := sent17(fd.take()); !strings.Contains(out, "PATCH") || strings.Contains(out, "That's wrong") {
		t.Fatal(out)
	}
	*now = at
	b.onInteraction(b.s, button(testMain, member("111"), "rep:9003:dispute"))
	if out := sent17(fd.take()); !strings.Contains(out, "24 hours") {
		t.Fatal(out)
	}
}

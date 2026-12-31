package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// contested198: side contests match id and the other player says no: it is with the mods.
func contested198(t *testing.T, b *Bot, id int64, side, claim string) {
	t.Helper()
	other := ClaimA
	if side == ClaimA {
		other = ClaimB
	}
	if s, comps := b.startContest(id, side, claim); !strings.HasPrefix(s, "Sent.") || len(comps) != 1 {
		t.Fatal(s)
	}
	if s, _ := b.applyContestAnswer(id, other, false, 0); !strings.HasPrefix(s, "The mods decide now.") {
		t.Fatal(s)
	}
}

// totals sets record_battles in a result row.
func totals(row string, n int) string {
	return strings.Replace(row, `"sim_ok"`, fmt.Sprintf(`"record_battles":%d,"sim_ok"`, n), 1)
}

func TestB198ContestReport(t *testing.T) {
	final := func() *Report {
		return &Report{State: StateFinal, Outcome: "s2-1-0", FinalBy: FinalByServer, FinalAt: t0}
	}
	r := final()
	for _, c := range []string{"", "x", "s2-1-0", "s2-1-0/A"} {
		if r.Contest(ClaimA, "1", c, t0) {
			t.Error("contested with", c)
		}
	}
	if r.Contest(ClaimA, "1", "s1-2-0", t0.Add(AutoDisputeWindow)) {
		t.Error("contested after 24 hours")
	}
	if !r.Contest(ClaimA, "1", "s1-2-0", t0) || !r.ContestOpen() || r.Contest(ClaimB, "2", ClaimDNF, t0) {
		t.Errorf("%+v", r)
	}
	m := &Match{Report: *r}
	if c, ok := m.Result(); !ok || c != "s2-1-0" {
		t.Error("the result doesn't stand:", c)
	}
	if m.Report.ContestToMods(ContestSilent, t0.Add(ContestWindow)); !m.Report.Contested() || m.Report.ClaimA != "s2-1-0" || m.Report.ClaimB != "s1-2-0" {
		t.Errorf("%+v", m.Report)
	}
	if c, ok := m.Result(); !ok || c != "s2-1-0" {
		t.Error("with the mods the result doesn't stand:", c)
	}
	if !m.Report.ModResolve(ClaimB, "9", t0) || m.Report.Outcome != "s1-2-0" {
		t.Errorf("%+v", m.Report)
	}
	if !r.AgreeContest() || r.Outcome != "s1-2-0" || r.FinalBy != FinalByAgreed || !r.FinalAt.Equal(t0) || r.AgreeContest() || r.CanContest(ClaimA, t0) {
		t.Errorf("%+v", r)
	}
	// A mod decides while the other player is asked: no contest is left.
	r = final()
	if r.Contest(ClaimA, "1", ClaimDNF, t0); !r.SetScore("s0-3-0", "9", t0) || r.ContestOpen() || r.ContestState != ContestMod {
		t.Errorf("%+v", r)
	}
	// The server's result ends a disagreement of the players, not a contest.
	r = &Report{State: StateDisputed, ClaimA: "s1-0-0", ClaimB: "s0-1-0", DisputedAt: t0}
	if !r.ServerFinal("s0-2-0", t0) || !r.DisputedAt.IsZero() {
		t.Errorf("%+v", r)
	}
	if r = (&Report{State: StateDisputed, DisputedBy: "1", ClaimA: "s1-0-0"}); r.ServerFinal("s0-2-0", t0) {
		t.Errorf("%+v", r)
	}
}

func TestB198Texts(t *testing.T) {
	m := &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, ServerSaw: "2-1-0-0-0-0", ServerShown: "2-1-0-0-0-0", ServerQuit: ClaimB, Rated: true,
		Report: Report{State: StateFinal, Outcome: "s2-1-0", FinalBy: FinalByServer, FinalAt: t0}}
	if n := finalNotes(m); !strings.HasPrefix(n, "<@222> left the last battle, so <@111> won it.\nScore from the game server. Wrong? Select **Contest**. It closes <t:") {
		t.Error(n)
	}
	var got []string
	for _, o := range ContestScores(m, ClaimB) {
		got = append(got, o.Label+"="+o.Value)
	}
	if s := strings.Join(got, "|"); s != "You won 3–0=s0-3-0|You won 2–1=s1-2-0|You lost 0–3=s3-0-0|Another score…=other" {
		t.Error(s)
	}
	m.Report.Contest(ClaimB, "222", "s1-2-0", t0)
	if n := finalNotes(m); !strings.Contains(n, "**<@222> says the score was <@111> 1–2 <@222>.**\n<@111>: select **Agree** or **No**.") || strings.Contains(n, "Contest") {
		t.Error(n)
	}
	var labels []string
	for _, c := range BattleButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components {
		labels = append(labels, c.(discordgo.Button).Label)
	}
	if !slices.Equal(labels, []string{"Agree", "No"}) {
		t.Error(labels)
	}
	cp := *m
	cp.Report.AgreeContest()
	if n := finalNotes(&cp); n != "Changed: both players agreed." || len(BattleButtons(&cp, "a", "b")) != 0 {
		t.Error(n)
	}
	cp.Report.Outcome = ClaimDNF
	if s := BattleText(&cp); !strings.Contains(s, "doesn't count · no rating change") {
		t.Error(s)
	}
	// With the mods: both views, and one button for each.
	m.Report.ContestToMods(ContestSilent, t0)
	q := ModQueueText(m)
	if !strings.Contains(q, "• The game server score: <@111> 2–1 <@222> (<@222> left the last battle)\n• <@222> says the score was <@111> 1–2 <@222>\n• <@111> didn't answer\nWho is right?") {
		t.Error(q)
	}
	bs := ModQueueButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components
	if len(bs) != 3 || bs[1].(discordgo.Button).Label != "Tyra is right: Nate 1–2 Tyra" || bs[1].(discordgo.Button).CustomID != "mod:7:b" {
		t.Error(bs)
	}
	m.Report.ClaimB = ClaimDNF
	if bs = ModQueueButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components; len(bs) != 2 || bs[1].(discordgo.Button).Label != "Tyra is right: it doesn't count" ||
		bs[1].(discordgo.Button).CustomID != "mod:7:void" {
		t.Error(bs)
	}
	m = &Match{ID: 7, A: "111", B: "222", NoRecord: true, Report: Report{State: StatePending}}
	if s := pendingText(m); !strings.Contains(s, "has no recording of this match. Select **Report score**") {
		t.Error(s)
	}
}

// The way it normally goes: the post waits, and is the result; all battles there means no waiting. Then a contest, agreed.
func TestB198InstantPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "")
	get := func() *Match {
		t.Helper()
		m, err := s.Match(ctx, 9003)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if _, err := s.pool.Exec(ctx, `UPDATE matches SET ended_at = $1 WHERE id = 9003`, now.Add(-20*time.Second)); err != nil {
		t.Fatal(err)
	}
	serve([]string{}...)
	b.pollBattles()
	b.pollServerResults()
	b.postMatch(ctx, get())
	if out := sent17(fd.take()); out != "" || get().Posted {
		t.Fatal("posted before the result:", out)
	}
	// The first of two battles: not the whole match.
	serve(totals(result(1, 9003, 1, 5, 6, 5, "ko", "02:59"), 2))
	b.pollServerResults()
	if out := sent17(fd.take()); out != "" || get().Report.State != StatePending || get().ServerSaw != "1-0-0-1-0-0" {
		t.Fatal("half a match:", out, get().ServerSaw)
	}
	serve(totals(result(2, 9003, 2, 5, 6, 5, "quit", "02:59"), 2))
	b.pollServerResults()
	out := sent17(fd.take())
	m := get()
	if m.Report.Outcome != "s2-0-0" || m.Report.FinalBy != FinalByServer || !m.Posted || !m.Rated || m.ServerQuit != ClaimB {
		t.Fatalf("%+v posted %v rated %v; %s", m.Report, m.Posted, m.Rated, out)
	}
	if strings.Count(out, "POST") < 1 || !strings.Contains(out, `"label":"Contest"`) || strings.Contains(out, "Report score") || !strings.Contains(out, "<@222> left the last battle") {
		t.Fatal(out)
	}
	delta := m.DeltaA
	press := func(user, id string) string {
		b.onInteraction(b.s, button(testMain, member(user), id))
		return sent17(fd.take())
	}
	if out := press("222", "rep:9003:dispute"); !strings.Contains(out, "rep:9003:cpick") || !strings.Contains(out, "You won 2–0") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	if out := press("333", "rep:9003:cvoid"); !strings.Contains(out, "This isn't your match") || get().Report.ContestState != "" {
		t.Fatal(out)
	}
	out, _ = b.startContest(9003, ClaimB, "s1-1-0")
	if get().Report.Outcome != "s2-0-0" || get().DeltaA != delta || !get().Report.ContestOpen() {
		t.Fatalf("%s %+v", out, get().Report)
	}
	if out := sent17(fd.take()); !strings.Contains(out, "says it was a draw 1–1 in match `#9003`") || strings.Count(out, `"users":["111"]`) != 1 {
		t.Fatal(out)
	}
	if out := press("222", "rep:9003:cyes0"); !strings.Contains(out, "You said that yourself") || !get().Report.ContestOpen() {
		t.Fatal(out)
	}
	if out := press("111", "rep:9003:dispute"); !strings.Contains(out, ContestOpenText) {
		t.Fatal(out)
	}
	if out := press("111", "rep:9003:cyes0"); !strings.Contains(out, "The result was changed") || !strings.Contains(out, "both players agreed") {
		t.Fatal(out)
	}
	m = get()
	if m.Report.Outcome != "s1-1-0" || m.Report.FinalBy != FinalByAgreed || !m.Rated || m.DeltaA >= delta {
		t.Fatalf("%+v %d", m.Report, m.DeltaA)
	}
	// Newer results of the server change nothing any more.
	serve(totals(result(3, 9003, 2, 5, 6, 5, "ko", "02:59"), 2))
	b.pollServerResults()
	if get().Report.Outcome != "s1-1-0" {
		t.Fatalf("%+v", get().Report)
	}
}

// The post doesn't wait forever, nor when nothing can come; a session without a battle gets none.
func TestB198HoldPostgres(t *testing.T) {
	b, _, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	m, _ := s.Match(ctx, 9003)
	m.EndedAt = now.Add(-time.Second)
	if b.holdPost(ctx, m) {
		t.Error("waits although the results were never read")
	}
	serve([]string{}...)
	b.pollBattles()
	b.pollServerResults()
	if !b.holdPost(ctx, m) {
		t.Error("doesn't wait")
	}
	for name, c := range map[string]func(m *Match){
		"no recording": func(m *Match) { m.NoRecord = true }, "old": func(m *Match) { m.EndedAt = now.Add(-postHold) },
		"entered by a mod": func(m *Match) { m.ID = -1 }, "unclear": func(m *Match) { m.ServerSaw, m.ServerShown = "0-0-0-1-0-0", "0-0-0-1-0-0" },
	} {
		cp := *m
		if c(&cp); b.holdPost(ctx, &cp) {
			t.Error("waits:", name)
		}
	}
	finalsMode(b, "off")
	if b.holdPost(ctx, m) {
		t.Error("waits with off")
	}
	finalsMode(b, "on")
	serve() // the server doesn't answer
	b.pollServerResults()
	if !b.holdPost(ctx, m) {
		t.Error("one failed read, and the player is asked")
	}
	*now = now.Add(time.Minute)
	b.pollServerResults()
	if b.holdPost(ctx, m) {
		t.Error("waits for a server that doesn't answer")
	}
	// The bot's first minute: nothing was read yet, and the match can be from while it was away.
	b.resultsRead.Store(nil)
	b.started, m.EndedAt = *now, now.Add(-10*time.Minute)
	if !b.holdPost(ctx, m) {
		t.Error("asks right after a restart")
	}
	*now = now.Add(startHold)
	if b.holdPost(ctx, m) {
		t.Error("waits longer than the first minute")
	}
	b.started = time.Time{}
	serve(strings.Replace(totals(result(1, 9003, 0, 5, 6, 0, "incomplete", "02:59"), 0), `"flags":[]`, `"flags":["no_battle"]`, 1))
	b.pollServerResults()
	if m, _ = s.Match(ctx, 9003); m.Report.Outcome != ClaimDNF || !m.Posted || m.Rated {
		t.Fatalf("%+v %v", m.Report, m.Posted)
	}
	if ps, _ := s.Posts(ctx, 9003); len(ps) != 0 {
		t.Error("posted a session without a battle")
	}
}

// Taken back; no answer in 24 hours; a player who contests everything; and a mod who takes the player's side.
func TestB198ContestEndsPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	get := func(id int64) *Match {
		t.Helper()
		m, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	// Also the match whose players gave different scores before (9001).
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9001, 1, 5, 6, 5, "giveup", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	if m := get(9001); m.Report.FinalBy != FinalByServer || m.Report.Outcome != "s1-0-0" {
		t.Fatalf("%+v", m.Report)
	}
	if out := sent17(fd.take()); !strings.Contains(out, "Decided by the game server's score") {
		t.Fatal(out)
	}
	b.startContest(9001, ClaimB, ClaimDNF)
	if out, _ := b.applyContestAnswer(9001, ClaimB, false, 0); !strings.HasPrefix(out, "Taken back.") || get(9001).Report.Outcome != "s1-0-0" {
		t.Fatal(out)
	}
	// Once more in the same 24 hours, and that's it; the other player still has their own.
	if text, _ := ContestCard(get(9001), ClaimB, "X"); !strings.Contains(text, "last try") {
		t.Fatal(text)
	}
	if out, _ := b.startContest(9001, ClaimB, ClaimDNF); !strings.HasPrefix(out, "Sent.") {
		t.Fatal(out)
	}
	if out, _ := b.startContest(9001, ClaimA, "s2-0-0"); out != ContestOpenText {
		t.Fatal(out)
	}
	if out, _ := b.applyContestAnswer(9001, ClaimB, false, 1); out != "Taken back. The result stands." {
		t.Fatal(out)
	}
	if out, comps := b.startContest(9001, ClaimB, ClaimDNF); out != ContestedText || comps != nil {
		t.Fatal(out)
	}
	if m := get(9001); !m.Report.CanContest(ClaimA, b.now()) || fmt.Sprint(BattleButtons(m, "A", "B")) == "[]" || !strings.Contains(finalNotes(m), "**Contest**") {
		t.Fatalf("%+v", m.Report)
	}
	b.startContest(9001, ClaimA, "s2-0-0")
	b.applyContestAnswer(9001, ClaimA, false, 2)
	b.startContest(9001, ClaimA, "s2-0-0")
	b.applyContestAnswer(9001, ClaimA, false, 3)
	if m := get(9001); len(BattleButtons(m, "A", "B")) != 0 || strings.Contains(finalNotes(m), "**Contest**") {
		t.Fatalf("%+v", m.Report)
	}
	b.startContest(9003, ClaimB, "s0-1-0")
	b.tickContests(now.Add(ContestWindow - time.Minute))
	if get(9003).Report.State != StateFinal {
		t.Fatal("too early")
	}
	b.tickContests(now.Add(ContestWindow))
	m := get(9003)
	if !m.Report.Contested() || m.Report.ContestState != ContestSilent || !m.Rated {
		t.Fatalf("%+v", m.Report)
	}
	if n := b.contestNote(ctx, m); n != "" {
		t.Error("one contest is not a lot:", n)
	}
	for id := int64(9010); id < 9012; id++ {
		x := &Match{ID: id, A: "222", B: "333", StartedAt: *now, EndedAt: *now, DurationS: 900}
		if _, err := s.InsertMatch(ctx, x); err != nil {
			t.Fatal(err)
		}
		x.Report = Report{State: StateFinal, Outcome: "s0-1-0", FinalBy: FinalByServer, FinalAt: *now, ContestBy: "222", ContestClaim: ClaimDNF, ContestAt: *now, ContestState: ContestAgreed}
		if err := s.SaveReport(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	if n := b.contestNote(ctx, m); n != "\n• <@222> contested 3 of their 4 results in the last 30 days" {
		t.Error(n)
	}
	if _, _, msg := b.settleDispute(b.guild(testMain), "9", 9003, ClaimB); msg != "" {
		t.Fatal(msg)
	}
	if m = get(9003); m.Report.Outcome != "s0-1-0" || m.DeltaA >= 0 || !exactScore(m) {
		t.Fatalf("%+v %d", m.Report, m.DeltaA)
	}
}

// A match left open while the results didn't count becomes final when they do.
func TestB198SwitchedOnPostgres(t *testing.T) {
	b, _, s, serve, _ := serverResultsBot(t)
	ctx := context.Background()
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	if m, _ := s.Match(ctx, 9003); !m.Report.Open() || m.ServerShown == "" {
		t.Fatalf("%+v", m.Report)
	}
	finalsMode(b, "on")
	b.pollServerResults()
	if m, _ := s.Match(ctx, 9003); m.Report.FinalBy != FinalByServer {
		t.Fatalf("%+v", m.Report)
	}
}

// The card, its menu and the form behind "Another score…".
func TestB198ContestPressesPostgres(t *testing.T) {
	b, fd, s, serve, _ := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9001, 1, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	fd.take()
	state := func(id int64) Report {
		t.Helper()
		m, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m.Report
	}
	send := func(i *discordgo.InteractionCreate) string {
		b.onInteraction(b.s, i)
		return sent17(fd.take())
	}
	if out := send(selectMenu(testMain, member("222"), "rep:9003:cpick", true, "bad")); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	if out := send(selectMenu(testMain, member("222"), "rep:9003:cpick", true, contestOther)); !strings.Contains(out, `"custom_id":"contest:9003"`) || !strings.Contains(out, "The right score") {
		t.Fatal(out)
	}
	if out := send(modal(testMain, member("222"), "contest:9003", map[string]string{fieldMine: "0", fieldTheirs: "1"})); !strings.Contains(out, "the score it has already") || state(9003).ContestState != "" {
		t.Fatal(out)
	}
	if out := send(modal(testMain, member("222"), "contest:9003", map[string]string{fieldMine: "x"})); state(9003).ContestState != "" || !strings.Contains(out, "again to fix it") {
		t.Fatal(out)
	}
	if out := send(modal(testMain, member("333"), "contest:9003", map[string]string{fieldMine: "2"})); !strings.Contains(out, "This isn't your match") {
		t.Fatal(out)
	}
	send(modal(testMain, member("222"), "contest:9003", map[string]string{fieldMine: "2", fieldTheirs: "1"}))
	if r := state(9003); !r.ContestOpen() || r.ContestClaim != "s1-2-0" || r.ContestBy != "222" {
		t.Fatalf("%+v", r)
	}
	send(button(testMain, member("222"), "rep:9001:disputeok")) // the prompt of before: the card
	if r := state(9001); r.ContestState != "" || r.State != StateFinal {
		t.Fatalf("%+v", r)
	}
	send(button(testMain, member("111"), "rep:9001:cvoid"))
	send(button(testMain, member("222"), "rep:9001:cyes0"))
	if m, _ := s.Match(ctx, 9001); m.Report.Outcome != ClaimDNF || m.Rated || m.DeltaA != 0 || m.Report.FinalBy != FinalByAgreed {
		t.Fatalf("%+v rated %v %d", m.Report, m.Rated, m.DeltaA)
	}
	if out := send(button(testMain, member("222"), "rep:9001:cyes0")); !strings.Contains(out, "decided already") {
		t.Fatal(out)
	}
}

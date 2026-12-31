package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func TestClosedText(t *testing.T) {
	for want, r := range map[string]Report{
		"The mods have this match now.": {State: StateDisputed},
		"was dropped":                   {State: StateExpired},
		"this match doesn't count":      {State: StateVoid},
		"A mod already decided":         {State: StateFinal, FinalBy: "mod:9"},
		"already final":                 {State: StateFinal, FinalBy: "players"},
	} {
		if s := ClosedText(r); !strings.Contains(s, want) {
			t.Errorf("%s: %s", want, s)
		}
	}
	if s := contestRefusedText(Report{State: StateFinal, FinalBy: FinalByServer}, t0); s != ContestTooLateText {
		t.Error(s)
	}
}

// "I won" is saved as 1–0: no text says a score nobody gave.
func TestOnlyWinnerTexts(t *testing.T) {
	m := saw172("")
	m.Report.Answer(ClaimA, "s1-0-0/A", t0)
	if s := BattleText(m); !strings.Contains(s, "<@111> says <@111> won (A tier).") || strings.Contains(s, "1–0") {
		t.Error(s)
	}
	if s, _ := ResultPickerFor(m, ClaimB, "A", "Nate"); !strings.HasPrefix(s, "**Nate says: you lost · A tier.**") {
		t.Error(s)
	}
	m.Report = Report{State: StateFinal, Outcome: "s1-0-0", FinalBy: "players"}
	if c := ResultCard(m, "Nate", "Tyra"); !strings.HasPrefix(c.Description, "Nate won vs Tyra\n") {
		t.Error(c.Description)
	}
	m.ServerSaw, m.ServerShown = "1-0-0-0-0-0", "1-0-0-0-0-0"
	if c := ResultCard(m, "Nate", "Tyra"); !strings.HasPrefix(c.Description, "Nate won **1–0** vs Tyra\n") {
		t.Error(c.Description)
	}
	m.TID, m.ServerSaw = 3, ""
	if c := ResultCard(m, "Nate", "Tyra"); !strings.HasPrefix(c.Description, "Nate won **1–0** vs Tyra\n") {
		t.Error(c.Description)
	}
}

func TestReminderTexts(t *testing.T) {
	m := saw172("")
	m.Reminder = ReminderStale
	if s := BattleText(m); !strings.Contains(s, "This match is dropped <t:") || strings.Contains(s, "by itself") {
		t.Error(s)
	}
	m.Report.Answer(ClaimA, "s2-0-0", t0)
	m.Reminder = ReminderWindow
	if s := BattleText(m); strings.Contains(s, "6 hours") {
		t.Error(s)
	}
}

// Contested, the server's score changed since: still the game server's.
func TestAutoScoreByAfterChange(t *testing.T) {
	m := saw172("3-1-0-0-0-0")
	m.Report = Report{State: StateDisputed, ClaimA: "s2-1-0", DisputedBy: "111"}
	if autoScoreBy(m) != "game server" {
		t.Error(autoScoreBy(m))
	}
	if m.ServerShown = ""; autoScoreBy(m) != "game" {
		t.Error(autoScoreBy(m))
	}
}

func TestCapsLeftWeek(t *testing.T) {
	day := "2026-12-16"
	win := func(id int64, d string) pairEvent {
		at, _ := time.Parse("2006-01-02", d)
		return pairEvent{At: at.Add(time.Duration(id) * time.Minute), ID: id, Day: d, Winner: "x", Loser: "y"}
	}
	c := DayCount{ID: "x", Day: day, WeekCap: 5, Pairs: map[string][]pairEvent{"y": {win(1, "2026-12-14"), win(2, "2026-12-14"),
		win(3, "2026-12-14"), win(4, "2026-12-15"), win(5, "2026-12-15")}}}
	if s := CapsLeftText(c, func(string) string { return "Tyra" }); !strings.Contains(s, "Rating limit reached vs Tyra for this week") || strings.Contains(s, "today (") {
		t.Error(s)
	}
}

// Two answers against the server's clear score: the players and the mods can take it with one press.
func TestServerScoreOnADisagreementPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	m, err := s.Match(ctx, 9003)
	if err != nil {
		t.Fatal(err)
	}
	m.Report.Answer(ClaimA, "s0-2-0", now.Add(-time.Hour))
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 5, "ko", "02:15"), result(3, 9003, 3, 5, 6, 6, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	fd.take()
	b.onInteraction(b.s, button(testMain, member("222"), "ux:q:9003:even:none"))
	if out := sent17(fd.take()); !strings.Contains(out, "The game server saw: you lost 2–1") && !strings.Contains(out, "The game server saw: you lost 1–2") ||
		!strings.Contains(out, "ux:q:9003:saw:none:s2-1-0") {
		t.Fatal(out)
	}
	if m, err = s.Match(ctx, 9003); err != nil || !m.Report.Mismatch() {
		t.Fatal(m.Report, err)
	}
	b.mu.Lock()
	m.Report.Escalate(ClaimB, *now)
	err = s.SaveReport(ctx, m)
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	text, comps := modQueuePost(m, "", "", "Nate", "Tyra")
	row := comps[0].(discordgo.ActionsRow).Components
	if btn := row[len(row)-1].(discordgo.Button); btn.CustomID != "mod:9003:saw" || btn.Label != "The server's score is right: Nate 2–1 Tyra" ||
		!strings.Contains(text, "Another score:") {
		t.Fatal(btn, text)
	}
	b.onInteraction(b.s, button(testMain, member("9", testModRole), "mod:9003:saw"))
	if out := sent17(fd.take()); !strings.Contains(out, "to <@111> 2–1 <@222>") || !strings.Contains(out, "x17:cf:s:9:") {
		t.Fatal(out)
	}
	if m, _ = s.Match(ctx, 9003); m.Report.State != StateDisputed {
		t.Fatal("decided without Yes")
	}
	b.onInteraction(b.s, button(testMain, member("111"), "rep:9003:score"))
	if out := sent17(fd.take()); !strings.Contains(out, "The mods have this match now.") {
		t.Fatal(out)
	}
}

// Nobody on the board and nothing to show: there is no weekly post, and the week counts as done.
func TestWeeklyNothingToSayPostgres(t *testing.T) {
	b, rd, s := b51Weekly(t)
	ctx := context.Background()
	for _, q := range []string{`DELETE FROM ratings`, `DELETE FROM meta WHERE key = 'achievements_seeded'`} { // the first badges aren't announced
		if _, err := s.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	b.weekly()
	if c := callsTo(rd.take(), "POST", "/channels/lb/messages"); len(c) != 0 {
		t.Fatal(sentText(c))
	}
	if last, _ := s.Meta(ctx, "weekly_last:"+testMain); last == "" {
		t.Error("not marked as done")
	}
}

// Another mod decides while the "Yes" of a score change is open: that Yes changes nothing.
func TestScoreYesAfterAnotherModPostgres(t *testing.T) {
	b, fd, s, _, now := serverResultsBot(t)
	ctx := context.Background()
	m, err := s.Match(ctx, 9003)
	if err != nil {
		t.Fatal(err)
	}
	m.Report.Answer(ClaimA, "s2-0-0", now.Add(-time.Hour))
	m.Report.Answer(ClaimB, "s0-2-0", now.Add(-time.Hour))
	m.Report.Escalate(ClaimB, *now)
	if err := s.SaveReport(ctx, m); err != nil || m.Report.State != StateDisputed {
		t.Fatal(m.Report.State, err)
	}
	yes := func() string { return fmt.Sprintf("x17:cf:s:9:%d:9003:s2-1-0", now.Unix()) }
	old := yes()
	*now = now.Add(time.Minute)
	if _, _, msg := b.settleDispute(b.cfg().Guild(testMain), "8", 9003, ClaimB); msg != "" {
		t.Fatal(msg)
	}
	fd.take()
	b.onInteraction(b.s, button(testMain, member("9", testModRole), old))
	if out := sent17(fd.take()); !strings.Contains(out, "Already decided by <@8>") {
		t.Fatal(out)
	}
	if m, _ = s.Match(ctx, 9003); m.Report.FinalBy != "mod:8" || m.Report.Outcome != "s0-2-0" {
		t.Fatal(m.Report)
	}
	*now = now.Add(time.Minute)
	b.onInteraction(b.s, button(testMain, member("9", testModRole), yes())) // a preview made after it knows that decision
	if m, _ = s.Match(ctx, 9003); m.Report.FinalBy != "mod:9" || m.Report.Outcome != "s2-1-0" {
		t.Fatal(m.Report)
	}
}

// The match has a result already, so its FinalAt doesn't move when a mod decides it: the preview's mark tells.
func TestScoreYesOnFinalAfterAnotherModPostgres(t *testing.T) {
	b, fd, s, _, now := serverResultsBot(t)
	ctx := context.Background()
	m, err := s.Match(ctx, 9003)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Report.ServerFinal("s2-0-0", now.Add(-time.Hour)) {
		t.Fatal(m.Report)
	}
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	yes := func() string {
		m, err := s.Match(ctx, 9003)
		if err != nil {
			t.Fatal(err)
		}
		return CorrectionButtons(CorrSetScore, "9", 9003, "s2-1-0~"+resultMark(m), *now)[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	}
	old := yes()
	*now = now.Add(time.Minute)
	if text, _ := b.applySetScore("8", testMain, true, 9003, ClaimDNF); !strings.Contains(text, "9003") {
		t.Fatal(text)
	}
	fd.take()
	b.onInteraction(b.s, button(testMain, member("9", testModRole), old))
	if out := sent17(fd.take()); !strings.Contains(out, "Already decided by <@8>") {
		t.Fatal(out)
	}
	if m, _ = s.Match(ctx, 9003); m.Report.FinalBy != "mod:8" || m.Report.Outcome != ClaimDNF {
		t.Fatal(m.Report)
	}
	b.onInteraction(b.s, button(testMain, member("9", testModRole), yes())) // a preview made after it knows that decision
	if m, _ = s.Match(ctx, 9003); m.Report.FinalBy != "mod:9" || m.Report.Outcome != "s2-1-0" {
		t.Fatal(m.Report)
	}
}

func TestModRoleNeverGivenOrManaged(t *testing.T) {
	roles := []*discordgo.Role{{ID: "1", Name: "Fighter"}, nil, {ID: "2", Name: "x"}}
	if r := adoptableLinkedRole(withoutRole(roles, "1"), "Fighter", "Fighter"); r != nil {
		t.Fatal("the mod role was taken over for players")
	}
	if r := adoptableLinkedRole(withoutRole(roles, ""), "Fighter", "Fighter"); r == nil || r.ID != "1" || len(roles) != 3 || roles[0].ID != "1" {
		t.Fatal(r, roles)
	}
	i := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{Type: discordgo.InteractionApplicationCommand, Data: discordgo.ApplicationCommandInteractionData{
		Resolved: &discordgo.ApplicationCommandInteractionDataResolved{Roles: map[string]*discordgo.Role{"b": {ID: "b", Managed: true}, "m": {ID: "m"}}}}}}
	if !managedRole(i, "b") || managedRole(i, "m") || managedRole(i, "?") {
		t.Fatal("managed")
	}
}

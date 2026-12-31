package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func saw172(saw string) *Match {
	return &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, ServerSaw: saw, ServerShown: saw, Report: Report{State: StatePending, EndedAt: t0}}
}

func labels172(m *Match) (out []string) {
	for _, c := range BattleButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components {
		out = append(out, c.(discordgo.Button).Label)
	}
	return out
}

func TestB172ServerClaim(t *testing.T) {
	for _, c := range []struct {
		saw, shown, claim string
		guess, ok         bool
	}{
		{"3-2-0-0-0-0", "3-2-0-0-0-0", "s3-2-0", false, true},
		{"1-0-1-0-0-2", "1-0-1-0-0-2", "s1-2-1", true, true},
		{"3-2-0-1-0-0", "3-2-0-1-0-0", "", false, false}, // a battle without a result
		{"3-2-0-0-0-0", "2-2-0-0-0-0", "", false, false}, // not settled
		{"3-2-0-0-0-0", "", "", false, false},
		{"", "", "", false, false},
		{"21-0-0-0-0-0", "21-0-0-0-0-0", "", false, false},
	} {
		m := saw172(c.saw)
		m.ServerShown = c.shown
		if claim, guess, ok := ServerClaim(m, ""); claim != c.claim || guess != c.guess || ok != c.ok {
			t.Errorf("%+v: %q %v %v", c, claim, guess, ok)
		}
	}
	if claim, _, _ := ServerClaim(saw172("3-2-0-0-0-0"), "A"); claim != "s3-2-0/A" {
		t.Error(claim)
	}
}

func TestB172Post(t *testing.T) {
	m := saw172("3-2-0-0-0-0")
	if s := BattleText(m); !strings.Contains(s, "The game server saw: <@111> 3–2 <@222>\nSelect **That's right**") || strings.Contains(s, "guess") {
		t.Error(s)
	}
	if l := strings.Join(labels172(m), "|"); l != "That's right|Report score" {
		t.Error(l)
	}
	if s := BattleText(saw172("1-0-0-0-0-1")); !strings.Contains(s, "The server's guess: <@111> 1–1 <@222>. "+guessNote) || strings.Contains(s, "server saw") {
		t.Error(s)
	}
	// No score to confirm: the post is as it always was.
	if a, b := BattleText(saw172("3-2-0-1-0-0")), BattleText(saw172("")); !strings.Contains(a, "can't tell the whole score. Select **Report score**: who won more battles?") ||
		!strings.Contains(b, "score shows here by itself, usually by <t:") || !strings.Contains(b, "who won more battles?") {
		t.Error(a, b)
	}
	// One answer with the same score: Agree is the button. With another one: both, each saying whose it is.
	m.Report.Answer(ClaimA, "s3-2-0", t0)
	if l := strings.Join(labels172(m), "|"); strings.Contains(l, "Server") || !strings.Contains(BattleText(m), "The game server saw: <@111> 3–2 <@222>") {
		t.Error(l, BattleText(m))
	}
	m = saw172("3-2-0-0-0-0")
	m.Report.Answer(ClaimA, "s4-1-0/A", t0)
	btn := BattleButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components[1].(discordgo.Button)
	if btn.Label != "Server's score is right" || btn.CustomID != "rep:7:saws3-2-0/A" || !strings.Contains(BattleText(m), "The game server saw: <@111> 3–2 <@222>") {
		t.Error(btn, BattleText(m))
	}
	// Both answered: the score that settles it stays, with its button.
	m.Report.Answer(ClaimB, "s1-4-0", t0)
	if l := strings.Join(labels172(m), "|"); !strings.Contains(l, "Server's score is right") || !strings.Contains(BattleText(m), "The game server saw: <@111> 3–2 <@222>\nScores differ.") {
		t.Error(l, BattleText(m))
	}
	// A tournament set: the same button, no tier, Didn't finish stays.
	m = saw172("2-1-0-0-0-0")
	m.TID, m.BoardTier = 3, "A"
	if l := strings.Join(labels172(m), "|"); l != "That's right|Report score|Didn't finish" {
		t.Error(l)
	}
	if id := BattleButtons(m, "Nate", "Tyra")[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID; id != "rep:7:saws2-1-0" {
		t.Error(id)
	}
}

func TestB172Card(t *testing.T) {
	m := saw172("3-2-0-0-0-0")
	first := func(comps []discordgo.MessageComponent) []discordgo.MessageComponent {
		return comps[0].(discordgo.ActionsRow).Components
	}
	text, comps := ResultPickerFor(m, ClaimB, "A", "Nate")
	if !strings.HasPrefix(text, "**The game server saw: you lost 2–3 · A tier.**\nRight? Select **That's right**.") || b55Lines(text) > 5 ||
		len(comps) != 3 || first(comps)[0].(discordgo.Button).CustomID != "ux:q:7:saw:A:s3-2-0/A" {
		t.Error(text, comps)
	}
	if text, _ := ResultPickerFor(saw172("1-0-0-0-2-0"), ClaimA, "", "Tyra"); !strings.HasPrefix(text, "**The server's guess: you won 3–0. "+guessNote+"**") {
		t.Error(text)
	}
	m.Report.Answer(ClaimA, "s4-1-0", t0)
	text, comps = ResultPickerFor(m, ClaimB, "", "Nate")
	if !strings.HasPrefix(text, "The game server saw: you lost 2–3.\n**Nate says: you lost 1–4.**") || b55Lines(text) > 5 || len(first(comps)) != 2 ||
		first(comps)[1].(discordgo.Button).Label != "Server's score is right" {
		t.Error(text, comps)
	}
	if text, comps := ResultPickerFor(m, ClaimA, "", "Tyra"); !strings.HasPrefix(text, "**The game server saw: you won 3–2.**") ||
		first(comps)[0].(discordgo.Button).CustomID != "ux:q:7:saw:none:s3-2-0" {
		t.Error("a player who has answered doesn't get the server's score:", text)
	}
}

// The whole way: results settle, the post is edited once without a ping, both players press, and the match is final.
func TestB172ConfirmPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	if err := s.AddPost(ctx, Post{MatchID: 9003, GuildID: testMain, Kind: "battle", ChannelID: "70", MessageID: "80"}); err != nil {
		t.Fatal(err)
	}
	poll := func(hour, min int) string {
		*now = time.Date(2026, 12, 23, hour, min, 0, 0, time.UTC)
		b.pollBattles()
		b.pollServerResults()
		return sent17(fd.take())
	}
	match := func() *Match {
		t.Helper()
		m, err := s.Match(ctx, 9003)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:58"), result(2, 9003, 2, 5, 6, 6, "ko", "02:58"))
	if out := poll(3, 0); strings.Contains(out, "server saw") || match().ServerShown != "" {
		t.Fatal("shown before it settled:", out)
	}
	serve([]string{}...) // nothing new
	out := poll(3, 4)
	if strings.Count(out, "PATCH") != 1 || !strings.Contains(out, "The game server saw: <@111> 1–1 <@222>") || !strings.Contains(out, "rep:9003:saws1-1-0") ||
		!strings.Contains(out, `"allowed_mentions":{"parse":[]`) || strings.Contains(out, "POST") {
		t.Fatal(out)
	}
	if out := poll(3, 6); out != "" {
		t.Fatal("edited again:", out)
	}
	// A third battle arrives: an old button saves nothing, then the post has the new score.
	serve(result(3, 9003, 3, 5, 6, 5, "ko", "03:07"))
	if out := poll(3, 8); strings.Contains(out, "PATCH") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "rep:9003:saws1-1-0"))
	if out := sent17(fd.take()); !strings.Contains(out, SawUpdatedText) || match().Report.ClaimA != ClaimNone {
		t.Fatal(out, match().Report)
	}
	serve([]string{}...) // nothing new
	if out := poll(3, 13); !strings.Contains(out, "2–1") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "rep:9003:saws1-1-0"))
	if out := sent17(fd.take()); !strings.Contains(out, SawUpdatedText) || match().Report.State != StatePending {
		t.Fatal(out)
	}
	// Somebody else, then the two players: the post, and the card.
	b.onInteraction(b.s, button(testMain, member("333"), "rep:9003:saws2-1-0"))
	if out := sent17(fd.take()); !strings.Contains(out, "This isn't your match") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "rep:9003:saws2-1-0"))
	if m := match(); m.Report.State != StateWaiting || m.Report.ClaimA != "s2-1-0" || m.Report.ClaimB != ClaimNone || m.Rated {
		t.Fatalf("one press: %+v", m.Report)
	}
	fd.take()
	b.onInteraction(b.s, button(testMain, member("222"), "ux:q:9003:saw:none:s2-1-0"))
	if m := match(); m.Report.State != StateFinal || m.Report.Outcome != "s2-1-0" || !m.Rated {
		t.Fatalf("both: %+v rated %v; %s", m.Report, m.Rated, sent17(fd.take()))
	}
}

// Answers given before the results came are never changed, also not by a press; an odd id saves nothing.
func TestB172KeepsAnswersPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	m, err := s.Match(ctx, 9003)
	if err != nil {
		t.Fatal(err)
	}
	m.Report.Answer(ClaimA, "s0-3-0", now.Add(-time.Hour))
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	serve(result(1, 9003, 1, 5, 6, 5, "giveup", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	fd.take()
	state := func() Report {
		t.Helper()
		m, err := s.Match(ctx, 9003)
		if err != nil {
			t.Fatal(err)
		}
		return m.Report
	}
	if r := state(); r.ClaimA != "s0-3-0" || r.ClaimB != ClaimNone || r.State != StateWaiting {
		t.Fatalf("changed by the results: %+v", r)
	}
	for _, id := range []string{"rep:9003:saw", "rep:9003:sawx", "rep:9003:sawdnf", "ux:q:9003:saw:none", "ux:q:9003:saw:none:s9-9-9"} {
		b.onInteraction(b.s, button(testMain, member("222"), id))
		if fd.take(); state().ClaimB != ClaimNone {
			t.Fatal(id, state())
		}
	}
	// The press takes the place of the player's own earlier answer; a second one changes nothing.
	b.onInteraction(b.s, button(testMain, member("111"), "rep:9003:saws1-0-0"))
	if r := state(); r.ClaimA != "s1-0-0" || r.State != StateWaiting {
		t.Fatalf("%+v %s", r, sent17(fd.take()))
	}
	fd.take()
	for _, id := range []string{"rep:9003:saws1-0-0", "ux:q:9003:saw:none:s1-0-0"} {
		b.onInteraction(b.s, button(testMain, member("111"), id))
		if out := sent17(fd.take()); !strings.Contains(out, SawAnsweredText) || state().ClaimA != "s1-0-0" {
			t.Fatal(id, out, state())
		}
	}
	b.onInteraction(b.s, button(testMain, member("222"), "rep:9003:score"))
	if out := sent17(fd.take()); !strings.Contains(out, "The server's guess: you lost") {
		t.Fatal(out)
	}
}

// "I won" is saved as 1–0. When the server saw the same winner, its exact score isn't offered to the other player: two
// answers that agree must not become a disagreement. Another winner, or a tournament set, keeps the button.
func TestB172SaidWinner(t *testing.T) {
	for _, c := range []struct {
		saw, said string
		tid       int64
		offer     bool
	}{
		{"3-2-0-0-0-0", "s1-0-0", 0, false},
		{"3-2-0-0-0-0", "s1-0-0/A", 0, false},
		{"1-1-0-0-0-0", "s0-0-1", 0, false}, // "Draw"
		{"2-3-0-0-0-0", "s1-0-0", 0, true},
		{"3-2-0-0-0-0", "s2-1-0", 0, true},
		{"3-2-0-0-0-0", "s1-0-0", 3, true},
	} {
		m := saw172(c.saw)
		m.TID = c.tid
		m.Report.Answer(ClaimA, c.said, t0)
		if got := strings.Contains(strings.Join(labels172(m), "|"), "Server's score"); got != c.offer || !strings.Contains(BattleText(m), "server saw") {
			t.Errorf("%+v: %v %s", c, got, BattleText(m))
		}
		if text, comps := ResultPickerFor(m, ClaimB, "", "Nate"); c.tid == 0 && (!strings.Contains(text, "server saw") ||
			(len(comps[0].(discordgo.ActionsRow).Components) == 2) != c.offer) {
			t.Errorf("%+v: %s", c, text)
		}
	}
}

// The other player says "I won" while the server's button is still on this player's screen.
func TestB172SaidWinnerPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 5, "giveup", "02:15")) // batch 177: only a guess; a clear score is taken (TestExactScorePostgres)
	*now = time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	b.pollBattles()
	b.pollServerResults()
	m, err := s.Match(ctx, 9003)
	if err != nil || m.ServerShown != "1-0-0-0-1-0" {
		t.Fatal(m, err)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "ux:q:9003:won:none"))
	fd.take()
	for _, id := range []string{"rep:9003:saws2-0-0", "ux:q:9003:saw:none:s2-0-0"} {
		b.onInteraction(b.s, button(testMain, member("222"), id))
		out := sent17(fd.take())
		if m, err = s.Match(ctx, 9003); err != nil || !strings.Contains(out, SawOtherText) || m.Report.ClaimA != "s1-0-0" || m.Report.ClaimB != ClaimNone {
			t.Fatal(id, out, m.Report, err)
		}
	}
	b.onInteraction(b.s, button(testMain, member("222"), "rep:9003:agreea"))
	if m, err = s.Match(ctx, 9003); err != nil || m.Report.State != StateFinal || m.Report.Outcome != "s1-0-0" {
		t.Fatal(m.Report, err)
	}
}

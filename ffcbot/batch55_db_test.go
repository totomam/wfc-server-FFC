package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Batch 55 database tests (FFCBOT_TEST_PG): the confirm prompts and next-step buttons end to end.

// U5, U14, U16: create links the sign-up post; start, a player leaving after the start (also /tournament drop),
// forfeit and cancel each ask first; only the asker's Yes acts; the keep buttons change nothing.
func TestBatch55TournamentConfirmsPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	omod, other := member("9", testModRole), member("10", testModRole)
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Winter Cup"), strOpt("format", FormatSwiss), intOpt("best_of", 3))))
	out := sent17(rd.take())
	if !strings.Contains(out, `"label":"Open sign-up post","style":5`) || !strings.Contains(out, `"url":"https://discord.com/channels/off/`) ||
		strings.Contains(out, "[the post]") {
		t.Fatal(out)
	}
	tr, _ := s.ActiveTournament(ctx, testOff)
	for k, id := range []string{"1001", "1002", "1003", "1004"} {
		_, _ = s.AddPlayer(ctx, tr.ID, id, 1100-float64(k))
	}
	state := func() string { cur, _ := s.Tournament(ctx, tr.ID); return cur.State }
	// Start: the prompt; Not yet; someone else's Yes; then Yes.
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("start")))
	calls := rd.take()
	yes := b55YesID(calls)
	if out := sent17(calls); yes != fmt.Sprintf("x17:ts:%d:signup:9", tr.ID) || !strings.Contains(out, "**Start Winter Cup with 4 players?**") ||
		!strings.Contains(out, `"label":"Not yet"`) || state() != TStateSignup {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, "x17:tk:9"))
	if out := sent17(rd.take()); !strings.Contains(out, "Nothing changed.") || state() != TStateSignup {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, other, yes))
	if out := sent17(rd.take()); !strings.Contains(out, "That button isn't yours.") || state() != TStateSignup {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, yes))
	if out := sent17(rd.take()); !strings.Contains(out, "**Winter Cup** has started with 4 players.") || state() != TStateRunning {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, yes)) // pressed again: nothing
	if out := sent17(rd.take()); !strings.Contains(out, "There's no tournament in sign-ups here.") {
		t.Fatal(out)
	}
	dropped := func(id string) bool {
		ps, _ := s.Players(ctx, tr.ID)
		for _, p := range ps {
			if p.ID == id {
				return p.Dropped
			}
		}
		return false
	}
	// A player leaves after the start (U14: leave works any time; drop is the same): asked first; Stay keeps them in.
	for _, sub := range []string{"leave", "drop"} {
		b.onInteraction(b.s, slash(testOff, member("1001"), "tournament", subOpt(sub)))
		calls = rd.take()
		if out := sent17(calls); b55YesID(calls) != fmt.Sprintf("x17:lv:%d:1001", tr.ID) || !strings.Contains(out, "**Leave Winter Cup?** You lose your remaining sets.") ||
			!strings.Contains(out, `"label":"Stay"`) || dropped("1001") {
			t.Fatal(sub, out)
		}
	}
	b.onInteraction(b.s, button(testOff, member("1001"), "x17:ls:1001"))
	if out := sent17(rd.take()); !strings.Contains(out, "You're still in.") || dropped("1001") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, member("1002"), fmt.Sprintf("x17:lv:%d:1001", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "That button isn't yours.") || dropped("1001") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, member("1001"), fmt.Sprintf("x17:lv:%d:1001", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "You left **Winter Cup**. You lose your remaining sets.") || !dropped("1001") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testOff, member("1001"), "tournament", subOpt("leave")))
	if out := sent17(rd.take()); !strings.Contains(out, "You're not playing in **Winter Cup**.") {
		t.Fatal(out)
	}
	// Forfeit: the prompt names the player; Yes removes them.
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("forfeit", strOpt("player", "1002"))))
	calls = rd.take()
	if out := sent17(calls); b55YesID(calls) != fmt.Sprintf("x17:tf:%d:1002:9", tr.ID) || !strings.Contains(out, "**Remove <@1002> from Winter Cup?**") || dropped("1002") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x17:tf:%d:1002:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "<@1002> is out of **Winter Cup**") || !dropped("1002") {
		t.Fatal(out)
	}
	// Cancel: Keep it changes nothing; Yes cancels.
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("cancel")))
	calls = rd.take()
	if out := sent17(calls); b55YesID(calls) != fmt.Sprintf("x17:tc:%d:9", tr.ID) || !strings.Contains(out, "**Cancel Winter Cup?** 4 players, round 1. This can't be undone.") ||
		!strings.Contains(out, `"label":"Keep it"`) || strings.Contains(out, `"label":"Cancel"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, omod, "x17:tk:9"))
	rd.take()
	if state() != TStateRunning {
		t.Fatal(state())
	}
	b.onInteraction(b.s, button(testOff, omod, fmt.Sprintf("x17:tc:%d:9", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "**Winter Cup** cancelled.") || state() != TStateCancelled {
		t.Fatal(out)
	}
}

// U5: Score is wrong asks first (Send to mods / Never mind); only a player of the match; Send to mods disputes.
func TestBatch55ScoreIsWrongConfirmPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	m := b51Match(t, s, 5501, "111", "222", 11, 12)
	m.Report = Report{EndedAt: m.EndedAt, State: StateFinal, Outcome: sc(2, 0, 0), FinalBy: FinalByModded, FinalAt: time.Now().Add(-time.Hour)}
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, button(testMain, member("333"), "rep:5501:dispute"))
	if out := sent17(fd.take()); !strings.Contains(out, "This isn't your match") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("222"), "rep:5501:dispute"))
	calls := fd.take()
	if out := sent17(calls); b55YesID(calls) != "rep:5501:disputeok" || !strings.Contains(out, "**Send match `#5501` to the mods?**") ||
		!strings.Contains(out, `"label":"Never mind"`) || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 5501); got.Report.State != StateFinal {
		t.Fatal("sent before Yes")
	}
	b.onInteraction(b.s, b31Prompt(testMain, member("222"), "rep:5501:disputeok"))
	if out := sent17(fd.take()); !strings.Contains(out, "Sent to the mods.") {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 5501); got.Report.State != StateDisputed || got.Report.DisputedBy != "222" {
		t.Fatalf("%+v", got.Report)
	}
}

// U10: the other player's answer first on the card; That's right takes it as it is (one tap: final).
func TestBatch55ThatsRightPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	m := b51Match(t, s, 5502, "111", "222", 11, 12)
	m.Report.Answer(ClaimB, sc(1, 3, 0), time.Now()) // Tyra (B) won 3–1
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, button(testMain, member("111"), "rep:5502:score"))
	calls := fd.take()
	agree := ""
	for _, id := range customIDs(calls) {
		if strings.HasPrefix(id, "ux:q:5502:agree:") {
			agree = id
		}
	}
	if out := sent17(calls); agree == "" || !strings.Contains(out, " says: you lost 1–3.**") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), agree))
	if out := sent17(fd.take()); !strings.Contains(out, "the same as") || !strings.Contains(out, "it's final") {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 5502); got.Report.State != StateFinal || got.Report.Outcome != sc(1, 3, 0) {
		t.Fatalf("%+v", got.Report)
	}
}

// U5, U16: a mod-queue choice shows its effect first; Don't change it keeps the disagreement; Yes decides and the
// answer links the match post.
func TestBatch55SettleConfirmPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	m := b51Match(t, s, 5503, "111", "222", 11, 12)
	m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(2, 0, 0), ClaimB: sc(0, 2, 0), DisputedAt: time.Now()}
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	_ = s.AddPost(ctx, Post{MatchID: 5503, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "m5503"})
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, button(testMain, mod, "mod:5503:a"))
	calls := fd.take()
	out := sent17(calls)
	if b55YesID(calls) != "x17:mq:5503:a:"+testMod || !strings.Contains(out, "**Is <@111>'s score right: <@111> 2–0 <@222>?** It becomes final.") ||
		!strings.Contains(out, "This changes 2 players' ratings") || !strings.Contains(out, "Nothing changes until you select **Yes**.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x17:mx:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "Nothing changed.") {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 5503); got.Report.State != StateDisputed {
		t.Fatal(got.Report.State)
	}
	b.onInteraction(b.s, button(testMain, mod, "x17:mq:5503:a:"+testMod))
	out = sent17(fd.take())
	if !strings.Contains(out, "Decided by <@"+testMod+">") || !strings.Contains(out, `"label":"Open match post","style":5`) ||
		!strings.Contains(out, `"url":"https://discord.com/channels/main/battles/m5503"`) {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 5503); got.Report.State != StateFinal || got.Report.Outcome != sc(2, 0, 0) {
		t.Fatalf("%+v", got.Report)
	}
	// Pressed again (or another server's queue): already decided, nothing more.
	b.onInteraction(b.s, button(testMain, mod, "x17:mq:5503:b:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "Already decided by") {
		t.Fatal(out)
	}
}

// U16 (wording audit M43): after /mod rating same-person, Cancel their recent matches opens the cancel-pair preview.
func TestBatch55SamePersonButtonPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, "DELETE FROM rating_same_person"); err != nil {
		t.Fatal(err)
	}
	b51Match(t, s, 5504, "111", "222", 11, 12)
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("rating", subOpt("same-person", userOpt("a", "111"), userOpt("b", "222")))))
	calls := fd.take()
	var ids []string
	undo := 0
	for _, id := range customIDs(calls) {
		if strings.HasPrefix(id, "x57:u:") { // batch 57: the mod-log lines' Undo
			undo++
			continue
		}
		ids = append(ids, id)
	}
	if undo != 2 || len(ids) != 1 || ids[0] != "x17:cp:111:222:"+testMod {
		t.Fatal(sent17(calls))
	}
	b.onInteraction(b.s, button(testMain, mod, ids[0]))
	calls = fd.take()
	if out := sent17(calls); !strings.Contains(out, "**Cancel 1 match of <@111> and <@222>?**") || !strings.Contains(out, "x17:cf:p:"+testMod) {
		t.Fatal(out)
	}
}

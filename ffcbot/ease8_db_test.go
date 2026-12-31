package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Undo under the answers, the ways back to the tournament card, the notes' buttons and leaving, with a real database.

// answer8: the text of the last answer to the press.
func answer8(calls []discordCall) string {
	for k := len(calls) - 1; k >= 0; k-- {
		if strings.Contains(calls[k].Path, "/webhooks/") || strings.Contains(calls[k].Path, "/callback") {
			return calls[k].Body
		}
	}
	return ""
}

func TestUndoOnTheAnswerPostgres(t *testing.T) {
	c := cup198(t, FormatDoubleElim)
	card := fmt.Sprintf("x59:ct:%d:9", c.tr.ID)
	gone := c.state().Ps[0].ID
	ans := answer8(c.press(fmt.Sprintf("x17:tf:%d:%s:9", c.tr.ID, gone)))
	undo := fmt.Sprintf("x57:u:%d", lastAction(t, c.s).ID)
	if !strings.Contains(ans, undo) || !strings.Contains(ans, card) || strings.Contains(ans, "mod log line") {
		t.Fatal(ans)
	}
	// Keep it, and the undo itself, lead back to the card.
	keep := fmt.Sprintf("x59:kt:%d:9", c.tr.ID)
	if ans = answer8(c.press(undo)); !strings.Contains(ans, keep) {
		t.Fatal(ans)
	}
	if ans = answer8(c.press(keep)); !strings.Contains(ans, "Nothing changed.") || !strings.Contains(ans, card) {
		t.Fatal(ans)
	}
	if ans = answer8(c.press(strings.Replace(undo, ":u:", ":uy:", 1) + ":9")); !strings.Contains(ans, "Undone.") || !strings.Contains(ans, card) {
		t.Fatal(ans)
	}
	if st := c.state(); st.player(gone).Dropped {
		t.Fatal("still out")
	}
	// Somebody else's prompt, and a player.
	c.b.onInteraction(c.b.s, button(testOff, member("10", testModRole), keep))
	if out := sent17(c.rd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	c.b.onInteraction(c.b.s, button(testOff, member("1001"), undo))
	if out := sent17(c.rd.take()); !strings.Contains(out, "Only members with the ") {
		t.Fatal(out)
	}
	// Who may run tournaments without the mod role can undo there, and only that.
	setup := member("1003")
	setup.Permissions = discordgo.PermissionManageGuild
	a := lastAction(t, c.s)
	c.b.onInteraction(c.b.s, button(testOff, setup, fmt.Sprintf("x57:u:%d", a.ID)))
	if out := sent17(c.rd.take()); !strings.Contains(out, "**Undo this?**") {
		t.Fatal(out)
	}
	id, err := c.s.AddModAction(context.Background(), ModAction{At: c.b.now(), Mod: "9", Guild: testOff, Kind: ActTierRemove, Target: "x", Before: &ActSnap{}, After: &ActSnap{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, press := range []string{fmt.Sprintf("x57:u:%d", id), fmt.Sprintf("x57:uy:%d:1003", id)} {
		c.b.onInteraction(c.b.s, button(testOff, setup, press))
		if out := sent17(c.rd.take()); !strings.Contains(out, "Only members with the ") {
			t.Fatal(press, out)
		}
	}
}

// A player who leaves after the start is a line with Undo in the mod log.
func TestLeaveHasUndoPostgres(t *testing.T) {
	c := cup198(t, FormatDoubleElim)
	p := c.state().Ps[1].ID
	c.rd.take()
	c.b.onInteraction(c.b.s, button(testOff, member(p), fmt.Sprintf("x17:lv:%d:%s", c.tr.ID, p)))
	calls := c.rd.take()
	a, now := lastAction(t, c.s), c.state()
	if a.Kind != ActTRemove || a.Mod != "" || a.A != p || len(undoIDs(calls)) != 1 || !now.player(p).Dropped {
		t.Fatalf("%+v %s", a, sent17(calls))
	}
	if strings.Contains(answer8(calls), "x57:u:") {
		t.Fatal("the player got Undo")
	}
	c.undo()
	if st := c.state(); st.player(p).Dropped || st.Ms[0].State == TMDone && st.Ms[1].State == TMDone {
		t.Fatal(dump198(st))
	}
}

// Sign-ups closed by their deadline: Leave asks first; the start time and the deadline each give the mods one note.
func TestClosedSignupsPostgres(t *testing.T) {
	b, rd, fs, s := b17cBot(t)
	ctx := context.Background()
	tr := &Tournament{GuildID: testOff, Name: "Cup", Format: FormatSwiss, BestOf: 3, Seeding: "elo", CreatedBy: "9", SignupDeadline: b.now().Add(time.Hour)}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	starts := b.now().Add(2 * time.Hour)
	if err := s.SaveTournamentEvent(ctx, TEvent{TID: tr.ID, StartsAt: starts, Gone: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPlayer(ctx, tr.ID, "1001", 1000); err != nil {
		t.Fatal(err)
	}
	b.signupsClosed(ctx)
	if out := sent17(rd.take()); strings.Contains(out, "have closed") || strings.Contains(out, "should start") {
		t.Fatal(out)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE tournaments SET signup_deadline = $2 WHERE id = $1`, tr.ID, b.now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	b.signupsClosed(ctx)
	if out := sent17(rd.take()); !strings.Contains(out, "have closed with 1 player.") || !strings.Contains(out, "x57:go:tournament") || strings.Contains(out, "should start") {
		t.Fatal(out)
	}
	if err := s.SaveTournamentEvent(ctx, TEvent{TID: tr.ID, StartsAt: b.now().Add(-time.Second), Gone: true}); err != nil {
		t.Fatal(err)
	}
	b.signupsClosed(ctx)
	if out := sent17(rd.take()); !strings.Contains(out, "**Cup** should start now, with 1 player.") || strings.Contains(out, "have closed") {
		t.Fatal(out)
	}
	b.signupsClosed(ctx)
	if out := sent17(rd.take()); strings.Contains(out, "should start") {
		t.Fatal("told twice: ", out)
	}
	b.onInteraction(b.s, button(testOff, member("1001"), fmt.Sprintf("x17:sl:%d", tr.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "Sign-ups are closed, so you can't join again.") {
		t.Fatal(out)
	}
	if ps, _ := s.Players(ctx, tr.ID); len(ps) != 1 {
		t.Fatal("left without the question")
	}
	b.onInteraction(b.s, button(testOff, member("1001"), fmt.Sprintf("x17:lv:%d:1001", tr.ID)))
	if ps, _ := s.Players(ctx, tr.ID); len(ps) != 0 {
		t.Fatal(sent17(rd.take()))
	}
	// Without a linked game: the button to link.
	open := &Tournament{GuildID: testMain, Name: "Cup 2", Format: FormatSwiss, BestOf: 3, Seeding: "elo", CreatedBy: "9"}
	if err := s.CreateTournament(ctx, open); err != nil {
		t.Fatal(err)
	}
	rd.take()
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b.onInteraction(b.s, button(testMain, member("777777"), fmt.Sprintf("x17:sj:%d", open.ID)))
	if out := sent17(rd.take()); !strings.Contains(out, "Then select **Sign up** again.") || !strings.Contains(out, `"label":"Link my game"`) {
		t.Fatal(out)
	}
}

// A Discord that still shows the commands of before batch 198: the card, privately; the typed options of create aren't lost silently.
func TestGoneTournamentCommandsPostgres(t *testing.T) {
	c := cup198(t, FormatDoubleElim)
	mod := member("9", testModRole)
	for sub := range goneTournamentSubs {
		c.rd.take()
		c.b.onInteraction(c.b.s, slash(testOff, mod, "mod", groupOpt("tournament", subOpt(sub, intOpt("match", 1)))))
		if out := sent17(c.rd.take()); !strings.Contains(out, goneCommandNote) || !strings.Contains(out, "**Winter Cup** · running") || !strings.Contains(out, `"flags":64`) {
			t.Fatal(sub, out)
		}
		c.b.onInteraction(c.b.s, slash(testOff, member("1001"), "mod", groupOpt("tournament", subOpt(sub))))
		if out := sent17(c.rd.take()); !strings.Contains(out, "Only this server's mods can do that.") {
			t.Fatal(sub, out)
		}
	}
	c.b.onInteraction(c.b.s, slash(testMain, mod, "mod", groupOpt("tournament", subOpt("create", strOpt("name", "Old Cup"), strOpt("format", FormatSwiss), intOpt("best_of", 5)))))
	if out := sent17(c.rd.take()); !strings.Contains(out, "**New tournament: Old Cup**") || !strings.Contains(out, "Only the name was taken over.") {
		t.Fatal(out)
	}
}

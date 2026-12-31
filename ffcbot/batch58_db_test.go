package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 58 database tests (FFCBOT_TEST_PG): the mods' who-won card from the command, Mod tools, the post's Apps menu
// and the dashboard; its preview, Yes, the record and Undo; Add a match with the card; disagreements decided on the
// dashboard only (with an open one from before the change still decidable); permissions.

// b58ID: the first custom id in calls with prefix ("" = none).
func b58ID(calls []discordCall, prefix string) string {
	for _, id := range customIDs(calls) {
		if strings.HasPrefix(id, prefix) {
			return id
		}
	}
	return ""
}

// U12 + M24 + M25: /mod match fix-score without numbers opens the card; a tier, then the same winner keeps the score
// with the new tier; the usual preview; Yes is logged with Undo, and Undo puts the old tier back.
func TestBatch58FixCardUndoPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	b57Final(t, b, s, 5801, "111", "222", ClaimWithTier(sc(3, 1, 0), "A"))
	fd.take()
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("fix-score", intOpt("match", 5801))))
	out := sent17(fd.take())
	if !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) || !strings.Contains(out, "**Fix match #5801: player 111 vs player 222**") ||
		!strings.Contains(out, "Now: player 111 3–1 player 222 · A tier.") || !strings.Contains(out, `"custom_id":"x58:w:5801:a:A:`+testMod+`"`) {
		t.Fatal(out)
	}
	// The tier option picks the card's tier.
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("fix-score", intOpt("match", 5801), strOpt("tier", "none"))))
	if out := sent17(fd.take()); !strings.Contains(out, `"custom_id":"x58:w:5801:a:none:`+testMod+`"`) {
		t.Fatal(out)
	}
	// Pick B tier: the card again, in place.
	b.onInteraction(b.s, selectMenu(testMain, mod, "x58:t:5801:"+testMod, true, "B"))
	if out := sent17(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "Tier: **B tier**") ||
		!strings.Contains(out, `"custom_id":"x58:w:5801:a:B:`+testMod+`"`) {
		t.Fatal(out)
	}
	// The same winner: the preview keeps 3–1 with B tier; nothing changes before Yes.
	b.onInteraction(b.s, button(testMain, mod, "x58:w:5801:a:B:"+testMod))
	calls := fd.take()
	out = sent17(calls)
	yes := b58ID(calls, "x17:cf:s:"+testMod+":")
	if !strings.Contains(out, "**Set match `#5801` (<@111> vs <@222>) to <@111> 3–1 <@222> (B tier)?**") || !strings.Contains(out, "Nothing changes until you select **Yes**.") ||
		!strings.HasSuffix(yes, ":5801:"+ClaimWithTier(sc(3, 1, 0), "B")) || !strings.Contains(out, `"label":"Don't change it"`) {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 5801); m.Report.Outcome != ClaimWithTier(sc(3, 1, 0), "A") {
		t.Fatal("changed before Yes")
	}
	// Another mod can't select this Yes.
	b.onInteraction(b.s, button(testMain, member("777", testModRole), yes))
	if out := sent17(fd.take()); !strings.Contains(out, "That button isn't yours.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, yes))
	calls = fd.take()
	if out := sent17(calls); !strings.Contains(out, "Match `#5801` set to <@111> 3–1 <@222> (B tier).") || !strings.Contains(out, "x57:u:") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 5801); m.Report.Outcome != ClaimWithTier(sc(3, 1, 0), "B") || m.Report.FinalBy != "mod:"+testMod {
		t.Fatal(m.Report)
	}
	a := lastAction(t, s)
	undo := fmt.Sprintf("x57:u:%d", a.ID)
	if a.Kind != ActScore || a.Target != "5801" || a.Mod != testMod || len(undoIDs(calls)) == 0 || undoIDs(calls)[0] != undo {
		t.Fatalf("%+v %v", a, undoIDs(calls))
	}
	// Undo: the prompt, then Yes: the A tier is back.
	b.onInteraction(b.s, button(testMain, mod, undo))
	if out := sent17(fd.take()); !strings.Contains(out, "**Undo this?**") || !strings.Contains(out, "(A tier)") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, fmt.Sprintf("x57:uy:%d:%s", a.ID, testMod)))
	if out := sent17(fd.take()); !strings.Contains(out, "Undone.") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 5801); m.Report.Outcome != ClaimWithTier(sc(3, 1, 0), "A") {
		t.Fatal(m.Report)
	}
	// The typed numbers still work (the preview at once).
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("fix-score", intOpt("match", 5801), intOpt("a_wins", 0), intOpt("b_wins", 2))))
	if out := sent17(fd.take()); !strings.Contains(out, "to <@111> 0–2 <@222> (A tier)?**") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("fix-score", intOpt("match", 5801), intOpt("a_wins", 0), intOpt("b_wins", 0))))
	if out := sent17(fd.take()); !strings.Contains(out, "Enter at least one battle") {
		t.Fatal(out)
	}
}

// U12: It doesn't count, Draw and Add exact score (prefilled, then the preview); the card refuses a mod's own match, a
// player, another mod's card and a cancelled match.
func TestBatch58FixCardPicksPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	b57Final(t, b, s, 5802, "111", "222", sc(2, 1, 0))
	fd.take()
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, button(testMain, mod, "x58:w:5802:n:none:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "doesn't count?**") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:w:5802:d:none:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "to <@111> 0–0 <@222> (1 draw)?**") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:w:5802:e:C:"+testMod))
	out := sent17(fd.take())
	if !strings.Contains(out, `"type":9`) || !strings.Contains(out, `"custom_id":"x58:f:5802:C:`+testMod+`"`) || !strings.Contains(out, `"label":"player 111's wins"`) ||
		!strings.Contains(out, `"value":"2"`) || !strings.Contains(out, `"title":"Match #5802: the exact score"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modal(testMain, mod, "x58:f:5802:C:"+testMod, map[string]string{"a": "", "b": "1"}))
	if out := sent17(fd.take()); !strings.Contains(out, "Type numbers from 0 to 20") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modal(testMain, mod, "x58:f:5802:C:"+testMod, map[string]string{"a": "1", "b": "3", "d": "1"}))
	calls := fd.take()
	if out := sent17(calls); !strings.Contains(out, "to <@111> 1–3 <@222> (1 draw) (C tier)?**") || !strings.HasSuffix(b58ID(calls, "x17:cf:s:"), ClaimWithTier(sc(1, 3, 1), "C")) {
		t.Fatal(out)
	}
	// Permissions.
	b.onInteraction(b.s, button(testMain, member("111", testModRole), "x58:w:5802:a:none:111"))
	if out := sent17(fd.take()); !strings.Contains(out, OwnMatchText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("222", testModRole), "match", subOpt("fix-score", intOpt("match", 5802))))
	if out := sent17(fd.take()); !strings.Contains(out, OwnMatchText) || strings.Contains(out, "x58:w:") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("333"), "x58:w:5802:a:none:333"))
	if out := sent17(fd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("777", testModRole), "x58:w:5802:a:none:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	old, _ := s.Match(ctx, 5802) // cancelled before batch 198
	old.Report.State, old.Report.VoidedBy = StateVoid, testMod
	if err := s.SaveReport(ctx, old); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:o:5802:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, SetScoreRefusedText) {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 5802); m.Report.State != StateVoid {
		t.Fatal(m.Report)
	}
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("fix-score", intOpt("match", 999999))))
	if out := sent17(fd.take()); !strings.Contains(out, "That match can't be found.") {
		t.Fatal(out)
	}
}

// M20: Fix this match on the battle post (or a mod-queue post) opens the card for that match; mods only, never their
// own match; another message isn't a match post.
func TestBatch58FixFromPostPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	b57Final(t, b, s, 5803, "111", "222", sc(1, 0, 0))
	if err := s.AddPost(ctx, Post{MatchID: 5803, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: "m5803"}); err != nil {
		t.Fatal(err)
	}
	fd.take()
	mod := member(testMod, testModRole)
	fix := func(m *discordgo.Member, msg string) string {
		b.onInteraction(b.s, menu(testMain, m, FixMatchMenu, discordgo.MessageApplicationCommand, msg,
			&discordgo.ApplicationCommandInteractionDataResolved{Messages: map[string]*discordgo.Message{msg: {ID: msg}}}))
		return sent17(fd.take())
	}
	if out := fix(mod, "m5803"); !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) || !strings.Contains(out, "**Fix match #5803:") ||
		!strings.Contains(out, `"custom_id":"x58:w:5803:b:none:`+testMod+`"`) {
		t.Fatal(out)
	}
	if out := fix(member("333"), "m5803"); !strings.Contains(out, "Only members with the") || strings.Contains(out, "x58:") {
		t.Fatal(out)
	}
	if out := fix(member("111", testModRole), "m5803"); !strings.Contains(out, OwnMatchText) || strings.Contains(out, "x58:") {
		t.Fatal(out)
	}
	if out := fix(mod, "chat123"); !strings.Contains(out, NotMatchPostText) {
		t.Fatal(out)
	}
	// The pick from there: the preview.
	b.onInteraction(b.s, button(testMain, mod, "x58:w:5803:b:none:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "**Set match `#5803` (<@111> vs <@222>) to <@111> 0–1 <@222>?**") {
		t.Fatal(out)
	}
}

// U12 (enter): /mod match enter without numbers: the card, a pick asks first, Yes adds it once (logged), Don't add
// it adds nothing; "yesterday 9pm" is read; only that mod's card.
func TestBatch58EnterCardPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("enter", userOpt("a", "111"), userOpt("b", "222"), strOpt("time", "yesterday 9pm"), strOpt("tier", "A"))))
	calls := fd.take()
	out := sent17(calls)
	pick := b58ID(calls, "x58:n:")
	if !strings.Contains(out, "**Add a match: player 111 vs player 222**") || !strings.Contains(out, "Tier: **A tier**") || !strings.Contains(out, `"flags":64`) ||
		!strings.HasSuffix(pick, ":a:A:"+testMod) {
		t.Fatal(out)
	}
	key := strings.Split(pick, ":")[2]
	// Another mod can't use it; Don't add it adds nothing.
	b.onInteraction(b.s, button(testMain, member("777", testModRole), pick))
	if out := sent17(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:n:"+key+":b:A:"+testMod))
	calls = fd.take()
	if out := sent17(calls); !strings.Contains(out, "**Add match: player 111 0–1 player 222 (A tier), played <t:") || b58ID(calls, "x58:ny:") != "x58:ny:"+key+":"+testMod {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:nk:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "Nothing was added.") {
		t.Fatal(out)
	}
	// The exact score form, then Yes.
	b.onInteraction(b.s, button(testMain, mod, "x58:n:"+key+":e:A:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, `"type":9`) || !strings.Contains(out, `"custom_id":"x58:nf:`+key+`:A:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modal(testMain, mod, "x58:nf:"+key+":A:"+testMod, map[string]string{"a": "3", "b": "2"}))
	if out := sent17(fd.take()); !strings.Contains(out, "**Add match: player 111 3–2 player 222 (A tier)") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:ny:"+key+":"+testMod))
	out = sent17(fd.take())
	if !strings.Contains(out, "Added the match: ") || !strings.Contains(out, "<@111> 3–2 <@222>, A tier. Ratings recalculated.") {
		t.Fatal(out)
	}
	a := lastAction(t, s)
	if a.Kind != ActEnter || a.A != "111" || a.B != "222" {
		t.Fatalf("%+v", a)
	}
	var id int64
	fmt.Sscan(a.Target, &id)
	m, err := s.Match(ctx, id)
	loc := b.zone()
	if err != nil || m.Report.State != StateFinal || m.Report.Outcome != ClaimWithTier(sc(3, 2, 0), "A") || m.StartedAt.In(loc).Hour() != 21 ||
		m.StartedAt.In(loc).Day() != time.Now().In(loc).AddDate(0, 0, -1).Day() {
		t.Fatal(m, err)
	}
	// A second Yes adds nothing.
	b.onInteraction(b.s, button(testMain, mod, "x58:ny:"+key+":"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, StaleButtonText) {
		t.Fatal(out)
	}
	if a2 := lastAction(t, s); a2.ID != a.ID {
		t.Fatal("added twice")
	}
	// Own match: refused before the card.
	b.onInteraction(b.s, slash(testMain, member("111", testModRole), "match", subOpt("enter", userOpt("a", "111"), userOpt("b", "222"))))
	if out := sent17(fd.take()); !strings.Contains(out, OwnMatchText) || strings.Contains(out, "x58:") {
		t.Fatal(out)
	}
}

// U7: in a server with a Mod dashboard post, a new disagreement gets no mod-queue post (it is on the dashboard); a
// server without one still gets it; the 48-hour reminder points to the dashboard.
func TestBatch58DashboardOnlyPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	ctx := context.Background()
	if err := s.SetMeta(ctx, "dashboard_channel:"+testMain, "dash"); err != nil {
		t.Fatal(err)
	}
	// Different home servers: before, both mod queues got a post.
	_ = s.SetHome(ctx, "111", testOff, HomeFromLink)
	_ = s.SetHome(ctx, "222", testMain, HomeFromUser)
	dispute := func(id int64, ago time.Duration) *Match {
		m := b51Match(t, s, id, "111", "222", 11, 12)
		m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(2, 0, 0), ClaimB: sc(0, 2, 0), DisputedAt: time.Now().Add(-ago)}
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := dispute(5804, 49*time.Hour)
	g.take()
	b.postModQueue(ctx, m)
	calls := g.take()
	if len(callsTo(calls, "POST", "/channels/mq/messages")) != 0 || len(callsTo(calls, "POST", "/channels/oq/messages")) != 1 {
		t.Fatal(sent17(calls))
	}
	ps, _ := s.Posts(ctx, 5804)
	if len(ps) != 1 || ps[0].GuildID != testOff || ps[0].Kind != "modq" {
		t.Fatal(ps)
	}
	// The dashboard lists it.
	if d := b.dashData(ctx, b.guild(testMain)); len(d.Disputes) != 1 || d.Disputes[0].ID != 5804 {
		t.Fatal(d.Disputes)
	}
	b.tickDisputes(time.Now())
	calls = g.take()
	mq, oq := sent17(callsTo(calls, "POST", "/channels/mq/messages")), sent17(callsTo(calls, "POST", "/channels/oq/messages"))
	if !strings.Contains(mq, "waited over 48 hours for a mod. Select **Decide score** on the **Mod dashboard**.") ||
		!strings.Contains(oq, "waited over 48 hours for a mod.") || strings.Contains(oq, "Mod dashboard") {
		t.Fatal(mq, oq)
	}
	// Both servers with a dashboard: no mod-queue post at all.
	if err := s.SetMeta(ctx, "dashboard_channel:"+testOff, "dash2"); err != nil {
		t.Fatal(err)
	}
	m = dispute(5805, time.Hour)
	g.take()
	b.postModQueue(ctx, m)
	if calls := g.take(); len(callsTo(calls, "POST", "/channels/mq/messages"))+len(callsTo(calls, "POST", "/channels/oq/messages")) != 0 {
		t.Fatal(sent17(calls))
	}
	if ps, _ := s.Posts(ctx, 5805); len(ps) != 0 {
		t.Fatal(ps)
	}
}

// U7: decided on the dashboard: Decide score, then Another score (the who-won card) and Yes. An open disagreement
// from before the change (its mod-queue post in a server that has a dashboard now) is still decidable from its post,
// and the post shows the decision.
func TestBatch58DashboardDecidePostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	if err := s.SetMeta(ctx, "dashboard_channel:"+testMain, "dash"); err != nil {
		t.Fatal(err)
	}
	mod := member(testMod, testModRole)
	dispute := func(id int64) {
		m := b51Match(t, s, id, "111", "222", 11, 12)
		m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(2, 0, 0), ClaimB: sc(0, 2, 0), DisputedAt: time.Now()}
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	dispute(5806)
	fd.take()
	b.onInteraction(b.s, button(testMain, mod, "x17:dd:5806"))
	calls := fd.take()
	another := b58ID(calls, "x58:o:")
	if another != "x58:o:5806:"+testMod || !strings.Contains(sent17(calls), `"flags":64`) {
		t.Fatal(sent17(calls))
	}
	b.onInteraction(b.s, button(testMain, member("111", testModRole), "x17:dd:5806"))
	if out := sent17(fd.take()); !strings.Contains(out, OwnMatchText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("777", testModRole), another))
	if out := sent17(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	ephemeral := button(testMain, mod, another)
	ephemeral.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	b.onInteraction(b.s, ephemeral)
	if out := sent17(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "Now: the players' scores differ.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x58:w:5806:d:none:"+testMod))
	calls = fd.take()
	yes := b58ID(calls, "x17:cf:s:")
	if !strings.Contains(sent17(calls), "to <@111> 0–0 <@222> (1 draw)?**") || yes == "" {
		t.Fatal(sent17(calls))
	}
	b.onInteraction(b.s, button(testMain, mod, yes))
	fd.take()
	if m, _ := s.Match(ctx, 5806); m.Report.State != StateFinal || m.Report.Outcome != sc(0, 0, 1) {
		t.Fatal(m.Report)
	}
	// From before the change: a mod-queue post with its buttons, in a server that has a dashboard now.
	dispute(5807)
	if err := s.AddPost(ctx, Post{MatchID: 5807, GuildID: testMain, Kind: "modq", ChannelID: "mq", MessageID: "q5807"}); err != nil {
		t.Fatal(err)
	}
	fd.take()
	b55Do(t, b, fd.take, button(testMain, mod, "mod:5807:a"))
	calls = fd.take()
	if out := sent17(calls); !strings.Contains(out, "Decided by <@"+testMod+">") {
		t.Fatal(out)
	}
	if len(callsTo(calls, "PATCH", "/channels/mq/messages/q5807")) == 0 {
		t.Fatal("the old post doesn't show the decision", sent17(calls))
	}
	if m, _ := s.Match(ctx, 5807); m.Report.State != StateFinal || m.Report.Outcome != sc(2, 0, 0) {
		t.Fatal(m.Report)
	}
	// Its Fix this match works too (the mod-queue post is a match post).
	b57Final(t, b, s, 5808, "111", "222", sc(1, 0, 0))
	_ = s.AddPost(ctx, Post{MatchID: 5808, GuildID: testMain, Kind: "modq", ChannelID: "mq", MessageID: "q5808"})
	fd.take()
	b.onInteraction(b.s, menu(testMain, mod, FixMatchMenu, discordgo.MessageApplicationCommand, "q5808", nil))
	if out := sent17(fd.take()); !strings.Contains(out, "**Fix match #5808:") {
		t.Fatal(out)
	}
}

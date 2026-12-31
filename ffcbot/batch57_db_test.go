package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 57 database tests (FFCBOT_TEST_PG): the mod action record, Undo (un-cancel, fix score, cancel-pair, pairs,
// board, tier; 24 hours; own match; changed since), the player lookup, the pairs list, the board, Mod tools, the
// account move, "Post this help for a player" and the forget-me / transfer rewrite.

func b57Bot(t *testing.T) (*Bot, *fakeDiscord, *fakeServer, *Store) {
	t.Helper()
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	for _, tb := range []string{"mod_actions", "rating_allowed_pairs", "rating_same_person", "lfb_entries"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	b.noPace = true
	b.b17.sync = true
	return b, fd, fs, s
}

// b57Final: a final match of a and bb (score claim) that started an hour ago.
func b57Final(t *testing.T, b *Bot, s *Store, id int64, a, bb, claim string) *Match {
	t.Helper()
	ctx := context.Background()
	m := b51Match(t, s, id, a, bb, 11, 12)
	m.Report.SetScore(claim, "9", time.Now().Add(-30*time.Minute))
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	b.replay(ctx)
	return m
}

// undoIDs: the Undo buttons in the calls.
func undoIDs(calls []discordCall) []string {
	var out []string
	for _, id := range customIDs(calls) {
		if strings.HasPrefix(id, "x57:u:") {
			out = append(out, id)
		}
	}
	return out
}

func lastAction(t *testing.T, s *Store) ModAction {
	t.Helper()
	as, err := s.RecentModActions(context.Background(), 1)
	if err != nil || len(as) != 1 {
		t.Fatal(as, err)
	}
	return as[0]
}

// M29 + M25 + M21: cancel is recorded with its before/after, its mod-log lines carry Undo; Undo asks first (with the
// rating effect), only the asking mod's Yes acts, a player and the mod who played are refused, the match is final
// again with the old ratings, the undo is logged and recorded, and a second undo is refused.
func TestBatch57UncancelPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	b57Final(t, b, s, 5701, "111", "222", sc(3, 1, 0))
	before, _ := s.Ratings(ctx)
	fd.take()
	if out, undo := b.applySetScore(testMod, testMain, true, 5701, ClaimDNF); !strings.Contains(out, "Match `#5701` doesn't count now") || undo == 0 {
		t.Fatal(out)
	}
	calls := fd.take()
	ids := undoIDs(calls)
	a := lastAction(t, s)
	want := fmt.Sprintf("x57:u:%d", a.ID)
	if len(ids) != 2 || ids[0] != want || ids[1] != want || len(callsTo(calls, "POST", "/channels/"+testModLog+"/messages")) != 1 {
		t.Fatal(ids, sent17(calls))
	}
	if a.Kind != ActScore || a.Mod != testMod || a.Guild != testMain || a.Target != "5701" || a.A != "111" || a.B != "222" ||
		a.Before == nil || a.Before.Matches[0].Report.State != StateFinal || a.After.Matches[0].Report.Outcome != ClaimDNF ||
		!strings.Contains(a.Summary, "that match `#5701` (<@111> vs <@222>) doesn't count.") {
		t.Fatalf("%+v", a)
	}
	mod, other := member(testMod, testModRole), member("777", testModRole)
	// A player can't; the mod who played in it can't.
	b.onInteraction(b.s, button(testMain, member("111"), want))
	if out := sent17(fd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("111", testModRole), want))
	if out := sent17(fd.take()); !strings.Contains(out, UndoOwnText) {
		t.Fatal(out)
	}
	// The prompt: what changes back, the rating effect, Yes / Keep it for the asking mod.
	b.onInteraction(b.s, button(testMain, mod, want))
	out := sent17(fd.take())
	yes := fmt.Sprintf("x57:uy:%d:%s", a.ID, testMod)
	if !strings.Contains(out, "**Undo this?** <@"+testMod+"> decided in ") || !strings.Contains(out, "Match `#5701` goes back to: final, <@111> 3–1 <@222>.") ||
		!strings.Contains(out, "This changes 2 players' ratings") || !strings.Contains(out, "Nothing changes until you select **Yes**.") ||
		!strings.Contains(out, `"custom_id":"`+yes+`"`) || !strings.Contains(out, `"label":"Keep it"`) || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 5701); m.Report.Outcome != ClaimDNF {
		t.Fatal("changed before Yes")
	}
	b.onInteraction(b.s, button(testMain, other, yes))
	if out := sent17(fd.take()); !strings.Contains(out, NotYourButtonText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x57:uk:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "Nothing changed.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, yes))
	calls = fd.take()
	out = sent17(calls)
	if !strings.Contains(out, "Undone. The mod log says so.") || !strings.Contains(out, "<@"+testMod+"> undid this (in ") {
		t.Fatal(out)
	}
	if len(undoIDs(calls)) != 0 {
		t.Fatal("an undo has no Undo")
	}
	m, _ := s.Match(ctx, 5701)
	if m.Report.State != StateFinal || m.Report.Outcome != sc(3, 1, 0) {
		t.Fatal(m.Report)
	}
	after, _ := s.Ratings(ctx)
	shown := func(rs map[string]*PlayerRating, id string) int {
		if r := rs[id]; r != nil {
			return Shown(r.Rating)
		}
		return -1
	}
	for _, id := range []string{"111", "222"} {
		if shown(after, id) != shown(before, id) {
			t.Fatal("rating not back", id)
		}
	}
	u := lastAction(t, s)
	if u.Kind != ActUndo || u.UndoOf != a.ID || u.Mod != testMod {
		t.Fatalf("%+v", u)
	}
	if got, _, _ := s.ModActionByID(ctx, a.ID); got.UndoneBy != testMod || got.UndoneAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	// Again: already undone (the prompt and a stale Yes).
	b.onInteraction(b.s, button(testMain, other, want))
	if out := sent17(fd.take()); !strings.Contains(out, "Already undone by <@"+testMod+">") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, yes))
	if out := sent17(fd.take()); !strings.Contains(out, "Already undone by") {
		t.Fatal(out)
	}
}

// M25: Fix a score can be undone; after 24 hours it can't; when the match changed since, nothing happens (and it can
// still be undone later in the right state); a cancel-pair puts every match back.
func TestBatch57UndoScoreExpiryChangedPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	b57Final(t, b, s, 5702, "111", "222", sc(2, 0, 0))
	fd.take()
	if out, undo := b.applySetScore(testMod, testMain, true, 5702, sc(0, 2, 0)); undo == 0 {
		t.Fatal(out)
	}
	first := lastAction(t, s)
	if first.Kind != ActScore || first.Before.Matches[0].Report.Outcome != sc(2, 0, 0) || first.After.Matches[0].Report.Outcome != sc(0, 2, 0) {
		t.Fatalf("%+v", first)
	}
	_, _ = b.applySetScore(testMod, testMain, true, 5702, sc(1, 2, 0))
	second := lastAction(t, s)
	fd.take()
	// The first fix: the match changed since.
	b.onInteraction(b.s, button(testMain, mod, fmt.Sprintf("x57:u:%d", first.ID)))
	if out := sent17(fd.take()); !strings.Contains(out, UndoChangedText) {
		t.Fatal(out)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, first.ID); msg != UndoChangedText {
		t.Fatal(msg)
	}
	if got, _, _ := s.ModActionByID(ctx, first.ID); !got.UndoneAt.IsZero() {
		t.Fatal("refused undo kept its claim")
	}
	// 25 hours later: too late.
	real := b.now
	b.now = func() time.Time { return real().Add(25 * time.Hour) }
	b.onInteraction(b.s, button(testMain, mod, fmt.Sprintf("x57:u:%d", second.ID)))
	if out := sent17(fd.take()); !strings.Contains(out, "Undo is only possible for 24 hours.") {
		t.Fatal(out)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, second.ID); !strings.Contains(msg, "only possible for 24 hours") {
		t.Fatal(msg)
	}
	if ok, _ := s.ClaimUndo(ctx, second.ID, testMod, b.now(), b.now().Add(-UndoWindow)); ok {
		t.Fatal("claimed after 24 h")
	}
	b.now = real
	// In time: back to 0–2, then the first fix fits again and goes back to 2–0.
	if msg := b.undoDo(b.guild(testMain), testMod, second.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if m, _ := s.Match(ctx, 5702); m.Report.Outcome != sc(0, 2, 0) {
		t.Fatal(m.Report.Outcome)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, first.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if m, _ := s.Match(ctx, 5702); m.Report.Outcome != sc(2, 0, 0) || m.Report.State != StateFinal {
		t.Fatal(m.Report)
	}
	// Cancel-pair: two open matches; Undo puts both back.
	b51Match(t, s, 5703, "333", "444", 1, 2)
	b51Match(t, s, 5704, "444", "333", 2, 1)
	if out, _ := b.applyVoidPair(testMod, testMain, true, "333", "444"); !strings.Contains(out, "Took out 2 matches") {
		t.Fatal(out)
	}
	cp := lastAction(t, s)
	if cp.Kind != ActCancelPair || cp.Target != "5703,5704" || len(cp.Before.Matches) != 2 {
		t.Fatalf("%+v", cp)
	}
	fd.take()
	b.onInteraction(b.s, button(testMain, mod, fmt.Sprintf("x57:u:%d", cp.ID)))
	if out := sent17(fd.take()); !strings.Contains(out, "2 matches go back to how they were") {
		t.Fatal(out)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, cp.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	for _, id := range []int64{5703, 5704} {
		if m, _ := s.Match(ctx, id); m.Report.State != StatePending {
			t.Fatal(id, m.Report.State)
		}
	}
}

// M60 + M25: the pairs list with Remove (never the mod's own pair), and Undo of a pair mark both ways.
func TestBatch57PairsPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt("rating", subOpt("allow-pair", userOpt("a", "111"), userOpt("b", "222")))))
	allow := lastAction(t, s)
	if allow.Kind != ActAllowPair || allow.A != "111" || allow.B != "222" || *allow.After.On != true || len(undoIDs(fd.take())) != 3 {
		t.Fatalf("%+v", allow)
	}
	if _, err := s.MarkSamePerson(ctx, "111", "333", "777", time.Now()); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt(playerGroup, subOpt("pairs"))))
	calls := fd.take()
	out := sent17(calls)
	if !strings.Contains(out, "**Pairs of accounts** · 2") || !strings.Contains(out, "One person: ") || !strings.Contains(out, "Allowed: ") ||
		!strings.Contains(out, `"x57:pr:s:111:333:`+testMod+`"`) || !strings.Contains(out, `"x57:pr:a:111:222:`+testMod+`"`) {
		t.Fatal(out)
	}
	// The mod who is in a pair can't remove it.
	b.onInteraction(b.s, button(testMain, member("111", testModRole), "x57:pr:s:111:333:111"))
	if out := sent17(fd.take()); !strings.Contains(out, "That's your own pair") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x57:pr:s:111:333:"+testMod))
	calls = fd.take()
	if out := sent17(calls); !strings.Contains(out, "Removed <@111> + <@333>.") || !strings.Contains(out, "x57:u:") || !strings.Contains(out, "took <@111> and <@333> off the one-person list") ||
		len(undoIDs(calls)) != 3 {
		t.Fatal(out)
	}
	if sp, _ := s.SamePersonPairs(ctx); sp[pairKey("111", "333")] {
		t.Fatal("still marked")
	}
	unmark := lastAction(t, s)
	if unmark.Kind != ActNotSame {
		t.Fatal(unmark.Kind)
	}
	// Undo: marked again; Undo of allow-pair: off the allow-list. The mod who is in the pair is refused.
	b.onInteraction(b.s, button(testMain, member("333", testModRole), fmt.Sprintf("x57:u:%d", unmark.ID)))
	if out := sent17(fd.take()); !strings.Contains(out, UndoOwnText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, fmt.Sprintf("x57:u:%d", unmark.ID)))
	if out := sent17(fd.take()); !strings.Contains(out, "are marked as one person again") {
		t.Fatal(out)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, unmark.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if sp, _ := s.SamePersonPairs(ctx); !sp[pairKey("111", "333")] {
		t.Fatal("not marked again")
	}
	if msg := b.undoDo(b.guild(testMain), testMod, allow.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if ap, _ := s.AllowedPairs(ctx); ap[pairKey("111", "222")] {
		t.Fatal("still allowed")
	}
}

// M38: the board list from Mod tools, Remove (logged, with Undo; never the mod's own entry), Undo puts them back
// until their time would have run out; after that, nothing to put back.
func TestBatch57BoardPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	now := time.Now()
	e := LFBEntry{DiscordID: "111", ProfileID: 5, Name: "Nate", FriendCode: "123456789012", Since: now.Add(-5 * time.Minute), ExpiresAt: now.Add(20 * time.Minute), Tier: "A tier"}
	if _, err := s.SetLFB(ctx, e); err != nil {
		t.Fatal(err)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, false, "board"))
	out := sent17(fd.take())
	if !strings.Contains(out, "**Looking for a battle** · 1 player") || !strings.Contains(out, `"custom_id":"x57:br:111:`+testMod+`"`) || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// Own entry: refused.
	b.onInteraction(b.s, button(testMain, member("111", testModRole), "x57:br:111:111"))
	if out := sent17(fd.take()); !strings.Contains(out, "That's you: select **Stop looking** on the board.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x57:br:111:"+testMod))
	calls := fd.take()
	if out := sent17(calls); !strings.Contains(out, "Took <@111> off the board.") || !strings.Contains(out, "took <@111> off the Looking for a battle board") ||
		len(undoIDs(calls)) != 3 {
		t.Fatal(out)
	}
	if _, on, _ := s.OnBoard(ctx, "111", time.Now()); on {
		t.Fatal("still on the board")
	}
	a := lastAction(t, s)
	if a.Kind != ActBoardRemove || a.A != "111" || a.Before.Board == nil || a.Before.Board.Tier != "A tier" {
		t.Fatalf("%+v", a)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, a.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if got, on, _ := s.OnBoard(ctx, "111", time.Now()); !on || got.Tier != "A tier" || got.ExpiresAt.Sub(e.ExpiresAt).Abs() > time.Millisecond {
		t.Fatal(got, on)
	}
	// Removed again; 21 minutes later its time is over: nothing to put back (and the undo isn't used up).
	b.onInteraction(b.s, button(testMain, mod, "x57:br:111:"+testMod))
	fd.take()
	a = lastAction(t, s)
	real := b.now
	b.now = func() time.Time { return real().Add(21 * time.Minute) }
	if msg := b.undoDo(b.guild(testMain), testMod, a.ID); !strings.Contains(msg, "ran out since") {
		t.Fatal(msg)
	}
	b.now = real
	if got, _, _ := s.ModActionByID(ctx, a.ID); !got.UndoneAt.IsZero() {
		t.Fatal("claim kept")
	}
}

// M55 (in M25): tier-set and tier-remove are recorded with the old tier; Undo puts it back (or takes a new one off).
func TestBatch57TierUndoPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	clearTiers(t, s)
	ctx := context.Background()
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, slash(testMain, mod, "mod", subOpt("tier-set", strOpt("vivosaur", "Aeros"), strOpt("tier", "S"))))
	added := lastAction(t, s)
	b.onInteraction(b.s, slash(testMain, mod, "mod", subOpt("tier-set", strOpt("vivosaur", "Aeros"), strOpt("tier", "A"))))
	moved := lastAction(t, s)
	if len(undoIDs(fd.take())) != 6 || added.Kind != ActTierSet || added.Before.Tier != nil || moved.Before.Tier == nil || moved.Before.Tier.Tier != "S" {
		t.Fatalf("%+v %+v", added, moved)
	}
	// The first set can't be undone while the second is in place.
	if msg := b.undoDo(b.guild(testMain), testMod, added.ID); msg != UndoChangedText {
		t.Fatal(msg)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, moved.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if v, ok, _ := s.VivoTierByName(ctx, "Aeros"); !ok || v.Tier != "S" {
		t.Fatal(v)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, added.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if _, ok, _ := s.VivoTierByName(ctx, "Aeros"); ok {
		t.Fatal("still on the list")
	}
	b.onInteraction(b.s, slash(testMain, mod, "mod", subOpt("tier-set", strOpt("vivosaur", "Aeros"), strOpt("tier", "B"))))
	b.onInteraction(b.s, slash(testMain, mod, "mod", subOpt("tier-remove", strOpt("vivosaur", "Aeros"))))
	rm := lastAction(t, s)
	if rm.Kind != ActTierRemove || rm.Before.Tier.Tier != "B" {
		t.Fatalf("%+v", rm)
	}
	if msg := b.undoDo(b.guild(testMain), testMod, rm.ID); msg != "Undone. The mod log says so." {
		t.Fatal(msg)
	}
	if v, ok, _ := s.VivoTierByName(ctx, "Aeros"); !ok || v.Tier != "B" {
		t.Fatal(v)
	}
}

// M10 + M11 + U17 + U18: the lookup card from the member menu, /mod player lookup (member, name, friend code), the
// Find form, a mod's own card, Move games to another account and Unlink a game.
func TestBatch57LookupPostgres(t *testing.T) {
	b, fd, fs, s := b57Bot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"},`+
		`{"profile_id":6,"discord_id":"111","name":"NateAlt","friend_code":"111122223333","banned":true},`+
		`{"profile_id":7,"discord_id":"222","name":"Natalie","friend_code":"999988887777"}]}`)
	mod := member(testMod, testModRole)
	b57Final(t, b, s, 5705, "111", "222", sc(3, 1, 0))
	b51Match(t, s, 5706, "111", "222", 11, 12)
	if _, err := s.AllowPair(ctx, "111", "333", "777", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHome(ctx, "111", testMain, HomeFromUser); err != nil {
		t.Fatal(err)
	}
	fd.take()
	b.onInteraction(b.s, menu(testMain, mod, LookupMenuName, discordgo.UserApplicationCommand, "111", nil))
	out := sent17(fd.take())
	for _, want := range []string{`"flags":64`, "· <@111> · home server ", "Games: **Nate** `123456 789012`, **NateAlt** `111122 223333` · game ban: yes",
		"open: 1 match waiting for a score", "Last matches: `#5706` vs ", "Marks: allowed pair with ",
		`"custom_id":"x57:mv:111:` + testMod + `"`, `"label":"Pairs (1)"`, `"custom_id":"x57:gu:111:` + testMod + `"`, `"label":"All their games (2)"`} {
		if !strings.Contains(out, want) {
			t.Fatal(want, "\n", out)
		}
	}
	if strings.Contains(out, "Take off the board") {
		t.Fatal(out)
	}
	// A mod's own card: only the Mod tools menu.
	b.onInteraction(b.s, menu(testMain, member("111", testModRole), LookupMenuName, discordgo.UserApplicationCommand, "111", nil))
	if out := sent17(fd.take()); !strings.Contains(out, "you: another mod acts on your account") || strings.Count(out, "x57:") != 1 {
		t.Fatal(out)
	}
	// By friend code, by a name part (two players: a pick), and the Find form.
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt(playerGroup, subOpt("lookup", strOpt("name_or_code", "1234 5678 9012")))))
	if out := sent17(fd.take()); !strings.Contains(out, "Games: **Nate**") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt(playerGroup, subOpt("lookup", strOpt("name_or_code", "nat")))))
	if out := sent17(fd.take()); !strings.Contains(out, "2 players match **nat**. Pick one:") || !strings.Contains(out, `"custom_id":"x57:lk:111:`+testMod+`"`) ||
		!strings.Contains(out, `"custom_id":"x57:lk:222:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, mod, "mod", groupOpt(playerGroup, subOpt("lookup"))))
	if out := sent17(fd.take()); !strings.Contains(out, LookupStartText[:20]) || !strings.Contains(out, `"custom_id":"x57:lf:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, "x57:lf:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, `"type":9`) || !strings.Contains(out, `"custom_id":"x57:lm:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modal(testMain, mod, "x57:lm:"+testMod, map[string]string{"q": "nobody"}))
	if out := sent17(fd.take()); !strings.Contains(out, "No linked game matches **nobody**") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, modal(testMain, mod, "x57:lm:"+testMod, map[string]string{"q": "NateAlt"}))
	if out := sent17(fd.take()); !strings.Contains(out, "Games: **Nate**") {
		t.Fatal(out)
	}
	// U18: Move games: pick the new account, then the transfer preview with Move it.
	b.onInteraction(b.s, button(testMain, mod, "x57:mv:111:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "**Move <@111>'s games to which account?**") || !strings.Contains(out, `"custom_id":"x57:ms:111:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:ms:111:"+testMod, true, "111"))
	if out := sent17(fd.take()); !strings.Contains(out, "Pick a different account") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:ms:111:"+testMod, true, "999"))
	if out := sent17(fd.take()); !strings.Contains(out, "**Move everything of <@111> to <@999>?**") || !strings.Contains(out, `"custom_id":"xfer:111:999:`+testMod+`"`) {
		t.Fatal(out)
	}
	// Unlink a game: the batch 55 prompt.
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:gu:111:"+testMod, true, "6"))
	if out := sent17(fd.take()); !strings.Contains(out, "**Unlink NateAlt (111122 223333) from <@111>?**") || !strings.Contains(out, `"custom_id":"x17:ul:111:6:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:gu:111:"+testMod, true, unlinkAll))
	if out := sent17(fd.take()); !strings.Contains(out, "**Unlink all 2 games of <@111>?**") || !strings.Contains(out, `"custom_id":"x17:ul:111:0:`+testMod+`"`) {
		t.Fatal(out)
	}
	// Pairs (1) from the card: only that player's pairs.
	b.onInteraction(b.s, button(testMain, mod, "x57:pl:0:111:"+testMod))
	if out := sent17(fd.take()); !strings.Contains(out, "**Pairs of accounts** · 1") {
		t.Fatal(out)
	}
}

// M0: Mod tools → Fix a score (match pick, form, the usual preview), Cancel a match, Mod log, the pointers.
func TestBatch57ModToolsPostgres(t *testing.T) {
	b, fd, _, s := b57Bot(t)
	mod := member(testMod, testModRole)
	b57Final(t, b, s, 5707, "111", "222", sc(2, 1, 0))
	fd.take()
	b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, false, "fix"))
	out := sent17(fd.take())
	if !strings.Contains(out, "**Fix a score**") || !strings.Contains(out, `"custom_id":"x57:mf:`+testMod+`"`) || !strings.Contains(out, `"value":"5707"`) {
		t.Fatal(out)
	}
	// Batch 58 (U12): the pick opens the mods' who-won card in place.
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:mf:"+testMod, true, "5707"))
	if out := sent17(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "**Fix match #5707:") ||
		!strings.Contains(out, `"custom_id":"x58:w:5707:a:none:`+testMod+`"`) || !strings.Contains(out, `"custom_id":"x58:w:5707:e:none:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("111", testModRole), "x57:mf:111", true, "5707"))
	if out := sent17(fd.take()); !strings.Contains(out, OwnMatchText) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, false, "cancel"))
	if out := sent17(fd.take()); !strings.Contains(out, "**A match shouldn't count**") || !strings.Contains(out, `"custom_id":"x57:mc:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:mc:"+testMod, true, "5707"))
	if out := sent17(fd.take()); !strings.Contains(out, "**Match `#5707`") || !strings.Contains(out, `"custom_id":"x17:cf:s:`+testMod) {
		t.Fatal(out)
	}
	// The mod log, with Undo for what can still be undone.
	_, _ = b.applySetScore(testMod, testMain, true, 5707, ClaimDNF)
	fd.take()
	b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, false, "log"))
	if out := sent17(fd.take()); !strings.Contains(out, "**Mod log** · newest first") || !strings.Contains(out, "that match `#5707`") ||
		!strings.Contains(out, `"label":"Undo 1"`) {
		t.Fatal(out)
	}
	for v, want := range map[string]string{"tournament": "New tournament", "tiers": "`/mod tier-set`", "help": "`/mod bot error-edit`",
		"posts": "`/mod setup channels`", "lookup": "**Look up a player**", "pairs": "**Pairs of accounts**"} {
		b.onInteraction(b.s, selectMenu(testMain, mod, ModToolsMenuID, false, v))
		if out := sent17(fd.take()); !strings.Contains(out, want) || !strings.Contains(out, `"flags":64`) {
			t.Fatal(v, out)
		}
	}
}

// M68: Post this help for a player: the player, the channel, one public post that mentions only them.
func TestBatch57HelpPostPostgres(t *testing.T) {
	b, fd, _, _ := b57Bot(t)
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:hp:link", true))
	if out := sent17(fd.take()); !strings.Contains(out, "**Post this help for a player**") || !strings.Contains(out, `"custom_id":"x57:hu:link:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:hu:link:"+testMod, true, "555"))
	if out := sent17(fd.take()); !strings.Contains(out, "**Post this help for <@555>**") || !strings.Contains(out, `"custom_id":"x57:hc:link:555:`+testMod+`"`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, mod, "x57:hc:link:555:"+testMod, true, "helpch"))
	calls := fd.take()
	posts := callsTo(calls, "POST", "/channels/helpch/messages")
	if len(posts) != 1 || !strings.Contains(sent17(posts), `"content":"<@555> here's how to link your game:"`) ||
		!strings.Contains(posts[0].Body, `"allowed_mentions":{"parse":null,"users":["555"]`) || strings.Count(sent17(posts), "<@") != 1 {
		t.Fatal(sent17(calls))
	}
	if out := sent17(calls); !strings.Contains(out, "Posted in <#helpch> for <@555>.") {
		t.Fatal(out)
	}
}

// The record follows a transfer and is cleaned by /forget-me (memberRewriteHooks): ids rewritten, and a forgotten
// player's before/after dropped (a board entry holds their name and friend code).
func TestBatch57RecordRewritePostgres(t *testing.T) {
	b, _, _, s := b57Bot(t)
	ctx := context.Background()
	const p, p2 = "731900000000000111", "731900000000000777"
	e := LFBEntry{DiscordID: p, Name: "Nate", FriendCode: "123456789012", Since: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	id := b.modAct(ctx, true, ModAction{Mod: testMod, Guild: testMain, Kind: ActBoardRemove, A: p, Before: &ActSnap{Board: &e}, After: &ActSnap{}},
		fmt.Sprintf("<@%s> took <@%s> off the Looking for a battle board.", testMod, p))
	if id <= 0 {
		t.Fatal(id)
	}
	if err := s.RewriteMember(ctx, p, p2, false); err != nil {
		t.Fatal(err)
	}
	a, _, _ := s.ModActionByID(ctx, id)
	if a.A != p2 || !strings.Contains(a.Summary, "<@"+p2+">") || strings.Contains(a.Summary, p) || a.Before == nil || a.Before.Board.DiscordID != p2 {
		t.Fatalf("%+v", a)
	}
	tomb := NewTombstone()
	if err := s.RewriteMember(ctx, p2, tomb, true); err != nil {
		t.Fatal(err)
	}
	a, _, _ = s.ModActionByID(ctx, id)
	if a.A != tomb || strings.Contains(a.Summary, p2) || a.Before != nil || a.After != nil || a.Mod != testMod {
		t.Fatalf("%+v", a)
	}
	// Without its before, it can't be undone.
	if msg := b.undoDo(b.guild(testMain), testMod, id); msg != "That action can't be undone with a button." {
		t.Fatal(msg)
	}
}

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 17c database tests (FFCBOT_TEST_PG: a THROWAWAY database; skipped without it).

// b17Tournament: a running double-elimination tournament of 4 in the offshoot, seeded 1..4.
func b17Tournament(t *testing.T, b *Bot, s *Store, guild string, ids ...string) *Tournament {
	t.Helper()
	ctx := context.Background()
	tr := &Tournament{GuildID: guild, Name: "Winter Cup", Format: FormatDoubleElim, BestOf: 3, Seeding: "elo", CreatedBy: testMod}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	for k, id := range ids {
		if _, err := s.AddPlayer(ctx, tr.ID, id, 1000-float64(k)); err != nil {
			t.Fatal(err)
		}
	}
	return tr
}

func TestPickersPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	now := time.Now()
	b.names["main:1"] = nameEntry{name: "Alice", at: now}
	b.names["main:2"] = nameEntry{name: "Bob", at: now}
	mk := func(id int64, at time.Time, state string) {
		m := &Match{ID: id, A: "1", B: "2", APID: 1, BPID: 2, MType: 3, StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
		m.Report = Report{EndedAt: m.EndedAt, State: state, Outcome: Score{2, 1, 0}.Claim(), FinalAt: at.Add(time.Hour)}
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	mk(101, now.Add(-2*time.Hour), StateFinal)
	mk(102, now.Add(-10*24*time.Hour), StateFinal) // past the 7-day void window
	mk(103, now.Add(-time.Hour), StateVoid)
	mk(104, now.Add(-30*24*time.Hour), StateFinal) // older than the picker looks
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, autocomplete(testMain, mod, "match", subOpt("set-score", focused(typedInt("match", "")))))
	cs := choicesOf(t, fd.take())
	if len(cs) != 2 || cs[0][1] != "101" || cs[1][1] != "102" || !strings.Contains(cs[0][0], "#101 · Alice vs Bob · ") || !strings.HasSuffix(cs[0][0], "final 2–1") {
		t.Fatal(cs)
	}
	b.onInteraction(b.s, autocomplete(testMain, mod, "match", subOpt("void", focused(typedInt("match", "")))))
	if cs := choicesOf(t, fd.take()); len(cs) != 1 || cs[0][1] != "101" {
		t.Fatal(cs)
	}
	b.onInteraction(b.s, autocomplete(testMain, mod, "match", subOpt("set-score", focused(typedInt("match", "102")))))
	if cs := choicesOf(t, fd.take()); len(cs) != 1 || cs[0][1] != "102" {
		t.Fatal(cs)
	}
	// Tournament pickers in the offshoot (its own mods).
	tr := b17Tournament(t, b, s, testOff, "1", "2", "3", "4")
	omod := member("9", testModRole)
	b.onInteraction(b.s, autocomplete(testOff, omod, "tournament", subOpt("bracket", focused(strOpt("tournament", "win")))))
	if cs := choicesOf(t, fd.take()); len(cs) != 1 || !strings.HasPrefix(cs[0][0], "Winter Cup · sign-ups open · ") {
		t.Fatal(cs)
	}
	b.onInteraction(b.s, autocomplete(testOff, omod, "tournament-admin", subOpt("forfeit", focused(strOpt("player", "")))))
	if cs := choicesOf(t, fd.take()); len(cs) != 4 {
		t.Fatal(cs)
	}
	ps, _ := s.Players(ctx, tr.ID)
	tr.State, tr.Round = TStateRunning, 1
	_ = s.SavePlayers(ctx, tr.ID, SeedPlayers(ps, "elo", nil))
	ms := NewDoubleElim(4, false)
	ResolveDoubleElim(ms, []string{"1", "2", "3", "4"}, nil)
	_ = s.SaveTMatches(ctx, tr.ID, ms)
	_ = s.SaveTournament(ctx, tr)
	b.onInteraction(b.s, autocomplete(testOff, omod, "tournament-admin", subOpt("set-result", focused(typedInt("match", "")))))
	cs = choicesOf(t, fd.take())
	if len(cs) != 2 || !strings.HasSuffix(cs[0][0], "· open") || !strings.Contains(cs[0][0], "Winners R1") {
		t.Fatal(cs)
	}
	// Regular members get no set or player suggestions.
	b.onInteraction(b.s, autocomplete(testOff, member("1"), "tournament-admin", subOpt("forfeit", focused(strOpt("player", "")))))
	if cs := choicesOf(t, fd.take()); len(cs) != 0 {
		t.Fatal(cs)
	}
}

// sent17: sentText with JSON's \u003c / \u003e / \u0026 turned back into < > &.
func sent17(calls []discordCall) string {
	return strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(sentText(calls))
}

// customIDs: every button custom_id in the calls, in order.
func customIDs(calls []discordCall) []string {
	var out []string
	for _, c := range calls {
		rest := c.Body
		for {
			k := strings.Index(rest, `"custom_id":"`)
			if k < 0 {
				break
			}
			rest = rest[k+len(`"custom_id":"`):]
			out = append(out, rest[:strings.Index(rest, `"`)])
		}
	}
	return out
}

// Batch 17c: /match void and set-score show the rating effect first; only the asking mod's Confirm changes anything.
func TestCorrectionPreviewPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	at := time.Now().Add(-3 * time.Hour)
	for k, pair := range [][2]string{{"1", "2"}, {"2", "3"}} {
		m := &Match{ID: int64(20 + k), A: pair[0], B: pair[1], APID: 1, BPID: 2, MType: 3, StartedAt: at.Add(time.Duration(k) * time.Minute),
			EndedAt: at.Add(10 * time.Minute), DurationS: 600}
		_, _ = s.InsertMatch(ctx, m)
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		m.Report.SetScore(sc(2, 0, 0), "9", at.Add(time.Hour))
		_ = s.SaveReport(ctx, m)
	}
	b.replay(ctx)
	before, _ := s.Ratings(ctx)
	mod, other := member(testMod, testModRole), member("777", testModRole)
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("void", intOpt("match", 20))))
	calls := fd.take()
	out := sent17(calls)
	if !strings.Contains(out, "Cancel match `#20`") || !strings.Contains(out, "This changes 3 players' ratings: ") || !strings.Contains(out, "<@1> 1020→1000") ||
		!strings.Contains(out, "Nothing changes until you select **Yes**") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	ids := customIDs(calls)
	if len(ids) != 2 || !strings.HasPrefix(ids[0], "x17:cf:v:"+testMod+":") || ids[1] != "x17:cx:"+testMod {
		t.Fatal(ids)
	}
	if m, _ := s.Match(ctx, 20); m.Report.State != StateFinal {
		t.Fatal("changed before Confirm")
	}
	// Another mod, or a non-mod, can't press it.
	b.onInteraction(b.s, button(testMain, other, ids[0]))
	if out := sent17(fd.take()); !strings.Contains(out, "That button isn't yours.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member(testMod), ids[0]))
	if out := sent17(fd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 20); m.Report.State != StateFinal {
		t.Fatal("changed by someone else's press")
	}
	// Cancel: nothing changes, the buttons go.
	b.onInteraction(b.s, button(testMain, mod, ids[1]))
	if out := sent17(fd.take()); !strings.Contains(out, "Nothing changed.") || !strings.Contains(out, `"components":[]`) {
		t.Fatal(out)
	}
	// Confirm voids and replays.
	b.onInteraction(b.s, button(testMain, mod, ids[0]))
	out = sent17(fd.take())
	if !strings.Contains(out, "Match `#20` cancelled; ratings recalculated.") || !strings.Contains(out, "cancelled match `#20`") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 20); m.Report.State != StateVoid {
		t.Fatal(m.Report.State)
	}
	after, _ := s.Ratings(ctx)
	if Shown(before["1"].Rating) != 1020 || after["1"] != nil && Shown(after["1"].Rating) != 1000 {
		t.Fatal(before["1"], after["1"])
	}
	// set-score: the preview names the new score; an expired preview changes nothing.
	b.onInteraction(b.s, slash(testMain, mod, "match", subOpt("set-score", intOpt("match", 21), intOpt("a_wins", 0), intOpt("b_wins", 2))))
	calls = fd.take()
	if out := sent17(calls); !strings.Contains(out, "Set match `#21`") || !strings.Contains(out, "<@3> 2–0") && !strings.Contains(out, "0–2") {
		t.Fatal(out)
	}
	ids = customIDs(calls)
	real := b.now
	b.now = func() time.Time { return real().Add(20 * time.Minute) }
	b.onInteraction(b.s, button(testMain, mod, ids[0]))
	if out := sent17(fd.take()); !strings.Contains(out, "expired") {
		t.Fatal(out)
	}
	b.now = real
	if m, _ := s.Match(ctx, 21); m.Report.Outcome != sc(2, 0, 0) {
		t.Fatal(m.Report.Outcome)
	}
	b.onInteraction(b.s, button(testMain, mod, ids[0]))
	if out := sent17(fd.take()); !strings.Contains(out, "Match `#21` set to") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 21); m.Report.Outcome != sc(0, 2, 0) {
		t.Fatal(m.Report.Outcome)
	}
}

// routeDiscord17c: a fake Discord that records like fakeDiscord, answers a new id for every thread or message it
// creates, and refuses (403) requests whose "METHOD path" contains one of fail's keys (privateFail: private threads).
type routeDiscord17c struct {
	*fakeDiscord
	mu          sync.Mutex
	next        int
	fail        map[string]bool
	privateFail bool
}

func (f *routeDiscord17c) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	f.fakeDiscord.mu.Lock()
	f.fakeDiscord.calls = append(f.fakeDiscord.calls, discordCall{r.Method, r.URL.Path, string(body)})
	f.fakeDiscord.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	f.mu.Lock()
	defer f.mu.Unlock()
	refuse := f.privateFail && strings.HasSuffix(r.URL.Path, "/threads") && strings.Contains(string(body), `"type":12`)
	for k := range f.fail {
		refuse = refuse || strings.Contains(key, k)
	}
	if refuse {
		return &http.Response{StatusCode: 403, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"message":"Missing Permissions","code":50013}`)), Request: r}, nil
	}
	out := `{"id":"1","channel_id":"c"}`
	switch {
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/threads"):
		f.next++
		out = fmt.Sprintf(`{"id":"th%d","type":12}`, f.next)
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/roles"):
		out = `{"id":"role17","name":"In tournament"}`
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/roles"):
		out = `[{"id":"role17","name":"In tournament"}]`
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/messages"):
		f.next++
		ch := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v9/channels/"), "/messages")
		out = fmt.Sprintf(`{"id":"m%d","channel_id":"%s"}`, f.next, ch)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(out)), Request: r}, nil
}

// b17cBot: the database bot with a routing fake Discord and a tournament channel in the offshoot.
func b17cBot(t *testing.T, fail ...string) (*Bot, *routeDiscord17c, *fakeServer, *Store) {
	t.Helper()
	b, _, fs, s := dbBot(t)
	ctx := context.Background()
	for _, tb := range []string{"tournament_role_holders"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	rd := &routeDiscord17c{fakeDiscord: &fakeDiscord{}, fail: map[string]bool{}}
	for _, f := range fail {
		rd.fail[f] = true
	}
	b.s.Client = &http.Client{Transport: rd}
	b.noPace = true
	cfg := *b.cfg()
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[1].TournamentChannel = "tch"
	b.cfgp.Store(&cfg)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"1001","name":"A","friend_code":"123456789012"}]}`)
	return b, rd, fs, s
}

// b17Start: a 4-player double elimination started by an offshoot mod; returns the tournament.
func b17Start(t *testing.T, b *Bot, rd *routeDiscord17c, s *Store, format string) *Tournament {
	t.Helper()
	ctx := context.Background()
	omod := member("9", testModRole)
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Winter Cup"), strOpt("format", format), intOpt("best_of", 3))))
	tr, err := s.ActiveTournament(ctx, testOff)
	if err != nil || tr == nil {
		t.Fatal(err, sent17(rd.take()))
	}
	for k, id := range []string{"1001", "1002", "1003", "1004"} {
		_, _ = s.AddPlayer(ctx, tr.ID, id, 1100-float64(k))
	}
	rd.take()
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("start"))) // batch 55: Yes on the prompt
	tr, _ = s.Tournament(ctx, tr.ID)
	if tr.State != TStateRunning {
		t.Fatal(tr.State, sent17(rd.take()))
	}
	return tr
}

func countCalls(calls []discordCall, method, pathPart string) int {
	n := 0
	for _, c := range calls {
		if c.Method == method && strings.Contains(c.Path, pathPart) {
			n++
		}
	}
	return n
}

// Batch 17c: each set gets a private thread with its two players; the result closes it; the "In tournament" role
// follows who is still in.
func TestTournamentThreadsAndRolePostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	tr := b17Start(t, b, rd, s, FormatDoubleElim)
	calls := rd.take()
	out := sent17(calls)
	// Two playable sets in winners round 1: two private threads in the tournament channel, no player names in them.
	if n := countCalls(calls, "POST", "/channels/tch/threads"); n != 2 {
		t.Fatal(n, out)
	}
	if !strings.Contains(out, `"name":"Set 1 · Winter Cup"`) || !strings.Contains(out, `"type":12`) || !strings.Contains(out, `"invitable":false`) {
		t.Fatal(out)
	}
	for _, p := range []string{"1001", "1002", "1003", "1004"} {
		if countCalls(calls, "PUT", "/thread-members/"+p) != 1 || countCalls(calls, "PUT", "/members/"+p+"/roles/role17") != 1 {
			t.Fatal(p, out)
		}
	}
	if !strings.Contains(out, `"mentionable":false`) || !strings.Contains(out, `"name":"In tournament"`) || !strings.Contains(out, `"permissions":"0"`) {
		t.Fatal(out)
	}
	ms, _ := s.TMatches(ctx, tr.ID)
	th := ms[0].MsgChannel
	if !strings.HasPrefix(th, "th") || countCalls(calls, "POST", "/channels/"+th+"/messages") != 1 {
		t.Fatal(ms[0].MsgChannel, out)
	}
	// The pairing post pings only its two players, in the thread.
	for _, c := range calls {
		if c.Method == "POST" && c.Path == "/api/v9/channels/"+th+"/messages" &&
			!(strings.Contains(c.Body, `"users":["`+ms[0].A+`","`+ms[0].B+`"]`) && strings.Contains(c.Body, "Battle any time") && !strings.Contains(c.Body, "Ready")) {
			t.Fatal(c.Body)
		}
	}
	if countCalls(calls, "POST", "/channels/tch/messages") != 0 { // nothing new in the channel itself (the bracket post is edited)
		t.Fatal(out)
	}
	// A result: the post is edited, a closing line (no pings) and the thread is archived. Nobody is out yet.
	omod := member("9", testModRole)
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("set-result", intOpt("match", 1), intOpt("a_wins", 2), intOpt("b_wins", 0))))
	calls = rd.take()
	out = sent17(calls)
	if countCalls(calls, "PATCH", "/channels/"+th) < 1 || !strings.Contains(out, `"archived":true`) || !strings.Contains(out, "Set 1 is done. What's next? **My next set** in") {
		t.Fatal(out)
	}
	if countCalls(calls, "DELETE", "/roles/role17") != 0 {
		t.Fatal("role taken from a player still in the losers bracket", out)
	}
	if got, ok, _ := s.TournamentThread(ctx, th); !ok || !got.Archived || got.Key != 0 {
		t.Fatal(got, ok)
	}
	// An edit refused in the archived thread unarchives it, tries again and archives it again (a stale post).
	rd.fail["PATCH /api/v9/channels/"+th+"/messages"] = true
	b.markChanged([]PostRef{{Channel: th, ID: ms[0].MsgID}})
	delete(rd.fail, "PATCH /api/v9/channels/"+th+"/messages")
	calls = rd.take()
	if countCalls(calls, "PATCH", "/channels/"+th+"/messages/") != 2 || !strings.Contains(sent17(calls), `"archived":false`) {
		t.Fatal(sent17(calls))
	}
	if got, _, _ := s.TournamentThread(ctx, th); !got.Archived {
		t.Fatal("not archived again")
	}
	// A forfeit takes the role from that player only.
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("forfeit", strOpt("player", "1004")))) // batch 55: Yes on the prompt
	calls = rd.take()
	if countCalls(calls, "DELETE", "/members/1004/roles/role17") != 1 || countCalls(calls, "DELETE", "/roles/role17") != 1 {
		t.Fatal(sent17(calls))
	}
	held, _ := s.RoleHolders(ctx, testOff)
	if len(held) != 3 || held["1004"] != 0 {
		t.Fatal(held)
	}
	// Cancel: everyone loses the role, every thread is archived.
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("cancel"))) // batch 55: Yes on the prompt
	calls = rd.take()
	if countCalls(calls, "DELETE", "/roles/role17") != 3 {
		t.Fatal(sent17(calls))
	}
	ths, _ := s.TournamentThreads(ctx, tr.ID)
	for _, th := range ths {
		if !th.Archived {
			t.Fatal("open thread after cancel", th)
		}
	}
	if held, _ := s.RoleHolders(ctx, testOff); len(held) != 0 {
		t.Fatal(held)
	}
	if !strings.Contains(sent17(calls), "Sign-ups → 2 rounds → Finals → **Cancelled**") {
		t.Fatal("no progress line on the bracket post", sent17(calls))
	}
	// Export: the mod gets both files privately; a regular member is refused.
	b.onInteraction(b.s, slash(testOff, member("1001"), "tournament-admin", subOpt("export")))
	if out := sent17(rd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("export", strOpt("tournament", "Winter Cup"))))
	calls = rd.take()
	out = sent17(calls)
	if !strings.Contains(out, `"flags":64`) || !strings.Contains(out, fmt.Sprintf(`filename="winter-cup-%d.json"`, tr.ID)) ||
		!strings.Contains(out, fmt.Sprintf(`filename="winter-cup-%d.csv"`, tr.ID)) || !strings.Contains(out, `"state": "cancelled"`) ||
		!strings.Contains(out, "Export of **Winter Cup**: 4 players") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("export", strOpt("tournament", "Nope"))))
	if out := sent17(rd.take()); !strings.Contains(out, "no tournament of that name") {
		t.Fatal(out)
	}
}

// Batch 17c: no private threads -> public ones; no threads at all -> the channel as before; each reason once in
// the mod log; no role permission -> logged once, the tournament still runs.
func TestTournamentThreadFallbacksPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t, "POST /api/v9/channels/tch/threads", "POST /api/v9/guilds/off/roles")
	tr := b17Start(t, b, rd, s, FormatSwiss)
	calls := rd.take()
	out := sent17(calls)
	// Batch 43: the thread and role reasons are the bot's own permissions: journal only; the mod log gets "started".
	if countCalls(calls, "POST", "/channels/offlog/messages") != 1 || strings.Contains(out, "couldn't create") || strings.Contains(out, "Give the bot") {
		t.Fatal(out)
	}
	if countCalls(calls, "POST", "/channels/tch/messages") != 2 || countCalls(calls, "POST", "/threads") != 2 { // both pairings in the channel; threads tried once

		t.Fatal(out)
	}
	ms, _ := s.TMatches(context.Background(), tr.ID)
	if ms[0].MsgChannel != "tch" || ms[1].MsgChannel != "tch" {
		t.Fatal(ms[0].MsgChannel, ms[1].MsgChannel)
	}
	// Private threads refused but public ones allowed.
	b2, rd2, _, s2 := b17cBot(t)
	rd2.privateFail = true
	tr2 := b17Start(t, b2, rd2, s2, FormatSwiss)
	calls = rd2.take()
	out = sent17(calls)
	if !strings.Contains(out, `"type":11`) || strings.Contains(out, "couldn't create private threads") { // batch 43: journal only
		t.Fatal(out)
	}
	if ths, _ := s2.TournamentThreads(context.Background(), tr2.ID); len(ths) != 2 || ths[0].Private {
		t.Fatal(ths)
	}
}

// Batch 17c: /tournament-admin create makes a Discord event; it goes live at the start and ends with the
// tournament; cancelling before the start cancels it; without the permission: no event, one mod-log line.
func TestTournamentEventPostgres(t *testing.T) {
	b, rd, _, s := b17cBot(t)
	ctx := context.Background()
	omod := member("9", testModRole)
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Winter Cup"), strOpt("format", FormatSwiss),
		intOpt("best_of", 3), strOpt("starts_at", "tomorrow 8pm"))))
	calls := rd.take()
	out := sent17(calls)
	if countCalls(calls, "POST", "/guilds/off/scheduled-events") != 1 || !strings.Contains(out, `"entity_type":3`) ||
		!strings.Contains(out, `"location":"FFC online / Discord"`) || !strings.Contains(out, `"privacy_level":2`) ||
		!strings.Contains(out, `"channel_id":null`) || !strings.Contains(out, "Discord event made for <t:") || !strings.Contains(out, "Starts <t:") ||
		!strings.Contains(out, "Stage: Sign-ups → Rounds → Final standings") {
		t.Fatal(out)
	}
	tr, _ := s.ActiveTournament(ctx, testOff)
	e, _ := s.TournamentEvent(ctx, tr.ID)
	loc := nyLoc17(t)
	if e.EventID != "1" || e.StartsAt.In(loc).Hour() != 20 || e.Status != 1 {
		t.Fatalf("%+v", e)
	}
	// A join changes nothing the event shows: no edit.
	for k, id := range []string{"1001", "1002", "1003", "1004"} {
		_, _ = s.AddPlayer(ctx, tr.ID, id, 1100-float64(k))
	}
	b.renderTournament(ctx, tr)
	if n := countCalls(rd.take(), "PATCH", "/scheduled-events/"); n != 0 {
		t.Fatal(n)
	}
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("start"))) // batch 55: Yes on the prompt
	calls = rd.take()
	if countCalls(calls, "PATCH", "/guilds/off/scheduled-events/1") != 1 || !strings.Contains(sent17(calls), `"status":2`) ||
		!strings.Contains(sent17(calls), "Stage: Sign-ups → Round 1 of 2 → Final standings") {
		t.Fatal(sent17(calls))
	}
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("cancel"))) // batch 55: Yes on the prompt
	calls = rd.take()
	if !strings.Contains(sent17(calls), `"status":3`) { // live: ended, not cancelled
		t.Fatal(sent17(calls))
	}
	if e, _ := s.TournamentEvent(ctx, tr.ID); e.Status != 3 {
		t.Fatalf("%+v", e)
	}
	// Cancelled before the start: the event is cancelled.
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Spring Cup"), strOpt("format", FormatSwiss),
		intOpt("best_of", 1), strOpt("signup_deadline", "in 2 hours"))))
	rd.take()
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("cancel"))) // batch 55: Yes on the prompt
	if out := sent17(rd.take()); !strings.Contains(out, `"status":4`) {
		t.Fatal(out)
	}
	// No start time: no event, and the reply says why.
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Open Cup"), strOpt("format", FormatSwiss), intOpt("best_of", 1))))
	calls = rd.take()
	if countCalls(calls, "POST", "/scheduled-events") != 0 || !strings.Contains(sent17(calls), "Set a start time with **Edit**") {
		t.Fatal(sent17(calls))
	}
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("cancel"))) // batch 55: Yes on the prompt
	rd.take()
	// No permission: no event; the reply says so (batch 43: no mod-log line, the journal has it).
	rd.fail["POST /api/v9/guilds/off/scheduled-events"] = true
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Late Cup"), strOpt("format", FormatSwiss),
		intOpt("best_of", 1), strOpt("starts_at", "in 3 hours"))))
	out = sent17(rd.take())
	if strings.Contains(out, "no Discord event was made") || !strings.Contains(out, "**Create Events**") {
		t.Fatal(out)
	}
	late, _ := s.ActiveTournament(ctx, testOff)
	b.renderTournament(ctx, late)
	if n := countCalls(rd.take(), "POST", "/scheduled-events"); n != 0 {
		t.Fatal("tried again", n)
	}
}

// Batch 17c: Sign up / Withdraw on the bracket post do what /tournament join and leave do; they go at the start.
func TestSignupButtonsPostgres(t *testing.T) {
	b, rd, fs, s := b17cBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[]}`)
	omod := member("9", testModRole)
	b.onInteraction(b.s, slash(testOff, omod, "tournament-admin", subOpt("create", strOpt("name", "Winter Cup"), strOpt("format", FormatSwiss), intOpt("best_of", 3))))
	calls := rd.take()
	tr, _ := s.ActiveTournament(ctx, testOff)
	ids := customIDs(calls)
	join, leave := fmt.Sprintf("x17:sj:%d", tr.ID), fmt.Sprintf("x17:sl:%d", tr.ID)
	if len(ids) != 4 || ids[0] != join || ids[1] != leave || ids[2] != "x59:tn" || countCalls(calls, "POST", "/channels/tch/messages") != 1 { // batch 59: + Tournament news
		t.Fatal(ids, sent17(calls))
	}
	b.onInteraction(b.s, button(testOff, member("1001"), join))
	out := sent17(rd.take())
	if !strings.Contains(out, `"flags":64`) || !strings.Contains(out, "You're in **Winter Cup**") || !strings.Contains(out, "Signed up (1)") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, member("1001"), join))
	if out := sent17(rd.take()); !strings.Contains(out, "You're already in") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, member("1001"), leave))
	if out := sent17(rd.take()); !strings.Contains(out, "You've left **Winter Cup**") {
		t.Fatal(out)
	}
	if ps, _ := s.Players(ctx, tr.ID); len(ps) != 0 {
		t.Fatal(ps)
	}
	for _, id := range []string{"1001", "1002"} {
		b.onInteraction(b.s, button(testOff, member(id), join))
	}
	rd.take()
	b55Do(t, b, rd.take, slash(testOff, omod, "tournament-admin", subOpt("start"))) // batch 55: Yes on the prompt
	// Batch 59: Sign up and Leave go at the start; My next set and Tournament news come.
	if out := sent17(rd.take()); strings.Contains(out, join) || strings.Contains(out, leave) || !strings.Contains(out, fmt.Sprintf(`"custom_id":"x59:ns:%d"`, tr.ID)) {
		t.Fatal("buttons kept after the start", out)
	}
	b.onInteraction(b.s, button(testOff, member("1003"), join))
	if out := sent17(rd.take()); !strings.Contains(out, "Sign-ups for this tournament are closed.") {
		t.Fatal(out)
	}
	if ps, _ := s.Players(ctx, tr.ID); len(ps) != 2 {
		t.Fatal(ps)
	}
	if got := SignupButtons(&Tournament{ID: 3, State: TStateCheckIn}); len(got) != 1 || len(got[0].(discordgo.ActionsRow).Components) != 2 { // Leave, Tournament news
		t.Fatal(got)
	}
}

// Batch 17c: the mod dashboard: one message, edited only when something changed; every item opens its action
// privately for main-server mods.
func TestModDashboardPostgres(t *testing.T) {
	b, rd, fs, s := b17cBot(t)
	ctx := context.Background()
	cfg := *b.cfg()
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[0].TournamentChannel = "mtch"
	b.cfgp.Store(&cfg)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, `{"reviews":[{"ref":"R-12","id":12,"ingame_name":"Nate","friend_code":"123456789012",
		"created_at":"2026-12-11T20:00:00Z","candidates":[{"throwaway_profile_id":900001,"profile_created_at":"2026-12-01T10:00:00Z"},
		{"throwaway_profile_id":900002,"has_played":true,"profile_created_at":"2026-12-02T10:00:00Z"}]}]}`)
	// A disputed match and a double no-show in a main-server tournament.
	m := &Match{ID: 31, A: "1001", B: "1002", APID: 1, BPID: 2, MType: 3, StartedAt: time.Now().Add(-3 * time.Hour), EndedAt: time.Now().Add(-2 * time.Hour), DurationS: 600}
	_, _ = s.InsertMatch(ctx, m)
	m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(2, 0, 0), ClaimB: sc(0, 2, 0), DisputedAt: time.Now().Add(-time.Hour)}
	_ = s.SaveReport(ctx, m)
	tr := b17Tournament(t, b, s, testMain, "1001", "1002", "1003", "1004")
	tr.State, tr.Round, tr.SwissRounds = TStateRunning, 1, 2
	_ = s.SaveTournament(ctx, tr)
	ps, _ := s.Players(ctx, tr.ID)
	_ = s.SavePlayers(ctx, tr.ID, SeedPlayers(ps, "elo", nil))
	ps, _ = s.Players(ctx, tr.ID)
	ms := NewDoubleElim(len(ps), true)
	ResolveDoubleElim(ms, seedList(ps), nil)
	ms[1].NoShowFlagged, ms[1].PlayableAt = true, time.Now()
	_ = s.SaveTMatches(ctx, tr.ID, ms)
	// /setup mod_dashboard (batch 21: any approved server; this test uses the main server's).
	admin := &discordgo.Member{User: &discordgo.User{ID: "5"}, Permissions: discordgo.PermissionAdministrator}
	chOpt := &discordgo.ApplicationCommandInteractionDataOption{Name: "mod_dashboard", Type: discordgo.ApplicationCommandOptionChannel, Value: "dash"}
	b.dashboardTick() // reads the (empty) channels: loaded
	rd.take()
	b.onInteraction(b.s, slash(testMain, admin, "setup", chOpt))
	for k := 0; k < 200; k++ { // the first post runs in the background
		rd.fakeDiscord.mu.Lock()
		done := strings.Contains(sentText(rd.fakeDiscord.calls), "POST /api/v9/channels/dash/messages")
		rd.fakeDiscord.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.dash.run.Lock() // the background refresh holds it until it has saved the message id
	b.dash.run.Unlock()
	calls := rd.take()
	out := sent17(calls)
	if countCalls(calls, "POST", "/channels/dash/messages") != 1 || !strings.Contains(out, "<#dash>: Mod dashboard") ||
		!strings.Contains(out, "**Scores to decide**") || !strings.Contains(out, "<@1001> and <@1002> gave different scores") || // batch 43
		!strings.Contains(out, "**Neither player showed up**") || !strings.Contains(out, "**Friend-code restore requests**") ||
		!strings.Contains(out, "A player lost their friend code (new save)") || !strings.Contains(out, `"allowed_mentions":{"parse":[]`) ||
		strings.Contains(out, "R-12") || strings.Contains(out, "#31") || strings.Contains(out, "900001") || strings.Contains(out, "Updated") {
		t.Fatal(out)
	}
	if strings.Contains(out, "123456") || strings.Contains(out, "Nate") {
		t.Fatal("friend code or typed name on the dashboard", out)
	}
	ids := customIDs(calls)
	want := []string{"x57:go:create", "x17:dd:31", fmt.Sprintf("x17:dt:%d:1", tr.ID), "x17:dr:12", "x57:mt"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatal(ids)
	}
	// Nothing changed: no edit.
	b.refreshDashboard()
	if calls := rd.take(); len(calls) != 0 && countCalls(calls, "PATCH", "/channels/dash/") != 0 {
		t.Fatal(sent17(calls))
	}
	// Non-mods are refused; a mod gets the mod-queue choices privately.
	b.onInteraction(b.s, button(testMain, member("1003"), "x17:dd:31"))
	if out := sent17(rd.take()); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	mod := member(testMod, testModRole)
	b.onInteraction(b.s, button(testMain, mod, "x17:dd:31"))
	calls = rd.take()
	ids = customIDs(calls)
	// Batch 58 (U7, U12): + [Another score] (the mods' who-won card), for this mod only.
	if len(ids) != 4 || ids[0] != "x17:ds:31:a" || ids[3] != "x58:o:31:"+testMod || !strings.Contains(sent17(calls), `"flags":64`) {
		t.Fatal(sent17(calls))
	}
	// Batch 55 (U5): the choice first asks (in place of the private copy); nothing is decided before Yes.
	b.onInteraction(b.s, button(testMain, mod, ids[1]))
	calls = rd.take()
	if yes := b55YesID(calls); yes != "x17:mq:31:b:"+testMod || !strings.Contains(sent17(calls), "Is <@1002>'s score right") {
		t.Fatal(sent17(calls))
	}
	if m, _ := s.Match(ctx, 31); m.Report.State != StateDisputed {
		t.Fatal("decided before Yes", m.Report.State)
	}
	b.onInteraction(b.s, button(testMain, mod, "x17:mq:31:b:"+testMod))
	calls = rd.take()
	if out := sent17(calls); !strings.Contains(out, "Decided by <@"+testMod+">") || !strings.Contains(out, "decided the score disagreement of match `#31`") {
		t.Fatal(out)
	}
	if m, _ := s.Match(ctx, 31); m.Report.State != StateFinal || m.Report.Outcome != sc(0, 2, 0) {
		t.Fatal(m.Report.State, m.Report.Outcome)
	}
	// The no-show set: who takes it, only the pressing mod's button, then decided.
	// Batch 59 (U13): the set card: a button per score the set can end on, asking first.
	b.onInteraction(b.s, button(testMain, mod, fmt.Sprintf("x17:dt:%d:1", tr.ID)))
	calls = rd.take()
	ids = customIDs(calls)
	bWins := fmt.Sprintf("x59:sr:%d:1:0:2:%s", tr.ID, testMod)
	if len(ids) != 7 || ids[0] != fmt.Sprintf("x59:sr:%d:1:2:0:%s", tr.ID, testMod) || ids[2] != bWins || !strings.Contains(sent17(calls), "Who won the set? Pick the score.") {
		t.Fatal(ids, sent17(calls))
	}
	b.onInteraction(b.s, button(testMain, member("777", testModRole), bWins))
	if out := sent17(rd.take()); !strings.Contains(out, "That button isn't yours.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, bWins))
	calls = rd.take()
	yes := fmt.Sprintf("x59:sy:%d:1:0:2:%s", tr.ID, testMod)
	if ids := customIDs(calls); len(ids) != 2 || ids[0] != yes || !strings.Contains(sent17(calls), "wins 2–0 against") {
		t.Fatal(sent17(calls))
	}
	if ms, _ := s.TMatches(ctx, tr.ID); ms[1].State == TMDone {
		t.Fatal("decided before Yes")
	}
	b.onInteraction(b.s, button(testMain, mod, yes))
	out = sent17(rd.take())
	if !strings.Contains(out, "Set 2 is now") {
		t.Fatal(out)
	}
	if ms, _ := s.TMatches(ctx, tr.ID); ms[1].State != TMDone || ms[1].Winner != ms[1].B || ms[1].BWins != 2 {
		t.Fatalf("%+v", ms[1])
	}
	// The R-code: its candidates that can be picked, then the usual confirm prompt.
	b.onInteraction(b.s, button(testMain, mod, "x17:dr:12"))
	calls = rd.take()
	if ids := customIDs(calls); len(ids) != 3 || ids[0] != "x17:rr:12:900001" || ids[1] != "x17:rd:12" || ids[2] != "x57:rp:12" { // + "Not theirs", "Ask for proof"
		t.Fatal(sent17(calls))
	}
	b.onInteraction(b.s, button(testMain, mod, "x17:rr:12:900001"))
	calls = rd.take()
	if ids := customIDs(calls); len(ids) != 2 || !strings.HasPrefix(ids[0], "rrv:resolve:12:900001:"+testMod+":") || ids[1] != "x17:mx:"+testMod || !strings.Contains(sent17(calls), RestoreConfirmText) {
		t.Fatal(sent17(calls))
	}
	// The set decision went to the mod log, which asked for a debounced refresh; run it now: an edit, not a new post.
	b.refreshDashboard()
	calls = rd.take()
	if countCalls(calls, "PATCH", "/channels/dash/messages/") != 1 || countCalls(calls, "POST", "/channels/dash/messages") != 0 ||
		strings.Contains(sent17(calls), "Neither player showed up") { // batch 43: an empty section isn't shown
		t.Fatal(sent17(calls))
	}
	b.dash.mu.Lock()
	pending := b.dash.timer != nil
	if b.dash.timer != nil {
		b.dash.timer.Stop()
		b.dash.timer = nil
	}
	b.dash.mu.Unlock()
	if !pending {
		t.Fatal("no debounced refresh was asked for")
	}
}

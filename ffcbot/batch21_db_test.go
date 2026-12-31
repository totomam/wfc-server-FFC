package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 21 database tests (FFCBOT_TEST_PG): home-server pings, dispute routing, first decision wins, the mod-log
// fan-out, head-mod gating, the home-server backfill and /settings home_server.

// gate21: the fake Discord with per-server membership and roles (GET /guilds/<g>/members/<u>).
type gate21 struct {
	*fakeDiscord
	mu     sync.Mutex
	absent map[string]bool     // "guild:user" not a member
	roles  map[string][]string // "guild:user" -> roles
}

func (f *gate21) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v9/guilds/") && strings.Contains(r.URL.Path, "/members/") {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v9/guilds/"), "/")
		if len(parts) == 3 {
			key := parts[0] + ":" + parts[2]
			f.mu.Lock()
			gone, roles := f.absent[key], f.roles[key]
			f.mu.Unlock()
			if gone {
				return &http.Response{StatusCode: 404, Header: http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(`{"message":"Unknown Member","code":10007}`)), Request: r}, nil
			}
			body := fmt.Sprintf(`{"user":{"id":%q},"roles":[%s]}`, parts[2], quoteAll(roles))
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
	}
	return f.fakeDiscord.RoundTrip(r)
}

// take21: the calls, with Discord's JSON escapes of < > & undone (mentions read as <@id>).
func (f *gate21) take21() ([]discordCall, string) {
	calls := f.take()
	r := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&")
	for k := range calls {
		calls[k].Body = r.Replace(calls[k].Body)
	}
	return calls, sentText(calls)
}

// out21: take21's text.
func (f *gate21) out21() string { _, out := f.take21(); return out }

// calls21: take21's calls.
func (f *gate21) calls21() []discordCall { c, _ := f.take21(); return c }

func quoteAll(ss []string) string {
	var out []string
	for _, s := range ss {
		out = append(out, fmt.Sprintf("%q", s))
	}
	return strings.Join(out, ",")
}

// b21Bot: two equal servers (main is the legacy main flag only), each with a battle channel, mod queue and mod log.
func b21Bot(t *testing.T) (*Bot, *gate21, *fakeServer, *Store) {
	t.Helper()
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	for _, tb := range []string{"home_servers", "restore_decisions", "link_requests"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	b.cfgp.Store(&Config{Guilds: []GuildConfig{
		{GuildID: testMain, Main: true, ModRole: testModRole, LogChannel: testModLog, BattleChannel: "battles", ModQueueChannel: "mq"},
		{GuildID: testOff, ModRole: testModRole, LogChannel: "offlog", BattleChannel: "offb", ModQueueChannel: "oq"},
	}})
	g := &gate21{fakeDiscord: fd, absent: map[string]bool{}, roles: map[string][]string{}}
	b.s.Client = &http.Client{Transport: g}
	_ = b.s.State.GuildAdd(&discordgo.Guild{ID: testMain, Name: "FFC Main"})
	_ = b.s.State.GuildAdd(&discordgo.Guild{ID: testOff, Name: "Offshoot"})
	fs.answers["/api/ffc/bot/results"] = answer(200, `{"results":[]}`)
	t.Cleanup(func() {
		for _, tb := range []string{"home_servers", "restore_decisions"} {
			_, _ = s.pool.Exec(context.Background(), "DELETE FROM "+tb)
		}
	})
	return b, g, fs, s
}

// battlePings: the users each battle post (by channel) allows to be pinged.
func battlePings(t *testing.T, calls []discordCall, channels ...string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, ch := range channels {
		for _, c := range callsTo(calls, "POST", "/channels/"+ch+"/messages") {
			parse, users, roles, ok := allowed(t, c.Body)
			if !ok || len(parse) != 0 || len(roles) != 0 {
				t.Fatalf("allowed_mentions of %s: %s", ch, c.Body)
			}
			out[ch] = append(out[ch], users...)
			if len(users) == 0 {
				out[ch] = append(out[ch], "-")
			}
		}
	}
	return out
}

func record21(t *testing.T, b *Bot, id int64, a, bb string) {
	t.Helper()
	now := time.Now()
	if err := b.recordBattle(context.Background(), ServerBattle{ID: id, HostDiscord: a, GuestDiscord: bb, HostPID: 5, GuestPID: 6,
		StartedAt: now.Add(-10 * time.Minute), EndedAt: now.Add(-time.Minute), DurationS: 540}); err != nil {
		t.Fatal(err)
	}
}

// Each player is pinged once, in their home server only; every other copy pings nobody.
func TestBatch21HomePingsPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	ctx := context.Background()
	if err := s.SetHome(ctx, "111", testOff, HomeFromUser); err != nil {
		t.Fatal(err)
	}
	// 222 has no row: the legacy main server is their home.
	g.take()
	record21(t, b, 901, "111", "222")
	calls := g.calls21()
	got := battlePings(t, calls, "battles", "offb")
	if !reflect.DeepEqual(got, map[string][]string{"battles": {"222"}, "offb": {"111"}}) {
		t.Fatalf("pings: %v\n%s", got, sentText(calls))
	}
	if m, _ := s.Match(ctx, 901); !m.Posted {
		t.Fatal("posted flag")
	}
	// Both at home in the same server: one copy pings both, the other nobody.
	_ = s.SetHome(ctx, "222", testOff, HomeFromUser)
	record21(t, b, 902, "111", "222")
	if got := battlePings(t, g.take(), "battles", "offb"); !reflect.DeepEqual(got, map[string][]string{"battles": {"-"}, "offb": {"111", "222"}}) {
		t.Fatal(got)
	}
}

// A home server the player isn't a member of pings them nowhere (no fallback ping elsewhere).
func TestBatch21HomeNotMemberNoPingPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	ctx := context.Background()
	_ = s.SetHome(ctx, "111", testOff, HomeFromUser)
	g.absent[testOff+":111"] = true
	g.take()
	record21(t, b, 903, "111", "222")
	calls := g.calls21()
	got := battlePings(t, calls, "battles", "offb")
	if !reflect.DeepEqual(got, map[string][]string{"battles": {"222"}, "offb": {"-"}}) {
		t.Fatalf("111 must not be pinged anywhere: %v", got)
	}
	// /settings shows the problem privately.
	b.onInteraction(b.s, slash(testMain, member("111"), "settings"))
	if out := g.out21(); !strings.Contains(out, "Home server: Offshoot") || !strings.Contains(out, "You aren't in that server") ||
		!strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
}

// dispute21: both players answer differently and 222 selects Send to mods.
func dispute21(t *testing.T, b *Bot, id int64) {
	t.Helper()
	b.onInteraction(b.s, modalSubmit(testMain, member("111"), id, "2", "0", ""))
	b.onInteraction(b.s, modalSubmit(testMain, member("222"), id, "2", "0", ""))
	b.onInteraction(b.s, button(testMain, member("222"), fmt.Sprintf("rep:%d:mods", id)))
}

// Disputes go to the players' home servers' mod queues; the first mod decision wins everywhere: the other queue
// post shows it with its buttons disabled, a later decision is told who decided where, and every server's mod log
// gets the decision without pings.
func TestBatch21DisputeRoutingAndFirstWinsPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	ctx := context.Background()
	// Both at home in the offshoot: only its queue.
	_ = s.SetHome(ctx, "111", testOff, HomeFromLink)
	_ = s.SetHome(ctx, "222", testOff, HomeFromLink)
	record21(t, b, 911, "111", "222")
	g.take()
	dispute21(t, b, 911)
	calls := g.calls21()
	if m, _ := s.Match(ctx, 911); m.Report.State != StateDisputed {
		t.Fatal(m.Report.State)
	}
	if len(callsTo(calls, "POST", "/channels/oq/messages")) != 1 || len(callsTo(calls, "POST", "/channels/mq/messages")) != 0 {
		t.Fatal("home queue only:", sentText(calls))
	}
	// Different homes: both queues.
	_ = s.SetHome(ctx, "222", testMain, HomeFromUser)
	record21(t, b, 912, "111", "222")
	g.take()
	dispute21(t, b, 912)
	calls = g.calls21()
	if len(callsTo(calls, "POST", "/channels/oq/messages")) != 1 || len(callsTo(calls, "POST", "/channels/mq/messages")) != 1 {
		t.Fatal("both home queues:", sentText(calls))
	}
	// An offshoot mod settles it.
	b.onInteraction(b.s, button(testOff, member(testMod, testModRole), "mod:912:a"))
	g.calls21() // batch 55 (U5): the private prompt first
	b.onInteraction(b.s, button(testOff, member(testMod, testModRole), "x17:mq:912:a:"+testMod))
	calls = g.calls21()
	m, _ := s.Match(ctx, 912)
	if m.Report.State != StateFinal || m.DecidedIn != testOff || m.Report.FinalBy != "mod:"+testMod {
		t.Fatalf("%+v %s", m.Report, m.DecidedIn)
	}
	queueEdits := 0
	for _, c := range calls {
		if c.Method == "PATCH" && strings.Contains(c.Body, "Decided by <@"+testMod+"> in **Offshoot**") {
			queueEdits++
			if !strings.Contains(c.Body, `"disabled":true`) || strings.Contains(c.Body, `"disabled":false`) {
				t.Fatal("decided queue post: buttons disabled", c.Body)
			}
		}
	}
	if queueEdits != 2 {
		t.Fatal("both queue posts show the decision:", sentText(calls))
	}
	for _, ch := range []string{testModLog, "offlog"} {
		logs := callsTo(calls, "POST", "/channels/"+ch+"/messages")
		if len(logs) != 1 || !strings.Contains(logs[0].Body, "decided the score disagreement of match `#912`") || !strings.Contains(logs[0].Body, "in **Offshoot**") {
			t.Fatalf("mod log %s: %s", ch, sentText(calls))
		}
		if parse, users, roles, ok := allowed(t, logs[0].Body); !ok || len(parse)+len(users)+len(roles) != 0 {
			t.Fatal("mod log pings", logs[0].Body)
		}
	}
	// A main-server mod presses the other queue's (stale) button: refused, nothing changes.
	b.onInteraction(b.s, button(testMain, member("777", testModRole), "mod:912:b"))
	calls = g.calls21()
	if out := sentText(calls); !strings.Contains(out, "Already decided by <@"+testMod+"> in **Offshoot**") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	if len(callsTo(calls, "POST", "/channels/"+testModLog+"/messages")) != 0 {
		t.Fatal("a refused decision was logged")
	}
	if m, _ := s.Match(ctx, 912); m.Report.Outcome != sc(2, 0, 0) || m.Report.FinalBy != "mod:"+testMod {
		t.Fatalf("%+v", m.Report)
	}
}

// Two decisions at the same moment (two bot processes would be the same): the database lets exactly one through.
func TestBatch21FirstDecisionWinsConcurrentPostgres(t *testing.T) {
	s := batch16Store(t)
	ctx := context.Background()
	for round := 0; round < 20; round++ {
		id := int64(950 + round)
		m := &Match{ID: id, A: "111", B: "222", StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
		m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(2, 0, 0), ClaimB: sc(0, 2, 0), DisputedAt: t0}
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
		picks := []struct{ pick, mod, guild string }{{ClaimA, "m1", testMain}, {ClaimB, "m2", testOff}}
		won := make([]bool, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for k, p := range picks {
			cp, err := s.Match(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if !cp.Report.ModResolve(p.pick, p.mod, t0.Add(time.Hour)) {
				t.Fatal("resolve")
			}
			cp.DecidedIn = p.guild
			wg.Add(1)
			go func(k int, cp *Match) {
				defer wg.Done()
				<-start
				ok, err := s.SaveReportIf(ctx, cp, StateDisputed)
				if err != nil {
					t.Error(err)
				}
				won[k] = ok
			}(k, cp)
		}
		close(start)
		wg.Wait()
		if won[0] == won[1] {
			t.Fatalf("round %d: exactly one decision must win: %v", round, won)
		}
		w := 0
		if won[1] {
			w = 1
		}
		got, _ := s.Match(ctx, id)
		want := sc(2, 0, 0)
		if w == 1 {
			want = sc(0, 2, 0)
		}
		if got.Report.State != StateFinal || got.Report.Outcome != want || got.Report.FinalBy != "mod:"+picks[w].mod || got.DecidedIn != picks[w].guild {
			t.Fatalf("round %d: %+v %s", round, got.Report, got.DecidedIn)
		}
	}
}

// R-codes: the first mod to resolve or dismiss wins; a later attempt from any server is told who decided where; a
// claim whose game-server call failed is released.
func TestBatch21RestoreFirstWinsPostgres(t *testing.T) {
	b, g, fs, s := b21Bot(t)
	ctx := context.Background()
	// Store level: concurrent claims, exactly one.
	var wg sync.WaitGroup
	oks := make([]bool, 2)
	for k, mod := range []string{"m1", "m2"} {
		wg.Add(1)
		go func(k int, mod string) {
			defer wg.Done()
			_, ok, err := s.ClaimRestoreDecision(ctx, 77, RestoreKindClose, "dismiss", mod, testMain)
			if err != nil {
				t.Error(err)
			}
			oks[k] = ok
		}(k, mod)
	}
	wg.Wait()
	if oks[0] == oks[1] {
		t.Fatal("exactly one claim", oks)
	}
	// Through Discord: an offshoot mod resolves R-12, a main mod's dismiss then is refused before the game server.
	// Batch 38: resolving needs a head mod (here: also a mod in the main server, whose mod role counts as head).
	g.mu.Lock()
	g.roles[testMain+":"+testMod] = []string{testModRole}
	g.mu.Unlock()
	fs.answers["/api/ffc/bot/restore_review"] = answer(200, `{"ref":"R-12","request_id":13,"throwaway_profile_id":1900000001,"restored_profile_id":123456789,"friend_code":"1234-5678-9012"}`)
	b.onInteraction(b.s, button(testOff, member(testMod, testModRole), rrvNow("rrv:resolve:12:1900000001:"+testMod)))
	if reqs := rtServerCalls(fs, "/api/ffc/bot/restore_review"); len(reqs) != 1 { // batch 36: after the own-restore check
		t.Fatal(reqs)
	}
	calls := g.calls21()
	if len(callsTo(calls, "POST", "/channels/"+testModLog+"/messages")) != 1 || len(callsTo(calls, "POST", "/channels/offlog/messages")) != 1 {
		t.Fatal("every mod log:", sentText(calls))
	}
	b.onInteraction(b.s, slash(testMain, member("777", testModRole), "restore", subOpt("dismiss", strOpt("request", "R-12"))))
	if reqs := fs.take(); len(reqs) != 0 {
		t.Fatal("the second decision reached the game server:", reqs)
	}
	if out := g.out21(); !strings.Contains(out, "Already decided by <@"+testMod+"> in **Offshoot**: R-12 was given back") {
		t.Fatal(out)
	}
	// A refused call releases the claim: the next mod can try.
	fs.answers["/api/ffc/bot/restore_review"] = answer(409, `{"error":"candidate_has_played"}`)
	b.onInteraction(b.s, button(testMain, member("777", testModRole), rrvNow("rrv:resolve:13:1900000001:777")))
	fs.take()
	g.take()
	if _, ok, _ := s.ClaimRestoreDecision(ctx, 13, RestoreKindClose, "dismiss", "888", testOff); !ok {
		t.Fatal("a failed resolve kept its claim")
	}
}

// /match set-score and /match void of a FINAL match needed a head mod (batch 21); batch 54 (owner: "There are no
// owner and head mods, just mods"): every mod of any approved server, the old head_mod_role ignored; a player (or a
// stale Confirm of someone who isn't a mod any more) is refused.
func TestBatch21HeadModCorrectionsPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	ctx := context.Background()
	final := func(id int64) {
		m := &Match{ID: id, A: "111", B: "222", StartedAt: time.Now().Add(-time.Hour), EndedAt: time.Now().Add(-50 * time.Minute), DurationS: 600}
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		_, _ = s.InsertMatch(ctx, m)
		m.Report.SetScore(sc(2, 1, 0), "players", time.Now().Add(-40*time.Minute))
		_ = s.SaveReport(ctx, m)
	}
	final(921)
	d := &Match{ID: 922, A: "111", B: "333", StartedAt: time.Now().Add(-time.Hour), EndedAt: time.Now().Add(-50 * time.Minute), DurationS: 600}
	d.Report = Report{EndedAt: d.EndedAt, State: StatePending}
	_, _ = s.InsertMatch(ctx, d)
	d.Report = Report{EndedAt: d.EndedAt, State: StateDisputed, ClaimA: sc(2, 0, 0), ClaimB: sc(0, 2, 0), DisputedAt: time.Now().Add(-30 * time.Minute)}
	_ = s.SaveReport(ctx, d)
	g.take()
	confirmOf := func() string {
		for _, id := range customIDs(g.calls21()) {
			if strings.HasPrefix(id, "x17:cf:") {
				return id
			}
		}
		return ""
	}
	// A player can't.
	b.onInteraction(b.s, slash(testOff, member("500"), "match", subOpt("void", intOpt("match", 921))))
	if out := g.out21(); !strings.Contains(out, "Only members with the") || strings.Contains(out, "x17:cf:") {
		t.Fatal(out)
	}
	offMod := member("501", testModRole)
	// An offshoot mod changes the final match (preview, Confirm), decided in the offshoot ...
	b.onInteraction(b.s, slash(testOff, offMod, "match", subOpt("void", intOpt("match", 921))))
	cf := confirmOf()
	if cf == "" {
		t.Fatal("an offshoot mod got no preview")
	}
	b.onInteraction(b.s, button(testOff, offMod, cf))
	if got, _ := s.Match(ctx, 921); got.Report.State != StateVoid || got.DecidedIn != testOff {
		t.Fatalf("%+v", got.Report)
	}
	g.take()
	// ... and settles the live dispute, logged in every server.
	b.onInteraction(b.s, slash(testOff, offMod, "match", subOpt("set-score", intOpt("match", 922), intOpt("a_wins", 2), intOpt("b_wins", 0))))
	if cf = confirmOf(); cf == "" {
		t.Fatal("no preview for a live dispute")
	}
	b.onInteraction(b.s, button(testOff, offMod, cf))
	calls := g.calls21()
	if got, _ := s.Match(ctx, 922); got.Report.State != StateFinal || got.DecidedIn != testOff {
		t.Fatalf("%+v", got.Report)
	}
	if len(callsTo(calls, "POST", "/channels/"+testModLog+"/messages")) != 1 || len(callsTo(calls, "POST", "/channels/offlog/messages")) != 1 {
		t.Fatal("set-score logged everywhere:", sentText(calls))
	}
	// A configured head_mod_role changes nothing: the mod role still does it.
	cfg := *b.cfg()
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[1].HeadModRole = "heads"
	b.cfgp.Store(&cfg)
	final(923)
	g.take()
	b.onInteraction(b.s, slash(testOff, member("502", testModRole), "match", subOpt("void", intOpt("match", 923))))
	if out := g.out21(); !strings.Contains(out, "x17:cf:v:502:") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testOff, member("503", "heads"), "match", subOpt("void", intOpt("match", 923))))
	if out := g.out21(); strings.Contains(out, "x17:cf:") {
		t.Fatal("the old head role alone:", out)
	}
	// A stale Confirm by someone who isn't a mod (any more) is refused at Confirm.
	stale := fmt.Sprintf("x17:cf:v:504:%d:923:-", time.Now().Unix())
	b.onInteraction(b.s, button(testOff, member("504"), stale))
	if out := g.out21(); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	if got, _ := s.Match(ctx, 923); got.Report.State != StateFinal {
		t.Fatal(got.Report.State)
	}
}

// The backfill: the first finished link's server, else the legacy main server; never a deleted player; running it
// again changes nothing, and a player's own choice is never overwritten.
func TestBatch21BackfillIdempotentPostgres(t *testing.T) {
	_, _, _, s := b21Bot(t)
	ctx := context.Background()
	now := time.Now()
	for _, r := range []LinkRequest{
		{RequestID: 1, DiscordID: "111", GuildID: testOff, ProfileID: 5, CreatedAt: now.Add(-72 * time.Hour)},
		{RequestID: 2, DiscordID: "111", GuildID: testMain, ProfileID: 6, CreatedAt: now.Add(-24 * time.Hour)},
		{RequestID: 3, DiscordID: "222", GuildID: testMain, ProfileID: 7, CreatedAt: now.Add(-48 * time.Hour)},
		{RequestID: 4, DiscordID: "555", GuildID: testOff, ProfileID: 8, CreatedAt: now.Add(-48 * time.Hour)}, // expired: not a link
	} {
		if err := s.AddLinkRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{1, 2, 3} {
		_ = s.SetLinkRequestState(ctx, id, "linked")
	}
	_ = s.SetLinkRequestState(ctx, 4, "expired")
	for k, pair := range [][2]string{{"222", "333"}, {"333", tombstonePrefix + "abc"}} {
		m := &Match{ID: int64(970 + k), A: pair[0], B: pair[1], StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		_, _ = s.InsertMatch(ctx, m)
	}
	_ = s.SetHome(ctx, "444", testOff, HomeFromUser)
	m := &Match{ID: 972, A: "444", B: "111", StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	_, _ = s.InsertMatch(ctx, m)

	// Without a legacy main server only the known link servers are filled in.
	if n, err := s.BackfillHomes(ctx, ""); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := s.BackfillHomes(ctx, testMain); err != nil || n != 1 {
		t.Fatal("333 gets the legacy main server", n, err)
	}
	want := map[string][2]string{"111": {testOff, HomeFromLink}, "222": {testMain, HomeFromLink}, "333": {testMain, HomeFromDefault},
		"444": {testOff, HomeFromUser}, "555": {"", ""}, tombstonePrefix + "abc": {"", ""}}
	check := func() {
		t.Helper()
		for id, w := range want {
			g, src, err := s.Home(ctx, id)
			if err != nil || g != w[0] || src != w[1] {
				t.Fatalf("%s: %q %q %v, want %v", id, g, src, err, w)
			}
		}
	}
	check()
	for k := 0; k < 2; k++ {
		if n, err := s.BackfillHomes(ctx, testMain); err != nil || n != 0 {
			t.Fatal("not idempotent", n, err)
		}
	}
	check()
	// The schema migration runs on every start: opening the store again keeps the rows.
	s2, err := OpenStore(ctx, testPGURL(t))
	if err != nil {
		t.Fatal(err)
	}
	s2.Close()
	check()
	// A new link never moves an existing home; a first link sets it.
	if ok, _ := s.SetHomeIfNone(ctx, "111", testMain); ok {
		t.Fatal("a later link moved the home server")
	}
	if ok, _ := s.SetHomeIfNone(ctx, "666", testMain); !ok {
		t.Fatal("first link")
	}
	// /forget-me drops it; /mod transfer moves it.
	if err := s.RewriteMember(ctx, "222", "777", false); err != nil {
		t.Fatal(err)
	}
	if g, _, _ := s.Home(ctx, "777"); g != testMain {
		t.Fatal("transfer", g)
	}
	if err := s.RewriteMember(ctx, "777", tombstonePrefix+"x", true); err != nil {
		t.Fatal(err)
	}
	if g, _, _ := s.Home(ctx, "777"); g != "" {
		t.Fatal("forget-me", g)
	}
	if g, _, _ := s.Home(ctx, tombstonePrefix+"x"); g != "" {
		t.Fatal("a tombstone got a home server", g)
	}
}

// /settings home_server: approved servers you're in are offered; another one, or one you aren't in, is refused.
func TestBatch21SettingsHomeServerPostgres(t *testing.T) {
	b, g, fs, s := b21Bot(t)
	ctx := context.Background()
	g.take()
	b.onInteraction(b.s, autocomplete(testMain, member("111"), "settings", focused(strOpt("home_server", ""))))
	cs := choicesOf(t, g.take())
	if len(cs) != 2 || cs[0] != [2]string{"FFC Main", testMain} || cs[1] != [2]string{"Offshoot", testOff} {
		t.Fatal(cs)
	}
	g.absent[testOff+":333"] = true
	b.onInteraction(b.s, autocomplete(testMain, member("333"), "settings", focused(strOpt("home_server", ""))))
	if cs := choicesOf(t, g.take()); len(cs) != 1 || cs[0][1] != testMain {
		t.Fatal("only servers you're in", cs)
	}
	b.onInteraction(b.s, autocomplete(testMain, member("111"), "settings", focused(strOpt("home_server", "off"))))
	if cs := choicesOf(t, g.take()); len(cs) != 1 || cs[0][1] != testOff {
		t.Fatal("typed filter", cs)
	}
	// Default: the legacy main server (no row yet).
	b.onInteraction(b.s, slash(testOff, member("111"), "settings"))
	if out := g.out21(); !strings.Contains(out, "Home server: FFC Main") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("111"), "settings", strOpt("home_server", testOff)))
	if out := g.out21(); !strings.Contains(out, "**Saved.**") || !strings.Contains(out, "Home server: Offshoot") {
		t.Fatal(out)
	}
	if gid, src, _ := s.Home(ctx, "111"); gid != testOff || src != HomeFromUser {
		t.Fatal(gid, src)
	}
	b.onInteraction(b.s, slash(testMain, member("333"), "settings", strOpt("home_server", testOff)))
	if out := g.out21(); !strings.Contains(out, "You aren't a member of that server") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("333"), "settings", strOpt("home_server", "123456789012345678")))
	if out := g.out21(); !strings.Contains(out, "isn't an approved FFC server") {
		t.Fatal(out)
	}
	if gid, _, _ := s.Home(ctx, "333"); gid != "" {
		t.Fatal("a refused choice was saved", gid)
	}
	// A finished link sets the home server of a player who has none, never moves one.
	fs.answers["/api/ffc/bot/link/status"] = answer(200, `{"state":"linked"}`)
	_ = s.AddLinkRequest(ctx, LinkRequest{RequestID: 41, DiscordID: "888", GuildID: testOff, ProfileID: 9, CreatedAt: time.Now()})
	_ = s.AddLinkRequest(ctx, LinkRequest{RequestID: 42, DiscordID: "111", GuildID: testMain, ProfileID: 10, CreatedAt: time.Now()})
	b.pollLinks()
	if gid, src, _ := s.Home(ctx, "888"); gid != testOff || src != HomeFromLink {
		t.Fatal("first link:", gid, src)
	}
	if gid, src, _ := s.Home(ctx, "111"); gid != testOff || src != HomeFromUser {
		t.Fatal("a later link moved the chosen home server:", gid, src)
	}
}

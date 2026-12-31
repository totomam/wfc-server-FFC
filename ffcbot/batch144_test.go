package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// playToFinal plays every set before the last one and returns it.
func (c *cup100) playToFinal() *TMatch {
	c.t.Helper()
	for n := 0; n < 12 && c.reload().State == TStateRunning; n++ {
		ms, _ := c.s.TMatches(context.Background(), c.tr.ID)
		for _, m := range ms {
			if m.State == TMPlayable {
				if m.Bracket == BracketFinal {
					return m
				}
				c.changed(c.report(m, StateFinal, sc(2, 0, 0), time.Hour), false)
				break
			}
		}
	}
	c.t.Fatal("no final")
	return nil
}

func (c *cup100) setResult(key int, aw, bw float64) string {
	c.t.Helper()
	c.rd.take()
	c.b.onInteraction(c.b.s, slash(testOff, member("9", testModRole), "tournament-admin", subOpt("set-result", intOpt("match", float64(key+1)), intOpt("a_wins", aw), intOpt("b_wins", bw))))
	calls := c.rd.take()
	if yes := yes198(calls); yes != "" { // more changes than this set: asked first
		c.b.onInteraction(c.b.s, button(testOff, member("9", testModRole), yes))
		calls = append(calls, c.rd.take()...)
	}
	return sent17(calls)
}

func (c *cup100) hasBadge(id string) bool {
	c.t.Helper()
	var n int
	if err := c.s.pool.QueryRow(context.Background(), `SELECT count(*) FROM achievements WHERE discord_id = $1 AND badge = $2`, id, BadgeChampion).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n > 0
}

func (c *cup100) badges() {
	c.t.Helper()
	if err := c.b.updateAchievements(context.Background()); err != nil {
		c.t.Fatal(err)
	}
}

// A final that a mod decided wrongly can be set again at any time; the champion, the role and the badge follow.
func TestModFinalCorrectedPostgres(t *testing.T) {
	c := newCup100(t)
	ctx := context.Background()
	_, _ = c.s.pool.Exec(ctx, `DELETE FROM achievements`)
	_ = c.s.SetMeta(ctx, "achievements_seeded", "1")
	f := c.playToFinal()
	c.setResult(f.Key, 0, 2)
	for c.reload().State == TStateRunning { // a bracket reset set may follow
		ms, _ := c.s.TMatches(ctx, c.tr.ID)
		for _, m := range ms {
			if m.State == TMPlayable {
				f = m
			}
		}
		c.setResult(f.Key, 0, 2)
	}
	wrong, ended := c.tr.Champion, c.tr.FinishedAt
	if wrong != f.B {
		t.Fatalf("champion %s, want %s", wrong, f.B)
	}
	c.badges()
	if ch := c.b.setChoices(ctx, c.b.guild(testOff), "", ""); len(ch) == 0 {
		t.Error("the picker offers no set of the finished tournament")
	}
	out := c.setResult(f.Key, 2, 0)
	if c.reload(); c.tr.State != TStateFinished || c.tr.Champion != f.A || !c.tr.FinishedAt.Equal(ended) || !strings.Contains(out, "Correction") {
		t.Fatalf("after the correction: %s, champion %s, want %s\n%s", c.tr.State, c.tr.Champion, f.A, out)
	}
	if h := c.b.guildSettings(testOff).ChampionHolder; h != f.A {
		t.Errorf("the role is with %s", h)
	}
	c.badges()
	if c.hasBadge(wrong) || !c.hasBadge(f.A) {
		t.Errorf("badges: old champion %v, new %v", c.hasBadge(wrong), c.hasBadge(f.A))
	}
	// A refused score leaves the tournament finished.
	if out := c.setResult(f.Key, 1, 1); c.reload().State != TStateFinished || !strings.Contains(out, "isn't a best of") {
		t.Errorf("an impossible score: %s\n%s", c.tr.State, out)
	}
	c.tr.FinishedAt = time.Now().Add(-25 * time.Hour)
	if err := c.s.SaveTournament(ctx, c.tr); err != nil {
		t.Fatal(err)
	}
	out = c.setResult(f.Key, 0, 2)
	if c.reload().Champion != f.B || !strings.Contains(out, "is now") || len(c.b.setChoices(ctx, c.b.guild(testOff), "", "")) == 0 {
		t.Errorf("after 24 hours: champion %s\n%s", c.tr.Champion, out)
	}
}

// A tournament that a correction opened again and a mod then cancelled leaves no champion behind.
func TestCancelledAfterReopenPostgres(t *testing.T) {
	c := newCup100(t)
	ctx := context.Background()
	_, _ = c.s.pool.Exec(ctx, `DELETE FROM achievements`)
	_ = c.s.SetMeta(ctx, "achievements_seeded", "1")
	c.play(nil)
	was := c.tr.Champion
	c.badges()
	if !c.hasBadge(was) || c.b.guildSettings(testOff).ChampionHolder != was {
		t.Fatal("no champion to begin with")
	}
	c.fin.Report.State, c.fin.Report.VoidedBy = StateVoid, "9"
	c.changed(c.fin, true)
	if c.reload().State != TStateRunning {
		t.Fatal(c.tr.State)
	}
	c.b.mu.Lock()
	c.tr.State, c.tr.FinishedAt = TStateCancelled, time.Now()
	err := c.s.SaveTournament(ctx, c.tr)
	c.b.dropCancelledChampion(ctx, c.tr)
	c.b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	c.badges()
	if h := c.b.guildSettings(testOff).ChampionHolder; h != "" || c.hasBadge(was) {
		t.Errorf("role with %q, badge %v", h, c.hasBadge(was))
	}
}

// A mod can't add a match of two players who weren't both Ranked; nothing is stored.
func TestEnterCasualRefusedPostgres(t *testing.T) {
	b, _, _, s := bot17b(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DELETE FROM member_modes`); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		ms, err := s.AllMatches(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(ms)
	}
	enter := func() string {
		return b.enterMatch("9", b.guild(testMain), "111", "222", Score{A: 3}, "", b.now())
	}
	modesOn(b, true)
	before := count()
	if got := enter(); got != EnterCasualText || count() != before {
		t.Errorf("both Casual: %q, %d new", got, count()-before)
	}
	past := b.now().Add(-time.Hour)
	_ = s.SetMode(ctx, "111", true, past)
	if got := enter(); got != EnterCasualText || count() != before {
		t.Errorf("one Ranked: %q", got)
	}
	_ = s.SetMode(ctx, "222", true, past)
	if got := b.enterCasual(ctx, "111", "222", past.Add(-time.Minute)); got != EnterCasualText {
		t.Errorf("before they chose Ranked: %q", got)
	}
	if got := enter(); !strings.HasPrefix(got, "Added the match") || count() != before+1 {
		t.Errorf("both Ranked: %q", got)
	}
	modesOn(b, false)
	_, _ = s.pool.Exec(ctx, `DELETE FROM member_modes`)
	if got := enter(); !strings.Contains(got, "at that time already") || count() != before+1 { // batch 168: not the same match twice
		t.Errorf("twice: %q", got)
	}
	_, _ = s.pool.Exec(ctx, `UPDATE matches SET started_at = started_at - interval '5 minutes'`)
	if got := enter(); !strings.HasPrefix(got, "Added the match") {
		t.Errorf("without the modes: %q", got)
	}
}

func TestUndoMoreTimeWarns(t *testing.T) {
	a := ModAction{Kind: ActTMoreTime, Before: &ActSnap{TSet: &TSetSnap{Key: 2, Deadline: time.Now()}}}
	if got := UndoTournamentLine(a); !strings.Contains(got, "can lose the set within a minute") {
		t.Error(got)
	}
}

// The season's top 10 is posted before its recap.
func TestSeasonPostsInOrderPostgres(t *testing.T) {
	b, rd, fs, s := bot17b(t)
	ctx := context.Background()
	cfg := *b.cfg()
	cfg.Guilds = []GuildConfig{{GuildID: testMain, Main: true, LeaderboardChannel: "lb"}}
	b.cfgp.Store(&cfg)
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111"},{"profile_id":6,"discord_id":"222"}]}`)
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"days":{}}`)
	for _, k := range []string{metaSeasonPosts, metaSeasonRecap, metaSeasonSettle, "season_posts_try", "season_recap_try", "season_post:" + testMain, "season_recap:" + testMain} {
		_ = s.SetMeta(ctx, k, "")
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM season_results`)
	_ = s.SetMeta(ctx, "season", "1")
	end := cfg.SeasonRule().ByNumber(1).End
	now := end.Add(time.Minute)
	b.now = func() time.Time { return now }
	finalMatch(t, s, 1, "111", "222", 2, 1, end.Add(-20*time.Hour))
	b.tick()
	rd.take()
	now = end.Add(seasonSettleAfter + time.Minute)
	b.tick()
	var posts []string
	for _, c := range callsTo(rd.take(), "POST", "/channels/lb/messages") {
		posts = append(posts, c.Body)
	}
	all := strings.Join(posts, "\n")
	top, recap := strings.Index(all, "top 10"), strings.Index(all, "recap")
	if top < 0 || recap < 0 || top > recap {
		t.Errorf("top 10 at %d, recap at %d in %d posts:\n%.900s", top, recap, len(posts), all)
	}
}

// A day's limit counts the matches already final for either player: a player who was second in all of them too.
func TestDailyLimitCountsBothSides(t *testing.T) {
	day := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	for _, second := range []bool{false, true} {
		var in []RatedInput
		for n := 0; n < PlayerDailyRated; n++ {
			m := RatedInput{ID: int64(n + 1), A: "busy", B: "p" + strings.Repeat("x", n+1), Outcome: sc(2, 0, 0), StartedAt: day.Add(time.Duration(n) * time.Minute), DurationS: 900, Frozen: true, FrozenRated: true}
			if second {
				m.A, m.B = m.B, m.A
			}
			in = append(in, m)
		}
		in = append(in, RatedInput{ID: 999, A: "busy", B: "new", Outcome: sc(2, 0, 0), StartedAt: day.Add(time.Hour), DurationS: 900})
		if _, d := Replay(in); d[999].CapKind != CapPlayer || d[999].Rated {
			t.Errorf("busy listed second %v: %+v", second, d[999])
		}
	}
}

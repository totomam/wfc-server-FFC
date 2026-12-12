package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// Live Postgres (FFCBOT_TEST_PG = a database URL of a THROWAWAY database; it is wiped).
func TestStorePostgres(t *testing.T) {
	url := os.Getenv("FFCBOT_TEST_PG")
	if url == "" {
		t.Skip("FFCBOT_TEST_PG not set")
	}
	ctx := context.Background()
	s, err := OpenStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tb := range []string{"posts", "matches", "ratings", "meta", "link_requests", "level_roles", "member_levels"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(id int64, a, b string, at time.Time) *Match {
		return &Match{ID: id, A: a, B: b, APID: 1, BPID: 2, MType: 3, StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
	}
	for i, mt := range []*Match{mk(1, "x", "y", t0), mk(2, "x", "z", t0.Add(time.Hour))} {
		if ok, err := s.InsertMatch(ctx, mt); err != nil || !ok {
			t.Fatal(i, ok, err)
		}
	}
	if ok, _ := s.InsertMatch(ctx, mk(1, "x", "y", t0)); ok {
		t.Fatal("duplicate battle inserted")
	}
	// Answer both, final, replay.
	for _, id := range []int64{1, 2} {
		m, err := s.Match(ctx, id)
		if err != nil || m.Report.State != StatePending || !m.Report.EndedAt.Equal(m.EndedAt) {
			t.Fatal(m, err)
		}
		m.Report.Answer(ClaimA, ScoreClaim(ClaimA, 1, 0, 0), t0.Add(2*time.Hour))
		m.Report.Answer(ClaimB, ScoreClaim(ClaimB, 0, 1, 0), t0.Add(2*time.Hour))
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	replay := func() []int64 {
		finals, err := s.FinalMatches(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var in []RatedInput
		for _, m := range finals {
			in = append(in, RatedInput{ID: m.ID, A: m.A, B: m.B, Outcome: m.Report.Outcome, StartedAt: m.StartedAt})
		}
		p, d := Replay(in)
		ch, err := s.SaveReplay(ctx, p, d, finals)
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	if ch := replay(); len(ch) != 2 {
		t.Fatal(ch)
	}
	if ch := replay(); len(ch) != 0 {
		t.Fatal("unchanged replay reported changes", ch)
	}
	r, _ := s.Ratings(ctx)
	if int(r["x"].Rating+0.5) != 1039 || r["x"].Rated != 2 {
		t.Fatalf("%+v", r["x"])
	}
	// Void match 1: match 2's numbers change, ratings drop the void.
	m1, _ := s.Match(ctx, 1)
	if !m1.Report.Void("mod", t0.Add(3*time.Hour)) {
		t.Fatal("void")
	}
	s.SaveReport(ctx, m1) //nolint:errcheck
	if ch := replay(); len(ch) != 1 || ch[0] != 2 {
		t.Fatal(ch)
	}
	m1, _ = s.Match(ctx, 1)
	m2, _ := s.Match(ctx, 2)
	if m1.Rated || m1.DeltaA != 0 || m1.Capped || m2.DeltaA != 20 || int(m2.AfterA) != 1020 || !m2.Rated {
		t.Fatalf("%+v %+v", m1, m2)
	}
	if r, _ := s.Ratings(ctx); r["x"].Rated != 1 || matchXP(r["x"]) != SessionXP(r["x"].Wins, r["x"].Losses) {
		t.Fatal("void must take the session's match XP back", r["x"])
	}
	// A multi-battle session with draws: per-battle numbers, draws in ratings, XP battles.
	m3 := mk(3, "z", "x", t0.Add(4*time.Hour))
	if ok, err := s.InsertMatch(ctx, m3); err != nil || !ok {
		t.Fatal(ok, err)
	}
	m3, _ = s.Match(ctx, 3)
	m3.Report.Answer(ClaimA, ScoreClaim(ClaimA, 2, 1, 2), t0.Add(5*time.Hour))
	m3.Report.Tick(t0.Add(5*time.Hour + ReportWindow)) // one report + 24 h silence
	if m3.Report.State != StateFinal {
		t.Fatal(m3.Report)
	}
	s.SaveReport(ctx, m3) //nolint:errcheck
	replay()
	m3, _ = s.Match(ctx, 3)
	// z (A) won 2-1 with 2 draws: one rated session win for z.
	if m3.Report.Outcome != "s2-1-2" || !m3.Rated || m3.Capped || m3.DeltaA <= 0 {
		t.Fatalf("%+v", m3)
	}
	r, _ = s.Ratings(ctx)
	if r["x"].Rated != 2 || r["x"].Wins != 1 || r["x"].Losses != 1 || r["x"].BattleWins != 2 || r["x"].BattleLosses != 2 ||
		r["x"].BattleDraws != 2 || r["z"].BattleWins != 2 {
		t.Fatalf("%+v %+v", r["x"], r["z"])
	}
	if matchXP(r["x"]) != r["x"].Wins*XPWin+r["x"].Losses*XPLoss || matchXP(r["z"]) < XPWin { // per session result, however many battles
		t.Fatal(matchXP(r["x"]))
	}
	// A short session is stored as skipped and never offered for reports.
	sk := mk(4, "x", "y", t0.Add(6*time.Hour))
	sk.DurationS = 30
	sk.Report.State = StateSkipped
	if ok, err := s.InsertMatch(ctx, sk); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got, _ := s.Match(ctx, 4); got.Report.State != StateSkipped {
		t.Fatal(got.Report.State)
	}
	if open, _ := s.OpenMatches(ctx); len(open) != 0 {
		t.Fatal("skipped or settled sessions listed as open", open)
	}
	// Batch 16: /profile's match list (newest first, skipped sessions left out: #4 is skipped).
	if h, n, _ := s.HistoryPage(ctx, "x", 0, 10); len(h) != 3 || n != 3 || h[0].Report.State == StateSkipped {
		t.Fatal(h, n)
	}
	if h, n, _ := s.HistoryPage(ctx, "x", 2, 10); len(h) != 1 || n != 3 {
		t.Fatal(h, n)
	}
	// Posts, meta, link requests, levels.
	if err := s.AddPost(ctx, Post{MatchID: 2, GuildID: "g", Kind: "battle", ChannelID: "c", MessageID: "m"}); err != nil {
		t.Fatal(err)
	}
	if ps, _ := s.Posts(ctx, 2); len(ps) != 1 || ps[0].MessageID != "m" {
		t.Fatal(ps)
	}
	s.SetMeta(ctx, "battle_cursor", "42") //nolint:errcheck
	if v, _ := s.Meta(ctx, "battle_cursor"); v != "42" {
		t.Fatal(v)
	}
	s.AddLinkRequest(ctx, LinkRequest{RequestID: 5, DiscordID: "x", GuildID: "g", ProfileID: 7, CreatedAt: t0}) //nolint:errcheck
	if rs, _ := s.PendingLinkRequests(ctx); len(rs) != 1 || rs[0].ProfileID != 7 {
		t.Fatal(rs)
	}
	s.SetLinkRequestState(ctx, 5, "linked") //nolint:errcheck
	if rs, _ := s.PendingLinkRequests(ctx); len(rs) != 0 {
		t.Fatal(rs)
	}
	// Ranks: roles, member ranks, season results; the old level roles are forgotten after migration.
	s.pool.Exec(ctx, `INSERT INTO level_roles (guild_id, step, role_id) VALUES ('g', 5, 'old5')`) //nolint:errcheck
	if roles, _ := s.LevelRoles(ctx, "g"); roles[5] != "old5" {
		t.Fatal(roles)
	}
	if err := s.ClearLevelRoles(ctx, "g"); err != nil {
		t.Fatal(err)
	}
	if roles, _ := s.LevelRoles(ctx, "g"); len(roles) != 0 {
		t.Fatal(roles)
	}
	s.SetRankRole(ctx, "g", 3, "r3")     //nolint:errcheck
	s.SetMemberRank(ctx, "g", "x", 3, 2) //nolint:errcheck
	if rr, _ := s.RankRoles(ctx, "g"); rr[3] != "r3" {
		t.Fatal(rr)
	}
	if rank, season, ok, _ := s.MemberRank(ctx, "g", "x"); !ok || rank != 3 || season != 2 {
		t.Fatal(rank, season, ok)
	}
	if _, _, ok, _ := s.MemberRank(ctx, "g", "nobody"); ok {
		t.Fatal("unknown member known")
	}
	if err := s.SaveSeasonResults(ctx, 1, []SeasonResult{{"x", 1234, 5}, {"y", 0, 1}}); err != nil {
		t.Fatal(err)
	}
	s.SaveSeasonResults(ctx, 1, []SeasonResult{{"x", 1300, 5}}) //nolint:errcheck // idempotent overwrite
	if r, ok, _ := s.SeasonResultOf(ctx, 1, "x"); !ok || r.XP != 1300 || r.Rank != 5 {
		t.Fatal(r, ok)
	}
	if _, ok, _ := s.SeasonResultOf(ctx, 2, "x"); ok {
		t.Fatal("season 2 result")
	}
	// Match XP per player in a window (season match XP) agrees with the replay; a void removes it on the next replay.
	all, _ := s.RatedSessionXP(ctx, time.Time{}, t0.Add(48*time.Hour))
	rr, _ := s.Ratings(ctx)
	if all["x"] != MatchXP(rr["x"]) || all["z"] != MatchXP(rr["z"]) || all["y"] != MatchXP(rr["y"]) || all["x"] == 0 {
		t.Fatal(all, rr["x"], rr["z"])
	}
	late, _ := s.RatedSessionXP(ctx, t0.Add(2*time.Hour), t0.Add(48*time.Hour))
	if late["x"] != XPLoss || late["z"] != XPWin { // session 3: z beat x 2-1
		t.Fatal(late)
	}
	m3, _ = s.Match(ctx, 3)
	if !m3.Report.Void("mod", m3.Report.FinalAt.Add(time.Hour)) {
		t.Fatal("void 3")
	}
	s.SaveReport(ctx, m3) //nolint:errcheck
	replay()
	if late, _ = s.RatedSessionXP(ctx, t0.Add(2*time.Hour), t0.Add(48*time.Hour)); late["x"] != 0 || late["z"] != 0 {
		t.Fatal("void kept the session's XP", late)
	}
	// Migration: an old single-battle answer ('a'/'b') becomes a one-battle score on the next start; re-running is a no-op.
	if _, err := s.pool.Exec(ctx, `UPDATE matches SET claim_a = 'b', claim_b = 'b', outcome = 'b' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	for k := 0; k < 2; k++ {
		s2, err := OpenStore(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		s2.Close()
	}
	if m2, _ = s.Match(ctx, 2); m2.Report.ClaimA != "s0-1-0" || m2.Report.ClaimB != "s0-1-0" || m2.Report.Outcome != "s0-1-0" {
		t.Fatalf("%+v", m2.Report)
	}
}

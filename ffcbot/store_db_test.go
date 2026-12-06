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
		m.Report.Answer(ClaimA, ClaimA, t0.Add(2*time.Hour))
		m.Report.Answer(ClaimB, ClaimA, t0.Add(2*time.Hour))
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
	if m1.Rated || m1.DeltaA != 0 || m2.DeltaA != 20 || int(m2.AfterA) != 1020 {
		t.Fatalf("%+v %+v", m1, m2)
	}
	if n, _ := s.ConfirmedCount(ctx, "x"); n != 1 {
		t.Fatal(n)
	}
	if h, _ := s.History(ctx, "x", 10); len(h) != 2 || h[0].ID != 2 {
		t.Fatal(h)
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
	s.SetLevelRole(ctx, "g", 5, "r5") //nolint:errcheck
	s.SetMemberStep(ctx, "g", "x", 5) //nolint:errcheck
	if st, ok, _ := s.MemberStep(ctx, "g", "x"); !ok || st != 5 {
		t.Fatal(st, ok)
	}
	if roles, _ := s.LevelRoles(ctx, "g"); roles[5] != "r5" {
		t.Fatal(roles)
	}
}

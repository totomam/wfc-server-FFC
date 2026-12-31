package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Batch 44 against the throwaway Postgres (FFCBOT_TEST_PG): the board prefill is stored with the session, the
// who-won card starts with it, Agree finishes with score and tier, the replay writes ratings_tier and the tier
// copy, /leaderboard tier:A, a mod's fix-score with a tier, transfer / forget-me and an idempotent schema.
func TestBatch44FlowPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DELETE FROM lfb_entries`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM lfb_entries`, `DELETE FROM ratings_tier`} {
			_, _ = s.pool.Exec(context.Background(), q)
		}
	})
	now := time.Now()
	for _, id := range []string{"111", "222"} {
		if _, err := s.SetLFB(ctx, LFBEntry{DiscordID: id, FriendCode: "123456789012", Since: now.Add(-20 * time.Minute),
			ExpiresAt: now.Add(10 * time.Minute), Tier: "A tier"}); err != nil {
			t.Fatal(err)
		}
	}
	g.take()
	record21(t, b, 4401, "111", "222")
	m, err := s.Match(ctx, 4401)
	if err != nil || m.BoardTier != "A" {
		t.Fatalf("board tier: %+v %v", m, err)
	}
	if es, _ := s.LFBEntries(ctx, now); len(es) != 0 {
		t.Fatal("still on the board")
	}
	// A different tier on the board (or none): no prefill.
	if _, err := s.SetLFB(ctx, LFBEntry{DiscordID: "111", FriendCode: "123456789012", Since: now.Add(-20 * time.Minute),
		ExpiresAt: now.Add(10 * time.Minute), Tier: "A tier"}); err != nil {
		t.Fatal(err)
	}
	record21(t, b, 4402, "111", "222")
	if m2, _ := s.Match(ctx, 4402); m2.BoardTier != "" {
		t.Fatal(m2.BoardTier)
	}

	// Report score: the card starts with the board's tier.
	g.take()
	b.onInteraction(b.s, button(testMain, member("111"), "rep:4401:score"))
	if out := sentText(g.calls21()); !strings.Contains(out, "Tier: **A** (from the board)") || !strings.Contains(out, "ux:q:4401:won:A") {
		t.Fatal(out)
	}
	// "I won" in A tier; the post's Agree names the tier; Tyra agrees: final with the tier.
	b.onInteraction(b.s, button(testMain, member("111"), "ux:q:4401:won:A"))
	out := sentText(g.calls21())
	if !strings.Contains(out, "Saved: you won, A tier.") || !strings.Contains(out, "· A tier") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("222"), "rep:4401:agreea"))
	g.calls21()
	m, _ = s.Match(ctx, 4401)
	if m.Report.State != StateFinal || m.Report.Outcome != "s1-0-0/A" || !m.Rated || m.TierDeltaA != 20 || m.TierDeltaB != -20 {
		t.Fatalf("%+v", m)
	}
	var tier string
	if err := s.pool.QueryRow(ctx, `SELECT tier FROM matches WHERE id = 4401`).Scan(&tier); err != nil || tier != "A" {
		t.Fatal(tier, err)
	}
	rs, err := s.Ratings(ctx)
	if err != nil || rs["111"].Tiers["A"] == nil || Shown(rs["111"].Tiers["A"].Rating) != 1020 || rs["111"].Tiers["A"].Rated != 1 ||
		rs["222"].Tiers["A"].Losses != 1 || len(rs["111"].Tiers) != 1 {
		t.Fatalf("%+v %v", rs["111"], err)
	}

	// /leaderboard tier:A answers with the tier board (nobody established in A yet).
	b.onInteraction(b.s, slash(testMain, member("111"), "leaderboard", strOpt("tier", "A")))
	if out := sentText(g.calls21()); !strings.Contains(out, "Nobody on the A tier leaderboard yet") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("222"), "leaderboard", strOpt("tier", boardCombined)))
	if out := sentText(g.calls21()); !strings.Contains(out, "Nobody on the leaderboard yet") || strings.Contains(out, "tier leaderboard") {
		t.Fatal(out)
	}

	// A head mod fixes the tier (same score): B, the A rating is gone, the B one is there.
	cur, _ := s.Match(ctx, 4401)
	if msg, _ := b.applySetScore(testMod, testMain, true, 4401, ClaimWithTier(sc(1, 0, 0), FixTier(cur, "B"))); !strings.Contains(msg, "(B tier)") {
		t.Fatal(msg)
	}
	if err := s.pool.QueryRow(ctx, `SELECT tier FROM matches WHERE id = 4401`).Scan(&tier); err != nil || tier != "B" {
		t.Fatal(tier, err)
	}
	rs, _ = s.Ratings(ctx)
	if rs["111"].Tiers["A"] != nil || rs["111"].Tiers["B"] == nil || Shown(rs["111"].Rating) != 1020 {
		t.Fatalf("%+v", rs["111"].Tiers)
	}
	// Left out, the option keeps the tier; "none" clears it (combined only).
	cur, _ = s.Match(ctx, 4401)
	b.applySetScore(testMod, testMain, true, 4401, ClaimWithTier(sc(2, 0, 0), FixTier(cur, "")))
	if cur, _ = s.Match(ctx, 4401); cur.Tier() != "B" {
		t.Fatal(cur.Report.Outcome)
	}
	b.applySetScore(testMod, testMain, true, 4401, ClaimWithTier(sc(2, 0, 0), FixTier(cur, tierNone)))
	if cur, _ = s.Match(ctx, 4401); cur.Tier() != "" || cur.TierDeltaA != 0 {
		t.Fatalf("%+v", cur)
	}
	rs, _ = s.Ratings(ctx)
	if rs["111"].Tiers != nil {
		t.Fatalf("%+v", rs["111"].Tiers)
	}

	// A transfer drops the old account's tier rows (the next replay rebuilds them under the new id).
	b.applySetScore(testMod, testMain, true, 4401, ClaimWithTier(sc(2, 0, 0), "C"))
	if err := s.RewriteMember(ctx, "222", "333", false); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM ratings_tier WHERE discord_id = '222'`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	b.replay(ctx)
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM ratings_tier WHERE discord_id = '333' AND tier = 'C'`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}

	// The schema is idempotent.
	s2, err := OpenStore(ctx, testPGURL(t))
	if err != nil {
		t.Fatal(err)
	}
	s2.Close()
}

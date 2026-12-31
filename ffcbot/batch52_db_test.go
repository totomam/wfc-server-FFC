package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Batch 52 (bot audit 2026-12-17, low findings) against the throwaway Postgres (FFCBOT_TEST_PG), the fake Discord
// and the fake game server.

// failUpdates makes every UPDATE of table fail until the test ends (a trigger), for "the write failed" paths.
func failUpdates(t *testing.T, s *Store, table string) {
	t.Helper()
	ctx := context.Background()
	for _, q := range []string{
		`CREATE OR REPLACE FUNCTION b52_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'b52 write refused'; END $$`,
		`CREATE TRIGGER b52_fail BEFORE UPDATE ON ` + table + ` FOR EACH ROW EXECUTE FUNCTION b52_fail()`,
	} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := s.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS b52_fail ON `+table); err != nil {
			t.Errorf("drop trigger: %v", err)
		}
	})
}

// B5: a finished link is announced only after its state was saved (a failed save announced it every 2 s); a bare 404
// (not the server's own "not_found") doesn't expire the request.
func TestBatch52LinkStateBeforeAnnouncePostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	cfg := *b.cfg()
	cfg.AnnounceLinks = true
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[0].LinksChannel = "links"
	b.cfgp.Store(&cfg)
	b.reloadGuilds(ctx)
	if _, err := s.pool.Exec(ctx, `DELETE FROM link_requests`); err != nil {
		t.Fatal(err)
	}
	_ = s.AddLinkRequest(ctx, LinkRequest{RequestID: 5201, DiscordID: "111", GuildID: testMain, ProfileID: 5, CreatedAt: time.Now()})
	// The status route answers a bare 404 (no handler): the request stays pending.
	b.pollLinks()
	if rs, _ := s.PendingLinkRequests(ctx); len(rs) != 1 {
		t.Fatal("a bare 404 expired the request", rs)
	}
	fs.answers["/api/ffc/bot/link/status"] = answer(200, `{"state":"linked"}`)
	failUpdates(t, s, "link_requests")
	fd.take()
	b.pollLinks()
	b.pollLinks()
	if out := sentText(callsTo(fd.take(), "POST", "/channels/links/messages")); out != "" {
		t.Fatal("announced although the state wasn't saved:", out)
	}
	if _, err := s.pool.Exec(ctx, `DROP TRIGGER b52_fail ON link_requests`); err != nil {
		t.Fatal(err)
	}
	b.pollLinks()
	b.pollLinks()
	if posts := callsTo(fd.take(), "POST", "/channels/links/messages"); len(posts) != 1 || !strings.Contains(posts[0].Body, "linked **") {
		t.Fatal("not announced once:", sentText(posts))
	}
	// The server's own "not_found": the request is swept.
	_ = s.AddLinkRequest(ctx, LinkRequest{RequestID: 5202, DiscordID: "222", GuildID: testMain, ProfileID: 6, CreatedAt: time.Now()})
	fs.answers["/api/ffc/bot/link/status"] = answer(404, `{"error":"not_found"}`)
	b.pollLinks()
	if rs, _ := s.PendingLinkRequests(ctx); len(rs) != 0 {
		t.Fatal("not_found didn't expire it", rs)
	}
}

// UX-13: when the score of a mod-entered match can't be saved, the half-made match is removed again.
func TestBatch52EnterMatchRemovedOnFailedScorePostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	failUpdates(t, s, "matches")
	out := b.enterMatch(testMod, b.guild(testMain), "111", "222", Score{A: 2, B: 1}, "", b.now())
	fd.take()
	if !strings.Contains(out, "Couldn't save the score") {
		t.Fatal(out)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM matches WHERE id < 0`).Scan(&n); err != nil || n != 0 {
		t.Fatal("half-made match left:", n, err)
	}
}

// M18: /forget-me also replaces the id where it names someone as a mod, and drops tournament role rows.
func TestBatch52ForgetModColumnsPostgres(t *testing.T) {
	_, _, _, s := dbBot(t)
	ctx := context.Background()
	const mod, tomb = "5299", "forgotten-b52"
	for _, q := range []string{`DELETE FROM rating_allowed_pairs`, `DELETE FROM rating_same_person`, `DELETE FROM tournament_role_holders`} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AllowPair(ctx, "111", "222", mod, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkSamePerson(ctx, "333", "444", mod, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ClaimRestoreDecision(ctx, 52, RestoreKindClose, "resolve", mod, testMain); err != nil {
		t.Fatal(err)
	}
	m := b51Match(t, s, 5203, "111", "222", 0, 0)
	m.Report.SetScore("s2-1-0", mod, time.Now())
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGuildChannels(ctx, GuildSettings{GuildID: testMain, LinksChannel: "L"}, mod); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRoleHolder(ctx, testMain, mod, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := s.RewriteMember(ctx, mod, tomb, true); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM rating_allowed_pairs WHERE added_by = $1) + (SELECT count(*) FROM rating_same_person WHERE added_by = $1) +
		(SELECT count(*) FROM restore_decisions WHERE mod_id = $1) + (SELECT count(*) FROM matches WHERE final_by LIKE '%' || $1 || '%') +
		(SELECT count(*) FROM guild_settings WHERE updated_by = $1) + (SELECT count(*) FROM tournament_role_holders WHERE discord_id = $1)`,
		mod).Scan(&left); err != nil || left != 0 {
		t.Fatal("the mod's id is left in", left, "rows", err)
	}
	if got, _ := s.Match(ctx, 5203); got.Report.FinalBy != "mod:"+tomb {
		t.Fatal(got.Report.FinalBy)
	}
}

// T4: the tournament row and its sets are saved together.
func TestBatch52SaveTournamentAndSetsPostgres(t *testing.T) {
	_, _, _, s := dbBot(t)
	ctx := context.Background()
	tr := &Tournament{GuildID: testMain, Name: "B52 Cup", Format: FormatSwiss, BestOf: 3, SwissRounds: 3, CreatedBy: "1"}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	tr.State, tr.Round = TStateRunning, 2
	ms := []*TMatch{{Key: 0, Bracket: BracketSwiss, Round: 2, A: "1", B: "2", State: TMPlayable}}
	if err := s.SaveTournamentAndTMatches(ctx, tr, ms); err != nil {
		t.Fatal(err)
	}
	got, err := s.Tournament(ctx, tr.ID)
	if err != nil || got.Round != 2 || got.State != TStateRunning {
		t.Fatal(got, err)
	}
	if tms, err := s.TMatches(ctx, tr.ID); err != nil || len(tms) != 1 || tms[0].Round != 2 {
		t.Fatal(tms, err)
	}
	// A failing row update leaves the sets unsaved too.
	failUpdates(t, s, "tournaments")
	tr.Round = 3
	ms = append(ms, &TMatch{Key: 1, Bracket: BracketSwiss, Round: 3, A: "1", B: "2", State: TMPlayable})
	if err := s.SaveTournamentAndTMatches(ctx, tr, ms); err == nil {
		t.Fatal("no error")
	}
	if tms, _ := s.TMatches(ctx, tr.ID); len(tms) != 1 {
		t.Fatal("the sets were saved without the row", len(tms))
	}
}

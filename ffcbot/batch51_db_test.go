package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Batch 51 (bot audit 2026-12-17, medium findings) against the throwaway Postgres (FFCBOT_TEST_PG), a fake Discord and
// a fake game server.

// b51Match stores an open session of a and bb that ended a minute ago.
func b51Match(t *testing.T, s *Store, id int64, a, bb string, apid, bpid uint32) *Match {
	t.Helper()
	now := time.Now()
	m := &Match{ID: id, A: a, B: bb, APID: apid, BPID: bpid, StartedAt: now.Add(-15 * time.Minute), EndedAt: now.Add(-time.Minute), DurationS: 840}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	if _, err := s.InsertMatch(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

// B1: the post row is saved with its own context right after the send, so a spent caller context no longer loses
// it (which made retryPosts post and ping the session again).
func TestBatch51PostSavedWithFreshContextPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	m := b51Match(t, s, 5101, "111", "222", 0, 0)
	fd.take()
	spent, cancel := context.WithCancel(context.Background())
	cancel()
	b.postMatch(spent, m)
	if len(callsTo(fd.take(), "POST", "/channels/battles/messages")) != 1 {
		t.Fatal("not posted")
	}
	posts, err := s.Posts(context.Background(), 5101)
	if err != nil || len(posts) != 1 {
		t.Fatalf("post row not saved: %v %v", posts, err)
	}
}

// B3: postMatch asks the game server for modded results before it takes b.mu.
func TestBatch51ModdedResultsOutsideLockPostgres(t *testing.T) {
	b, _, fs, s := dbBot(t)
	var calls, locked atomic.Int32
	fs.mu.Lock()
	fs.answers["/api/ffc/bot/results"] = func(w http.ResponseWriter) {
		calls.Add(1)
		if b.mu.TryLock() {
			b.mu.Unlock()
		} else {
			locked.Add(1)
		}
		answer(200, `{"results":[]}`)(w)
	}
	fs.mu.Unlock()
	m := b51Match(t, s, 5102, "111", "222", 11, 12)
	b.postMatch(context.Background(), m)
	if calls.Load() != 1 || locked.Load() != 0 {
		t.Fatalf("results calls %d, under b.mu %d", calls.Load(), locked.Load())
	}
}

// B2: applyClaim tells the player when it can't read the session (was: nothing after the ack).
func TestBatch51ApplyClaimReadErrorAnsweredPostgres(t *testing.T) {
	b, fd, _, _ := dbBot(t)
	in := button(testMain, member("111"), "rep:5199:dnf")
	if b.applyClaim(in, 5199, ClaimA, ClaimDNF) {
		t.Fatal("claim on a missing session saved")
	}
	if out := sentText(fd.take()); !strings.Contains(out, "Couldn't save that. Try again.") {
		t.Fatal(out)
	}
}

// UX-2 / M5: void-pair saves the voids and replays under b.mu, answers, and re-renders the posts afterwards in the
// background (was: every re-render under b.mu before the answer, so a slow Discord held every button).
func TestBatch51VoidPairRendersAfterPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	lg := captureLog(t)
	ctx := context.Background()
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	var edited atomic.Int32
	for k, id := range []int64{5110, 5111} {
		b51Match(t, s, id, "111", "222", 0, 0)
		msg := fmt.Sprintf("m%d", k)
		if err := s.AddPost(ctx, Post{MatchID: id, GuildID: testMain, Kind: "battle", ChannelID: "battles", MessageID: msg}); err != nil {
			t.Fatal(err)
		}
		rd.routes["PATCH /api/v9/channels/battles/messages/"+msg] = func() (int, string) {
			<-release // Discord is slow
			edited.Add(1)
			return 200, `{"id":"x","channel_id":"battles"}`
		}
	}
	done := make(chan string, 1)
	go func() { text, _ := b.applyVoidPair(testMod, testMain, true, "111", "222"); done <- text }()
	select {
	case got := <-done:
		if got != "Cancelled 2 matches; ratings recalculated." {
			t.Fatal(got)
		}
	case <-time.After(5 * time.Second):
		once.Do(func() { close(release) })
		t.Fatal("void-pair waited for the post edits")
	}
	for _, id := range []int64{5110, 5111} {
		if m, err := s.Match(ctx, id); err != nil || m.Report.State != StateVoid {
			t.Fatalf("%d: %+v %v", id, m, err)
		}
	}
	once.Do(func() { close(release) })
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(lg.String(), "void-pair: ") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if edited.Load() != 2 || !strings.Contains(lg.String(), "void-pair: 2 post(s)") {
		t.Fatalf("edits %d; log %s", edited.Load(), lg.String())
	}
}

// b51Weekly: Monday 13:30 New York, the weekly post on, one server with a leaderboard channel and a mod log.
func b51Weekly(t *testing.T) (*Bot, *routeDiscord17b, *Store) {
	t.Helper()
	b, rd, _, s := bot17b(t)
	now := time.Date(2026, 12, 14, 18, 30, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	cfg := *b.cfg()
	cfg.Guilds = []GuildConfig{{GuildID: testMain, Main: true, LeaderboardChannel: "lb", LogChannel: testModLog, ModRole: testModRole}}
	h := 13
	cfg.WeeklyPost = WeeklyPost{Enabled: true, Weekday: "Monday", Hour: &h, Zone: "America/New_York"}
	cfg.WeeklyPost.loc, _ = time.LoadLocation("America/New_York")
	cfg.WeeklyPost.hour = h
	b.cfgp.Store(&cfg)
	ctx := context.Background()
	_ = s.SetMeta(ctx, "achievements_seeded", "1")
	for _, k := range []string{"weekly_last:" + testMain, "integrity_last"} {
		if _, err := s.pool.Exec(ctx, `DELETE FROM meta WHERE key = $1`, k); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO ratings (discord_id, rating, rated, wins, losses, draws, battle_wins, battle_losses,
		battle_draws, last_rated_at, opponents) VALUES ('901', 1100, 10, 5, 5, 0, 10, 10, 0, $1, 5)`, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	rd.take()
	return b, rd, s
}

// renameTable renames a table for the test (a read of it then fails) and back afterwards.
func renameTable(t *testing.T, s *Store, from, to string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, "ALTER TABLE "+from+" RENAME TO "+to); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := s.pool.Exec(context.Background(), "ALTER TABLE "+to+" RENAME TO "+from); err != nil {
			t.Errorf("rename back %s: %v", to, err)
		}
	})
}

// B4: a failed read of the weekly "posted" marker skips the round (was: read as "not posted yet" and posted again).
func TestBatch51WeeklySkipsOnMetaReadErrorPostgres(t *testing.T) {
	b, rd, s := b51Weekly(t)
	renameTable(t, s, "meta", "meta_b51")
	b.weekly()
	if c := callsTo(rd.take(), "POST", "/channels/lb/messages"); len(c) != 0 {
		t.Fatal("posted without knowing whether it was posted:", sentText(c))
	}
}

// R1: when the hidden players can't be read, the weekly post waits (fail closed) instead of showing them; the board
// filter shows no one.
func TestBatch51HiddenReadErrorFailsClosedPostgres(t *testing.T) {
	b, rd, s := b51Weekly(t)
	renameTable(t, s, "member_settings", "member_settings_b51")
	shown, err := b.boardShown(context.Background())
	if err == nil || shown("901") {
		t.Fatal("boardShown didn't fail closed")
	}
	if _, err := b.visibleBoard(context.Background(), testMain, false); err == nil {
		t.Fatal("visibleBoard without an error")
	}
	b.weekly()
	if c := callsTo(rd.take(), "POST", "/channels/lb/messages"); len(c) != 0 {
		t.Fatal("weekly post made without the hidden players:", sentText(c))
	}
}

// M7: the integrity summary's date is saved before it is posted; when that save fails nothing is posted, so it
// can't repeat every minute. Once it saves, it is posted once.
func TestBatch51IntegrityMarkerFirstPostgres(t *testing.T) {
	b, rd, s := b51Weekly(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `CREATE OR REPLACE FUNCTION b51_no_integrity() RETURNS trigger AS $$
		BEGIN IF NEW.key = 'integrity_last' THEN RAISE EXCEPTION 'b51 test: no write'; END IF; RETURN NEW; END $$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `CREATE TRIGGER b51_no_integrity BEFORE INSERT OR UPDATE ON meta FOR EACH ROW EXECUTE FUNCTION b51_no_integrity()`); err != nil {
		t.Fatal(err)
	}
	dropped := false
	drop := func() {
		if !dropped {
			dropped = true
			_, _ = s.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS b51_no_integrity ON meta`)
			_, _ = s.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS b51_no_integrity()`)
		}
	}
	t.Cleanup(drop)
	b.integrityWeekly()
	b.integrityWeekly()
	if c := callsTo(rd.take(), "POST", "/channels/"+testModLog+"/messages"); len(c) != 0 {
		t.Fatalf("posted %d time(s) with the date unsaved", len(c))
	}
	drop()
	at := b.now().Add(-24 * time.Hour)
	if _, err := s.InsertMatch(ctx, &Match{ID: 5190, A: "901", B: "902", MType: 3, StartedAt: at, EndedAt: at.Add(20 * time.Minute), DurationS: 1200, SameOrigin: true}); err != nil {
		t.Fatal(err)
	}
	b.integrityWeekly()
	b.integrityWeekly()
	if c := callsTo(rd.take(), "POST", "/channels/"+testModLog+"/messages"); len(c) == 0 {
		t.Fatal("not posted once the date saves")
	} else if v, _ := s.Meta(ctx, "integrity_last"); v != "2026-12-14" {
		t.Fatal(v)
	} else {
		n := len(c)
		b.integrityWeekly()
		if more := callsTo(rd.take(), "POST", "/channels/"+testModLog+"/messages"); len(more) != 0 {
			t.Fatal("posted again", n, len(more))
		}
	}
}

// M6: /mod match fix-score refuses an expired session more than 7 days after it expired (a void's limit); a
// recent one is still set.
func TestBatch51FixScoreOldExpiredPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	for _, c := range []struct {
		id  int64
		age time.Duration
		ok  bool
	}{{5120, 30 * 24 * time.Hour, false}, {5121, 2 * 24 * time.Hour, true}} {
		m := b51Match(t, s, c.id, "111", "222", 0, 0)
		m.Report.State, m.Report.FinalAt = StateExpired, time.Now().Add(-c.age)
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
		got, _ := b.applySetScore(testMod, testMain, true, c.id, sc(2, 1, 0))
		cur, _ := s.Match(ctx, c.id)
		if c.ok != (cur.Report.State == StateFinal) || (!c.ok && got != SetScoreRefusedText) {
			t.Fatalf("%d: %q %s", c.id, got, cur.Report.State)
		}
	}
}

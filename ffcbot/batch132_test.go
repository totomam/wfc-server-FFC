package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A match played before a weekly post whose score is settled only after it counts in the next post, once.
func TestLateMatchCountsNextWeekPostgres(t *testing.T) {
	_, _, _, s := bot17b(t)
	ctx := context.Background()
	post := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	finalMatch(t, s, 1, "111", "222", 2, 1, post.Add(-30*time.Hour)) // settled before the post
	finalMatch(t, s, 2, "111", "222", 2, 1, post.Add(-3*time.Hour))  // settled a day later
	finalMatch(t, s, 3, "111", "222", 2, 1, post.Add(50*time.Hour))
	if _, err := s.pool.Exec(ctx, `UPDATE matches SET final_at = $1 WHERE id = 2`, post.Add(21*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, w := range []struct {
		end  time.Time
		want string
	}{{post, "1"}, {post.AddDate(0, 0, 7), "2 3"}, {post.AddDate(0, 0, 14), ""}} {
		ms, err := s.FinalizedBetween(ctx, w.end.AddDate(0, 0, -7), w.end)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range ms {
			got = append(got, string(rune('0'+m.ID)))
		}
		if g := strings.Join(got, " "); g != w.want {
			t.Errorf("post of %s: matches %q, want %q", w.end.Format("Jan 2"), g, w.want)
		}
	}
}

// The season's results are saved again once its last matches are settled, and its posts wait for that.
func TestSeasonWaitsForLastScoresPostgres(t *testing.T) {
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
	now := end.Add(5 * time.Minute)
	b.now = func() time.Time { return now }
	xp := func() int {
		t.Helper()
		r, _, err := s.SeasonResultOf(ctx, 1, "111")
		if err != nil {
			t.Fatal(err)
		}
		return r.XP
	}
	posts := func() int { return len(callsTo(rd.take(), "POST", "/channels/lb/messages")) }

	b.seasonRollover()
	if v, _ := s.Meta(ctx, "season"); v != "2" || xp() != 0 || posts() != 0 {
		t.Fatalf("at the season's end: season %s, XP %d, or something was posted", v, xp())
	}
	// The match of the last evening is settled 20 hours later.
	finalMatch(t, s, 1, "111", "222", 2, 1, end.Add(-2*time.Hour))
	if _, err := s.pool.Exec(ctx, `UPDATE matches SET rated = true, final_at = $1 WHERE id = 1`, end.Add(20*time.Hour)); err != nil {
		t.Fatal(err)
	}
	now = end.Add(21 * time.Hour)
	b.seasonEndPosts(ctx)
	b.seasonRecapPosts(ctx)
	if posts() != 0 || xp() != 0 {
		t.Fatal("posted or saved before the last scores were in")
	}
	// The game server doesn't answer at first: nothing is posted, and it is tried again.
	now = end.Add(seasonSettleAfter)
	ok := fs.answers["/api/ffc/bot/playtime"]
	fs.answers["/api/ffc/bot/playtime"] = func(w http.ResponseWriter) { w.WriteHeader(500) }
	b.seasonEndPosts(ctx)
	if posts() != 0 || xp() != 0 {
		t.Fatal("posted although the results could not be saved")
	}
	fs.answers["/api/ffc/bot/playtime"] = ok
	now = now.Add(seasonPostRetry)
	b.seasonEndPosts(ctx)
	b.seasonRecapPosts(ctx)
	if n := posts(); n != 2 || xp() != XPMatch {
		t.Fatalf("after the last scores: %d posts (want the top 10 and the recap), XP %d, want %d", n, xp(), XPMatch)
	}
	now = now.Add(24 * time.Hour)
	b.seasonEndPosts(ctx)
	b.seasonRecapPosts(ctx)
	if n := posts(); n != 0 {
		t.Fatalf("%d posts again", n)
	}
}

// If the results can't be saved again in time, the first ones are posted, with time left to retry the posts.
func TestSeasonSettleGivesUpPostgres(t *testing.T) {
	b, _, fs, s := bot17b(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/profiles"] = func(w http.ResponseWriter) { w.WriteHeader(500) }
	since := t0
	now := since.Add(-time.Second)
	b.now = func() time.Time { return now }
	_ = s.SetMeta(ctx, metaSeasonSettle, SeasonPostsPending{Season: 1, Since: since}.String())
	for _, c := range []struct {
		at   time.Duration
		want bool
	}{{-time.Second, false}, {time.Minute, false}, {seasonSettleGiveUp - time.Minute, false}, {seasonSettleGiveUp, true},
		{seasonSettleGiveUp + time.Hour, true}} {
		now = since.Add(c.at)
		if got := b.seasonSettle(ctx); got != c.want {
			t.Errorf("%v after: %v, want %v", c.at, got, c.want)
		}
	}
	// A post that fails right after that is tried again: the posts give up later than the results.
	if left := seasonPostGiveUp - seasonSettleGiveUp; left < 10*seasonPostRetry {
		t.Errorf("only %v left for the posts", left)
	}
}

func TestCrosscodeInHelp(t *testing.T) {
	if !strings.Contains(HelpTopic(nil, HelpLinking), "/crosscode") {
		t.Error("the help on linking doesn't mention /crosscode")
	}
}

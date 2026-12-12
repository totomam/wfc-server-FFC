package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// batch16Store: the store on a THROWAWAY Postgres (FFCBOT_TEST_PG; its tables are wiped), skipped without it.
func batch16Store(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("FFCBOT_TEST_PG")
	if url == "" {
		t.Skip("FFCBOT_TEST_PG not set")
	}
	ctx := context.Background()
	s, err := OpenStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, tb := range []string{"tournament_matches", "tournament_players", "tournaments", "guild_settings", "posts", "matches",
		"ratings", "member_settings", "season_results", "member_ranks", "member_levels", "meta"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// Batch 16: the last known ban list is kept in meta; a bot that starts while the game server is down uses it, and
// a later refresh replaces it.
func TestBannedFallbackPostgres(t *testing.T) {
	s := batch16Store(t)
	ctx := context.Background()
	fs := &fakeServer{answers: map[string]func(w http.ResponseWriter){}}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	now := t0
	mk := func() *Bot {
		b := &Bot{api: NewServerAPI(srv.URL, "k"), store: s, now: func() time.Time { return now }, names: map[string]nameEntry{}}
		b.cfgp.Store(&Config{})
		return b
	}
	// Game server up: two bans, saved.
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[{"profile_id":1,"discord_id":"b1"},{"profile_id":2,"discord_id":"b2"}]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b := mk()
	if got := b.bannedSet(ctx); !got["b1"] || !got["b2"] || len(got) != 2 {
		t.Fatal(got)
	}
	if v, _ := s.Meta(ctx, metaBanned); v != "ban:b1,b2" {
		t.Fatal(v)
	}
	// Restart while the game server is down: the saved list hides them.
	fs.answers["/api/ffc/bot/banned"] = answer(500, `{}`)
	b = mk()
	if got := b.bannedSet(ctx); !got["b1"] || !got["b2"] {
		t.Fatal("banned players not hidden after a restart with the game server down", got)
	}
	// Retried after bannedRetry, not on every call; once it answers, the new list replaces the saved one.
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[{"profile_id":2,"discord_id":"b2"}]}`)
	if got := b.bannedSet(ctx); !got["b1"] {
		t.Fatal("refreshed before bannedRetry", got)
	}
	now = now.Add(bannedRetry + time.Second)
	if got := b.bannedSet(ctx); got["b1"] || !got["b2"] {
		t.Fatal(got)
	}
	if v, _ := s.Meta(ctx, metaBanned); v != "ban:b2" {
		t.Fatal(v)
	}
}

// failDiscord: a fake Discord that refuses posts in the channels in fail (403), else answers like fakeDiscord.
type failDiscord struct {
	*fakeDiscord
	fail map[string]bool
}

func (f *failDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	for ch := range f.fail {
		if r.URL.Path == "/api/v9/channels/"+ch+"/messages" {
			_, _ = f.fakeDiscord.RoundTrip(r)
			return &http.Response{StatusCode: 403, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"message":"Missing Access","code":50001}`)), Request: r}, nil
		}
	}
	return f.fakeDiscord.RoundTrip(r)
}

// Batch 16: the season-end top 10 leaves out hidden, banned and deleted players like /leaderboard; servers without
// a leaderboard channel are skipped; a failed post is retried later and not repeated where it worked.
func TestSeasonEndPostsPostgres(t *testing.T) {
	s := batch16Store(t)
	ctx := context.Background()
	b, fd, fs := restoreTestBot(t)
	fdl := &failDiscord{fakeDiscord: fd, fail: map[string]bool{"lbfail": true}}
	b.s.Client = &http.Client{Transport: fdl}
	b.store = s
	now := t0
	b.now = func() time.Time { return now }
	b.cfgp.Store(&Config{Guilds: []GuildConfig{
		{GuildID: testMain, Main: true, LeaderboardChannel: "lbmain"},
		{GuildID: testOff},
		{GuildID: "off2", LeaderboardChannel: "lbfail"},
	}})
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[{"profile_id":2,"discord_id":"222"}]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	if err := s.SetSettings(ctx, "111", MemberSettings{HideBoard: true, Reminders: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSeasonResults(ctx, 1, []SeasonResult{{"111", 900, 5}, {"222", 800, 4}, {"333", 700, 4},
		{tombstonePrefix + "ab", 600, 3}}); err != nil {
		t.Fatal(err)
	}
	_ = s.SetMeta(ctx, metaSeasonPosts, SeasonPostsPending{Season: 1, Since: now}.String())
	b.seasonEndPosts(ctx)
	calls := fd.take()
	var posts []discordCall
	for _, c := range calls {
		if strings.HasSuffix(c.Path, "/messages") && c.Method == "POST" {
			posts = append(posts, c)
		}
	}
	if len(posts) != 2 || !strings.Contains(posts[0].Path, "lbmain") || !strings.Contains(posts[1].Path, "lbfail") {
		t.Fatal(sentText(posts))
	}
	if !strings.Contains(posts[0].Body, "700 XP") || strings.Contains(posts[0].Body, "900 XP") || strings.Contains(posts[0].Body, "800 XP") ||
		strings.Contains(posts[0].Body, "600 XP") {
		t.Fatal("hidden, banned or deleted players in the top 10:", posts[0].Body)
	}
	if v, _ := s.Meta(ctx, metaSeasonPosts); v == "" {
		t.Fatal("pending cleared although a post failed")
	}
	// Not retried before seasonPostRetry; then only the failed server.
	now = now.Add(time.Minute)
	b.seasonEndPosts(ctx)
	if c := fd.take(); len(c) != 0 {
		t.Fatal(sentText(c))
	}
	delete(fdl.fail, "lbfail")
	now = now.Add(seasonPostRetry)
	b.seasonEndPosts(ctx)
	posts = nil
	for _, c := range fd.take() {
		if strings.HasSuffix(c.Path, "/messages") && c.Method == "POST" {
			posts = append(posts, c)
		}
	}
	if len(posts) != 1 || !strings.Contains(posts[0].Path, "lbfail") {
		t.Fatal(sentText(posts))
	}
	if v, _ := s.Meta(ctx, metaSeasonPosts); v != "" {
		t.Fatal("still pending", v)
	}
	if p, ok := ParseSeasonPosts(SeasonPostsPending{Season: 3, Since: t0}.String()); !ok || p.Season != 3 || !p.Since.Equal(t0) {
		t.Fatal(p)
	}
	if _, ok := ParseSeasonPosts(""); ok {
		t.Fatal("empty parsed")
	}
}

// dbBot: the restore test bot (fake Discord and game server) with the throwaway store.
func dbBot(t *testing.T) (*Bot, *fakeDiscord, *fakeServer, *Store) {
	t.Helper()
	s := batch16Store(t)
	b, fd, fs := restoreTestBot(t)
	b.store = s
	fs.answers["/api/ffc/bot/banned"] = answer(200, `{"banned":[]}`)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"}]}`)
	return b, fd, fs, s
}

// Batch 16: /profile doesn't fail when the playtime lookup fails.
func TestProfilePlaytimeUnavailablePostgres(t *testing.T) {
	b, fd, fs, _ := dbBot(t)
	fs.answers["/api/ffc/bot/playtime"] = answer(500, `{}`)
	b.onInteraction(b.s, slash(testMain, member("111"), "profile"))
	out := sentText(fd.take())
	if !strings.Contains(out, "Playtime: unavailable") || !strings.Contains(out, "Level 1") || strings.Contains(out, "didn't answer") {
		t.Fatal(out)
	}
}

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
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

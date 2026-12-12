package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestTournamentStorePostgres(t *testing.T) {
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
	for _, tb := range []string{"tournament_matches", "tournament_players", "tournaments", "guild_settings", "posts", "matches"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	// Re-running the schema is a no-op (idempotent migrations).
	if s2, err := OpenStore(ctx, url); err != nil {
		t.Fatal(err)
	} else {
		s2.Close()
	}
	tr := &Tournament{GuildID: "g1", Name: "Cup", Format: FormatDoubleElim, BestOf: 3, Rated: true, Seeding: "elo",
		SignupDeadline: t0.Add(24 * time.Hour), RoundHours: 48, CreatedBy: "mod", NoShowMinutes: 20}
	if err := s.CreateTournament(ctx, tr); err != nil || tr.ID == 0 || tr.State != TStateSignup {
		t.Fatal(tr, err)
	}
	if err := s.CreateTournament(ctx, &Tournament{GuildID: "g1", Name: "Two", Format: FormatSwiss, BestOf: 1, CreatedBy: "m"}); !errors.Is(err, ErrActiveTournament) {
		t.Fatal("second active tournament in one server", err)
	}
	if err := s.CreateTournament(ctx, &Tournament{GuildID: "g2", Name: "Other", Format: FormatSwiss, BestOf: 1, CreatedBy: "m"}); err != nil {
		t.Fatal("another server", err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if ok, err := s.AddPlayer(ctx, tr.ID, id, 1000); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	if ok, _ := s.AddPlayer(ctx, tr.ID, "a", 1000); ok {
		t.Fatal("joined twice")
	}
	if ok, _ := s.RemovePlayer(ctx, tr.ID, "c"); !ok {
		t.Fatal("leave")
	}
	ps, _ := s.Players(ctx, tr.ID)
	ps = SeedPlayers(ps, "elo", nil)
	ps[1].Dropped = true
	if err := s.SavePlayers(ctx, tr.ID, ps); err != nil {
		t.Fatal(err)
	}
	if back, _ := s.Players(ctx, tr.ID); len(back) != 2 || back[0].Seed != 1 || !back[1].Dropped {
		t.Fatal(back)
	}
	ms := NewDoubleElim(2, true)
	ResolveDoubleElim(ms, []string{"a", "b"}, nil)
	ms[0].SessionID, ms[0].Deadline, ms[0].PlayableAt, ms[0].MsgID = 77, t0.Add(48*time.Hour), t0, "m1"
	ms[1].NoShowFlagged = true
	if err := s.SaveTMatches(ctx, tr.ID, ms); err != nil {
		t.Fatal(err)
	}
	back, err := s.TMatches(ctx, tr.ID)
	if err != nil || len(back) != len(ms) || back[0].SessionID != 77 || !back[0].Deadline.Equal(t0.Add(48*time.Hour)) ||
		back[0].MsgID != "m1" || back[1].SrcA != ms[1].SrcA || back[1].SrcB != ms[1].SrcB || back[0].A != "a" ||
		back[0].NoShowFlagged || !back[1].NoShowFlagged {
		t.Fatalf("%+v", back)
	}
	// Upsert again after a change.
	SetResult(back[0], 2, 0, "play")
	if err := s.SaveTMatches(ctx, tr.ID, back); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.TMatches(ctx, tr.ID); again[0].State != TMDone || again[0].Winner != "a" {
		t.Fatal(again[0])
	}
	tr.State, tr.Round, tr.BracketMsg = TStateRunning, 1, "bm"
	if err := s.SaveTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	run, _ := s.RunningTournaments(ctx)
	if len(run) != 1 || run[0].ID != tr.ID || run[0].BracketMsg != "bm" || run[0].RoundHours != 48 || run[0].NoShowMinutes != 20 {
		t.Fatal(run)
	}
	if act, _ := s.ActiveTournament(ctx, "g1"); act == nil || act.ID != tr.ID {
		t.Fatal("active")
	}
	// A session deciding a set; its tournament fields come back on the match.
	mt := &Match{ID: 500, A: "a", B: "b", APID: 1, BPID: 2, MType: 3, StartedAt: t0, EndedAt: t0.Add(10 * time.Minute), DurationS: 600}
	if ok, err := s.InsertMatch(ctx, mt); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got, _ := s.Match(ctx, 500); got.TID != 0 || !got.TRated {
		t.Fatal("plain session", got.TID, got.TRated)
	}
	if err := s.SetMatchTournament(ctx, 500, tr.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Match(ctx, 500); got.TID != tr.ID || got.TKey != 0 || got.TRated {
		t.Fatal(got.TID, got.TKey, got.TRated)
	}
	if tid, key, err := s.MatchTournament(ctx, 500); err != nil || tid != tr.ID || key != 0 {
		t.Fatal(tid, key, err)
	}
	// Guild settings: /setup values merge (empty keeps), champion stored separately.
	if err := s.SetGuildChannels(ctx, GuildSettings{GuildID: "g1", BattleChannel: "b1", ModRole: "r1"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGuildChannels(ctx, GuildSettings{GuildID: "g1", TournamentChannel: "t1", WeeklyScope: ScopeGlobal}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChampion(ctx, "g1", "role", "a"); err != nil {
		t.Fatal(err)
	}
	all, _ := s.AllGuildSettings(ctx)
	if g := all["g1"]; g.BattleChannel != "b1" || g.TournamentChannel != "t1" || g.ModRole != "r1" || g.ChampionRole != "role" ||
		g.ChampionHolder != "a" || g.WeeklyScope != ScopeGlobal {
		t.Fatalf("%+v", g)
	}
	// An empty /setup value keeps the stored weekly scope.
	if err := s.SetGuildChannels(ctx, GuildSettings{GuildID: "g1", ModRole: "r2"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if all, _ = s.AllGuildSettings(ctx); all["g1"].WeeklyScope != ScopeGlobal || all["g1"].ModRole != "r2" {
		t.Fatalf("%+v", all["g1"])
	}
}

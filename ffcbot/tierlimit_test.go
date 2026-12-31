package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOverLimit(t *testing.T) {
	r := &Roster{List: []Vivosaur{{Row: 1, Short: "Aa"}, {Row: 2, Short: "Bb"}, {Row: 3, Short: "Cc"}, {Row: 4, Short: "Dd"}, {Row: 5, Short: "Ee"}}}
	list := map[string]string{"aa": "B", "bb": "S+", "cc": "D*", "dd": "Nigo"}
	for _, c := range []struct {
		limit string
		want  []string
	}{
		{"B", []string{"Bb (S+ tier)", "Dd (Nigo)", "Ee (not in the tier list)"}},
		{"E", []string{"Aa (B tier)", "Bb (S+ tier)", "Cc (D tier)", "Dd (Nigo)", "Ee (not in the tier list)"}},
		{"S+", []string{"Dd (Nigo)", "Ee (not in the tier list)"}},
		{"", nil},
	} {
		if got := OverLimit([]int32{1, 2, 3, 4, 5, 2}, r, list, c.limit); !slices.Equal(got, c.want) {
			t.Errorf("%q: %v", c.limit, got)
		}
	}
	tr := &Tournament{Name: "Cup", Format: FormatSwiss, BestOf: 3, State: TStateRunning}
	if s := tournamentHead(tr) + EventDescription(tr, nil, ""); strings.Contains(s, "ier limit") {
		t.Error(s)
	}
	tr.TierLimit = "B"
	if s := tournamentHead(tr); !strings.Contains(s, "\nTier limit: B tier and lower (a vivosaur's tier: `/vivo`)") {
		t.Error(s)
	}
	if s := EventDescription(tr, nil, ""); !strings.Contains(s, "Tier limit: B tier and lower") {
		t.Error(s)
	}
}

// A set gets the server's score by itself. While a player says it's wrong the set stays decided; a cancelled match opens it
// again. A team above the tier limit is told to the mods once, and changes nothing.
func TestServerScoreInSetPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	finalsMode(b, "on")
	setTiers(t, s, map[int32]string{1: "B", 2: "C", 3: "D*", 4: "S", 5: "B", 6: "Nigo"})
	if err := s.SetGuildChannels(ctx, GuildSettings{GuildID: testMain, ModQueueChannel: "990", TournamentChannel: "991"}, "9"); err != nil {
		t.Fatal(err)
	}
	b.reloadGuilds(ctx)
	tr := &Tournament{GuildID: testMain, Name: "Cup", Format: FormatSwiss, BestOf: 3, Seeding: "elo", CreatedBy: "9", TierLimit: "B", SwissRounds: 1}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	tr.State, tr.Round, tr.StartedAt = TStateRunning, 1, now.Add(-3*time.Hour)
	if err := s.SaveTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"111", "222", "333", "444"} {
		if _, err := s.AddPlayer(ctx, tr.ID, id, 1000); err != nil {
			t.Fatal(err)
		}
	}
	// A second open set keeps the tournament running.
	if err := s.SaveTMatches(ctx, tr.ID, []*TMatch{{Key: 0, Bracket: "S", Round: 1, A: "222", B: "111", State: TMPlayable, PlayableAt: now.Add(-3 * time.Hour)},
		{Key: 1, Bracket: "S", Round: 1, A: "333", B: "444", State: TMPlayable, PlayableAt: now.Add(-3 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMatchTournament(ctx, 9003, tr.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	set := func() *TMatch {
		t.Helper()
		ms, err := s.TMatches(ctx, tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ms[0]
	}
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), result(2, 9003, 2, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	out := sent17(fd.take())
	m, err := s.Match(ctx, 9003)
	if err != nil || m.Report.State != StateFinal || m.Report.Outcome != "s2-0-0" || m.Rated {
		t.Fatalf("%+v %v", m.Report, err)
	}
	if x := set(); x.State != TMDone || x.Winner != "111" || x.AWins != 0 || x.BWins != 2 {
		t.Fatalf("%+v", x)
	}
	over := roster.shortOf(4) + " (S tier), " + roster.shortOf(6) + " (Nigo)"
	if n := strings.Count(out, "/channels/990/messages"); n == 0 || strings.Count(out, "Tier limit: B tier and lower, but the game server saw:\\n• <@222>: "+over) != 2 || // the mod queue and the mod log

		strings.Contains(out, "• <@111>: ") {
		t.Fatal(n, out)
	}
	// One more battle: the score follows, the mods aren't told again.
	serve(result(3, 9003, 3, 5, 6, 5, "ko", "02:20"))
	b.pollServerResults()
	if out := sent17(fd.take()); strings.Contains(out, "ier limit: B tier and lower, but") || set().BWins != 3 {
		t.Fatal(out, set())
	}
	b.onInteraction(b.s, b31Prompt(testMain, member("222"), "rep:9003:disputeok"))
	fd.take()
	if x := set(); x.State != TMDone || x.Winner != "111" || x.BWins != 3 {
		t.Fatalf("the set changed before the mods decided: %+v", x)
	}
	b.settleDispute(b.guild(testMain), "9", 9003, StateVoid)
	if x := set(); x.State != TMPlayable || x.AWins+x.BWins != 0 {
		t.Fatalf("a cancelled match still decides the set: %+v", x)
	}
}

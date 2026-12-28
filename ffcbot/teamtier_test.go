package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func TestHighestTier(t *testing.T) {
	r := &Roster{List: []Vivosaur{{Row: 1, Short: "Aa"}, {Row: 2, Short: "Bb"}, {Row: 3, Short: "Cc"}, {Row: 4, Short: "Dd"}, {Row: 5, Short: "Ee"}, {Row: 6, Short: "Ff"}}}
	list := map[string]string{"aa": "B", "bb": "S+", "cc": "D*", "dd": "Nigo", "ee": "F"}
	for _, c := range []struct {
		rows []int32
		want string
	}{
		{[]int32{1, 5, 3}, "B"}, {[]int32{1, 2, 5}, "S+"}, {[]int32{3, 5}, "D"}, {[]int32{5}, "F"},
		{[]int32{1, 4}, tierNone}, // Nigo
		{[]int32{1, 6}, tierNone}, // not listed
		{[]int32{1, 99}, tierNone},
		{nil, ""},
	} {
		if got := HighestTier(c.rows, r, list); got != c.want {
			t.Errorf("%v: %q, want %q", c.rows, got, c.want)
		}
	}
}

// With the teams' tier known there is nothing to pick, and an old card's tier doesn't count.
func TestTeamTierCard(t *testing.T) {
	m := saw172("3-2-0-0-0-0")
	m.BoardTier, m.ServerTier = "A", "B"
	text, comps := ResultPickerFor(m, ClaimA, "S", "Tyra")
	if !strings.Contains(text, "Tier: **B tier** (from the teams)") || strings.Contains(text, "pick one") || len(comps) != 2 {
		t.Error(text, comps)
	}
	for _, c := range comps {
		if _, sel := c.(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); sel {
			t.Error("a tier to pick")
		}
	}
	if claim, _, _ := ServerClaim(m, "S"); claim != "s3-2-0/B" || ReportTier(m, ClaimA) != "B" || FixTier(m, "") != "B" || FixTier(m, "C") != "C" {
		t.Error(claim)
	}
	m.ServerTier = tierNone
	if claim, _, _ := ServerClaim(m, "S"); claim != "s3-2-0" || m.fitClaim("s3-2-0/A") != "s3-2-0" || m.fitClaim(ClaimDNF) != ClaimDNF || m.fitClaim("") != "" {
		t.Error(claim)
	}
	m.TID, m.ServerTier = 4, "B"
	if m.fitClaim("s2-0-0") != "s2-0-0" || ReportTier(m, ClaimA) != "" {
		t.Error("a tournament set got a tier")
	}
}

func setTiers(t *testing.T, s *Store, tiers map[int32]string) {
	t.Helper()
	if _, err := s.pool.Exec(context.Background(), `DELETE FROM vivosaur_tiers`); err != nil {
		t.Fatal(err)
	}
	for row, tier := range tiers {
		if _, err := s.SetVivoTier(context.Background(), VivoTier{Name: roster.shortOf(row), Tier: tier, UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), `DELETE FROM vivosaur_tiers`) })
}

// The teams' tier takes the place of what the players picked: in new answers, in answers that only had different tiers, in a
// disagreement about the tier, and in a result that was final before the server's came. Not in a mod's.
func TestTeamTierPostgres(t *testing.T) {
	b, fd, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	setTiers(t, s, map[int32]string{1: "C", 2: "D*", 3: "F", 4: "A", 5: "C", 6: "C"})
	set := func(id int64, f func(r *Report)) {
		t.Helper()
		m, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		f(&m.Report)
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id int64) *Match {
		t.Helper()
		m, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	set(9001, func(r *Report) { r.ClaimA, r.ClaimB = "s2-1-0/S", "s2-1-0/B" })
	set(9002, func(r *Report) { r.ClaimA, r.ClaimB, r.Outcome = "s2-0-0/S", "s2-0-0/S", "s2-0-0/S" })
	set(9003, func(r *Report) { r.Answer(ClaimA, "s1-0-0/S", now.Add(-time.Hour)) })
	serve(result(1, 9001, 1, 5, 6, 5, "ko", "02:15"), result(2, 9002, 1, 5, 6, 5, "ko", "02:15"), result(3, 9003, 1, 5, 6, 5, "ko", "02:15"))
	b.pollBattles()
	b.pollServerResults()
	fd.take()
	if m := get(9001); m.Report.State != StateFinal || m.Report.Outcome != "s2-1-0/A" || m.Tier() != "A" || !m.Rated || m.TierDeltaA == 0 {
		t.Errorf("a disagreement about the tier only: %+v rated %v", m.Report, m.Rated)
	}
	if m := get(9002); m.Report.Outcome != "s2-0-0/A" || m.Report.FinalBy != "both" || !m.Rated {
		t.Errorf("final before: %+v", m.Report)
	}
	if m := get(9003); m.Report.ClaimA != "s1-0-0/A" || m.Report.State != StateWaiting {
		t.Errorf("open: %+v", m.Report)
	}
	// Another tier in the button: the same answer.
	b.onInteraction(b.s, button(testMain, member("222"), "ux:q:9003:lost:C"))
	if m := get(9003); m.Report.State != StateFinal || m.Report.Outcome != "s1-0-0/A" {
		t.Errorf("answered: %+v %s", m.Report, sent17(fd.take()))
	}
	// A mod's tier stays, also with new results.
	m := get(9002)
	m.Report.SetScore("s2-0-0/C", "999", b.now())
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	serve(result(4, 9002, 2, 5, 6, 5, "ko", "02:20"))
	b.pollServerResults()
	if m := get(9002); m.Report.Outcome != "s2-0-0/C" || m.ServerSaw != "2-0-0-0-0-0" {
		t.Errorf("a mod's score changed: %+v", m.Report)
	}
}

// Without both teams, or with a vivosaur outside the format tiers: no tier known, or none.
func TestTeamTierNonePostgres(t *testing.T) {
	b, _, s, serve, _ := serverResultsBot(t)
	ctx := context.Background()
	setTiers(t, s, map[int32]string{1: "C", 2: "C", 3: "Nigo", 4: "A", 5: "C", 6: "C"})
	serve(result(1, 9003, 1, 5, 6, 5, "ko", "02:15"), strings.Replace(result(2, 9001, 1, 5, 6, 5, "ko", "02:15"), `"rows":[4,5,6]`, `"rows":[]`, 1))
	b.pollBattles()
	b.pollServerResults()
	if m, err := s.Match(ctx, 9003); err != nil || m.ServerTier != tierNone {
		t.Error(m, err)
	}
	if m, err := s.Match(ctx, 9001); err != nil || m.ServerTier != "" || m.Report.State != StateDisputed {
		t.Error(m, err)
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func ny() SeasonRule {
	r, err := NewSeasonRule("America/New_York", 6, "2027-04-01")
	if err != nil {
		panic(err)
	}
	return r
}

func TestSeasonBoundaries(t *testing.T) {
	r := ny()
	for _, c := range []struct {
		at string
		n  int
	}{
		{"2026-12-07 12:00", 1},
		{"2027-01-01 11:00", 1}, // the Jan 1 reset is skipped for the first season
		{"2027-04-01 09:59", 1}, // Apr 1 06:00 EDT = 10:00 UTC
		{"2027-04-01 10:00", 2},
		{"2027-07-01 09:59", 2},
		{"2027-07-01 10:00", 3},
		{"2027-10-01 10:00", 4},
		{"2028-01-01 10:59", 4}, // Jan 1 06:00 EST = 11:00 UTC (winter)
		{"2028-01-01 11:00", 5},
		{"2028-04-01 10:00", 6},
	} {
		if got := r.At(utc(c.at)); got.N != c.n {
			t.Errorf("%s UTC: season %d, want %d", c.at, got.N, c.n)
		}
	}
	s1 := r.At(utc("2026-12-07 12:00"))
	if !s1.Start.IsZero() || !s1.End.Equal(utc("2027-04-01 10:00")) {
		t.Fatal(s1)
	}
	s5 := r.At(utc("2028-02-01 00:00"))
	if !s5.Start.Equal(utc("2028-01-01 11:00")) || !s5.End.Equal(utc("2028-04-01 10:00")) {
		t.Fatal(s5)
	}
	for n := 1; n <= 6; n++ {
		b := r.ByNumber(n)
		if b.N != n || r.At(b.End.Add(-time.Second)).N != n || (n > 1 && r.At(b.Start).N != n) {
			t.Fatal("ByNumber", n, b)
		}
	}
	for _, bad := range []string{"2027-03-01", "2027-04-02", "x"} {
		if _, err := NewSeasonRule("America/New_York", 6, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestSeasonXP(t *testing.T) {
	r := ny()
	days := map[string]int64{
		"2027-03-31": 5 * 3600, // last server day of Season 1 (capped at 144)
		"2027-04-01": 30 * 60,  // first server day of Season 2
		"2027-06-30": 60 * 60,
		"2027-07-01": 600, // Season 3
	}
	s1, s2 := r.ByNumber(1), r.ByNumber(2)
	if r.SeasonXP(s1, days, 2*XPWin) != 144+100 || r.SeasonXP(s2, days, XPDraw) != 18+36+50 {
		t.Fatal(r.SeasonXP(s1, days, 2*XPWin), r.SeasonXP(s2, days, XPDraw))
	}
}

func TestRankRoleMigrationAndOrder(t *testing.T) {
	guild := []*discordgo.Role{
		{ID: "e", Name: "@everyone", Position: 0},
		{ID: "l5", Name: "FFC Level 5", Position: 3},         // stored first-system role: deleted
		{ID: "cur", Name: "FFC Level 7", Position: 4},        // a CURRENT level role (same name pattern): never deleted
		{ID: "renamed", Name: "Veterans", Position: 5},       // a stored role a mod renamed: still ours (stored id)
		{ID: "mine", Name: "FFC Level Up Club", Position: 6}, // a mod's own role: not ours, kept
		{ID: "bot", Name: "FFC BOT", Position: 20},
	}
	got := OldLevelRoles(guild, map[int]string{5: "l5", 15: "renamed"})
	if strings.Join(got, ",") != "l5,renamed" {
		t.Fatal(got)
	}
	// Freshly created rank roles all sit at position 1-ish in creation order: reorder so Rank 10 is highest.
	var roles []*discordgo.Role
	rank := map[int]string{}
	for i := 1; i <= MaxRank; i++ {
		id := "r" + string(rune('a'+i))
		rank[i] = id
		roles = append(roles, &discordgo.Role{ID: id, Name: RankRoleName(i), Position: 1})
	}
	order := RankRoleOrder(append(roles, guild...), rank)
	if len(order) != MaxRank {
		t.Fatal(order)
	}
	pos := map[string]int{}
	for _, o := range order {
		pos[o.ID] = o.Position
	}
	for i := 1; i < MaxRank; i++ {
		if pos[rank[i]] >= pos[rank[i+1]] {
			t.Fatal("rank", i, "not below", i+1, pos)
		}
	}
	if pos[rank[MaxRank]] >= 20 {
		t.Fatal("rank roles must stay below the bot's role", pos)
	}
	// Already in order: nothing to do.
	for _, r := range roles {
		r.Position = pos[r.ID]
	}
	if RankRoleOrder(roles, rank) != nil {
		t.Fatal("reordered an ordered set")
	}
}

func TestSeasonEndText(t *testing.T) {
	var rs []SeasonResult
	for i := 0; i < 12; i++ {
		rs = append(rs, SeasonResult{DiscordID: string(rune('a' + i)), XP: i * 1000, Rank: RankFor(i * 1000)})
	}
	names := map[string]string{"l": "Tyra", "k": "toto *x*"}
	s := SeasonEndText(1, rs, names, map[string]string{"k": "3 wins in a row"})
	if !strings.HasPrefix(s, "**Season 1 ended**") || !strings.Contains(s, "1. Tyra · Level 5 · 11000 XP\n") ||
		!strings.Contains(s, `2. toto \*x\* · Level 5 · 10000 XP · 3 wins in a row`) || strings.Contains(s, "11. ") || !strings.Contains(s, "Season 2 has started") {
		t.Fatal(s)
	}
	if !strings.Contains(SeasonEndText(3, []SeasonResult{{"a", 0, 1}}, nil, nil), "Nobody earned XP") {
		t.Fatal("empty season")
	}
}

func TestConfigSeasons(t *testing.T) {
	base := `{"app_id":"100000000000000100","api_base":"http://127.0.0.1","database_url":"x",
	"guilds":[{"guild_id":"100000000000000101","links_channel":"100000000000000105","battle_channel":"100000000000000106",
	"leaderboard_channel":"100000000000000107","modqueue_channel":"100000000000000108","mod_role":"100000000000000103"}]`
	p := filepath.Join(t.TempDir(), "c.json")
	load := func(extra string) (*Config, error) {
		os.WriteFile(p, []byte(base+extra+"}"), 0o600) //nolint:errcheck
		return LoadConfig(p)
	}
	c, err := load("")
	if err != nil || c.SeasonRule().At(utc("2027-04-01 09:59")).N != 1 || c.SeasonRule().At(utc("2027-04-01 10:00")).N != 2 {
		t.Fatal(err)
	}
	c, err = load(`,"seasons":{"first_season_end":"2027-01-01"}`)
	if err != nil || c.SeasonRule().At(utc("2027-01-01 11:00")).N != 2 {
		t.Fatal(err)
	}
	if _, err := load(`,"seasons":{"first_season_end":"2027-02-01"}`); err == nil {
		t.Fatal("non-quarter accepted")
	}
}

func TestConfigRankXP(t *testing.T) {
	base := `{"app_id":"100000000000000100","api_base":"http://127.0.0.1","database_url":"x",
	"guilds":[{"guild_id":"100000000000000101","links_channel":"100000000000000105","battle_channel":"100000000000000106",
	"leaderboard_channel":"100000000000000107","modqueue_channel":"100000000000000108","mod_role":"100000000000000103"}]`
	p := filepath.Join(t.TempDir(), "c.json")
	load := func(extra string) (*Config, error) {
		os.WriteFile(p, []byte(base+extra+"}"), 0o600) //nolint:errcheck
		return LoadConfig(p)
	}
	c, err := load("")
	if err != nil || c.RankTable() != DefaultRankXP {
		t.Fatal(err)
	}
	c, err = load(`,"rank_xp":[0,10,20,30,40,50]`)
	if err != nil || c.RankTable()[5] != 50 {
		t.Fatal(err)
	}
	for _, bad := range []string{`[0,10]`, `[0,10,20,30,40]`, `[5,10,20,30,40,50]`, `[0,10,10,30,40,50]`, `[0,10,20,30,40,50,60,70,80,90]`} {
		if _, err := load(`,"rank_xp":` + bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

package main

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func players(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("p%02d", i+1)
	}
	return out
}

// playDE resolves and plays every playable match with pick(m) choosing the winner until the bracket stops.
func playDE(t *testing.T, ms []*TMatch, seeds []string, dropped map[string]bool, pick func(m *TMatch) string) int {
	t.Helper()
	played := 0
	for guard := 0; guard < 1000; guard++ {
		ResolveDoubleElim(ms, seeds, dropped)
		var next *TMatch
		for _, m := range ms {
			if m.State == TMPlayable {
				next = m
				break
			}
		}
		if next == nil {
			return played
		}
		w := pick(next)
		if w == "" { // pick decided it some other way (a drop)
			continue
		}
		if w == next.A {
			SetResult(next, 2, 1, "play")
		} else {
			SetResult(next, 1, 2, "play")
		}
		played++
	}
	t.Fatal("bracket never finished")
	return 0
}

func TestDoubleElimShape(t *testing.T) {
	ms := NewDoubleElim(8, false)
	count := map[string]int{}
	for _, m := range ms {
		count[m.Bracket]++
	}
	if count[BracketWinners] != 7 || count[BracketLosers] != 6 || count[BracketFinal] != 1 || count[BracketReset] != 0 {
		t.Fatal(count)
	}
	if NewDoubleElim(1, false) != nil {
		t.Fatal("1 player")
	}
	if o := seedOrder(8); o[0] != 1 || o[1] != 8 || o[2] != 4 || o[3] != 5 { // 1v8, 4v5, 2v7, 3v6
		t.Fatal(seedOrder(8))
	}
}

func TestDoubleElimTopSeedWinsAndLossCounts(t *testing.T) {
	for n := 2; n <= 17; n++ {
		for _, reset := range []bool{false, true} {
			seeds := players(n)
			ms := NewDoubleElim(n, reset)
			rank := map[string]int{}
			for i, s := range seeds {
				rank[s] = i
			}
			// Better seed always wins.
			playDE(t, ms, seeds, nil, func(m *TMatch) string {
				if rank[m.A] < rank[m.B] {
					return m.A
				}
				return m.B
			})
			if c := DoubleElimChampion(ms); c != "p01" {
				t.Fatalf("n=%d reset=%v champion %q", n, reset, c)
			}
			for _, m := range ms {
				if m.State != TMDone {
					t.Fatalf("n=%d: match %d still %s", n, m.Key, m.State)
				}
			}
			// Random results: everyone but the champion is out after exactly 2 losses; the champion has at most 1
			// (2 when a reset was played).
			ms = NewDoubleElim(n, reset)
			rnd := rand.New(rand.NewSource(int64(n)))
			playDE(t, ms, seeds, nil, func(m *TMatch) string {
				if rnd.Intn(2) == 0 {
					return m.A
				}
				return m.B
			})
			champ := DoubleElimChampion(ms)
			if champ == "" {
				t.Fatalf("n=%d: no champion", n)
			}
			gfLoser := ""
			for _, m := range ms {
				if m.Bracket == BracketFinal {
					gfLoser = m.Loser
				}
			}
			losses := map[string]int{}
			for _, m := range ms {
				if m.State == TMDone && !m.NotNeeded && m.Loser != ByeID && m.DecidedBy == "play" {
					losses[m.Loser]++
				}
			}
			for _, s := range seeds {
				switch {
				case s == champ && losses[s] > 2:
					t.Fatalf("n=%d: champion lost %d", n, losses[s])
				case s == gfLoser && !reset && losses[s] == 1: // the WB champion beaten once in a single grand final
				case s != champ && losses[s] != 2:
					t.Fatalf("n=%d reset=%v: %s lost %d times", n, reset, s, losses[s])
				}
			}
		}
	}
}

func TestDoubleElimByesAndReset(t *testing.T) {
	seeds := players(5)
	ms := NewDoubleElim(5, true)
	ResolveDoubleElim(ms, seeds, nil)
	byes := 0
	for _, m := range ms {
		if m.DecidedBy == "bye" {
			byes++
		}
	}
	if byes < 3 { // WB round 1: seeds 6, 7, 8 are byes
		t.Fatal(byes)
	}
	// Grand final won by the losers-bracket player -> the reset is played.
	var gf, rs *TMatch
	playDE(t, ms, seeds, nil, func(m *TMatch) string {
		if m.Bracket == BracketFinal {
			gf = m
			return m.B
		}
		if m.Bracket == BracketReset {
			rs = m
			return m.A
		}
		if m.A < m.B {
			return m.A
		}
		return m.B
	})
	if gf == nil || rs == nil || rs.NotNeeded || DoubleElimChampion(ms) != rs.Winner {
		t.Fatal(gf, rs)
	}
	// Won by the winners-bracket player -> not needed.
	ms = NewDoubleElim(4, true)
	playDE(t, ms, players(4), nil, func(m *TMatch) string { return m.A })
	last := ms[len(ms)-1]
	if last.Bracket != BracketReset || !last.NotNeeded || DoubleElimChampion(ms) != ms[len(ms)-2].Winner {
		t.Fatal(last)
	}
}

func TestDoubleElimDropped(t *testing.T) {
	seeds := players(4)
	ms := NewDoubleElim(4, false)
	dropped := map[string]bool{"p02": true}
	playDE(t, ms, seeds, dropped, func(m *TMatch) string { return m.A })
	for _, m := range ms {
		if (m.A == "p02" || m.B == "p02") && m.Winner == "p02" {
			t.Fatal("a dropped player won", m)
		}
	}
	if DoubleElimChampion(ms) == "p02" || DoubleElimChampion(ms) == "" {
		t.Fatal(DoubleElimChampion(ms))
	}
}

func TestSwissPairingNoRematchesAndByes(t *testing.T) {
	for _, n := range []int{2, 5, 7, 8, 9, 16} {
		var ps []TPlayer
		for i, id := range players(n) {
			ps = append(ps, TPlayer{ID: id, Seed: i + 1, Rating: 1500 - float64(i)*10})
		}
		rounds := SwissRounds(n)
		var ms []*TMatch
		rnd := rand.New(rand.NewSource(int64(n)))
		for r := 1; r <= rounds; r++ {
			ms = SwissRoundMatches(ms, ps, r)
			for _, m := range ms {
				if m.Round == r && m.State == TMPlayable {
					if rnd.Intn(2) == 0 {
						SetResult(m, 2, 0, "play")
					} else {
						SetResult(m, 0, 2, "play")
					}
				}
			}
		}
		met, byes := map[string]int{}, map[string]int{}
		for _, m := range ms {
			if m.B == ByeID {
				byes[m.A]++
				continue
			}
			met[pairKey(m.A, m.B)]++
		}
		for k, c := range met {
			if c > 1 && n > rounds+1 {
				t.Fatalf("n=%d: rematch %s", n, k)
			}
		}
		for id, c := range byes {
			if c > 1 {
				t.Fatalf("n=%d: %s got %d byes", n, id, c)
			}
		}
		perRound := map[int]int{}
		for _, m := range ms {
			perRound[m.Round]++
		}
		for r := 1; r <= rounds; r++ {
			if perRound[r] != (n+1)/2 {
				t.Fatalf("n=%d round %d: %d matches", n, r, perRound[r])
			}
		}
	}
	if SwissRounds(8) != 3 || SwissRounds(9) != 4 || SwissRounds(2) != 1 {
		t.Fatal("rounds")
	}
}

func TestSwissStandingsPoints(t *testing.T) {
	ms := []*TMatch{
		{Bracket: BracketSwiss, Round: 1, A: "a", B: "b", State: TMDone, Winner: "a", Loser: "b"},
		{Bracket: BracketSwiss, Round: 1, A: "c", B: ByeID, State: TMDone, Winner: "c", Loser: ByeID},
		{Bracket: BracketSwiss, Round: 2, A: "a", B: "c", State: TMDone, Winner: "c", Loser: "a"},
		{Bracket: BracketSwiss, Round: 2, A: "b", B: ByeID, State: TMDone, Winner: "b", Loser: ByeID},
	}
	st := SwissStandings([]string{"a", "b", "c"}, nil, ms)
	// c: bye + beat a = 2 points, opponents a(1) -> Buchholz 1. a: 1 point, opponents b(1), c(2) -> 3. b: 1 point
	// (bye), opponent a(1) -> 1.
	if st[0].ID != "c" || st[0].Points != 2 || st[0].Buchholz != 1 || st[1].ID != "a" || st[1].Buchholz != 3 || st[2].ID != "b" {
		t.Fatalf("%+v", st)
	}
	// Active filter: dropped players aren't paired.
	pairs := SwissPair(st, map[string]bool{"a": true, "c": true})
	if len(pairs) != 1 || pairs[0] != [2]string{"c", "a"} && pairs[0] != [2]string{"a", "c"} {
		t.Fatal(pairs)
	}
}

func TestDecideSet(t *testing.T) {
	for _, c := range []struct {
		bo, a, b int
		want     string
	}{
		{1, 1, 0, ClaimA}, {1, 0, 1, ClaimB}, {1, 0, 0, ""},
		{3, 2, 1, ClaimA}, {3, 1, 2, ClaimB}, {3, 1, 1, ""}, {3, 2, 2, ""},
		{5, 3, 0, ClaimA}, {5, 2, 3, ClaimB}, {5, 2, 2, ""}, {5, 3, 3, ""},
	} {
		if got := DecideSet(c.bo, c.a, c.b); got != c.want {
			t.Errorf("bo%d %d-%d: %q want %q", c.bo, c.a, c.b, got, c.want)
		}
	}
	if Need(1) != 1 || Need(3) != 2 || Need(5) != 3 || ValidBestOf(2) || !ValidBestOf(5) {
		t.Fatal("need")
	}
}

func TestDeadlineAction(t *testing.T) {
	now := t0
	open := func() *TMatch {
		return &TMatch{A: "x", B: "y", State: TMPlayable, Deadline: now.Add(-time.Minute)}
	}
	m := open()
	m.ReadyA = true
	if DeadlineAction(m, now, false) != ClaimA {
		t.Fatal("ready a")
	}
	m = open()
	m.ReadyB = true
	if DeadlineAction(m, now, false) != ClaimB {
		t.Fatal("ready b")
	}
	m = open()
	if DeadlineAction(m, now, false) != "flag" {
		t.Fatal("none ready")
	}
	m.ReadyA, m.ReadyB = true, true
	if DeadlineAction(m, now, false) != "flag" {
		t.Fatal("both ready")
	}
	m.Flagged = true
	if DeadlineAction(m, now, false) != "" {
		t.Fatal("flag once")
	}
	m = open()
	m.SessionID = 5 // informational only
	if DeadlineAction(m, now, false) != "flag" {
		t.Fatal("a final session attached doesn't block")
	}
	if DeadlineAction(open(), now, true) != "" {
		t.Fatal("session still being reported")
	}
	m = open()
	m.Deadline = now.Add(time.Hour)
	if DeadlineAction(m, now, false) != "" {
		t.Fatal("not passed")
	}
	m.Deadline = time.Time{}
	if DeadlineAction(m, now, false) != "" {
		t.Fatal("no deadline")
	}
}

func TestFindSetForPair(t *testing.T) {
	ms := []*TMatch{
		{Key: 0, A: "a", B: "b", State: TMDone},
		{Key: 1, A: "c", B: "a", State: TMPlayable, PlayableAt: t0},
		{Key: 2, A: "d", B: "e", State: TMPlayable, SessionID: 3},
	}
	if s := FindSetForPair(ms, "a", "c", t0.Add(time.Minute)); s == nil || s.Key != 1 {
		t.Fatal("either order")
	}
	if FindSetForPair(ms, "a", "c", t0.Add(-time.Minute)) != nil {
		t.Fatal("a session before the set opened")
	}
	if FindSetForPair(ms, "a", "b", t0) != nil {
		t.Fatal("done")
	}
	// A set with a session already attached still takes the next session (multiple sessions per set).
	if s := FindSetForPair(ms, "d", "e", t0); s == nil || s.Key != 2 {
		t.Fatal("attached set must take more sessions")
	}
}

func TestTournamentRatingRules(t *testing.T) {
	// 4 sessions of one pair in one server day: normally the 4th is capped; as a rated tournament set it's rated
	// and doesn't use up the daily budget; an unrated tournament set changes no Elo but counts battles.
	base := []RatedInput{
		m(1, "x", "y", sc(1, 0, 0), t0), m(2, "x", "y", sc(1, 0, 0), t0.Add(time.Minute)),
		m(3, "x", "y", sc(1, 0, 0), t0.Add(2*time.Minute)),
	}
	in := append(append([]RatedInput(nil), base...), m(4, "x", "y", sc(1, 0, 0), t0.Add(3*time.Minute)))
	_, d := Replay(in)
	if !d[4].Capped {
		t.Fatal("4th should be capped")
	}
	tr := m(4, "x", "y", sc(1, 0, 0), t0.Add(3*time.Minute))
	tr.NoCap = true
	ps, d := Replay(append(append([]RatedInput(nil), base...), tr, m(5, "x", "y", sc(1, 0, 0), t0.Add(4*time.Minute))))
	if !d[4].Rated || d[4].Capped || !d[5].Capped || ps["x"].Rated != 4 {
		t.Fatal(d[4], d[5], ps["x"].Rated)
	}
	un := m(6, "x", "z", sc(2, 1, 0), t0)
	un.Unrated = true
	ps, d = Replay([]RatedInput{un})
	if d[6].Rated || d[6].Capped || ps["x"].Rating != StartRating || ps["x"].BattleWins != 2 || ps["z"].BattleWins != 1 || ps["x"].Rated != 0 {
		t.Fatal(d[6], ps["x"])
	}
}

// Batch 21: every approved server with a battle channel where a player is a member gets a copy; each player is
// pinged only in their home server, and only when they are a member there; nobody twice.
func TestPostTargets(t *testing.T) {
	guilds := []GuildConfig{
		{GuildID: "s1", BattleChannel: "c1"}, {GuildID: "s2", Main: true, BattleChannel: "cm"},
		{GuildID: "s3", BattleChannel: "c3"}, {GuildID: "s4"}, // s4: no battle channel
	}
	members := map[string]bool{"s1:a": true, "s1:b": true, "s3:b": true, "s4:a": true}
	member := func(g, u string) bool { return members[g+":"+u] }
	homes := map[string]string{"a": "s1", "b": "s3"}
	home := func(u string) string { return homes[u] }
	got := PostTargets(guilds, member, home, "a", "b")
	// s2 (the legacy main server) has neither player: no copy. a is pinged in s1, b in s3, never twice.
	if len(got) != 2 || got[0].GuildID != "s1" || !reflect.DeepEqual(got[0].Mentions, []string{"a"}) ||
		got[1].GuildID != "s3" || !reflect.DeepEqual(got[1].Mentions, []string{"b"}) {
		t.Fatalf("%+v", got)
	}
	// Same home server: both pinged once in that copy, the other copies ping nobody.
	homes["b"] = "s1"
	got = PostTargets(guilds, member, home, "a", "b")
	if len(got) != 2 || !reflect.DeepEqual(got[0].Mentions, []string{"a", "b"}) || len(got[1].Mentions) != 0 {
		t.Fatalf("%+v", got)
	}
	// Nobody a member anywhere: no copy at all (the post is retried while it has none).
	if got = PostTargets(guilds, func(string, string) bool { return false }, home, "a", "b"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Batch 21: a home server the player isn't a member of pings nobody; the copies they can see still appear.
func TestPostTargetsHomeNotMember(t *testing.T) {
	guilds := []GuildConfig{{GuildID: "s1", BattleChannel: "c1"}, {GuildID: "s2", BattleChannel: "c2"}}
	members := map[string]bool{"s2:a": true, "s2:b": true}
	got := PostTargets(guilds, func(g, u string) bool { return members[g+":"+u] },
		func(u string) string { return map[string]string{"a": "s1", "b": "s2"}[u] }, "a", "b")
	if len(got) != 1 || got[0].GuildID != "s2" || !reflect.DeepEqual(got[0].Mentions, []string{"b"}) {
		t.Fatalf("a's home is s1 (not a member): a must not be pinged anywhere: %+v", got)
	}
	// Each player pinged at most once over all copies.
	count := map[string]int{}
	for _, tg := range got {
		for _, u := range tg.Mentions {
			count[u]++
		}
	}
	if count["a"] != 0 || count["b"] != 1 {
		t.Fatal(count)
	}
}

// Batch 21: disputes go to the players' home servers' mod queues (deduplicated); none of those has one = every queue.
func TestModQueueGuildsHomes(t *testing.T) {
	guilds := []GuildConfig{{GuildID: "s1", ModQueueChannel: "q1"}, {GuildID: "s2", Main: true, ModQueueChannel: "q2"},
		{GuildID: "s3", ModQueueChannel: "q3"}, {GuildID: "s4"}}
	if g := ModQueueGuilds(guilds, "s3", "s1"); !reflect.DeepEqual(g, []string{"s3", "s1"}) {
		t.Fatal(g)
	}
	if g := ModQueueGuilds(guilds, "s3", "s3"); !reflect.DeepEqual(g, []string{"s3"}) {
		t.Fatal("dedup", g)
	}
	if g := ModQueueGuilds(guilds, "s4", "s4"); !reflect.DeepEqual(g, []string{"s1", "s2", "s3"}) {
		t.Fatal("no home queue: every queue", g)
	}
	if g := ModQueueGuilds(guilds, "gone", ""); !reflect.DeepEqual(g, []string{"s1", "s2", "s3"}) {
		t.Fatal("unknown homes: every queue", g)
	}
	if g := ModQueueGuilds([]GuildConfig{{GuildID: "s1"}}, "s1"); len(g) != 0 {
		t.Fatal("no mod queue channel anywhere", g)
	}
}

// Batch 21: mods of any approved server moderate; tournaments stay per server.
func TestEqualModerationAndTournaments(t *testing.T) {
	mod := &discordgo.Member{Roles: []string{"mods"}}
	admin := &discordgo.Member{Permissions: discordgo.PermissionAdministrator}
	manager := &discordgo.Member{Permissions: discordgo.PermissionManageGuild}
	player := &discordgo.Member{}
	main := &GuildConfig{Main: true, ModRole: "mods"}
	off := &GuildConfig{ModRole: "mods"}
	if !CanModerate(main, mod) || !CanModerate(main, admin) || !CanModerate(off, mod) || !CanModerate(off, admin) ||
		CanModerate(main, player) || CanModerate(off, player) || CanModerate(nil, mod) {
		t.Fatal("disputes, voids and history: any approved server's mods")
	}
	if !CanRunTournament(off, mod) || !CanRunTournament(off, admin) || !CanRunTournament(off, manager) ||
		!CanRunTournament(main, mod) || CanRunTournament(off, player) || CanRunTournament(nil, mod) {
		t.Fatal("tournaments: any server's mods")
	}
	if !CanSetup(manager) || !CanSetup(admin) || CanSetup(mod) {
		t.Fatal("setup permission")
	}
	if s := onlyModsText(&GuildConfig{ModRole: "7"}); !strings.Contains(s, "<@&7>") || !strings.Contains(s, "Ask an admin") {
		t.Fatal(s)
	}
	if s := onlyModsText(&GuildConfig{}); !strings.Contains(s, "no mod role yet") || !strings.Contains(s, DefaultOwnerContactName) {
		t.Fatal(s)
	}
}

func TestMergeAndBoardScope(t *testing.T) {
	g := Merge(GuildConfig{GuildID: "g", Main: true, BattleChannel: "file", ModRole: "r1"},
		GuildSettings{BattleChannel: "db", TournamentChannel: "tc"})
	if g.BattleChannel != "db" || g.TournamentChannel != "tc" || g.ModRole != "r1" || !g.Main {
		t.Fatalf("%+v", g)
	}
	board := []*PlayerRating{{DiscordID: "a"}, {DiscordID: "b"}, {DiscordID: "c"}}
	here := FilterBoard(board, func(id string) bool { return id != "b" })
	if len(here) != 2 || here[0].DiscordID != "a" || here[1].DiscordID != "c" {
		t.Fatal(here)
	}
	// Batch 21: the same status line in every server; no main/offshoot wording.
	setup := SetupText(g, map[string]string{"battle_channel": "db", "lfb_channel": "db", "tournament_channel": "tc"})
	if !strings.Contains(setup, "\n<#db>: match posts, Looking for a battle board\n<#tc>: tournaments\nMod role: <@&r1>\nNot set: Get started panel, link posts, ") ||
		strings.Contains(setup, "live leaderboard") || strings.Contains(setup, "shows:") {
		t.Fatal(setup)
	}
	// Weekly post scope: global by default everywhere (batch 21), /setup overrides.
	if g.EffectiveWeeklyScope() != ScopeGlobal || (GuildConfig{}).EffectiveWeeklyScope() != ScopeGlobal {
		t.Fatal("weekly scope defaults")
	}
	if Merge(GuildConfig{Main: true}, GuildSettings{WeeklyScope: ScopeServer}).EffectiveWeeklyScope() != ScopeServer ||
		Merge(GuildConfig{}, GuildSettings{WeeklyScope: ScopeGlobal}).EffectiveWeeklyScope() != ScopeGlobal {
		t.Fatal("weekly scope override")
	}
	if !strings.Contains(SetupText(GuildConfig{WeeklyScope: ScopeServer}, nil), "only this server's members") {
		t.Fatal("setup weekly line")
	}
}

func TestTournamentTexts(t *testing.T) {
	tr := &Tournament{ID: 3, Name: "Winter `Cup`", Format: FormatDoubleElim, BestOf: 3, Rated: true, State: TStateRunning}
	seeds := players(32)
	ms := NewDoubleElim(32, false)
	names := map[string]string{}
	for _, s := range seeds {
		names[s] = "Player_With_A_Long_Name_" + s
	}
	playDE(t, ms, seeds, nil, func(m *TMatch) string { return m.A })
	tr.Champion = DoubleElimChampion(ms)
	txt := TournamentGrid(tr, ms, nil, names, 1890-len(tournamentHead(tr))) // batch 59 (U21): the grid is the export's now
	if len(txt) > 2000 || !strings.Contains(txt, "Grand final") || !strings.Contains(txt, "Champion") || strings.Count(txt, "```") != 2 {
		t.Fatal(len(txt), txt)
	}
	txt = TournamentText(tr, ms, nil, names) // … and the bracket post is plain lines
	if len(txt) > 2000 || !strings.Contains(txt, "**Grand final**") || !strings.Contains(txt, "Champion") || strings.Contains(txt, "```") ||
		!strings.Contains(txt, "Winter \\`Cup\\`") {
		t.Fatal(len(txt), txt)
	}
	sw := &Tournament{ID: 4, Name: "S", Format: FormatSwiss, BestOf: 1, State: TStateRunning}
	st := []Standing{{ID: "p01", Points: 2, Buchholz: 1}}
	if s := TournamentText(sw, nil, st, names); !strings.Contains(s, "Standings") || !strings.Contains(s, "Swiss") {
		t.Fatal(s)
	}
	m := &TMatch{Key: 4, Bracket: BracketLosers, Round: 2, A: "x", B: "y", State: TMPlayable, AWins: 1, Deadline: t0}
	p := PairingText(tr, m, nil)
	if !strings.Contains(p, "Losers round 2 · set 5") || !strings.Contains(p, "best of 3") || !strings.Contains(p, "So far: 1–0") {
		t.Fatal(p)
	}
	if len(PairingButtons(tr, m)) != 1 {
		t.Fatal("ready button")
	}
	SetResult(m, 1, 2, "play")
	if p := PairingText(tr, m, nil); !strings.Contains(p, "<@y> beat <@x> 2–1") || len(PairingButtons(tr, m)) != 0 {
		t.Fatal(p)
	}
	if l := MatchLabel(tr, m, "FFC Offshoot"); !strings.Contains(l, "Winter") || !strings.Contains(l, "(FFC Offshoot)") || !strings.Contains(l, "best of 3") {
		t.Fatal(l)
	}
	if l := MatchLabel(tr, m, ""); strings.Contains(l, "()") {
		t.Fatal(l)
	}
	if SeedPlayers([]TPlayer{{ID: "a", Rating: 900}, {ID: "b", Rating: 1100}}, "elo", nil)[0].ID != "b" {
		t.Fatal("elo seeding")
	}
}

package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

var t0 = time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)

// ---------------------------------------------------------------- report state machine

func newReport() *Report { return &Report{EndedAt: t0, State: StatePending} }

func TestReportAgree(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, ClaimFor(ClaimA, "won"), t0.Add(time.Minute))
	if r.State != StateWaiting {
		t.Fatal(r.State)
	}
	r.Answer(ClaimB, ClaimFor(ClaimB, "lost"), t0.Add(2*time.Minute))
	if r.State != StateFinal || r.Outcome != ClaimA || r.FinalBy != "players" {
		t.Fatalf("%+v", r)
	}
	if r.Answer(ClaimB, ClaimA, t0.Add(3*time.Minute)) {
		t.Fatal("answer accepted after final")
	}
}

func TestReportDNFBoth(t *testing.T) {
	r := newReport()
	r.Answer(ClaimB, ClaimFor(ClaimB, "dnf"), t0)
	r.Answer(ClaimA, ClaimFor(ClaimA, "dnf"), t0)
	if r.State != StateFinal || r.Outcome != ClaimDNF {
		t.Fatalf("%+v", r)
	}
}

func TestReport24hRule(t *testing.T) {
	r := newReport()
	first := t0.Add(10 * time.Minute)
	r.Answer(ClaimB, ClaimFor(ClaimB, "won"), first)
	if r.Tick(first.Add(ReportWindow - time.Second)) {
		t.Fatal("finished before 24 h")
	}
	// The silent player may still answer inside the window (here: agreeing).
	r2 := *r
	r2.Answer(ClaimA, ClaimFor(ClaimA, "lost"), first.Add(23*time.Hour))
	if r2.State != StateFinal || r2.Outcome != ClaimB || r2.FinalBy != "players" {
		t.Fatalf("%+v", r2)
	}
	if !r.Tick(first.Add(ReportWindow)) || r.State != StateFinal || r.Outcome != ClaimB || r.FinalBy != "timeout" || !r.FinalAt.Equal(first.Add(ReportWindow)) {
		t.Fatalf("%+v", r)
	}
}

func TestReportChangeOfMind(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, ClaimFor(ClaimA, "won"), t0)
	r.Answer(ClaimA, ClaimFor(ClaimA, "lost"), t0.Add(time.Minute)) // A corrects themself
	r.Answer(ClaimB, ClaimFor(ClaimB, "won"), t0.Add(2*time.Minute))
	if r.State != StateFinal || r.Outcome != ClaimB {
		t.Fatalf("%+v", r)
	}
	// The 24 h window counts from the FIRST answer, not the correction.
	r = newReport()
	r.Answer(ClaimA, ClaimFor(ClaimA, "won"), t0)
	r.Answer(ClaimA, ClaimFor(ClaimA, "dnf"), t0.Add(20*time.Hour))
	r.Tick(t0.Add(ReportWindow))
	if r.State != StateFinal || r.Outcome != ClaimDNF {
		t.Fatalf("%+v", r)
	}
}

func TestReportDisputeAndMod(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, ClaimFor(ClaimA, "won"), t0)
	r.Answer(ClaimB, ClaimFor(ClaimB, "won"), t0)
	if r.State != StateDisputed {
		t.Fatal(r.State)
	}
	if r.Answer(ClaimA, ClaimB, t0) {
		t.Fatal("answer accepted while disputed")
	}
	if r.Tick(t0.Add(30 * 24 * time.Hour)) {
		t.Fatal("dispute timed out on its own")
	}
	if r.ModResolve("x", "9", t0) {
		t.Fatal("bad pick accepted")
	}
	if !r.ModResolve(ClaimB, "999", t0.Add(time.Hour)) || r.State != StateFinal || r.Outcome != ClaimB || r.FinalBy != "mod:999" {
		t.Fatalf("%+v", r)
	}
	if r.ModResolve(ClaimA, "999", t0) {
		t.Fatal("second mod resolve accepted")
	}
	r2 := newReport()
	r2.Answer(ClaimA, ClaimDNF, t0)
	r2.Answer(ClaimB, ClaimA, t0)
	if !r2.ModResolve(StateVoid, "7", t0) || r2.State != StateVoid {
		t.Fatalf("%+v", r2)
	}
}

func TestReportExpiry(t *testing.T) {
	r := newReport()
	if r.Tick(t0.Add(ExpireAfter - time.Minute)) {
		t.Fatal("expired early")
	}
	if !r.Tick(t0.Add(ExpireAfter)) || r.State != StateExpired {
		t.Fatal(r.State)
	}
	if r.Answer(ClaimA, ClaimA, t0.Add(ExpireAfter+time.Minute)) {
		t.Fatal("answer after expiry")
	}
	if r.Void("1", t0) {
		t.Fatal("expired match voided")
	}
}

func TestReportVoidWindow(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, ClaimA, t0)
	r.Answer(ClaimB, ClaimA, t0)
	if r.Void("1", r.FinalAt.Add(VoidWindow+time.Second)) {
		t.Fatal("voided after the window")
	}
	if !r.Void("1", r.FinalAt.Add(VoidWindow)) || r.State != StateVoid || r.VoidedBy != "1" {
		t.Fatalf("%+v", r)
	}
	if r.Void("1", t0) {
		t.Fatal("voided twice")
	}
}

// ---------------------------------------------------------------- Elo

func m(id int64, a, b, outcome string, at time.Time) RatedInput {
	return RatedInput{ID: id, A: a, B: b, Outcome: outcome, StartedAt: at}
}

func TestEloBasics(t *testing.T) {
	players, d := Replay([]RatedInput{m(1, "x", "y", ClaimA, t0)})
	if math.Abs(players["x"].Rating-1020) > 1e-9 || math.Abs(players["y"].Rating-980) > 1e-9 {
		t.Fatal(players["x"].Rating, players["y"].Rating)
	}
	if d[1].DeltaA != 20 || d[1].DeltaB != -20 || !d[1].Rated {
		t.Fatalf("%+v", d[1])
	}
	if players["x"].Wins != 1 || players["y"].Losses != 1 {
		t.Fatal("record")
	}
}

func TestEloKSwitchesAfter10(t *testing.T) {
	var in []RatedInput
	// x plays 10 rated matches against 10 different fresh opponents (no pair cap), then an 11th.
	for i := 0; i < 11; i++ {
		in = append(in, m(int64(i+1), "x", "o"+string(rune('a'+i)), ClaimB, t0.Add(time.Duration(i)*time.Hour)))
	}
	players, d := Replay(in)
	if players["x"].Rated != 11 {
		t.Fatal(players["x"].Rated)
	}
	// 11th match: x (settled) uses K 20, the fresh opponent K 40, so the two changes differ.
	last := d[11]
	ex := expected(players["x"].Rating-float64(last.DeltaA), 1000)
	_ = ex
	if last.DeltaA >= 0 || last.DeltaB <= 0 || -last.DeltaA*2 > last.DeltaB+1 || -last.DeltaA*2 < last.DeltaB-1 {
		t.Fatalf("K not switched: %+v", last)
	}
}

func TestEloDNFAndSelfAndPairCap(t *testing.T) {
	in := []RatedInput{
		m(1, "x", "y", ClaimDNF, t0),
		m(2, "x", "x", ClaimA, t0),
	}
	for i := 0; i < 5; i++ {
		in = append(in, m(int64(10+i), "x", "y", ClaimA, t0.Add(time.Duration(i)*time.Minute)))
	}
	in = append(in, m(20, "y", "x", ClaimA, t0.Add(24*time.Hour))) // next UTC day: rated again (reversed sides too)
	players, d := Replay(in)
	if _, ok := d[1]; ok {
		t.Fatal("DNF rated")
	}
	if _, ok := d[2]; ok {
		t.Fatal("self match rated")
	}
	rated := 0
	for i := 10; i < 15; i++ {
		if d[int64(i)].Rated {
			rated++
		}
	}
	if rated != PairDailyRated || d[13].Rated || d[14].Rated {
		t.Fatal("pair cap", rated, d[13], d[14])
	}
	if !d[20].Rated || players["x"].Rated != 4 {
		t.Fatal("next day", d[20], players["x"].Rated)
	}
}

func TestEloVoidReplayChangesLaterDeltas(t *testing.T) {
	all := []RatedInput{m(1, "x", "y", ClaimA, t0), m(2, "x", "z", ClaimA, t0.Add(time.Hour))}
	_, d1 := Replay(all)
	_, d2 := Replay(all[1:]) // match 1 voided
	if d1[2].DeltaA == d2[2].DeltaA && d1[2].AfterA == d2[2].AfterA {
		t.Fatal("void did not change the later match")
	}
	if d2[2].AfterA != 1020 {
		t.Fatal(d2[2])
	}
}

func TestBoardRules(t *testing.T) {
	var in []RatedInput
	for i := 0; i < 5; i++ { // "x" 5 rated, recent; "y" 5 rated (old); fresh opponents
		in = append(in, m(int64(i+1), "x", "p"+string(rune('a'+i)), ClaimA, t0.Add(-time.Duration(i)*time.Hour)))
		in = append(in, m(int64(i+100), "y", "q"+string(rune('a'+i)), ClaimA, t0.Add(-40*24*time.Hour)))
	}
	players, _ := Replay(in)
	board := Board(players, t0)
	if len(board) != 1 || board[0].DiscordID != "x" || RankOf(board, "x") != 1 || RankOf(board, "y") != 0 {
		t.Fatal(board)
	}
}

// ---------------------------------------------------------------- levels

func TestLevels(t *testing.T) {
	if LevelFor(0) != 1 || LevelFor(99) != 1 || LevelFor(100) != 2 || LevelFor(1000) != 5 || LevelFor(4500) != 10 {
		t.Fatal(LevelFor(100), LevelFor(1000), LevelFor(4500))
	}
	if PlayXP(map[string]int64{"2026-12-01": 10 * 3600, "2026-12-02": 30 * 60, "2026-12-03": 59}) != XPPerDayCap+30 {
		t.Fatal(PlayXP(map[string]int64{"2026-12-01": 10 * 3600, "2026-12-02": 30 * 60}))
	}
	if RoleStep(4) != 0 || RoleStep(5) != 5 || RoleStep(14) != 10 || RoleStep(99) != 50 {
		t.Fatal("steps")
	}
}

// ---------------------------------------------------------------- permissions + rendering

func TestPermissions(t *testing.T) {
	mt := &Match{A: "111", B: "222"}
	if SideOf(mt, "111") != ClaimA || SideOf(mt, "222") != ClaimB || SideOf(mt, "333") != "" {
		t.Fatal("SideOf")
	}
	g := &GuildConfig{ModRole: "555"}
	if IsMod(g, &discordgo.Member{Roles: []string{"1", "2"}}) {
		t.Fatal("non-mod is mod")
	}
	if !IsMod(g, &discordgo.Member{Roles: []string{"555"}}) {
		t.Fatal("mod role not mod")
	}
	if !IsMod(g, &discordgo.Member{Permissions: discordgo.PermissionAdministrator}) {
		t.Fatal("admin not mod")
	}
	if IsMod(nil, &discordgo.Member{Roles: []string{"555"}}) || IsMod(g, nil) {
		t.Fatal("nil")
	}
	for _, c := range []struct{ side, ans, want string }{{"a", "won", "a"}, {"a", "lost", "b"}, {"b", "won", "b"}, {"b", "lost", "a"}, {"b", "dnf", "dnf"}, {"a", "x", ""}} {
		if ClaimFor(c.side, c.ans) != c.want {
			t.Fatal(c)
		}
	}
	if _, _, _, ok := parseCustomID("rep:12:won"); !ok {
		t.Fatal("parse")
	}
	if _, _, _, ok := parseCustomID("rep:x:won"); ok {
		t.Fatal("parse bad id")
	}
}

func TestRender(t *testing.T) {
	mt := &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, Report: Report{State: StatePending, EndedAt: t0}}
	if s := BattleText(mt); !strings.Contains(s, "<@111> vs <@222>") || !strings.Contains(s, "12 min") || len(BattleButtons(mt)) != 1 {
		t.Fatal(s)
	}
	mt.Report = Report{State: StateFinal, Outcome: ClaimA}
	mt.Rated, mt.DeltaA, mt.DeltaB, mt.AfterA, mt.AfterB = true, 16, -16, 1032, 984
	want := "🏆 <@111> beat <@222> · <@111> 1032 (+16) · <@222> 984 (−16) · `#7`"
	if s := BattleText(mt); s != want {
		t.Fatalf("%q", s)
	}
	if len(BattleButtons(mt)) != 0 {
		t.Fatal("buttons on a final match")
	}
	mt.Report.Outcome = ClaimB
	if s := BattleText(mt); !strings.HasPrefix(s, "🏆 <@222> beat <@111> · <@222> 984 (−16)") {
		t.Fatal(s)
	}
	mt.Rated = false
	if s := BattleText(mt); !strings.Contains(s, "not rated") {
		t.Fatal(s)
	}
	mt.Report = Report{State: StateWaiting, ClaimB: ClaimA, FirstAt: t0}
	if s := BattleText(mt); !strings.Contains(s, "<@222> says <@111> won") || !strings.Contains(s, "unless <@111> disagrees") {
		t.Fatal(s)
	}
	if s := escapeName("@everyone *bold*"); strings.Contains(s, "@everyone") && !strings.Contains(s, `\@`) {
		t.Fatal(s)
	}
	board := []*PlayerRating{{DiscordID: "1", Rating: 1043.4, Wins: 5, Losses: 1}}
	if s := LeaderboardText(board, map[string]string{"1": "Tyra"}, 20); !strings.Contains(s, "1. Tyra · 1043 · 5–1") {
		t.Fatal(s)
	}
	if len(ModQueueButtons(&Match{ID: 3, Report: Report{State: StateDisputed}}, strings.Repeat("n", 100), "b")) != 1 {
		t.Fatal("mod buttons")
	}
}

// ---------------------------------------------------------------- config

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	good := `{"app_id":"1579236768094617702","token_file":"/etc/ffc/discord-token","api_base":"http://127.0.0.1",
	"api_key_file":"/etc/ffc/bot-api-key","database_url":"postgres:///ffcbot?host=/var/run/postgresql","announce_links":true,
	"weekly_post":{"enabled":true,"weekday":"Monday","hour_utc":18},
	"guilds":[{"guild_id":"1579260158918533210","links_channel":"1579261255921836132","battle_channel":"1579262046266990698",
	"leaderboard_channel":"1579262434668060794","modqueue_channel":"1579262626985148606","mod_role":"1579260848072032417"}]}`
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(good), 0o600) //nolint:errcheck
	c, err := LoadConfig(p)
	if err != nil || c.Guild("1579260158918533210") == nil || c.Guild("1") != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(good, "http://127.0.0.1", "https://example.com", 1)
	os.WriteFile(p, []byte(bad), 0o600) //nolint:errcheck
	if _, err := LoadConfig(p); err == nil {
		t.Fatal("non-loopback api_base accepted")
	}
	os.WriteFile(p, []byte(strings.Replace(good, `"announce_links"`, `"typo":1,"announce_links"`, 1)), 0o600) //nolint:errcheck
	if _, err := LoadConfig(p); err == nil {
		t.Fatal("unknown key accepted")
	}
	// Secrets: credential dir wins over the file.
	cred := filepath.Join(dir, "cred")
	os.Mkdir(cred, 0o700)                                                           //nolint:errcheck
	os.WriteFile(filepath.Join(cred, "discord-token"), []byte("fromcred\n"), 0o600) //nolint:errcheck
	os.WriteFile(filepath.Join(dir, "tok"), []byte("fromfile\n"), 0o600)            //nolint:errcheck
	t.Setenv("CREDENTIALS_DIRECTORY", cred)
	if s, _ := readSecret("discord-token", filepath.Join(dir, "tok")); s != "fromcred" {
		t.Fatal(s)
	}
	if s, _ := readSecret("bot-api-key", filepath.Join(dir, "tok")); s != "fromfile" {
		t.Fatal(s)
	}
}

func TestPickProfile(t *testing.T) {
	ps := []Profile{{ProfileID: 1, FriendCode: "1111-2222-3333"}, {ProfileID: 2, FriendCode: "4444-5555-6666"}}
	if p, _ := pickProfile(ps, ""); p != nil {
		t.Fatal("ambiguous picked")
	}
	if p, _ := pickProfile(ps, "444455556666"); p == nil || p.ProfileID != 2 {
		t.Fatal(p)
	}
	if p, _ := pickProfile(ps[:1], ""); p == nil || p.ProfileID != 1 {
		t.Fatal(p)
	}
}

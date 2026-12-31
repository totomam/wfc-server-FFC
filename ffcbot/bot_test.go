package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

var t0 = time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)

// ---------------------------------------------------------------- session scores (score.go)

// sc: a claim in the A/B frame.
func sc(a, b, d int) string { return Score{a, b, d}.Claim() }

func TestScoreClaimRoundTrip(t *testing.T) {
	if c := sc(3, 2, 1); c != "s3-2-1" {
		t.Fatal(c)
	}
	if s, ok := ParseClaim("s3-2-1"); !ok || s != (Score{3, 2, 1}) || s.Total() != 6 {
		t.Fatal(s, ok)
	}
	for _, bad := range []string{"", "dnf", "a", "s", "s1-2", "s1-2-3-4", "s01-0-0", "s-1-0-0", "s0-0-0", "s21-0-0", "x1-0-0", "s1-0-a"} {
		if _, ok := ParseClaim(bad); ok {
			t.Fatal("accepted", bad)
		}
	}
}

func TestScoreNormalisation(t *testing.T) {
	// A (host) says "I won 3, they won 2, 1 draw"; B says "I won 2, they won 3, 1 draw": the same claim.
	if ScoreClaim(ClaimA, 3, 2, 1) != sc(3, 2, 1) || ScoreClaim(ClaimB, 2, 3, 1) != sc(3, 2, 1) {
		t.Fatal(ScoreClaim(ClaimA, 3, 2, 1), ScoreClaim(ClaimB, 2, 3, 1))
	}
	if ScoreClaim(ClaimB, 3, 2, 0) != sc(2, 3, 0) {
		t.Fatal("B frame")
	}
}

func TestScoreForm(t *testing.T) {
	for _, c := range []struct {
		m, t, d     string
		wm, wt, wd  int
		wantErrPart string
	}{
		{"3", "2", "1", 3, 2, 1, ""},
		{" 2 ", "", "", 2, 0, 0, ""}, // spaces trimmed, empty = 0
		{"", "", "4", 0, 0, 4, ""},   // draws only is fine
		{"20", "20", "20", 20, 20, 20, ""},
		{"", "", "", 0, 0, 0, "Didn't finish"},
		{"0", "0", "0", 0, 0, 0, "Didn't finish"},
		{"21", "0", "0", 0, 0, 0, "My wins"},
		{"1", "-1", "0", 0, 0, 0, "Their wins"},
		{"1", "0", "x", 0, 0, 0, "Draws"},
		{"1.5", "0", "0", 0, 0, 0, "My wins"},
	} {
		m, tt, d, msg := ParseScoreForm(c.m, c.t, c.d)
		if c.wantErrPart != "" {
			if !strings.Contains(msg, c.wantErrPart) {
				t.Fatalf("%+v -> %q", c, msg)
			}
			continue
		}
		if msg != "" || m != c.wm || tt != c.wt || d != c.wd {
			t.Fatalf("%+v -> %d %d %d %q", c, m, tt, d, msg)
		}
	}
}

func TestModalValues(t *testing.T) {
	comps := []discordgo.MessageComponent{
		&discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: fieldMine, Value: "3"}}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{CustomID: fieldTheirs, Value: "2"}}},
		&discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: fieldDraws, Value: ""}}},
	}
	v := ModalValues(comps)
	if v[fieldMine] != "3" || v[fieldTheirs] != "2" || v[fieldDraws] != "" {
		t.Fatal(v)
	}
	// The form: 3 boxes, title and labels inside Discord's 45-character limits, pre-filled from the player's own frame.
	f := ScoreModal(9, ClaimB, sc(3, 2, 1))
	if f.CustomID != "score:9" || len(f.Components) != 3 || len([]rune(f.Title)) > 45 {
		t.Fatal(f)
	}
	vals := ModalValues(f.Components)
	if vals[fieldMine] != "2" || vals[fieldTheirs] != "3" || vals[fieldDraws] != "1" {
		t.Fatal(vals) // B's view of A 3-2 B
	}
}

// ---------------------------------------------------------------- report state machine

func newReport() *Report { return &Report{EndedAt: t0, State: StatePending} }

func TestReportAgree(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, ScoreClaim(ClaimA, 3, 2, 1), t0.Add(time.Minute))
	if r.State != StateWaiting {
		t.Fatal(r.State)
	}
	r.Answer(ClaimB, ScoreClaim(ClaimB, 2, 3, 1), t0.Add(2*time.Minute)) // same score from B's side
	if r.State != StateFinal || r.Outcome != sc(3, 2, 1) || r.FinalBy != "players" {
		t.Fatalf("%+v", r)
	}
	if r.Answer(ClaimB, sc(1, 0, 0), t0.Add(3*time.Minute)) {
		t.Fatal("answer accepted after final")
	}
}

func TestReportDNFCombos(t *testing.T) {
	r := newReport()
	r.Answer(ClaimB, ClaimDNF, t0)
	r.Answer(ClaimA, ClaimDNF, t0)
	if r.State != StateFinal || r.Outcome != ClaimDNF {
		t.Fatalf("both dnf: %+v", r)
	}
	r = newReport()
	r.Answer(ClaimA, ClaimDNF, t0)
	r.Tick(t0.Add(ReportWindow))
	if r.State != StateFinal || r.Outcome != ClaimDNF || r.FinalBy != "timeout" {
		t.Fatalf("one dnf + 24h: %+v", r)
	}
	// Batch 16: a score against Didn't finish is a mismatch, not a dispute at once; it is one when the first player
	// answers again (both confirmed).
	r = newReport()
	r.Answer(ClaimA, ClaimDNF, t0)
	r.Answer(ClaimB, sc(1, 0, 0), t0)
	if r.State != StateWaiting || !r.Mismatch() || r.ConfirmA || !r.ConfirmB {
		t.Fatalf("dnf vs score: %+v", r)
	}
	r.Answer(ClaimA, ClaimDNF, t0.Add(time.Minute))
	if r.State != StateDisputed || !r.DisputedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("dnf vs score, both confirmed: %+v", r)
	}
}

func TestReport24hRule(t *testing.T) {
	r := newReport()
	first := t0.Add(10 * time.Minute)
	r.Answer(ClaimB, ScoreClaim(ClaimB, 2, 1, 0), first)
	if r.Tick(first.Add(ReportWindow - time.Second)) {
		t.Fatal("finished before 24 h")
	}
	// The silent player may still answer inside the window (here: agreeing).
	r2 := *r
	r2.Answer(ClaimA, ScoreClaim(ClaimA, 1, 2, 0), first.Add(23*time.Hour))
	if r2.State != StateFinal || r2.Outcome != sc(1, 2, 0) || r2.FinalBy != "players" {
		t.Fatalf("%+v", r2)
	}
	if !r.Tick(first.Add(ReportWindow)) || r.State != StateFinal || r.Outcome != sc(1, 2, 0) || r.FinalBy != "timeout" || !r.FinalAt.Equal(first.Add(ReportWindow)) {
		t.Fatalf("%+v", r)
	}
}

func TestReportResubmitLatestWins(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, sc(2, 0, 0), t0)
	r.Answer(ClaimA, sc(2, 1, 0), t0.Add(time.Minute)) // A corrects themself
	r.Answer(ClaimB, sc(2, 1, 0), t0.Add(2*time.Minute))
	if r.State != StateFinal || r.Outcome != sc(2, 1, 0) {
		t.Fatalf("%+v", r)
	}
	// The 24 h window counts from the FIRST answer, not the correction.
	r = newReport()
	r.Answer(ClaimA, sc(1, 0, 0), t0)
	r.Answer(ClaimA, ClaimDNF, t0.Add(20*time.Hour))
	r.Tick(t0.Add(ReportWindow))
	if r.State != StateFinal || r.Outcome != ClaimDNF {
		t.Fatalf("%+v", r)
	}
}

func TestReportDisputeAndMod(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, sc(3, 1, 0), t0)
	r.Answer(ClaimB, sc(2, 2, 0), t0)
	if r.State != StateWaiting || !r.Mismatch() { // batch 16: no dispute at once
		t.Fatal(r.State)
	}
	r.Answer(ClaimA, sc(3, 1, 0), t0) // A answers again, knowing B's answer: both confirmed
	if r.State != StateDisputed {
		t.Fatal(r.State)
	}
	if r.Answer(ClaimA, sc(2, 2, 0), t0) {
		t.Fatal("answer accepted while disputed")
	}
	if r.Tick(t0.Add(30 * 24 * time.Hour)) {
		t.Fatal("dispute timed out on its own")
	}
	if r.ModResolve("x", "9", t0) {
		t.Fatal("bad pick accepted")
	}
	if !r.ModResolve(ClaimB, "999", t0.Add(time.Hour)) || r.State != StateFinal || r.Outcome != sc(2, 2, 0) || r.FinalBy != "mod:999" {
		t.Fatalf("use B's score: %+v", r)
	}
	if r.ModResolve(ClaimA, "999", t0) {
		t.Fatal("second mod resolve accepted")
	}
	r2 := newReport()
	r2.Answer(ClaimA, ClaimDNF, t0)
	r2.Answer(ClaimB, sc(1, 0, 0), t0)
	if r2.ModResolve(ClaimA, "7", t0) {
		t.Fatal("a mismatch nobody sent to the mods was resolved")
	}
	r2.Escalate(ClaimB, t0)
	if !r2.ModResolve(ClaimA, "7", t0) || r2.Outcome != ClaimDNF {
		t.Fatalf("use A's dnf: %+v", r2)
	}
	r3 := newReport()
	r3.Answer(ClaimA, ClaimDNF, t0)
	r3.Answer(ClaimB, sc(1, 0, 0), t0)
	r3.Tick(t0.Add(ReportWindow)) // the window ended with a mismatch: disputed
	if r3.State != StateDisputed || !r3.DisputedAt.Equal(t0.Add(ReportWindow)) {
		t.Fatalf("%+v", r3)
	}
	if !r3.ModResolve(StateVoid, "7", t0) || r3.State != StateFinal || r3.Outcome != ClaimDNF || !r3.takenOut() {
		t.Fatalf("%+v", r3)
	}
}

func TestReportExpiry(t *testing.T) {
	r := newReport()
	// Batch 20 (owner): nobody reports within the report window (24 h) = expired (was 7 days).
	if r.Tick(t0.Add(ReportWindow - time.Minute)) {
		t.Fatal("expired early")
	}
	if !r.Tick(t0.Add(ReportWindow)) || r.State != StateExpired || !r.FinalAt.Equal(t0.Add(ReportWindow)) {
		t.Fatal(r.State)
	}
	if r.Answer(ClaimA, sc(1, 0, 0), t0.Add(ReportWindow+time.Minute)) {
		t.Fatal("answer after expiry")
	}
	sk := &Report{EndedAt: t0, State: StateSkipped}
	if sk.Open() || sk.Answer(ClaimA, sc(1, 0, 0), t0) || sk.Tick(t0.Add(ReportWindowLong)) || sk.SetScore(ClaimDNF, "1", t0) {
		t.Fatalf("skipped session changed: %+v", sk)
	}
}

// It doesn't count: at any age, keeps the match's date, and a score can follow.
func TestReportTakenOut(t *testing.T) {
	r := newReport()
	r.Answer(ClaimA, sc(1, 0, 0), t0)
	r.Answer(ClaimB, sc(1, 0, 0), t0)
	at := r.FinalAt
	if !r.SetScore(ClaimDNF, "1", at.Add(100*24*time.Hour)) || r.State != StateFinal || !r.takenOut() || !r.FinalAt.Equal(at) || r.FinalBy != "mod:1" {
		t.Fatalf("%+v", r)
	}
	if !r.SetScore(sc(0, 1, 0), "1", at.Add(101*24*time.Hour)) || r.takenOut() {
		t.Fatalf("%+v", r)
	}
	if (Report{State: StateFinal, Outcome: ClaimDNF, FinalBy: "players"}).takenOut() {
		t.Fatal("it broke off")
	}
}

// ---------------------------------------------------------------- Elo

func m(id int64, a, b, outcome string, at time.Time) RatedInput {
	return RatedInput{ID: id, A: a, B: b, Outcome: outcome, StartedAt: at}
}

func TestEloBasics(t *testing.T) {
	players, d := Replay([]RatedInput{m(1, "x", "y", sc(1, 0, 0), t0)})
	if math.Abs(players["x"].Rating-1020) > 1e-9 || math.Abs(players["y"].Rating-980) > 1e-9 {
		t.Fatal(players["x"].Rating, players["y"].Rating)
	}
	if d[1].DeltaA != 20 || d[1].DeltaB != -20 || !d[1].Rated || d[1].Capped {
		t.Fatalf("%+v", d[1])
	}
	if players["x"].Wins != 1 || players["y"].Losses != 1 {
		t.Fatal("record")
	}
}

func TestEloSessionResult(t *testing.T) {
	for _, c := range []struct {
		s    Score
		want float64
	}{{Score{3, 2, 0}, 1}, {Score{2, 3, 4}, 0}, {Score{2, 2, 1}, 0.5}, {Score{0, 0, 3}, 0.5}, {Score{1, 0, 5}, 1}} {
		if SessionResult(c.s) != c.want {
			t.Fatal(c)
		}
	}
	// 3-2 is ONE win for Elo: the same change as 1-0.
	_, big := Replay([]RatedInput{m(1, "x", "y", sc(3, 2, 1), t0)})
	_, one := Replay([]RatedInput{m(1, "x", "y", sc(1, 0, 0), t0)})
	if big[1] != one[1] {
		t.Fatal(big[1], one[1])
	}
	// Battle record counts every battle; session record counts the session.
	players, _ := Replay([]RatedInput{m(1, "x", "y", sc(3, 2, 1), t0)})
	x := players["x"]
	if x.Wins != 1 || x.Losses != 0 || x.Rated != 1 || x.BattleWins != 3 || x.BattleLosses != 2 || x.BattleDraws != 1 {
		t.Fatalf("%+v", x)
	}
	if y := players["y"]; y.Losses != 1 || y.BattleWins != 2 || y.BattleLosses != 3 || y.BattleDraws != 1 {
		t.Fatalf("%+v", y)
	}
}

func TestEloDrawnSession(t *testing.T) {
	for _, o := range []string{sc(0, 0, 2), sc(2, 2, 0), sc(1, 1, 3)} {
		players, d := Replay([]RatedInput{m(1, "x", "y", o, t0)})
		if players["x"].Rating != 1000 || players["y"].Rating != 1000 || d[1].DeltaA != 0 || !d[1].Rated {
			t.Fatal(o, players["x"], d[1])
		}
		if players["x"].Draws != 1 || players["y"].Draws != 1 || players["x"].Rated != 1 {
			t.Fatal("draw record", o)
		}
	}
	// A drawn session against a stronger player gains rating.
	players, _ := Replay([]RatedInput{m(1, "x", "y", sc(1, 0, 0), t0), m(2, "y", "x", sc(1, 1, 0), t0.Add(48*time.Hour))})
	if !(players["y"].Rating > 980) {
		t.Fatal("draw vs stronger", players["y"].Rating)
	}
}

func TestEloKSwitchesAfter10(t *testing.T) {
	var in []RatedInput
	// x plays 10 rated sessions against 10 different fresh opponents, then an 11th.
	for i := 0; i < 11; i++ {
		in = append(in, m(int64(i+1), "x", "o"+string(rune('a'+i)), sc(0, 1, 0), t0.Add(time.Duration(i)*time.Hour)))
	}
	players, d := Replay(in)
	if players["x"].Rated != 11 {
		t.Fatal(players["x"].Rated)
	}
	// 11th: x (settled) uses K 20, the fresh opponent K 40, so the two changes differ by about 2x.
	last := d[11]
	if last.DeltaA >= 0 || last.DeltaB <= 0 || -last.DeltaA*2 > last.DeltaB+1 || -last.DeltaA*2 < last.DeltaB-1 {
		t.Fatalf("K not switched: %+v", last)
	}
}

func TestEloDNFSelfAndPairCap(t *testing.T) {
	in := []RatedInput{
		m(1, "x", "y", ClaimDNF, t0),
		m(2, "x", "x", sc(1, 0, 0), t0),
	}
	for i := 0; i < 5; i++ { // 5 sessions of one pair on one UTC day: 3 rated, 2 capped
		in = append(in, m(int64(10+i), "x", "y", sc(2, 1, 0), t0.Add(time.Duration(i)*time.Minute)))
	}
	in = append(in, m(20, "y", "x", sc(1, 0, 0), t0.Add(24*time.Hour))) // next UTC day: rated again (reversed sides too)
	players, d := Replay(in)
	if _, ok := d[1]; ok {
		t.Fatal("DNF rated")
	}
	if _, ok := d[2]; ok {
		t.Fatal("self match rated")
	}
	if !d[10].Rated || !d[11].Rated || !d[12].Rated || d[13].Rated || !d[13].Capped || d[14].Rated || !d[14].Capped {
		t.Fatal("pair cap", d[12], d[13], d[14])
	}
	if d[13].AfterA != d[12].AfterA || d[13].DeltaA != 0 {
		t.Fatal("capped session changed ratings", d[13])
	}
	if !d[20].Rated || players["x"].Rated != 4 {
		t.Fatal("next day", d[20], players["x"].Rated)
	}
	// Capped sessions still count their battles: 5 sessions x 2-1 for x, plus the 0-1 next day.
	if x := players["x"]; x.BattleWins != 10 || x.BattleLosses != 6 || x.Wins != 3 || x.Losses != 1 {
		t.Fatalf("%+v", x)
	}
}

func TestEloPlayerDailyCap(t *testing.T) {
	// x plays 22 sessions on one UTC day against 22 different opponents: the first 20 are rated, 21 and 22 capped.
	var in []RatedInput
	for i := 0; i < 22; i++ {
		in = append(in, m(int64(i+1), "x", fmt.Sprintf("o%02d", i), sc(1, 0, 0), t0.Add(time.Duration(i)*time.Minute)))
	}
	// o20 also plays someone else the same day: their session is rated (only x is over the cap).
	in = append(in, m(100, "o20", "z", sc(1, 0, 0), t0.Add(time.Hour)))
	players, d := Replay(in)
	if players["x"].Rated != PlayerDailyRated || !d[20].Rated || d[21].Rated || !d[21].Capped || d[22].Rated {
		t.Fatal(players["x"].Rated, d[20], d[21], d[22])
	}
	if !d[100].Rated {
		t.Fatal("other player's session capped", d[100])
	}
	if players["o20"].Rated != 1 || players["o20"].BattleLosses != 1 {
		t.Fatalf("%+v", players["o20"]) // capped session vs x: battles count, not rated
	}
	// The next UTC day starts a new budget.
	in = append(in, m(200, "x", "o00", sc(1, 0, 0), t0.Add(30*time.Hour)))
	_, d = Replay(in)
	if !d[200].Rated {
		t.Fatal("next day", d[200])
	}
}

func TestEloVoidReplayWithCaps(t *testing.T) {
	all := []RatedInput{m(1, "x", "y", sc(1, 0, 0), t0), m(2, "x", "z", sc(1, 0, 0), t0.Add(time.Hour))}
	_, d1 := Replay(all)
	_, d2 := Replay(all[1:]) // session 1 voided
	if d1[2].DeltaA == d2[2].DeltaA && d1[2].AfterA == d2[2].AfterA {
		t.Fatal("void did not change the later session")
	}
	if d2[2].AfterA != 1020 {
		t.Fatal(d2[2])
	}
	// Voiding one of a pair's first 3 sessions of the day frees the budget: the 4th becomes rated.
	var four []RatedInput
	for i := 0; i < 4; i++ {
		four = append(four, m(int64(i+1), "x", "y", sc(1, 0, 0), t0.Add(time.Duration(i)*time.Minute)))
	}
	_, before := Replay(four)
	_, after := Replay(append([]RatedInput{}, four[1:]...))
	if before[4].Rated || !before[4].Capped || !after[4].Rated {
		t.Fatal("budget", before[4], after[4])
	}
}

func TestBoardRules(t *testing.T) {
	var in []RatedInput
	for i := 0; i < 5; i++ { // "x" 5 rated, recent; "y" 5 rated (old); fresh opponents
		in = append(in, m(int64(i+1), "x", "p"+string(rune('a'+i)), sc(1, 0, 0), t0.Add(-time.Duration(i)*time.Hour)))
		in = append(in, m(int64(i+100), "y", "q"+string(rune('a'+i)), sc(1, 0, 0), t0.Add(-40*24*time.Hour)))
	}
	for k := range in {
		in[k].DurationS = 900 // batch 42: established = 5 opponents in 10+ min matches
	}
	// "w": one session with many battles is still 1 rated session: not on the board.
	in = append(in, m(200, "w", "v", sc(9, 8, 3), t0.Add(-2*time.Hour)))
	in[len(in)-1].DurationS = 900
	players, _ := Replay(in)
	board := Board(players, t0)
	if RankOf(board, "x") == 0 || RankOf(board, "y") != 0 || RankOf(board, "w") != 0 || players["w"].Rated != 1 {
		t.Fatal(board, players["w"])
	}
}

// ---------------------------------------------------------------- levels

func TestRanksAndPlayXP(t *testing.T) {
	if RankXP != DefaultRankXP || DefaultRankXP != [MaxRank]int{0, 300, 1000, 3000, 8000, 21500} {
		t.Fatal(RankXP)
	}
	for _, c := range []struct{ xp, rank, next int }{
		{0, 1, 300}, {299, 1, 1}, {300, 2, 700}, {999, 2, 1}, {1000, 3, 2000}, {2999, 3, 1}, {3000, 4, 5000}, {7999, 4, 1},
		{8000, 5, 13500}, {21499, 5, 1}, {21500, 6, 0}, {1 << 30, 6, 0},
	} {
		if RankFor(c.xp) != c.rank || XPToNext(c.xp) != c.next {
			t.Errorf("xp %d: rank %d next %d, want %d %d", c.xp, RankFor(c.xp), XPToNext(c.xp), c.rank, c.next)
		}
	}
	// Batch 16: match XP 50 for a win, draw or loss alike (was 100/30/10), thresholds kept (retuned after Season 1).
	// The old basis day, 2 active hours (72 XP) + 3 rated sessions, is now 222 XP: Level 5, just short of the top, after a ~91-day season.
	if XPWin != 50 || XPDraw != 50 || XPLoss != 50 || SessionXP(3, 0) != SessionXP(0, 3) {
		t.Fatal(XPWin, XPDraw, XPLoss)
	}
	daily := 2*3600/SecondsPerXP + 3*XPMatch
	if daily != 222 || RankFor(daily*91) != 5 {
		t.Fatal(daily, RankFor(daily*91))
	}
	if SessionXP(3, 2) != XPWin || SessionXP(2, 3) != XPLoss || SessionXP(2, 2) != XPDraw || SessionXP(0, 0) != XPDraw {
		t.Fatal("session xp")
	}
	if XPPerDayCap != 144 || PlayXP(map[string]int64{"2026-12-01": 10 * 3600, "2026-12-02": 30 * 60, "2026-12-03": 59}, "", "") != 144+18 {
		t.Fatal("play xp")
	}
	if PlayXP(map[string]int64{"2026-12-01": 4 * 3600}, "", "") != 144 || PlayXP(map[string]int64{"2026-12-01": 4*3600 - 100}, "", "") != 143 {
		t.Fatal("4 h cap")
	}
	// Day range [from, to).
	days := map[string]int64{"2027-03-31": 600, "2027-04-01": 1200, "2027-06-30": 60, "2027-07-01": 6000}
	if PlayXP(days, "2027-04-01", "2027-07-01") != 12 || PlayXP(days, "", "2027-04-01") != 6 {
		t.Fatal(PlayXP(days, "2027-04-01", "2027-07-01"), PlayXP(days, "", "2027-04-01"))
	}
	if RankRoleName(6) != "FFC Level 6" {
		t.Fatal(RankRoleName(6))
	}
}

// matchXP: a player's match XP over the whole replay (season scoping: ranks_test.go).
func matchXP(p *PlayerRating) int { return MatchXP(p) }

func TestMatchXPOnlyFromRatedSessions(t *testing.T) {
	// x: a rated win, a rated drawn session, a DNF, 3 more vs y the same server day (pair cap 3 -> 1 of them capped).
	in := []RatedInput{
		m(1, "x", "y", sc(5, 0, 0), t0), // many battles: still one session = one win (50 XP each)
		m(2, "x", "y", sc(1, 1, 0), t0.Add(time.Minute)),
		m(3, "x", "y", ClaimDNF, t0.Add(2*time.Minute)),
		m(4, "x", "y", sc(1, 0, 0), t0.Add(3*time.Minute)), // 3rd rated of the pair today (batch 47: a y win would be a comeback)
		m(5, "x", "y", sc(1, 0, 0), t0.Add(4*time.Minute)), // batch 47: the draw didn't use up the limit, so rated
		m(6, "x", "y", sc(1, 0, 0), t0.Add(5*time.Minute)), // capped: no XP
	}
	players, d := Replay(in)
	// x and y: three rated sessions, 50 XP each whatever the result.
	if !d[6].Capped || matchXP(players["x"]) != 3*XPWin+XPDraw || matchXP(players["y"]) != 3*XPLoss+XPDraw {
		t.Fatal(matchXP(players["x"]), d[6])
	}
	// Playtime XP adds on top, per-day capped.
	if PlayXP(map[string]int64{"2026-12-06": 5 * 3600}, "", "")+matchXP(players["x"]) != 144+200 {
		t.Fatal("playtime + match XP")
	}
	// Voiding session 1 (dropping it from the replay) takes its XP back and lets session 5 be rated instead.
	players, d = Replay(in[1:])
	// Sessions 2 (draw), 4, 5 and 6 (x won) are rated now.
	if !d[6].Rated || matchXP(players["x"]) != XPDraw+3*XPWin {
		t.Fatal(d[6], matchXP(players["x"]))
	}
	players, _ = Replay(in[2:3]) // only the DNF
	if matchXP(players["x"]) != 0 {
		t.Fatal("DNF gave XP")
	}
	// Player cap: 22 won sessions in one server day -> 20 rated -> 20 x XPWin match XP.
	var many []RatedInput
	for i := 0; i < 22; i++ {
		many = append(many, m(int64(100+i), "x", fmt.Sprintf("p%02d", i), sc(1, 0, 0), t0.Add(time.Duration(i)*time.Minute)))
	}
	players, _ = Replay(many)
	if matchXP(players["x"]) != PlayerDailyRated*XPWin {
		t.Fatal(matchXP(players["x"]))
	}
	if matchXP(nil) != 0 {
		t.Fatal("nil player")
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
	if _, _, a, ok := parseCustomID("rep:12:score"); !ok || a != "score" {
		t.Fatal("parse")
	}
	if _, _, _, ok := parseCustomID("rep:x:dnf"); ok {
		t.Fatal("parse bad id")
	}
}

func TestRender(t *testing.T) {
	mt := &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, Report: Report{State: StatePending, EndedAt: t0}}
	if s := BattleText(mt); !strings.Contains(s, "<@111> vs <@222>") || !strings.Contains(s, "12 min") || !strings.Contains(s, "who won more battles") || !strings.Contains(s, "`#7`") {
		t.Fatal(s)
	}
	btns := BattleButtons(mt, "Nate", "Tyra")
	row := btns[0].(discordgo.ActionsRow)
	// Batch 55 (U8): Report score only (Didn't finish is on the who-won card); a tournament set keeps Didn't finish.
	if len(btns) != 1 || len(row.Components) != 1 || row.Components[0].(discordgo.Button).CustomID != "rep:7:score" {
		t.Fatal(btns)
	}
	mt.TID = 3
	if row := BattleButtons(mt, "Nate", "Tyra")[0].(discordgo.ActionsRow); len(row.Components) != 2 || row.Components[1].(discordgo.Button).CustomID != "rep:7:dnf" {
		t.Fatal(row)
	}
	mt.TID = 0
	mt.Report = Report{State: StateFinal, Outcome: sc(3, 2, 1)}
	mt.Rated, mt.DeltaA, mt.DeltaB, mt.AfterA, mt.AfterB = true, 16, -16, 1032, 984
	want := "<@111> won 3–2 vs <@222> (1 draw) · <@111> 1032 (+16) · <@222> 984 (−16) · `#7`"
	if s := BattleText(mt); s != want {
		t.Fatalf("%q", s)
	}
	if len(BattleButtons(mt, "Nate", "Tyra")) != 0 {
		t.Fatal("buttons on a final session")
	}
	mt.Report.Outcome = sc(1, 4, 0) // B won: B first
	mt.DeltaA, mt.DeltaB, mt.AfterA, mt.AfterB = -16, 16, 984, 1016
	if s := BattleText(mt); s != "<@222> won 4–1 vs <@111> · <@222> 1016 (+16) · <@111> 984 (−16) · `#7`" {
		t.Fatalf("%q", s)
	}
	mt.Report.Outcome = sc(2, 2, 1)
	mt.DeltaA, mt.DeltaB, mt.AfterA, mt.AfterB = 0, 0, 1000, 1000
	if s := BattleText(mt); s != "<@111> drew 2–2 vs <@222> (1 draw) · <@111> 1000 (±0) · <@222> 1000 (±0) · `#7`" {
		t.Fatalf("%q", s)
	}
	mt.Report.Outcome = sc(0, 0, 2)
	if s := BattleText(mt); !strings.HasPrefix(s, "<@111> drew 0–0 vs <@222> (2 draws)") {
		t.Fatal(s)
	}
	mt.Report.Outcome = sc(3, 2, 1)
	mt.Rated, mt.Capped = false, true
	mt.CapKind = CapPair
	if s := BattleText(mt); s != "<@111> won 3–2 vs <@222> (1 draw) (not rated: daily limit for you two) · `#7`" {
		t.Fatalf("%q", s)
	}
	mt.Report = Report{State: StateFinal, Outcome: ClaimDNF}
	if s := BattleText(mt); !strings.Contains(s, "didn't finish") {
		t.Fatal(s)
	}
	mt.Report = Report{State: StateWaiting, ClaimB: sc(0, 2, 0), FirstAt: t0}
	if s := BattleText(mt); !strings.Contains(s, "<@222> says <@111> 0–2 <@222>") || !strings.Contains(s, "<@111>: select ✓ **Agree**") {
		t.Fatal(s)
	}
	mt.Report = Report{State: StateSkipped}
	if s := BattleText(mt); !strings.Contains(s, "not posted") || len(BattleButtons(mt, "Nate", "Tyra")) != 0 {
		t.Fatal(s)
	}
	mt.Report = Report{State: StateDisputed, ClaimA: sc(3, 1, 0), ClaimB: ClaimDNF}
	if s := ModQueueText(mt); !strings.Contains(s, "<@111> reported <@111> 3–1 <@222>") || !strings.Contains(s, "<@222> reported it didn't finish") {
		t.Fatal(s)
	}
	if s := escapeName("@everyone *bold*"); strings.Contains(s, "@everyone") && !strings.Contains(s, `\@`) {
		t.Fatal(s)
	}
	board := []*PlayerRating{{DiscordID: "1", Rating: 1043.4, Wins: 5, Losses: 1, Draws: 2, BattleWins: 30}}
	if s := LeaderboardText(board, map[string]string{"1": "Tyra"}, 20); !strings.Contains(s, "1. Tyra · 1043 · 5–1–2") {
		t.Fatal(s)
	}
	// Batch 43: plain choices with each report's score.
	mb := ModQueueButtons(&Match{ID: 3, Report: Report{State: StateDisputed, ClaimA: sc(3, 1, 0), ClaimB: sc(2, 3, 1)}}, strings.Repeat("n", 100), "Bo")
	r := mb[0].(discordgo.ActionsRow)
	// Batch 53 (wording audit M25): both names in the score, so B's claim never reads as a win.
	if l := r.Components[0].(discordgo.Button).Label; len(mb) != 1 || len([]rune(l)) > 80 || !strings.HasSuffix(l, "'s score is right: nnnnnnnnnnnnnnn… 3–1 Bo") ||
		r.Components[1].(discordgo.Button).Label != "Bo's score is right: nnnnnnnnnnnnnnn… 2–3 Bo, 1 draw" || r.Components[2].(discordgo.Button).Label != "It doesn't count" {
		t.Fatal(mb)
	}
}

// ---------------------------------------------------------------- config

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	good := `{"app_id":"100000000000000100","token_file":"/etc/ffc/discord-token","api_base":"http://127.0.0.1",
	"api_key_file":"/etc/ffc/bot-api-key","database_url":"postgres:///ffcbot?host=/var/run/postgresql","announce_links":true,
	"weekly_post":{"enabled":true,"weekday":"Monday","hour_utc":18},
	"guilds":[{"guild_id":"100000000000000101","links_channel":"100000000000000105","battle_channel":"100000000000000106",
	"leaderboard_channel":"100000000000000107","modqueue_channel":"100000000000000108","mod_role":"100000000000000103"}]}`
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(good), 0o600) //nolint:errcheck
	c, err := LoadConfig(p)
	if err != nil || c.Guild("100000000000000101") == nil || c.Guild("1") != nil {
		t.Fatal(err)
	}
	if m := c.MainGuild(); m == nil || m.GuildID != "100000000000000101" {
		t.Fatal("the only guild is the main server", m)
	}
	// Legacy main server (batch 21: optional, defaults only): "main" wins; else the first legacy "trusted" guild; two
	// mains = error; none among several = fine (no legacy main server).
	two := func(a, b string) string {
		return strings.Replace(good, `"guilds":[{"guild_id":"100000000000000101",`,
			`"guilds":[{"guild_id":"100000000000000102"`+a+`},{"guild_id":"100000000000000101"`+b+`,`, 1)
	}
	for _, tc := range []struct {
		json, main string
	}{
		{two(``, `,"main":true`), "100000000000000101"},
		{two(`,"trusted":true`, ``), "100000000000000102"},
		{two(``, `,"trusted":true`), "100000000000000101"},
		{two(`,"main":true`, `,"main":true`), ""},
		{two(``, ``), "none"},
	} {
		os.WriteFile(p, []byte(tc.json), 0o600) //nolint:errcheck
		c, err := LoadConfig(p)
		if tc.main == "" {
			if err == nil {
				t.Fatalf("accepted: %s", tc.json)
			}
			continue
		}
		if tc.main == "none" {
			if err != nil || c.MainGuild() != nil {
				t.Fatalf("no main flag among several guilds must load: %v", err)
			}
			continue
		}
		if err != nil || c.MainGuild() == nil || c.MainGuild().GuildID != tc.main {
			t.Fatalf("%v %s", err, tc.json)
		}
	}
	for _, bad := range []string{
		strings.Replace(good, `"announce_links":true`, `"announce_links":true,"main_invite_url":"https://evil.example/x"`, 1),
		strings.Replace(good, `"mod_role":"100000000000000103"`, `"mod_role":"100000000000000103","weekly_scope":"world"`, 1),
	} {
		os.WriteFile(p, []byte(bad), 0o600) //nolint:errcheck
		if _, err := LoadConfig(p); err == nil {
			t.Fatalf("accepted: %s", bad)
		}
	}
	os.WriteFile(p, []byte(strings.Replace(good, `"announce_links":true`, `"announce_links":true,"main_invite_url":"https://discord.gg/abc"`, 1)), 0o600) //nolint:errcheck
	if c, err := LoadConfig(p); err != nil || c.MainInviteURL != "https://discord.gg/abc" {
		t.Fatal(err)
	}
	// Batch 21: head_mod_role per server (a role id). Batch 54: no head mods; the old field still loads, any value.
	os.WriteFile(p, []byte(strings.Replace(good, `"mod_role":"100000000000000103"`, `"mod_role":"100000000000000103","head_mod_role":"100000000000000104"`, 1)), 0o600) //nolint:errcheck
	if c, err := LoadConfig(p); err != nil || c.Guilds[0].HeadModRole != "100000000000000104" {
		t.Fatal(err)
	}
	os.WriteFile(p, []byte(strings.Replace(good, `"mod_role":"100000000000000103"`, `"mod_role":"100000000000000103","head_mod_role":"x"`, 1)), 0o600) //nolint:errcheck
	if _, err := LoadConfig(p); err != nil {
		t.Fatal("old head_mod_role refused:", err)
	}
	os.WriteFile(p, []byte(good), 0o600) //nolint:errcheck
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

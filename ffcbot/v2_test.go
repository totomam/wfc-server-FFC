package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------- regressions from the bug hunt

// A Bo1 set where the players rematch inside one session (2–1) is decided by the player with more wins.
func TestBo1SessionWithRematchDecides(t *testing.T) {
	one := func(id int64, a string, sc Score) SetSession { return SetSession{ID: id, A: a, Score: sc} }
	if aw, bw, w, _, _ := RecomputeSet(1, "1", []SetSession{one(1, "1", Score{A: 2, B: 1})}); w != ClaimA || aw != 2 || bw != 1 {
		t.Fatalf("Bo1 2-1 must decide for A: %d-%d %q", aw, bw, w)
	}
	// Bo3, one session 2–2: an exact tie at Need stays open (flagged to the mods by the bot); the next session breaks it.
	ss := []SetSession{one(1, "1", Score{A: 2, B: 2})}
	if _, _, w, tie, _ := RecomputeSet(3, "1", ss); w != "" || !tie {
		t.Fatalf("2-2 must stay open as a tie: %q %v", w, tie)
	}
	if _, _, w, _, _ := RecomputeSet(3, "1", append(ss, one(2, "2", Score{A: 0, B: 1}))); w != ClaimA {
		t.Fatalf("tie broken by the next session: %q", w)
	}
}

// A second answer after the 24 h window: the first player's report already counted.
func TestLateSecondAnswerAfterWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	r := &Report{EndedAt: t0, State: StatePending}
	r.Answer(ClaimA, "s2-1-0", t0)
	if r.Answer(ClaimB, "s1-2-0", t0.Add(ReportWindow+30*time.Second)) {
		t.Fatal("a late answer must be refused")
	}
	if r.State != StateFinal || r.Outcome != "s2-1-0" || !r.FinalAt.Equal(t0.Add(ReportWindow)) {
		t.Fatalf("state=%s outcome=%s", r.State, r.Outcome)
	}
}

// An answer after the expiry (24 h without any answer, batch 20) is refused, even before the tick ran.
func TestAnswerAfterExpiry(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	r := &Report{EndedAt: t0, State: StatePending}
	if r.Answer(ClaimA, "s1-0-0", t0.Add(ReportWindow+time.Minute/2)) || r.State != StateExpired {
		t.Fatalf("answer accepted after expiry, state=%s", r.State)
	}
}

// Unrated tournament sets are labelled as such, never as the daily limit or a pending rating.
func TestUnratedTournamentLabel(t *testing.T) {
	m := &Match{ID: 1, A: "1", B: "2", TID: 5, TRated: false}
	m.Report = Report{State: StateFinal, Outcome: "s1-0-0"}
	s := BattleText(m)
	if strings.Contains(s, "daily limit") || !strings.Contains(s, "tournament set: no rating change") {
		t.Errorf("unrated tournament set: %s", s)
	}
	m = &Match{ID: 2, A: "1", B: "2", Capped: true}
	m.Report = Report{State: StateFinal, Outcome: "s1-0-0"}
	if s := FinalLine(m, Score{A: 1}); !strings.Contains(s, "not rated: daily limit") {
		t.Error(s)
	}
	// Batch 16: which cap, in plain words.
	m.CapKind = CapPair
	if s := FinalLine(m, Score{A: 1}); !strings.Contains(s, "daily limit for you two") {
		t.Error(s)
	}
	m.CapKind = CapPlayer
	if s := FinalLine(m, Score{A: 1}); !strings.Contains(s, "one of you reached today's limit") {
		t.Error(s)
	}
	m.Capped = false
	if s := FinalLine(m, Score{A: 1}); !strings.Contains(s, "ratings update in a minute") {
		t.Error(s)
	}
}

// ---------------------------------------------------------------- reports

func TestModdedAutoFinalAndDispute(t *testing.T) {
	r := &Report{EndedAt: t0, State: StatePending}
	if !r.AutoFinal("s2-1-0", t0) || r.State != StateFinal || r.FinalBy != FinalByModded {
		t.Fatalf("%+v", r)
	}
	if r.AutoFinal("s1-0-0", t0) {
		t.Fatal("only once")
	}
	if !r.CanDisputeAuto(t0.Add(23*time.Hour)) || r.CanDisputeAuto(t0.Add(AutoDisputeWindow)) {
		t.Fatal("dispute window")
	}
	if !r.Contest("u1", "s1-2-0", t0.Add(time.Hour)) || !r.ContestToMods(ContestNo, t0.Add(time.Hour)) || r.State != StateDisputed || r.ClaimA != "s2-1-0" || r.ClaimB != "s1-2-0" || r.DisputedBy != "u1" {
		t.Fatalf("%+v", r)
	}
	// A player already answered: no auto result.
	r = &Report{EndedAt: t0, State: StatePending}
	r.Answer(ClaimA, "s1-0-0", t0)
	if r.AutoFinal("s2-1-0", t0) {
		t.Fatal("players' answers win over the modded result")
	}
	if r.AutoFinal("garbage", t0) {
		t.Fatal("bad claim")
	}
}

func TestModdedScore(t *testing.T) {
	rs := []ModdedResult{{WinnerPID: 10}, {WinnerPID: 20}, {WinnerPID: 10}, {Draw: true}}
	s, ok := ModdedScore(rs, 10, 20)
	if !ok || s != (Score{A: 2, B: 1, D: 1}) {
		t.Fatal(s, ok)
	}
	if _, ok := ModdedScore(rs, 20, 30); ok {
		t.Fatal("a winner outside the pair")
	}
	if _, ok := ModdedScore(nil, 1, 2); ok {
		t.Fatal("empty")
	}
}

func TestReminders(t *testing.T) {
	r := &Report{EndedAt: t0, State: StatePending}
	// Batch 20: the no-report reminder comes 6 h before the 24 h expiry (was after 3 days).
	if r.ReminderDue(t0.Add(17*time.Hour)) != ReminderNone || r.ReminderDue(t0.Add(18*time.Hour)) != ReminderStale {
		t.Fatal("stale")
	}
	r.Answer(ClaimA, "s1-0-0", t0)
	if r.ReminderDue(t0.Add(17*time.Hour)) != ReminderNone || r.ReminderDue(t0.Add(18*time.Hour)) != ReminderWindow {
		t.Fatal("window")
	}
	r.Answer(ClaimB, "s0-1-0", t0.Add(time.Hour))
	r.Escalate(ClaimB, t0.Add(time.Hour)) // batch 16: a mismatch is disputed once a player sends it to the mods
	if r.State != StateDisputed || r.DisputeReminderDue(t0.Add(47*time.Hour)) || !r.DisputeReminderDue(t0.Add(49*time.Hour)) {
		t.Fatalf("dispute reminder %+v", r)
	}
}

func TestModSetScore(t *testing.T) {
	r := &Report{EndedAt: t0, State: StatePending}
	r.Answer(ClaimA, "s1-0-0", t0)
	r.Answer(ClaimB, "s1-0-0", t0)
	if !r.SetScore("s0-2-0", "mod", t0.Add(time.Hour)) || r.Outcome != "s0-2-0" || r.FinalBy != "mod:mod" {
		t.Fatalf("correct a final: %+v", r)
	}
	if r.SetScore("nope", "mod", t0) {
		t.Fatal("bad claim")
	}
	r.State = StateVoid
	if r.SetScore("s1-0-0", "mod", t0) {
		t.Fatal("void stays void")
	}
}

// ---------------------------------------------------------------- frozen rated status

func TestFrozenRatedStatus(t *testing.T) {
	// Three posted-final rated sessions on one server day, then an EARLIER session resolves late: the pair budget (3)
	// is used up by the frozen ones, so the late one is capped and the posted ones stay rated.
	fr := func(id int64, at time.Time) RatedInput {
		x := m(id, "x", "y", sc(1, 0, 0), at)
		x.Frozen, x.FrozenRated = true, true
		return x
	}
	in := []RatedInput{
		m(1, "x", "y", sc(1, 0, 0), t0),
		fr(2, t0.Add(time.Minute)), fr(3, t0.Add(2*time.Minute)), fr(4, t0.Add(3*time.Minute)),
	}
	_, d := Replay(in)
	if d[1].Rated || !d[1].Capped || !d[2].Rated || !d[3].Rated || !d[4].Rated {
		t.Fatal(d)
	}
	// A frozen non-rated session stays unrated even when budget is free.
	x := m(5, "x", "y", sc(1, 0, 0), t0)
	x.Frozen = true
	_, d = Replay([]RatedInput{x})
	if d[5].Rated {
		t.Fatal("frozen unrated")
	}
}

// ---------------------------------------------------------------- tournaments

func TestRecomputeSet(t *testing.T) {
	ss := []SetSession{{ID: 1, A: "y", Score: Score{A: 1}}, {ID: 2, A: "x", Score: Score{A: 1, B: 1}}, {ID: 3, A: "x", Score: Score{A: 5}}}
	aw, bw, w, tie, used := RecomputeSet(3, "x", ss)
	if aw != 1 || bw != 2 || w != ClaimB || tie || used != 2 {
		t.Fatal(aw, bw, w, tie, used)
	}
	aw, bw, w, tie, _ = RecomputeSet(3, "x", []SetSession{{A: "x", Score: Score{A: 2, B: 2}}})
	if w != "" || !tie || aw != 2 || bw != 2 {
		t.Fatal("tie")
	}
}

func TestRollbackDoubleElim(t *testing.T) {
	ms := NewDoubleElim(4, false)
	seeds := []string{"a", "b", "c", "d"}
	ResolveDoubleElim(ms, seeds, nil)
	var r1 []*TMatch
	for _, x := range ms {
		if x.Bracket == BracketWinners && x.Round == 1 {
			r1 = append(r1, x)
		}
	}
	SetResult(r1[0], 1, 0, "play")
	ResolveDoubleElim(ms, seeds, nil)
	deps := Dependents(ms, r1[0].Key)
	if len(deps) != 2 {
		t.Fatalf("a WB round-1 set feeds the WB final and the LB: %v", deps)
	}
	if ok, _ := CanRollback(ms, r1[0].Key, false, nil); !ok {
		t.Fatal("nothing downstream played yet")
	}
	ms[deps[0]].MsgID, ms[deps[0]].MsgChannel = "m", "c"
	SetResult(r1[1], 1, 0, "play")
	ResolveDoubleElim(ms, seeds, nil)
	if ok, bl := CanRollback(ms, r1[0].Key, false, func(k int) bool { return k == deps[0] }); ok || len(bl) == 0 {
		t.Fatal("a session on a dependent set blocks")
	}
	refs := Rollback(ms, r1[0].Key)
	if len(refs) != 1 || ms[deps[0]].State != TMWaiting || ms[deps[0]].A != "" {
		t.Fatal(refs, ms[deps[0]])
	}
	// Played dependents block.
	ResolveDoubleElim(ms, seeds, nil)
	SetResult(ms[deps[0]], 1, 0, "play")
	if ok, _ := CanRollback(ms, r1[0].Key, false, nil); ok {
		t.Fatal("decided dependent")
	}
	Reopen(r1[0], t0, 0)
	if r1[0].State != TMPlayable || r1[0].Winner != "" || r1[0].AWins != 0 {
		t.Fatal(r1[0])
	}
}

func TestRollbackSwiss(t *testing.T) {
	ms := []*TMatch{{Key: 0, Bracket: BracketSwiss, Round: 1, State: TMDone}, {Key: 1, Bracket: BracketSwiss, Round: 2}}
	if ok, bl := CanRollback(ms, 0, true, nil); ok || len(bl) != 1 {
		t.Fatal("a later round blocks")
	}
	if ok, _ := CanRollback(ms, 1, true, nil); !ok {
		t.Fatal("newest round")
	}
}

func TestSwissPairBounded(t *testing.T) {
	// 40 players; "p39" has met everyone else: full backtracking would explode; the budget falls back to greedy.
	var st []Standing
	active := map[string]bool{}
	for k := 0; k < 40; k++ {
		id := fmt.Sprintf("p%02d", k)
		s := Standing{ID: id}
		if k == 39 {
			for j := 0; j < 39; j++ {
				s.Opponents = append(s.Opponents, fmt.Sprintf("p%02d", j))
			}
		}
		st = append(st, s)
		active[id] = true
	}
	start := time.Now()
	pairs := SwissPair(st, active)
	if time.Since(start) > 5*time.Second {
		t.Fatal("too slow")
	}
	seen := map[string]bool{}
	for _, p := range pairs {
		seen[p[0]], seen[p[1]] = true, true
	}
	if len(pairs) != 20 || len(seen) != 40 {
		t.Fatal(len(pairs), len(seen))
	}
}

func TestDeadlineRemindersAndCheckIn(t *testing.T) {
	m := &TMatch{State: TMPlayable, PlayableAt: t0, Deadline: t0.Add(48 * time.Hour)}
	if ReminderStep(m, t0.Add(23*time.Hour)) != 0 || ReminderStep(m, t0.Add(24*time.Hour)) != 1 ||
		ReminderStep(m, t0.Add(47*time.Hour)) != 2 || ReminderStep(m, t0.Add(48*time.Hour)) != 0 {
		t.Fatal("steps")
	}
	m.RemindHalf = true
	tr := &Tournament{ID: 3, Name: "Cup", BestOf: 3}
	m.A, m.B = "1", "2"
	txt := PairingText(tr, m, map[string]string{"1": "123456789012"})
	if !strings.Contains(txt, "`123456 789012`") || !strings.Contains(txt, "not linked") || !strings.Contains(txt, "Half the time") {
		t.Fatal(txt)
	}
	ps := []TPlayer{{ID: "1", CheckedIn: true}, {ID: "2"}}
	if in := CheckedIn(ps); len(in) != 1 || in[0].ID != "1" {
		t.Fatal(in)
	}
	tr.State, tr.CheckInEnds = TStateCheckIn, t0
	if txt := CheckInText(tr, ps); !strings.Contains(txt, "Checked in (1)") || len(CheckInButtons(tr)) != 1 {
		t.Fatal(txt)
	}
	tr.State = TStateRunning
	if len(CheckInButtons(tr)) != 0 {
		t.Fatal("no button after check-in")
	}
}

// ---------------------------------------------------------------- polling, leaderboard, profile, export

func TestNewMatchSkips(t *testing.T) {
	sb := ServerBattle{ID: 1, HostDiscord: "1", GuestDiscord: "2", DurationS: 600, StartedAt: t0, EndedAt: t0.Add(10 * time.Minute)}
	if m := NewMatch(sb); m.Report.State != StatePending || m.SkipReason != "" {
		t.Fatal(m)
	}
	sb.GuestBanned = true
	if m := NewMatch(sb); m.Report.State != StateSkipped || m.SkipReason != "banned" {
		t.Fatal(m)
	}
	sb.GuestBanned, sb.DurationS = false, 5
	if m := NewMatch(sb); m.Report.State != StateSkipped || m.SkipReason != "short" {
		t.Fatal(m)
	}
}

func TestLeaderboardPage(t *testing.T) {
	var board []*PlayerRating
	names, igns := map[string]string{}, map[string]string{}
	for k := 0; k < 25; k++ {
		id := fmt.Sprint(k)
		board = append(board, &PlayerRating{DiscordID: id, Rating: 1500.5 - float64(k)})
		names[id], igns[id] = "N"+id, "I"+id
	}
	igns["0"] = "n0" // same as the name, ignoring case: not repeated
	p1 := LeaderboardPage(board, names, igns, 1, 10, "v", 12)
	if !strings.Contains(p1, "page 1/3") || !strings.Contains(p1, "1. N0 · 1501") || strings.Contains(p1, "(n0)") ||
		!strings.Contains(p1, "N1 (I1)") || !strings.Contains(p1, "You are #12") {
		t.Fatal(p1)
	}
	if p := LeaderboardPage(board, names, igns, 9, 10, "v", 0); !strings.Contains(p, "page 3/3") || !strings.Contains(p, "21. N20") ||
		!strings.Contains(p, "not on this board") {
		t.Fatal(p)
	}
}

func TestTruncRunes(t *testing.T) {
	if truncRunes("héllo", 10) != "héllo" || truncRunes("ééééé", 3) != "éé…" {
		t.Fatal(truncRunes("ééééé", 3))
	}
}

func TestIGNMapAndTombstones(t *testing.T) {
	got := IGNMap([]Profile{{DiscordID: "1", IGN: " Ash ", Name: "x"}, {DiscordID: "1", IGN: "Other"}, {DiscordID: "2", Name: "LB"}})
	if got["1"] != "Ash" || got["2"] != "LB" {
		t.Fatal(got)
	}
	ts := NewTombstone()
	if !IsTombstone(ts) || IsTombstone("123") || ts == NewTombstone() {
		t.Fatal(ts)
	}
	if mention(ts) != "(deleted player)" {
		t.Fatal(mention(ts))
	}
}

func fm(id int64, a, b, outcome string, rated bool, afterA, afterB float64) *Match {
	m := &Match{ID: id, A: a, B: b, Rated: rated, AfterA: afterA, AfterB: afterB}
	m.Report = Report{State: StateFinal, Outcome: outcome}
	return m
}

func TestHeadToHeadAndExtras(t *testing.T) {
	ms := []*Match{
		fm(1, "x", "y", sc(2, 1, 0), true, 1510, 1490),
		fm(2, "y", "x", sc(1, 1, 1), true, 1500, 1500),
		fm(3, "x", "z", sc(0, 2, 0), true, 1490, 1510),
		fm(4, "y", "x", sc(0, 3, 0), true, 1480, 1520),
		fm(5, "x", "y", ClaimDNF, false, 0, 0),
		fm(6, "x", "y", sc(1, 0, 0), true, 1530, 1470),
	}
	var xy []*Match
	for _, m := range ms {
		if m.B != "z" && m.A != "z" {
			xy = append(xy, m)
		}
	}
	h := HeadToHead(xy, "x")
	if h.Sessions != 5 || h.W != 3 || h.D != 1 || h.L != 0 {
		t.Fatalf("%+v", h)
	}
	x := Extras(ms, "x")
	if x.StreakKind != "W" || x.Streak != 2 || x.Best != 1530 || x.Rival != "y" || x.RivalSessions != 5 {
		t.Fatalf("%+v", x)
	}
	if s := ExtrasText(x, "Why"); !strings.Contains(s, "2 wins in a row") || !strings.Contains(s, "Best rating: 1530") || !strings.Contains(s, "Rival: Why") {
		t.Fatal(s)
	}
}

func TestExportCSV(t *testing.T) {
	rs := map[string]*PlayerRating{"2": {DiscordID: "2", Rating: 1499.6}, "1": {DiscordID: "1", Rating: 1500.4}}
	m := fm(7, "1", "2", sc(1, 0, 0), true, 1500, 1500)
	m.Report.FinalBy = "mod:999"
	r, s := ExportCSV(rs, []*Match{m})
	lines := strings.Split(strings.TrimSpace(string(r)), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "1,1500,") || !strings.HasPrefix(lines[2], "2,1500,") {
		t.Fatal(string(r))
	}
	if !strings.Contains(string(s), ",mod,") || strings.Contains(string(s), "999") {
		t.Fatal(string(s))
	}
}

func TestHelpAndSettingsText(t *testing.T) {
	h := ""
	for _, tp := range helpTopics {
		h += HelpTopic(nil, tp.Value)
	}
	for _, w := range []string{"/link", "/leaderboard", "/tournament", "/settings"} {
		if !strings.Contains(h, w) {
			t.Errorf("help lacks %s", w)
		}
	}
	if s, _ := SettingsCard(settingsView{User: "1", Hidden: true}); !strings.Contains(strings.ToLower(s), "hidden") { // batch 56: the card
		t.Error(s)
	}
}

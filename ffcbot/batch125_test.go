package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestModeTexts(t *testing.T) {
	m := &Match{A: "111", B: "222", SkipReason: SkipCasual, StartedAt: time.Now(), Report: Report{State: StateSkipped}}
	for saw, want := range map[string][2]string{
		"":            {"casual", "casual"},
		"3-1-0-0-0-0": {"casual · battles 3–1", "casual · battles 1–3"},
		"1-0-1-1-0-2": {"casual · battles 1–2, 1 draw · 1 without a sure winner", "casual · battles 2–1, 1 draw · 1 without a sure winner"},
		"0-0-0-0-1-0": {"casual · battles 1–0", "casual · battles 0–1"},
	} {
		m.ServerSaw = saw
		if a, b := CasualLine(m, "111"), CasualLine(m, "222"); a != want[0] || b != want[1] {
			t.Errorf("%q: %q / %q", saw, a, b)
		}
	}
	if CasualRecordLine(Score{}) != "" || CasualRecordLine(Score{5, 3, 1}) != "Casual battles: 5 won, 3 lost, 1 draw" {
		t.Error("record line")
	}
	// The card shows the choice only while the modes are on, in 5 rows at most.
	v := settingsView{User: "111", Games: []Profile{{ProfileID: 5, Name: "Nate"}}}
	if text, _ := SettingsCard(v); strings.Contains(text, "Matches:") {
		t.Error("shown while off")
	}
	v.Modes = true
	if text, comps := SettingsCard(v); !strings.Contains(text, "Matches: **Casual**") || len(comps) > 5 {
		t.Errorf("%d rows: %s", len(comps), text)
	}
}

func TestFeatureListModes(t *testing.T) {
	on, off := FeatureList(true), FeatureList(false)
	if off != FeatureListText || !strings.Contains(on, "**Ranked or Casual**") || strings.Contains(on, "post by themselves") || len([]rune(on)) > 4096 {
		t.Fatalf("%d characters: %s", len([]rune(on)), on)
	}
}

func modesBot(t *testing.T) (*Bot, *fakeDiscord, *fakeServer, *Store) {
	t.Helper()
	b, fd, fs, s := dbBot(t)
	if _, err := s.pool.Exec(context.Background(), `DELETE FROM member_modes`); err != nil {
		t.Fatal(err)
	}
	cfg := *b.cfg()
	cfg.RatingModes = true
	b.cfgp.Store(&cfg)
	return b, fd, fs, s
}

func modeBattle(id int64, at time.Time) ServerBattle {
	return ServerBattle{ID: id, HostPID: 5, GuestPID: 6, HostDiscord: "111", GuestDiscord: "222", HostName: "Nate", GuestName: "Tyra", MType: 3,
		StartedAt: at, EndedAt: at.Add(20 * time.Minute), DurationS: 1200}
}

// A match counts only if both were Ranked when it started, whatever they pressed during or after it.
func TestRatingModesPostgres(t *testing.T) {
	b, fd, _, s := modesBot(t)
	ctx := context.Background()
	at := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
	set := func(id string, ranked bool, d time.Duration) {
		t.Helper()
		if err := s.SetMode(ctx, id, ranked, at.Add(d)); err != nil {
			t.Fatal(err)
		}
	}
	record := func(id int64, d time.Duration) *Match {
		t.Helper()
		fd.take()
		if err := b.recordBattle(ctx, modeBattle(id, at.Add(d))); err != nil {
			t.Fatal(err)
		}
		m, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	casual := func(m *Match) bool { return m.Report.State == StateSkipped && m.SkipReason == SkipCasual }

	if m := record(1, 0); !casual(m) || strings.Contains(sentText(fd.take()), "POST /api/v9/channels") {
		t.Fatalf("nobody chose: %+v", m)
	}
	set("111", true, time.Minute)
	if m := record(2, 2*time.Minute); !casual(m) {
		t.Fatal("only one is Ranked")
	}
	set("222", true, 10*time.Minute)
	if m := record(3, 9*time.Minute); !casual(m) {
		t.Fatal("chosen after the start")
	}
	if m := record(4, 11*time.Minute); m.Report.State != StatePending {
		t.Fatalf("both Ranked: %+v", m.Report)
	}
	// Leaving during the match, and even coming back, doesn't change it.
	set("222", false, 21*time.Minute)
	set("222", true, 22*time.Minute)
	if m := record(5, 20*time.Minute); m.Report.State != StatePending {
		t.Fatal("left during the match")
	}
	if m := record(6, 21*time.Minute); !casual(m) {
		t.Fatal("Casual at the start")
	}
	// Off: every match counts, as before.
	cfg := *b.cfg()
	cfg.RatingModes = false
	b.cfgp.Store(&cfg)
	if m := record(7, 0); m.Report.State != StatePending {
		t.Fatal("switched off")
	}
	if n, err := s.ShortMatchesSince(ctx, "111", at.Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("casual matches counted as short ones: %d %v", n, err)
	}
}

// Casual matches are in the match list with what the server saw, and in the record by sure results only.
func TestCasualHistoryPostgres(t *testing.T) {
	b, _, _, s := modesBot(t)
	ctx := context.Background()
	at := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
	if err := b.recordBattle(ctx, modeBattle(1, at)); err != nil {
		t.Fatal(err)
	}
	m, _ := s.Match(ctx, 1)
	w := func(p uint32) *uint32 { return &p }
	for k, g := range []ServerGame{{WinnerPID: w(5), EndType: "ko"}, {WinnerPID: w(5), EndType: "ko"}, {WinnerPID: w(6), EndType: "ko"}, {WinnerPID: w(6), EndType: "giveup"}} {
		g.Seq, g.Idx, g.RecordFile, g.HostPID, g.GuestPID, g.SimOK, g.ComputedAt = int64(k+1), k+1, "r1", 5, 6, true, at
		if _, err := s.SaveServerGame(ctx, m, g); err != nil {
			t.Fatal(err)
		}
	}
	for who, want := range map[string][2]string{"111": {"Casual battles: 2 won, 2 lost", "casual · battles 2–2"},
		"222": {"Casual battles: 2 won, 2 lost", "casual · battles 2–2"}} {
		if text, _ := b.historyBlock(ctx, testMain, who); !strings.Contains(text, want[0]) || !strings.Contains(text, want[1]) {
			t.Errorf("%s: %s", who, text)
		}
	}
	if fs, err := s.FinalMatches(ctx); err != nil || len(fs) != 0 {
		t.Fatalf("a casual match is final: %v %v", fs, err)
	}
}

// The button: saves the choice, says from when it counts, and changes the Ranked role; a role problem doesn't undo it.
func TestModeButtonPostgres(t *testing.T) {
	b, fd, _, s := modesBot(t)
	ctx := context.Background()
	press := func(act string) string {
		t.Helper()
		fd.take()
		b.onInteraction(b.s, button(testMain, member("111"), settingsID(act, "111")))
		return sentText(fd.take())
	}
	out := press("ranked")
	if r, _ := s.RankedAt(ctx, "111", b.now()); !r || !strings.Contains(out, "It counts from your next match") || !strings.Contains(out, "Matches: **Ranked**") ||
		!strings.Contains(out, "POST /api/v9/guilds/main/roles") || !strings.Contains(out, "PUT /api/v9/guilds/main/members/111/roles/1") {
		t.Fatal(out)
	}
	out = press("casual")
	if r, _ := s.RankedAt(ctx, "111", b.now()); r || !strings.Contains(out, "Matches: **Casual**") {
		t.Fatal(out)
	}
	// Somebody else's card.
	b.onInteraction(b.s, button(testMain, member("222"), settingsID("ranked", "111")))
	if r, _ := s.RankedAt(ctx, "222", b.now()); r {
		t.Fatal("pressed on another player's card")
	}
	// A transfer moves the choices, /forget-me deletes them.
	count := func(id string) (n int) {
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM member_modes WHERE discord_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := s.RewriteMember(ctx, "111", "333", false); err != nil || count("111") != 0 || count("333") != 2 {
		t.Fatalf("transfer: %v, %d and %d", err, count("111"), count("333"))
	}
	if err := s.RewriteMember(ctx, "333", NewTombstone(), true); err != nil || count("333") != 0 {
		t.Fatalf("forget: %v, %d", err, count("333"))
	}
	// Off: an old card's button does nothing.
	cfg := *b.cfg()
	cfg.RatingModes = false
	b.cfgp.Store(&cfg)
	press("ranked")
	if count("111") != 0 {
		t.Fatal("saved while off")
	}
}

// A set of a running tournament counts whatever the players chose.
func TestRatingModesTournamentPostgres(t *testing.T) {
	b, _, _, s := modesBot(t)
	ctx := context.Background()
	at := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
	tr := &Tournament{GuildID: testMain, Name: "Cup", State: TStateRunning, Format: FormatSwiss, BestOf: 3}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	tr.State = TStateRunning // a new one starts with sign-ups
	if err := s.SaveTournamentAndTMatches(ctx, tr, []*TMatch{{Key: 0, Round: 1, A: "222", B: "111", State: TMPlayable, PlayableAt: at}}); err != nil {
		t.Fatal(err)
	}
	for start, want := range map[time.Duration]bool{-time.Minute: false, time.Minute: true} { // before and after the set opened
		m := NewMatch(modeBattle(1, at.Add(start)))
		if set, err := b.inTournamentSet(ctx, m); err != nil || set != want {
			t.Errorf("%v: %v %v", start, set, err)
		}
		if c, err := b.isCasual(ctx, m); err != nil || c == want {
			t.Errorf("%v: casual %v %v", start, c, err)
		}
	}
}

package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// v2 columns and functions on a live (THROWAWAY) Postgres: FFCBOT_TEST_PG.
func TestStoreV2Postgres(t *testing.T) {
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
	for _, tb := range []string{"tournament_matches", "tournament_players", "tournaments", "guild_settings", "posts", "matches",
		"ratings", "member_settings", "season_results", "member_ranks", "member_levels"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(id int64, a, b string, at time.Time) *Match {
		m := &Match{ID: id, A: a, B: b, APID: 1, BPID: 2, MType: 3, StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
		m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
		return m
	}
	// posted / skip_reason.
	skip := mk(1, "x", "y", t0)
	skip.Report.State, skip.SkipReason = StateSkipped, "banned"
	if _, err := s.InsertMatch(ctx, skip); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertMatch(ctx, mk(2, "x", "y", t0.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	m1, _ := s.Match(ctx, 1)
	if !m1.Posted || m1.SkipReason != "banned" {
		t.Fatalf("skipped rows count as posted: %+v", m1)
	}
	un, err := s.UnpostedMatches(ctx, t0.Add(-time.Hour))
	if err != nil || len(un) != 1 || un[0].ID != 2 {
		t.Fatal(un, err)
	}
	m2 := un[0]
	m2.Posted, m2.Reminder, m2.ReminderNamed, m2.ModqReminded = true, ReminderWindow, false, true
	if err := s.SetMatchFlags(ctx, m2); err != nil {
		t.Fatal(err)
	}
	back, _ := s.Match(ctx, 2)
	if !back.Posted || back.Reminder != ReminderWindow || back.ReminderNamed || !back.ModqReminded {
		t.Fatalf("%+v", back)
	}
	// Dispute bookkeeping.
	back.Report.Answer(ClaimA, "s1-0-0", t0.Add(2*time.Hour))
	back.Report.Answer(ClaimB, "s0-1-0", t0.Add(3*time.Hour))
	// Batch 16: the mismatch is stored with its confirm flags, then disputed by Send to mods.
	if err := s.SaveReport(ctx, back); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Match(ctx, 2); got.Report.State != StateWaiting || got.Report.ConfirmA || !got.Report.ConfirmB {
		t.Fatalf("%+v", got.Report)
	}
	back.Report.Escalate(ClaimB, t0.Add(3*time.Hour))
	if err := s.SaveReport(ctx, back); err != nil {
		t.Fatal(err)
	}
	ds, err := s.DisputedMatches(ctx)
	if err != nil || len(ds) != 1 || !ds[0].Report.DisputedAt.Equal(t0.Add(3*time.Hour)) {
		t.Fatal(ds, err)
	}
	// Modded auto-final + window.
	m3 := mk(3, "x", "z", t0.Add(2*time.Hour))
	_, _ = s.InsertMatch(ctx, m3)
	m3.Report.AutoFinal("s2-0-0", t0.Add(3*time.Hour))
	_ = s.SaveReport(ctx, m3)
	aw, err := s.AutoWindowOpen(ctx)
	if err != nil || len(aw) != 1 || aw[0].ID != 3 {
		t.Fatal(aw, err)
	}
	// Replay freezes.
	if need, _ := s.NeedsReplay(ctx); !need {
		t.Fatal("unfrozen final")
	}
	finals, _ := s.FinalMatches(ctx)
	var in []RatedInput
	for _, f := range finals {
		in = append(in, RatedInput{ID: f.ID, A: f.A, B: f.B, Outcome: f.Report.Outcome, StartedAt: f.StartedAt})
	}
	p, d := Replay(in)
	if _, err := s.SaveReplay(ctx, p, d, finals); err != nil {
		t.Fatal(err)
	}
	if need, _ := s.NeedsReplay(ctx); need {
		t.Fatal("frozen after replay")
	}
	if f, _ := s.Match(ctx, 3); !f.Frozen || !f.Rated {
		t.Fatalf("%+v", f)
	}
	// Manual ids are negative and decreasing.
	id, err := s.NextManualID(ctx)
	if err != nil || id != -1 {
		t.Fatal(id, err)
	}
	_, _ = s.InsertMatch(ctx, mk(id, "x", "y", t0.Add(4*time.Hour)))
	if id2, _ := s.NextManualID(ctx); id2 != -2 {
		t.Fatal(id2)
	}
	// Settings.
	if st, err := s.Settings(ctx, "x"); err != nil || st.HideBoard || !st.Reminders {
		t.Fatal(st, err)
	}
	_ = s.SetSettings(ctx, "x", MemberSettings{HideBoard: true})
	if h, _ := s.HiddenFromBoard(ctx); !h["x"] || len(h) != 1 {
		t.Fatal(h)
	}
	// Between / FinalOf.
	if bs, _ := s.Between(ctx, "z", "x"); len(bs) != 1 || bs[0].ID != 3 {
		t.Fatal(bs)
	}
	// Transfer x -> w: sessions, settings, season results move.
	_ = s.SaveSeasonResults(ctx, 1, []SeasonResult{{DiscordID: "x", XP: 100, Rank: 2}})
	tr := &Tournament{GuildID: "g1", Name: "Cup", Format: FormatSwiss, BestOf: 1, CreatedBy: "x", CheckInMinutes: 30}
	if err := s.CreateTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	_, _ = s.AddPlayer(ctx, tr.ID, "x", 1500)
	_, _ = s.AddPlayer(ctx, tr.ID, "w", 1500) // both in one tournament: w's row is kept
	if err := s.RewriteMember(ctx, "x", "w", false); err != nil {
		t.Fatal(err)
	}
	if fo, _ := s.FinalOf(ctx, "x"); len(fo) != 0 {
		t.Fatal("x left behind", fo)
	}
	if fo, _ := s.FinalOf(ctx, "w"); len(fo) != 1 {
		t.Fatal(fo)
	}
	if h, _ := s.HiddenFromBoard(ctx); !h["w"] || h["x"] {
		t.Fatal(h)
	}
	if rs, _ := s.SeasonResultsOf(ctx, "w"); len(rs) != 1 || rs[0].XP != 100 {
		t.Fatal(rs)
	}
	if ps, _ := s.Players(ctx, tr.ID); len(ps) != 1 || ps[0].ID != "w" {
		t.Fatal(ps)
	}
	// Forget w.
	ts := NewTombstone()
	if err := s.RewriteMember(ctx, "w", ts, true); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.HiddenFromBoard(ctx); len(h) != 0 {
		t.Fatal(h)
	}
	if rs, _ := s.SeasonResultsOf(ctx, ts); len(rs) != 0 {
		t.Fatal("season results are deleted on forget", rs)
	}
	if bs, _ := s.Between(ctx, ts, "z"); len(bs) != 1 {
		t.Fatal(bs)
	}
	// Tournament v2 columns: check-in, reminders, hash, tie flag; log channel.
	tr.State, tr.CheckInEnds, tr.CheckInChannel, tr.CheckInMsg = TStateCheckIn, t0.Add(time.Hour), "c", "m"
	if err := s.SaveTournament(ctx, tr); err != nil {
		t.Fatal(err)
	}
	ci, err := s.CheckInTournaments(ctx)
	if err != nil || len(ci) != 1 || ci[0].CheckInMinutes != 30 || !ci[0].CheckInEnds.Equal(t0.Add(time.Hour)) || ci[0].CheckInMsg != "m" {
		t.Fatal(ci, err)
	}
	if a, _ := s.ActiveTournament(ctx, "g1"); a == nil || a.ID != tr.ID {
		t.Fatal("check-in counts as active")
	}
	ps, _ := s.Players(ctx, tr.ID)
	ps[0].CheckedIn = true
	_ = s.SavePlayers(ctx, tr.ID, ps)
	if ps, _ := s.Players(ctx, tr.ID); !ps[0].CheckedIn {
		t.Fatal("checked_in")
	}
	ms := []*TMatch{{Key: 0, Bracket: BracketSwiss, Round: 1, A: ts, B: "z", State: TMPlayable, RemindHalf: true, RemindHour: true,
		MsgHash: "abc", TieFlagged: true}}
	_ = s.SaveTMatches(ctx, tr.ID, ms)
	if bm, _ := s.TMatches(ctx, tr.ID); len(bm) != 1 || !bm[0].RemindHalf || !bm[0].RemindHour || bm[0].MsgHash != "abc" || !bm[0].TieFlagged {
		t.Fatal(bm)
	}
	_ = s.SetMatchTournament(ctx, 3, tr.ID, 0, false)
	if ss, _ := s.SetSessions(ctx, tr.ID, 0); len(ss) != 1 || ss[0].ID != 3 {
		t.Fatal(ss)
	}
	if err := s.SetGuildChannels(ctx, GuildSettings{GuildID: "g1", LogChannel: "123"}, "mod"); err != nil {
		t.Fatal(err)
	}
	if gs, _ := s.AllGuildSettings(ctx); gs["g1"].LogChannel != "123" {
		t.Fatal(gs)
	}
}

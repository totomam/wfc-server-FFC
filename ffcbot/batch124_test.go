package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestServerSaw(t *testing.T) {
	for _, s := range []ServerSaw{{Score: Score{3, 2, 0}}, {Score: Score{0, 0, 1}, Unclear: 2}, {Unclear: 1}} {
		if got, ok := ParseServerSaw(s.String()); !ok || got != s {
			t.Errorf("%+v: %q %+v %v", s, s.String(), got, ok)
		}
	}
	for _, v := range []string{"", "1-2", "1-2-3-4-5-x", "-1-0-0-0-0-0", "1-2-3-4-5"} {
		if _, ok := ParseServerSaw(v); ok {
			t.Errorf("%q parsed", v)
		}
	}
	if (ServerSaw{}).String() != "" {
		t.Error("nothing seen must be empty")
	}
	m := &Match{A: "111", B: "222"}
	for saw, want := range map[string]string{
		"":            "",
		"3-2-0-0-0-0": "\n• The game server saw <@111> 3–2 <@222>",
		"1-0-0-0-2-0": "\n• The game server saw <@111> 3–0 <@222>",
		"0-0-0-0-0-1": "\n• The game server saw <@111> 0–1 <@222>", // from before batch 198: a give-up
		"0-0-0-0-0-0": "\n• The game server saw no battle",
		"1-0-1-1-0-0": "\n• The game server saw <@111> 1–0 <@222>, 1 draw, and 1 battle without a clear result",
		"0-0-0-2-0-0": "\n• The game server saw 2 battles without a clear result",
	} {
		m.ServerSaw = saw
		if got := ServerSawLine(m); got != want {
			t.Errorf("%q: %q, want %q", saw, got, want)
		}
	}
	for _, c := range [][3]string{
		{"s3-2-0", "3-2-0-0-0-0", "agree"}, {"s2-3-0", "3-2-0-0-0-0", "differ"}, {"s3-1-0", "3-2-0-0-0-0", "differ"},
		{"s3-2-0", "3-2-0-1-0-0", ""}, {"s3-2-0", "2-2-0-0-1-0", "agree"}, {"s3-2-0", "3-2-0-0-0-1", "differ"}, {ClaimDNF, "0-0-0-0-0-0", ""}, {"s3-2-0", "", ""},
		{ClaimDNF, "3-2-0-0-0-0", ""}, {"", "3-2-0-0-0-0", ""},
	} {
		if got := CompareServer(c[0], c[1]); got != c[2] {
			t.Errorf("%v: %q", c, got)
		}
	}
}

func TestGameSide(t *testing.T) {
	m := &Match{APID: 5, BPID: 6}
	w := func(p uint32) *uint32 { return &p }
	for _, c := range []struct {
		g    ServerGame
		side string
		same bool
		ok   bool
	}{
		{ServerGame{HostPID: 5, GuestPID: 6, WinnerPID: w(5), EndType: "ko", SimOK: true}, "a", true, true},
		{ServerGame{HostPID: 6, GuestPID: 5, WinnerPID: w(6), EndType: "giveup", SimOK: true}, "b", false, true},
		{ServerGame{HostPID: 5, GuestPID: 6, WinnerPID: w(6), EndType: "quit", SimOK: true}, "b", true, true},
		{ServerGame{HostPID: 5, GuestPID: 6, EndType: "ko", Flags: []string{"draw"}, SimOK: true}, "d", true, true},
		{ServerGame{HostPID: 5, GuestPID: 6, EndType: "ko", Flags: []string{"side_unknown"}, SimOK: true}, "", true, true},
		{ServerGame{HostPID: 5, GuestPID: 6, EndType: "incomplete", SimOK: true}, "", true, true},
		{ServerGame{HostPID: 5, GuestPID: 6, WinnerPID: w(5), EndType: "ko"}, "", true, true}, // the replay had trouble
		{ServerGame{HostPID: 5, GuestPID: 7, WinnerPID: w(5), EndType: "ko", SimOK: true}, "", false, false},
	} {
		if side, same, ok := gameSide(m, c.g); side != c.side || same != c.same || ok != c.ok {
			t.Errorf("%+v: %q %v %v", c.g, side, same, ok)
		}
	}
}

// serverResultsBot: the test bot with three matches of the players 111 (profile 5) and 222 (6): 9001 disputed, 9002 final
// 2-0, 9003 open; and a server whose results the test sets.
func serverResultsBot(t *testing.T) (b *Bot, fd *fakeDiscord, s *Store, serve func(rs ...string), now *time.Time) {
	t.Helper()
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	clock := time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return clock }
	at := clock.Add(-2 * time.Hour)
	for id, state := range map[int64]string{9001: StateDisputed, 9002: StateFinal, 9003: StatePending} {
		m := &Match{ID: id, A: "111", B: "222", APID: 5, BPID: 6, MType: 3, StartedAt: at, EndedAt: at.Add(30 * time.Minute), DurationS: 1800}
		if _, err := s.InsertMatch(ctx, m); err != nil {
			t.Fatal(err)
		}
		m.Report = Report{State: state, CreatedAt: at}
		switch state {
		case StateDisputed:
			m.Report.ClaimA, m.Report.ClaimB, m.Report.DisputedAt = "s3-1-0", "s1-3-0", at
		case StateFinal:
			m.Report.ClaimA, m.Report.ClaimB, m.Report.Outcome, m.Report.FinalAt, m.Report.FinalBy = "s2-0-0", "s2-0-0", "s2-0-0", at, "both"
		}
		if err := s.SaveReport(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddPost(ctx, Post{MatchID: 9001, GuildID: testMain, Kind: "modq", ChannelID: "77", MessageID: "88"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(ctx, serverResultsCursor, "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM bot_events`); err != nil {
		t.Fatal(err)
	}
	fs.answers["/api/ffc/bot/battles"] = answer(200, `{"battles":[]}`)
	serve = func(rs ...string) {
		body := `{"results":[` + strings.Join(rs, ",") + `],"next_after":0}`
		if rs == nil {
			body = "" // a broken answer
		}
		fs.answers["/api/ffc/bot/battle_results"] = answer(map[bool]int{true: 500, false: 200}[rs == nil], body)
	}
	finalsMode(b, ServerFinalsOff) // the answers and the comparison; the tests of batch 177 and 198 switch it on
	fd.take()
	return b, fd, s, serve, &clock
}

// result is one row of the server's answer, stored by the server at computed ("15:04"); winner 0 = none.
func result(seq, session int64, idx, host, guest, winner int, end, computed string) string {
	w, flags := "null", "[]"
	if winner != 0 {
		w = fmt.Sprint(winner)
	}
	if end == "giveup" {
		flags = `["winner_guess"]`
	}
	return fmt.Sprintf(`{"seq":%d,"session_id":%d,"idx":%d,"record_file":"r%d","host_pid":%d,"guest_pid":%d,"started_at":"2026-12-23T01:00:00Z",
		"team_host":{"rows":[1,2,3]},"team_guest":{"rows":[4,5,6]},"winner_pid":%s,"end_type":%q,"turns":9,"kos":[3,1],"flags":%s,"sim_ok":true,
		"computed_at":"2026-12-23T%s:00Z"}`, seq, session, idx, session, host, guest, w, end, flags, computed)
}

func counts(t *testing.T, s *Store) [2]int {
	t.Helper()
	n, err := s.EventCounts(context.Background(), time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return [2]int{n[EventServerAgree], n[EventServerDiffer]}
}

// The whole way against the throwaway database: results are copied for the bot's matches only, a repeated or changed result
// updates the sum, the disagreement post shows it once, with guesses apart, and each final score is counted once.
func TestServerResultsPostgres(t *testing.T) {
	b, fd, s, serve, _ := serverResultsBot(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cursor := func(want string) {
		t.Helper()
		if c, _ := s.Meta(ctx, serverResultsCursor); c != want {
			t.Fatalf("cursor %q, want %q", c, want)
		}
	}
	noSession := strings.Replace(result(1, 1, 1, 5, 6, 5, "ko", "02:15"), `"session_id":1`, `"session_id":null`, 1)
	serve(noSession, result(2, 9001, 1, 5, 6, 5, "ko", "02:15"), result(3, 9001, 2, 5, 6, 6, "giveup", "02:15"), result(4, 9001, 3, 6, 5, 5, "ko", "02:15"),
		result(5, 8000, 1, 5, 6, 5, "ko", "02:15"), // a session that isn't the bot's
		result(6, 9002, 1, 5, 6, 5, "ko", "02:15"), result(7, 9002, 2, 5, 6, 5, "ko", "02:15"))
	b.pollServerResults()
	cursor("1") // no battle poll yet: the matches may be missing (the first result has no session)
	b.pollBattles()
	b.pollServerResults()
	cursor("7")

	m, err := s.Match(ctx, 9001)
	must(err)
	if m.ServerSaw != "2-1-0-0-0-0" {
		t.Fatalf("saw %q", m.ServerSaw)
	}
	out := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(sentText(fd.take()))
	if strings.Count(out, "The game server saw <@111> 2–1 <@222>") != 1 || strings.Count(out, "PATCH") != 1 {
		t.Fatalf("disagreement post: %s", out)
	}
	var games int
	var ta, tb []int32
	must(s.pool.QueryRow(ctx, `SELECT count(*) FROM server_games`).Scan(&games))
	must(s.pool.QueryRow(ctx, `SELECT team_a, team_b FROM server_games WHERE record_file = 'r9001' AND idx = 3`).Scan(&ta, &tb))
	if games != 5 || ta[0] != 4 || tb[0] != 1 { // A was the guest in battle 3
		t.Fatalf("%d games, teams %v %v", games, ta, tb)
	}
	if n := counts(t, s); n != [2]int{1, 0} {
		t.Fatalf("counts %v", n)
	}

	// The same results again change nothing and count nothing.
	must(s.SetMeta(ctx, serverResultsCursor, "0"))
	b.pollServerResults()
	if out := sentText(fd.take()); strings.Contains(out, "PATCH") {
		t.Fatal("edited again without a change")
	}
	if n := counts(t, s); n != [2]int{1, 0} {
		t.Fatalf("counted again: %v", n)
	}
	// A battle that was replayed again with another winner: the final score differs now, and stays as it is.
	serve(result(9, 9002, 2, 5, 6, 6, "ko", "02:30"))
	b.pollServerResults()
	if n := counts(t, s); n != [2]int{1, 1} {
		t.Fatalf("after the change: %v", n)
	}
	if m, _ := s.Match(ctx, 9002); m.Report.Outcome != "s2-0-0" || m.Report.State != StateFinal {
		t.Fatalf("the result was changed: %+v", m.Report)
	}
	serve() // the game server fails: nothing moves
	b.pollServerResults()
	cursor("9")
	// Deleting a match deletes its copy.
	_, err = s.pool.Exec(ctx, `DELETE FROM matches WHERE id = 9001`)
	must(err)
	must(s.pool.QueryRow(ctx, `SELECT count(*) FROM server_games WHERE match_id = 9001`).Scan(&games))
	if games != 0 {
		t.Fatalf("%d left", games)
	}
}

// Batch 198: a give-up counts like a knockout.
func TestServerResultsGiveUpCountedPostgres(t *testing.T) {
	b, _, s, serve, _ := serverResultsBot(t)
	b.pollBattles()
	serve(result(1, 9002, 1, 5, 6, 5, "ko", "02:15"), result(2, 9002, 2, 5, 6, 6, "giveup", "02:15"))
	b.pollServerResults()
	if n := counts(t, s); n != [2]int{0, 1} {
		t.Fatalf("counts %v", n)
	}
}

// Review of v1, 2: a match whose battles arrive in two polls is compared once, when it is complete, and never after a
// poll that stopped early.
func TestServerResultsHalfReadPostgres(t *testing.T) {
	b, _, s, serve, now := serverResultsBot(t)
	b.pollBattles()
	*now = time.Date(2026, 12, 23, 3, 2, 0, 0, time.UTC)
	b.pollBattles()
	serve(result(1, 9002, 1, 5, 6, 5, "ko", "03:00"))
	b.pollServerResults()
	if n := counts(t, s); n != [2]int{} {
		t.Fatalf("compared after battle 1: %v", n)
	}
	*now = now.Add(2 * time.Minute)
	b.pollBattles()
	serve(result(2, 9002, 2, 5, 6, 5, "ko", "03:01"))
	b.pollServerResults()
	if n := counts(t, s); n != [2]int{} {
		t.Fatalf("compared too early: %v", n)
	}
	*now = now.Add(5 * time.Minute)
	serve() // an error: not a clean run
	b.pollServerResults()
	if n := counts(t, s); n != [2]int{} {
		t.Fatalf("compared after an error: %v", n)
	}
	serve([]string{}...) // nothing new
	b.pollServerResults()
	b.pollServerResults()
	if n := counts(t, s); n != [2]int{1, 0} {
		t.Fatalf("complete: %v", n)
	}
}

// Review of v1, 3: a session the battle poll never returns (Battle with Anyone, here 9999) doesn't hold up the results
// behind it; a result made after the last complete battle poll waits for the next one.
func TestServerResultsNoStuckQueuePostgres(t *testing.T) {
	b, _, s, serve, now := serverResultsBot(t)
	ctx := context.Background()
	b.pollBattles() // 03:00
	serve(result(1, 9999, 1, 5, 6, 5, "ko", "02:59"), result(2, 9001, 1, 5, 6, 5, "ko", "02:59"), result(3, 9003, 1, 5, 6, 5, "ko", "03:00"))
	b.pollServerResults()
	if c, _ := s.Meta(ctx, serverResultsCursor); c != "2" {
		t.Fatalf("cursor %q", c)
	}
	*now = now.Add(10 * time.Second)
	b.pollBattles()
	b.pollServerResults()
	if m, _ := s.Match(ctx, 9003); m.ServerSaw != "1-0-0-0-0-0" {
		t.Fatalf("saw %q", m.ServerSaw)
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// ---------------------------------------------------------------- /error

func TestErrorLookup(t *testing.T) {
	for _, tc := range []struct {
		typed, code, want string
	}{
		{"60000", "60000", restorePage},
		{"060000", "60000", "old friend code"}, // batch 27: the owner's restore steps
		{"60123", "60123", restorePage},
		{"20110", "20110", "still on auto"}, // batch 27
		{"20102", "20102", "Recheck the DNS"},
		{"20500", "20500", "DNS"},
		{"23502", "23502", "Usually DNS too"},
		{"23400", "23400", "read the directions carefully"},
		{"24100", "24100", "busy"},
		{"51100", "51100", "open or WEP network"},
		{"51330", "51330", "open or WEP network"},
		{"52102", "52102", "Recheck the DNS, then your router"},
		{"52010", "52010", "Recheck the DNS, then your router"}, {"57123", "57123", "open or WEP network"},
		{"80430", "80430", "same home Wi-Fi"},
		{"86420", "86420", "retried several times"},
		{"86123", "86123", "NAT negotiation"},
		{"84100", "84100", "Matchmaking problem"},
		{"31010", "31010", "haven't confirmed"},
		{"32002", "32002", "haven't confirmed"},
		{"003-2002", "003-2002", "the big button, not Nintendo DS Connections"},
		{" 86 420 ", "86420", "retried"},
	} {
		code, e, ok := LookupError(tc.typed)
		if !ok || code != tc.code || !strings.Contains(e.Title+" "+e.Fix, tc.want) {
			t.Errorf("%q: %v %q %+v", tc.typed, ok, code, e)
		}
	}
	for _, bad := range []string{"", "abc", "12345", "99999", "123456789"} {
		if _, _, ok := LookupError(bad); ok {
			t.Errorf("%q matched", bad)
		}
	}
}

func TestErrorTableSane(t *testing.T) {
	for k, e := range ErrorTable {
		if e.From > e.To || e.Title == "" || e.Fix == "" || e.Src == "" {
			t.Fatalf("row %d: %+v", k, e)
		}
		// Two overlapping rows must differ in width, so the narrowest one is well defined.
		for j, o := range ErrorTable[k+1:] {
			if e.From <= o.To && o.From <= e.To && e.To-e.From == o.To-o.From {
				t.Fatalf("rows %d and %d overlap with the same width", k, k+1+j)
			}
		}
		if strings.Contains(e.Fix, "@") {
			t.Fatalf("row %d could mention someone", k)
		}
	}
}

func TestErrorText(t *testing.T) {
	if s := ErrorText("20110", "66.42.113.101"); !strings.Contains(s, "`066.042.113.101`") || !strings.Contains(s, "Primary and Secondary") {
		t.Fatal(s)
	}
	if s := ErrorText("20110", ""); !strings.Contains(s, "`066.042.113.101`") || strings.Contains(s, "ask a mod") { // batch 27: the owner's DNS
		t.Fatal(s)
	}
	if s := ErrorText("60000", "1.2.3.4"); strings.Contains(s, "1.2.3.4") {
		t.Fatal("60000 is not a DNS problem:", s)
	}
	if s := ErrorText("12345", ""); !strings.Contains(s, "Error 12345") || !strings.Contains(s, discordInvite) {
		t.Fatal(s)
	}
	if s := ErrorText("<@1> **x**", ""); strings.Contains(s, "<@1>") || !strings.Contains(s, discordInvite) {
		t.Fatal(s)
	}
	if s := ErrorText("31010", ""); !strings.Contains(s, "not confirmed") {
		t.Fatal(s)
	}
}

// publicAnswer: the one interaction answer must be public (no ephemeral flag) and allow no mentions.
func publicAnswer(t *testing.T, calls []discordCall) string {
	t.Helper()
	if len(calls) == 2 && strings.HasPrefix(calls[0].Path, "/api/v9/interactions/") && calls[1].Method == "PATCH" &&
		strings.HasSuffix(calls[1].Path, "/messages/@original") {
		return publicDeferredAnswer(t, calls)
	}
	if len(calls) != 1 || !strings.HasPrefix(calls[0].Path, "/api/v9/interactions/") {
		t.Fatalf("calls: %s", sentText(calls))
	}
	var resp struct {
		Type discordgo.InteractionResponseType `json:"type"`
		Data struct {
			Content         string                            `json:"content"`
			Flags           discordgo.MessageFlags            `json:"flags"`
			AllowedMentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(calls[0].Body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Type != discordgo.InteractionResponseChannelMessageWithSource || resp.Data.Flags&discordgo.MessageFlagsEphemeral != 0 ||
		resp.Data.AllowedMentions == nil || len(resp.Data.AllowedMentions.Parse) != 0 {
		t.Fatalf("not a public no-ping answer: %s", calls[0].Body)
	}
	return resp.Data.Content
}

// publicDeferredAnswer: a public defer, then the answer as the edit of it (batch 51: /error and /help error), with
// no pings.
func publicDeferredAnswer(t *testing.T, calls []discordCall) string {
	t.Helper()
	var d struct {
		Type discordgo.InteractionResponseType `json:"type"`
		Data struct {
			Flags discordgo.MessageFlags `json:"flags"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(calls[0].Body), &d); err != nil {
		t.Fatal(err)
	}
	if d.Type != discordgo.InteractionResponseDeferredChannelMessageWithSource || d.Data.Flags&discordgo.MessageFlagsEphemeral != 0 {
		t.Fatalf("not a public defer: %s", calls[0].Body)
	}
	var e struct {
		Content         string                            `json:"content"`
		AllowedMentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
	}
	if err := json.Unmarshal([]byte(calls[1].Body), &e); err != nil {
		t.Fatal(err)
	}
	if e.AllowedMentions == nil || len(e.AllowedMentions.Parse) != 0 {
		t.Fatalf("not a no-ping answer: %s", calls[1].Body)
	}
	return e.Content
}

func TestErrorAndDNSCommands(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	cfg := *b.cfg()
	cfg.DNSIP = "66.42.113.101"
	b.cfgp.Store(&cfg)
	b.cool.Reset()
	b.onInteraction(b.s, slash(testOff, member("1"), "error", strOpt("code", "60000")))
	if s := publicAnswer(t, fd.take()); !strings.Contains(s, DefaultRestoreURL) || strings.Contains(s, restorePage) {
		t.Fatal(s)
	}
	// Batch 16: restore_url replaces the restore page everywhere in the reply.
	cfg.RestoreURL = "https://ffc.example/restore"
	b.cfgp.Store(&cfg)
	b.cool.Reset()
	b.onInteraction(b.s, slash(testOff, member("1"), "error", strOpt("code", "60123")))
	if s := publicAnswer(t, fd.take()); !strings.Contains(s, "https://ffc.example/restore") || strings.Contains(s, DefaultRestoreURL) {
		t.Fatal(s)
	}
	cfg.RestoreURL = ""
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "dns"))
	if s := publicAnswer(t, fd.take()); !strings.Contains(s, "`066.042.113.101`") || !strings.Contains(s, "WEP") {
		t.Fatal(s)
	}
	cfg.DNSIP = ""
	b.cfgp.Store(&cfg)
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "dns"))
	if s := publicAnswer(t, fd.take()); !strings.Contains(s, "`066.042.113.101`") || strings.Contains(s, "ask a mod") { // batch 27: the owner's DNS
		t.Fatal(s)
	}
	found := map[string]bool{}
	for _, c := range commands {
		found[c.Name] = true
	}
	if found["error"] || found["dns"] || !found["help"] || helpCommand.Options[1].Name != "error" { // batch 29: /help error, /help connection
		t.Fatal("commands")
	}
}

func TestDNSText(t *testing.T) {
	s := DNSText("66.42.113.101") // batch 27: the owner's join instructions
	for _, want := range []string{"`066.042.113.101`", "Primary and Secondary DNS", "open or WEP", "DSi and 3DS can use normal WPA/WPA2", "Auto-obtain DNS: No",
		"Bonus Data: The original gifts are back."} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q: %s", want, s)
		}
	}
	if len([]rune(s)) > 2000 {
		t.Fatal("too long for one message")
	}
}

// ---------------------------------------------------------------- config

func TestConfigBatch14(t *testing.T) {
	dir := t.TempDir()
	base := `{"app_id":"100000000000000100","api_base":"http://127.0.0.1","database_url":"postgres:///x",
	"guilds":[{"guild_id":"100000000000000101","main":true}]%s}`
	p := filepath.Join(dir, "c.json")
	load := func(extra string) (*Config, error) {
		os.WriteFile(p, []byte(strings.Replace(base, "%s", extra, 1)), 0o600) //nolint:errcheck
		return LoadConfig(p)
	}
	c, err := load(``)
	if err != nil || c.DNSIP != "" || c.InactiveDays() != 30 || c.Watchdog() != 5*time.Minute || !c.Integrity.On() ||
		c.Integrity.Thresholds().PairSessions != 12 {
		t.Fatal(err, c)
	}
	c, err = load(`,"dns_ip":"66.42.113.101","leaderboard_inactive_days":14,
		"watchdog_minutes":7,"integrity_summary":{"enabled":false,"focus_pct":60}`)
	if err != nil || c.DNSIP != "66.42.113.101" || c.InactiveWindow() != 14*24*time.Hour || c.Watchdog() != 7*time.Minute || c.Integrity.On() ||
		c.Integrity.Thresholds().FocusPct != 60 {
		t.Fatal(err, c)
	}
	if c, err := load(`,"restore_url":"https://ffc.example/r"`); err != nil || c.Restore() != "https://ffc.example/r" {
		t.Fatal(err)
	}
	if c, err := load(``); err != nil || c.Restore() != DefaultRestoreURL {
		t.Fatal(err)
	}
	for _, bad := range []string{`,"restore_url":"ftp://x/y"`, `,"restore_url":"restore page"`, `,"dns_ip":"ffc.example"`, `,"dns_ip":"::1"`, `,"leaderboard_inactive_days":-1`, `,"watchdog_minutes":1`,
		`,"rating_decay":{"enabled":false}`, `,"integrity_summary":{"one_sided_pct":120}`, `,"unknown_key":1`} {
		if _, err := load(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

// ---------------------------------------------------------------- inactivity

func TestInactiveBoard(t *testing.T) {
	var in []RatedInput
	for i := 0; i < 5; i++ {
		in = append(in, m(int64(i+1), "x", "p"+string(rune('a'+i)), sc(1, 0, 0), t0.Add(-20*24*time.Hour+time.Duration(i)*time.Hour)))
		in[i].DurationS = 900 // batch 42: established = 5 opponents in 10+ min matches
	}
	players, _ := Replay(in)
	x := players["x"]
	if RankOf(BoardWindow(players, t0, 30*24*time.Hour), "x") != 1 || RankOf(BoardWindow(players, t0, 14*24*time.Hour), "x") != 0 {
		t.Fatal("window")
	}
	if Inactive(x, t0, 30*24*time.Hour) || !Inactive(x, t0, 14*24*time.Hour) || Inactive(&PlayerRating{}, t0, time.Hour) {
		t.Fatal("inactive")
	}
	if s := InactiveText(x, t0, 14*24*time.Hour); !strings.Contains(s, "14 days") {
		t.Fatal(s)
	}
	// Batch 16: no decay: a long gap changes nothing until the next session (a plain replay).
	back := append(append([]RatedInput{}, in...), m(99, "x", "z", sc(0, 0, 1), t0.Add(60*24*time.Hour)))
	a, _ := Replay(back[:5])
	c, _ := Replay(back)
	if math.Abs(a["x"].Rating-x.Rating) > 1e-9 || c["x"].Rating >= x.Rating || c["x"].Rating < x.Rating-KSettled {
		t.Fatal(a["x"].Rating, c["x"].Rating, x.Rating)
	}
}

func TestLeaderboardPageOf(t *testing.T) {
	board := []*PlayerRating{{DiscordID: "1", Rating: 1043, Wins: 5, Losses: 1, Draws: 2}}
	s := LeaderboardPageOf(board, map[string]string{"1": "Tyra"}, nil, 1, 20, "", 0, BoardView{Days: 14})
	// Batch 20: who appears is explained in /help Rating; the board points there.
	if strings.Contains(s, "Season") || !strings.Contains(s, HelpRef(HelpRating)) || !strings.Contains(s, "1. Tyra · 1043") {
		t.Fatal(s)
	}
	if s := LeaderboardPage(nil, nil, nil, 1, 20, "", 0); !strings.Contains(s, "No one on the board yet") || !strings.Contains(s, HelpRef(HelpRating)) {
		t.Fatal(s)
	}
	// Batch 16: the season rating is gone; the Elo is the single rating.
	for _, c := range commands {
		if c.Name == "leaderboard" {
			for _, o := range c.Options {
				if o.Name == "rating" {
					t.Fatal("/leaderboard still has a rating option")
				}
			}
		}
	}
}

// ---------------------------------------------------------------- integrity

func sess(id int64, a, b, outcome string, at time.Time, reportedAt time.Time) *Match {
	mt := &Match{ID: id, A: a, B: b, StartedAt: at}
	mt.Report.State, mt.Report.Outcome, mt.Report.FirstAt = StateFinal, outcome, reportedAt
	mt.Report.ClaimA, mt.Report.ClaimB = outcome, outcome
	return mt
}

func TestIntegrity(t *testing.T) {
	th := IntegritySummary{}.Thresholds()
	var ms []*Match
	id := int64(0)
	add := func(a, b, outcome string, at, rep time.Time) {
		id++
		ms = append(ms, sess(id, a, b, outcome, at, rep))
	}
	// a & b: 12 sessions, b wins 11 of 12 -> many sessions, one-sided, and both mostly against each other.
	for k := 0; k < 12; k++ {
		at := t0.Add(time.Duration(k) * 3 * time.Hour)
		out := sc(0, 2, 0)
		if k == 0 {
			out = sc(2, 0, 0)
		}
		add("a", "b", out, at, at.Add(time.Hour))
	}
	// c reports 6 sessions vs different players within 20 minutes -> burst; nobody over the pair thresholds.
	for k := 0; k < 6; k++ {
		at := t0.Add(time.Duration(k) * 24 * time.Hour)
		add("c", "p"+string(rune('a'+k)), sc(1, 0, 0), at, t0.Add(8*24*time.Hour+time.Duration(k)*4*time.Minute))
	}
	// skipped sessions and tombstones don't count
	sk := sess(999, "a", "b", "", t0, time.Time{})
	sk.Report.State = StateSkipped
	ms = append(ms, sk, sess(998, "a", tombstonePrefix+"x", sc(1, 0, 0), t0, t0))
	r := Integrity(ms, th)
	if r.Sessions != 18 || len(r.Pairs) != 1 || r.Pairs[0].N != 12 {
		t.Fatalf("pairs %+v", r)
	}
	if len(r.OneSided) != 1 || r.OneSided[0].A != "b" || r.OneSided[0].N != 11 || r.OneSided[0].Of != 12 {
		t.Fatalf("one-sided %+v", r.OneSided)
	}
	if len(r.Focus) != 2 || len(r.Bursts) != 1 || r.Bursts[0].A != "c" || r.Bursts[0].N != 6 {
		t.Fatalf("focus %+v bursts %+v", r.Focus, r.Bursts)
	}
	text := IntegrityText(r, th, t0, t0.Add(7*24*time.Hour))
	for _, want := range []string{"<@b> won 11 of 12 vs <@a>", "<@a> & <@b>: 12 matches", "<@c>: 6 matches", "for you to look at"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	if len([]rune(text)) > 1900 {
		t.Fatal("too long")
	}
	if s := IntegrityText(Integrity(nil, th), th, t0, t0); !strings.Contains(s, "Nothing unusual this week") {
		t.Fatal(s)
	}
	// Worst case still fits one mod-log message.
	var big IntegrityReport
	for k := 0; k < 40; k++ {
		row := IntegrityRow{A: "157926015891853321" + string(rune('0'+k%10)), B: "100000000000000101", N: 99, Of: 999}
		big.Pairs, big.OneSided, big.Focus, big.Bursts = append(big.Pairs, row), append(big.OneSided, row), append(big.Focus, row), append(big.Bursts, row)
		big.Disputes, big.LostDisputes = append(big.Disputes, row), append(big.LostDisputes, row) // batch 16
	}
	// Batch 16: six sections can be longer than one message: the post is split at line ends.
	s := IntegrityText(big, th, t0, t0)
	parts := SplitLines(s, 1900)
	if len(parts) < 2 || strings.Join(parts, "\n") != s || !strings.Contains(s, "and 35 more") {
		t.Fatal(len(parts), s)
	}
	for _, p := range parts {
		if len([]rune(p)) > 1900 {
			t.Fatal(len([]rune(p)))
		}
	}
}

func TestIntegritySchedule(t *testing.T) {
	c := &Config{}
	sched := c.integritySchedule()
	ny, _ := time.LoadLocation("America/New_York")
	if _, due := sched.Due(time.Date(2026, 12, 14, 13, 5, 0, 0, ny)); !due { // a Monday
		t.Fatal("default Monday 13:00 New York")
	}
	if _, due := sched.Due(time.Date(2026, 12, 15, 13, 5, 0, 0, ny)); due {
		t.Fatal("Tuesday")
	}
}

// ---------------------------------------------------------------- watchdog

func TestGatewayStale(t *testing.T) {
	start := t0
	limit := 5 * time.Minute
	for _, tc := range []struct {
		now, ack, ev time.Time
		stale        bool
	}{
		{t0.Add(4 * time.Minute), time.Time{}, time.Time{}, false}, // nothing yet, but the watchdog only just started
		{t0.Add(6 * time.Minute), time.Time{}, time.Time{}, true},
		{t0.Add(9 * time.Minute), t0.Add(5 * time.Minute), time.Time{}, false}, // a recent ACK
		{t0.Add(9 * time.Minute), time.Time{}, t0.Add(5 * time.Minute), false}, // a recent event
		{t0.Add(11 * time.Minute), t0.Add(5 * time.Minute), t0.Add(4 * time.Minute), true},
	} {
		if got, _ := GatewayStale(tc.now, start, tc.ack, tc.ev, limit); got != tc.stale {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestWatchdogExits(t *testing.T) {
	b, _, _ := restoreTestBot(t)
	now := t0
	b.now = func() time.Time { return now }
	code := -1
	b.wd.exit = func(c int) { code = c }
	b.s.LastHeartbeatAck = t0.Add(-time.Hour)
	b.onGatewayEvent(b.s, &discordgo.Event{})
	now = t0.Add(4 * time.Minute)
	if b.watchdogCheck(t0.Add(-time.Hour), 5*time.Minute) || code != -1 {
		t.Fatal("exited while events arrive")
	}
	now = t0.Add(6 * time.Minute)
	if !b.watchdogCheck(t0.Add(-time.Hour), 5*time.Minute) || code != 3 {
		t.Fatal("no exit after 5 silent minutes", code)
	}
}

// ---------------------------------------------------------------- live status

type memKV struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *memKV) Meta(_ context.Context, key string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.m[key], nil
}
func (k *memKV) SetMeta(_ context.Context, key, v string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[key] = v
	return nil
}

// goneDiscord: like fakeDiscord, but message edits answer 404 Unknown Message while gone is set.
type goneDiscord struct {
	fakeDiscord
	gone bool
}

func (g *goneDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := g.fakeDiscord.RoundTrip(r)
	if g.gone && r.Method == http.MethodPatch {
		resp.StatusCode = 404
		resp.Body = io.NopCloser(strings.NewReader(`{"message":"Unknown Message","code":10008}`))
	}
	return resp, err
}

func TestStatusTexts(t *testing.T) {
	st := ServerStatus{Online: 5, InBattle: 2, Rooms: 3, Commit: "9a1fda6abcdef", DB: true, UptimeS: 3*86400 + 4*3600 + 59}
	if p := PresenceText(st, nil); p != "5 online · 2 battling" {
		t.Fatal(p)
	}
	// Batch 43: players see online/offline and the counts; nothing about the database, uptime, version or rooms.
	raw, _ := json.Marshal(StatusEmbed(st, nil))
	for _, want := range []string{`"Online","value":"5"`, `"Battling","value":"2"`, "Game server: online"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %s: %s", want, raw)
		}
	}
	st.DB, st.Partial = false, true
	raw, _ = json.Marshal(StatusEmbed(st, nil))
	for _, bad := range []string{"database", "answering", "9a1fda6", "Rooms", "up ", "Version"} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("internal detail %q shown: %s", bad, raw)
		}
	}
	raw, _ = json.Marshal(StatusEmbed(st, errors.New("down")))
	if !strings.Contains(string(raw), "Game server: offline") || strings.Contains(string(raw), "down") {
		t.Fatal(string(raw))
	}
	if p := PresenceText(st, errors.New("x")); p != "Game server: offline" {
		t.Fatal(p)
	}
}

func TestStatusAPIFallback(t *testing.T) {
	b, _, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/status"] = answer(200, `{"online":4,"matchmaking":2,"in_battle":2,"rooms":1,"commit":"abc1234","db":true,"uptime_s":60}`)
	st, err := b.api.Status(context.Background())
	if err != nil || st.Online != 4 || st.Rooms != 1 || st.Partial || st.UptimeS != 60 {
		t.Fatal(err, st)
	}
	// An older server: no bot route -> the public counts and health.
	delete(fs.answers, "/api/ffc/bot/status")
	fs.answers["/api/ffc/online"] = answer(200, `{"online":3,"matchmaking":1,"in_battle":0,"modded":0,"vanilla":1}`)
	fs.answers["/api/ffc/health"] = answer(503, `{"ok":false,"db":false,"commit":"def5678"}`)
	st, err = b.api.Status(context.Background())
	if err != nil || st.Online != 3 || !st.Partial || st.DB {
		t.Fatal(err, st)
	}
	fs.answers["/api/ffc/health"] = answer(200, `{"ok":true,"db":true,"commit":"def5678"}`)
	if st, err = b.api.Status(context.Background()); err != nil || !st.DB || st.Commit != "def5678" {
		t.Fatal(err, st)
	}
	delete(fs.answers, "/api/ffc/online")
	if _, err := b.api.Status(context.Background()); err == nil {
		t.Fatal("no source answered, but no error")
	}
}

func TestStatusEmbedEditedInPlace(t *testing.T) {
	b, _, fs := restoreTestBot(t)
	gd := &goneDiscord{}
	b.s.Client = &http.Client{Transport: gd}
	kvs := &memKV{m: map[string]string{}}
	b.status.meta = kvs
	status := `{"online":%d,"in_battle":2,"rooms":1,"commit":"abc1234","db":true,"uptime_s":60}`
	set := func(n string) { fs.answers["/api/ffc/bot/status"] = answer(200, strings.Replace(status, "%d", n, 1)) }
	set("5")
	posts := func() (post, patch int, other []string) {
		for _, c := range gd.take() {
			switch {
			case c.Method == "POST" && c.Path == "/api/v9/channels/statusch/messages":
				post++
			case c.Method == "PATCH" && c.Path == "/api/v9/channels/statusch/messages/1":
				patch++
			default:
				other = append(other, c.Method+" "+c.Path)
			}
		}
		return
	}
	b.statusTick() // no status channel yet: nothing
	if p, e, o := posts(); p+e+len(o) != 0 {
		t.Fatal(p, e, o)
	}
	kvs.m["status_channel:"+testMain] = "statuschannel"
	kvs.m["status_channel:"+testMain] = "statusch"
	b.statusTick()
	if p, e, o := posts(); p != 1 || e != 0 || len(o) != 0 || kvs.m["status_msg:"+testMain] != "1" {
		t.Fatal("first post", p, e, o, kvs.m)
	}
	for k := 0; k < 3; k++ { // nothing changed: no Discord call at all
		b.statusTick()
	}
	if p, e, o := posts(); p+e+len(o) != 0 {
		t.Fatal("unchanged status touched Discord", p, e, o)
	}
	set("6")
	b.statusTick()
	if p, e, o := posts(); p != 0 || e != 1 || len(o) != 0 {
		t.Fatal("change: one edit", p, e, o)
	}
	gd.gone = true // someone deleted the embed: one new post
	set("7")
	b.statusTick()
	if p, e, _ := posts(); p != 1 || e != 1 {
		t.Fatal("deleted embed", p, e)
	}
	// Batch 21: any approved server can have its own status embed (the offshoot's admins too).
	if msg := b.setupStatusChannel(nil, b.guild(testOff), "offch"); msg != "" {
		t.Fatal(msg)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if v, _ := kvs.Meta(context.Background(), "status_msg:"+testOff); v != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no status embed in the offshoot")
		}
	}
	b.status.mu.Lock()
	b.status.mu.Unlock()
	if out := sentText(gd.take()); !strings.Contains(out, "POST /api/v9/channels/offch/messages") || strings.Contains(out, "PATCH") {
		t.Fatal("offshoot embed:", out)
	}
	if msg := b.setupStatusChannel(nil, b.guild(testMain), "newch"); msg != "" {
		t.Fatal(msg)
	}
	// setupStatusChannel starts a status poll in the background, which posts the embed in the new channel and saves
	// its id. Wait for it (locked reads only) and for it to let go of b.status.mu, so it can't outlive this test: a
	// race run caught the old unlocked kvs.m reads here against that poll's SetMeta (batch 17).
	ctx := context.Background()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if v, _ := kvs.Meta(ctx, "status_msg:"+testMain); v != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no status embed in the new channel")
		}
	}
	b.status.mu.Lock()
	b.status.mu.Unlock() // (only waits for the background poll)
	if ch, _ := kvs.Meta(ctx, "status_channel:"+testMain); ch != "newch" {
		t.Fatal(ch)
	}
	out := sentText(gd.take())
	if !strings.Contains(out, "DELETE /api/v9/channels/statusch/messages/") || !strings.Contains(out, "POST /api/v9/channels/newch/messages") {
		t.Fatal(out)
	}
}

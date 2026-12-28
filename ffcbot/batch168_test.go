package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func final168(t *testing.T, b *Bot, s *Store, m *Match) {
	t.Helper()
	prev := m.Report.State
	if err := s.SaveReport(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.afterChange(context.Background(), m, prev)
	b.mu.Unlock()
}

// A match that stops being final is rated again when it becomes final again: a contested one that mods keep (it counts all the time), an undone
// decision, and "didn't finish" corrected to a score.
func TestB168RatedAgainPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	g := b.guild(testMain)
	rated := func(id int64) *Match {
		t.Helper()
		x, err := s.Match(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}

	m := b51Match(t, s, 9101, "111", "222", 11, 12)
	m.Report.AutoFinal(sc(2, 0, 0), time.Now().Add(-time.Hour))
	final168(t, b, s, m)
	first := rated(9101)
	b.onInteraction(b.s, b31Prompt(testMain, member("222"), "rep:9101:disputeok"))
	if x := rated(9101); x.Report.State != StateDisputed || !x.Rated || !x.Frozen || x.DeltaA != first.DeltaA { // batch 177: until a mod decides
		t.Errorf("contested: %s, rated %v frozen %v", x.Report.State, x.Rated, x.Frozen)
	}
	b.settleDispute(g, "9", 9101, ClaimA)
	if x := rated(9101); !first.Rated || !x.Rated || x.DeltaA != first.DeltaA || x.DeltaB != first.DeltaB {
		t.Errorf("turned down: rated %v, %d/%d, before %d/%d", x.Rated, x.DeltaA, x.DeltaB, first.DeltaA, first.DeltaB)
	}

	m = b51Match(t, s, 9201, "333", "444", 13, 14)
	m.Report.Answer(ClaimA, sc(3, 1, 0), time.Now())
	m.Report.Answer(ClaimB, sc(1, 3, 0), time.Now())
	m.Report.Escalate(ClaimA, time.Now())
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	b.settleDispute(g, "9", 9201, ClaimB)
	as, err := s.RecentModActions(ctx, 1)
	if err != nil || len(as) != 1 {
		t.Fatal(as, err)
	}
	b.undoDo(g, "9", as[0].ID)
	b.settleDispute(g, "9", 9201, ClaimA)
	if x := rated(9201); !x.Rated || x.DeltaA <= 0 {
		t.Errorf("undone and decided: rated %v, %d", x.Rated, x.DeltaA)
	}

	m = b51Match(t, s, 9102, "555", "666", 15, 16)
	m.Report.Answer(ClaimA, ClaimDNF, time.Now())
	m.Report.Answer(ClaimB, ClaimDNF, time.Now())
	final168(t, b, s, m)
	if x := rated(9102); x.Rated || x.Frozen {
		t.Errorf("didn't finish: rated %v frozen %v", x.Rated, x.Frozen)
	}
	if need, err := s.NeedsReplay(ctx); err != nil || need {
		t.Errorf("replay every minute: %v %v", need, err)
	}
	b.applySetScore("9", testMain, true, 9102, sc(3, 1, 0))
	if x := rated(9102); !x.Rated || x.DeltaA <= 0 {
		t.Errorf("corrected: rated %v, %d", x.Rated, x.DeltaA)
	}
}

// At the deadline Ready decides only while nothing was played.
func TestB168DeadlineAfterGames(t *testing.T) {
	now := time.Now()
	m := TMatch{A: "a", B: "b", State: TMPlayable, PlayableAt: now.Add(-48 * time.Hour), Deadline: now.Add(-time.Minute), ReadyB: true}
	if got := DeadlineAction(&m, now, false); got != ClaimB {
		t.Errorf("nothing played: %q", got)
	}
	m.AWins = 2
	if got := DeadlineAction(&m, now, false); got != "flag" {
		t.Errorf("2-0: %q", got)
	}
}

// "That's right" agrees only with the answer the card showed.
func TestB168ThatsRightPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	m := b51Match(t, s, 9103, "111", "222", 11, 12)
	m.Report.Answer(ClaimB, sc(3, 1, 0), time.Now())
	if err := s.SaveReport(ctx, m); err != nil {
		t.Fatal(err)
	}
	card := func() string {
		b.onInteraction(b.s, button(testMain, member("111"), "rep:9103:score"))
		for _, id := range customIDs(fd.take()) {
			if strings.HasPrefix(id, "ux:q:9103:agree:") {
				return id
			}
		}
		t.Fatal("no button")
		return ""
	}
	agree := card()
	b.onInteraction(b.s, modal(testMain, member("222"), "score:9103:none", map[string]string{"mine": "3", "theirs": "0", "draws": "0"}))
	fd.take()
	b.onInteraction(b.s, button(testMain, member("111"), agree))
	out := sent17(fd.take())
	if x, _ := s.Match(ctx, 9103); x.Report.State == StateFinal || !strings.Contains(out, "answer changed") {
		t.Errorf("agreed with another answer: %s %s, %s", x.Report.State, x.Report.Outcome, out)
	}
	b.onInteraction(b.s, button(testMain, member("111"), card()))
	if x, _ := s.Match(ctx, 9103); x.Report.State != StateFinal {
		t.Errorf("the answer as shown: %s", x.Report.State)
	}
}

func TestB168EnterOldPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	g := b.guild(testMain)
	if got := b.enterMatch("9", g, "111", "222", Score{A: 1}, "", b.now().Add(-8*24*time.Hour)); got != EnterTooOldText {
		t.Error(got)
	}
	if fin, _ := s.FinalMatches(context.Background()); len(fin) != 0 {
		t.Error(len(fin), "matches")
	}
}

// Drawn matches of a pair give XP three times a day.
func TestB168DrawXPPostgres(t *testing.T) {
	_, _, _, s := dbBot(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	for k := range 8 {
		m := b51Match(t, s, int64(9300+k), "111", "222", 11, 12)
		out := sc(1, 1, 0)
		if k == 7 {
			out = sc(2, 1, 0)
		}
		if _, err := s.pool.Exec(ctx, `UPDATE matches SET state = 'final', rated = true, outcome = $2, started_at = $3 WHERE id = $1`, m.ID, out, at.Add(time.Duration(k)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	xp, err := s.RatedSessionXP(ctx, time.Time{}, at.Add(24*time.Hour))
	if err != nil || xp["111"] != 3*XPDraw+XPWin || xp["222"] != 3*XPDraw+XPLoss {
		t.Error(xp, err)
	}
}

func TestB168LogTokens(t *testing.T) {
	var out bytes.Buffer
	line := `defer: Post "https://discord.com/api/v9/interactions/123/aW50ZXJhY3Rpb24/callback": EOF; Patch "https://discord.com/api/v9/webhooks/9/tok/messages/@original"`
	if n, err := (tokenFilter{&out}).Write([]byte(line)); n != len(line) || err != nil {
		t.Fatal(n, err)
	}
	if s := out.String(); strings.Contains(s, "aW50") || strings.Contains(s, "/tok/") || !strings.Contains(s, "/interactions/123/.../callback") {
		t.Error(s)
	}
}

func TestB168LoopbackURL(t *testing.T) {
	for u, want := range map[string]bool{"http://127.0.0.1": true, "http://127.0.0.1:80/x": true, "http://localhost:8080": true, "http://[::1]:80": true,
		"http://127.0.0.1.example.com": false, "http://localhost.example.com": false, "http://127.0.0.1@example.com": false, "https://127.0.0.1": false, "": false} {
		if loopbackURL(u) != want {
			t.Error(u)
		}
	}
}

func TestB168ImageMeta(t *testing.T) {
	chunk := func(kind, data string) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
		return append(append(append(b, kind...), data...), "crc!"...)
	}
	sig := []byte("\x89PNG\r\n\x1a\n")
	want := bytes.Join([][]byte{sig, chunk("IHDR", "1234567890123"), chunk("IDAT", "pixels"), chunk("IEND", "")}, nil)
	got := stripImageMeta(bytes.Join([][]byte{sig, chunk("IHDR", "1234567890123"), chunk("tEXt", "place"), chunk("eXIf", "gps"), chunk("IDAT", "pixels"), chunk("IEND", ""), []byte("tail")}, nil), "image/png")
	if !bytes.Equal(got, want) {
		t.Errorf("png %q", got)
	}
	seg := func(m byte, data string) []byte {
		return append(binary.BigEndian.AppendUint16([]byte{0xff, m}, uint16(len(data)+2)), data...)
	}
	soi, scan := []byte{0xff, 0xd8}, append(seg(0xda, "s"), "pixels\xff\xd9"...)
	got = stripImageMeta(bytes.Join([][]byte{soi, seg(0xe0, "JFIF"), seg(0xe1, "Exif gps"), seg(0xfe, "comment"), seg(0xdb, "q"), scan}, nil), "image/jpeg")
	if want := bytes.Join([][]byte{soi, seg(0xe0, "JFIF"), seg(0xdb, "q"), scan}, nil); !bytes.Equal(got, want) {
		t.Errorf("jpeg %q", got)
	}
	for _, d := range [][]byte{nil, sig, []byte("\xff\xd8\xff"), append(bytes.Clone(sig), 0xff, 0xff, 0xff, 0xff, 'a', 'b', 'c', 'd', 0, 0, 0, 0)} {
		if !bytes.Equal(stripImageMeta(d, "image/png"), d) || !bytes.Equal(stripImageMeta(d, "image/jpeg"), d) {
			t.Errorf("a broken file was changed: %q", d)
		}
	}
}

// Nobody unlinks their own banned game, mods neither; for others the prompt says what is lost.
func TestB168BannedUnlink(t *testing.T) {
	ps := []Profile{{ProfileID: 5, Name: "Nate", FriendCode: "123456789012", Banned: true}}
	if text, _ := UnlinkPrompt(ps, "111", "5", "9"); !strings.Contains(text, "Banned game") {
		t.Error(text)
	}
	ps[0].Banned = false
	if text, _ := UnlinkPrompt(ps, "111", "5", "9"); strings.Contains(text, "Banned game") {
		t.Error(text)
	}
	b, fd, fs, _ := dbBot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"9","name":"Nate","friend_code":"123456789012","banned":true}]}`)
	fd.take()
	b.unlinkPlayerDo(button(testMain, member("9", testModRole), "x"), b.guild(testMain), "9", 0)
	if out := sent17(fd.take()); !strings.Contains(out, "banned") {
		t.Error(out)
	}
	for _, c := range fs.take() {
		if strings.Contains(c, "/unlink") {
			t.Error("unlinked")
		}
	}
}

// A turned photo keeps its orientation and nothing else of the camera data.
func TestB170Orientation(t *testing.T) {
	seg := orientationOnly(6)
	if int(binary.BigEndian.Uint16(seg[2:])) != len(seg)-2 || exifOrientation(seg[4:]) != 6 {
		t.Fatalf("% x", seg)
	}
	le := []byte("Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x02\x00" + "\x10\x01\x02\x00\x05\x00\x00\x00\x26\x00\x00\x00" + "\x12\x01\x03\x00\x01\x00\x00\x00\x08\x00\x00\x00" + "\x00\x00\x00\x00" + "camera")
	if exifOrientation(le) != 8 {
		t.Error("little-endian")
	}
	app1 := append(binary.BigEndian.AppendUint16([]byte{0xff, 0xe1}, uint16(len(le)+2)), le...)
	pic := append(append([]byte{0xff, 0xd8}, app1...), "\xff\xda\x00\x03spixels"...)
	got := stripImageMeta(pic, "image/jpeg")
	if bytes.Contains(got, []byte("camera")) || !bytes.Contains(got, orientationOnly(8)) || !bytes.HasSuffix(got, []byte("pixels")) {
		t.Errorf("%q", got)
	}
	for k := range le { // cut short anywhere: no panic
		exifOrientation(le[:k])
	}
}

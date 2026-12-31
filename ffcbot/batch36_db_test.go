package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Batch 36 (B) against the throwaway Postgres: a battle that is final when posted (modded ROM) goes out with its
// result card; the pings are the same as before (each player in their home server only, from the head line); a
// match made final by the players' answers gets the card on the edit; a void afterwards removes it.
func TestBatch36ResultCardPostsPostgres(t *testing.T) {
	b, g, fs, s := b21Bot(t)
	ctx := context.Background()
	if err := s.SetHome(ctx, "111", testOff, HomeFromUser); err != nil {
		t.Fatal(err)
	}
	setBanners(t, map[string]string{"card_win": "501", "card_draw": "502"})
	win := `{"results":[{"id":1,"pid_a":5,"pid_b":6,"winner_pid":5},{"id":2,"pid_a":5,"pid_b":6,"winner_pid":5}]}`
	draw := `{"results":[{"id":3,"pid_a":5,"pid_b":6,"draw":true}]}`

	g.take()
	fs.answers["/api/ffc/bot/results"] = answer(200, win)
	record21(t, b, 931, "111", "222")
	calls := g.calls21()
	if got := battlePings(t, calls, "battles", "offb"); !reflect.DeepEqual(got, map[string][]string{"battles": {"222"}, "offb": {"111"}}) {
		t.Fatalf("pings changed: %v", got)
	}
	for _, ch := range []string{"battles", "offb"} {
		cs := callsTo(calls, "POST", "/channels/"+ch+"/messages")
		if len(cs) != 1 {
			t.Fatal(ch, len(cs))
		}
		body := cs[0].Body
		if !strings.Contains(body, `"content":"**<@111> vs <@222>**`) || !strings.Contains(body, `"title":"Rated"`) ||
			!strings.Contains(body, `<@111> won **2–0** vs <@222>\n<@111> 1020 ↑20 · <@222> 980 ↓20\nScore from the game.`) || !strings.Contains(body, `"thumbnail":{"url":"https://cdn.discordapp.com/emojis/501.png"`) {
			t.Fatal(body)
		}
	}

	// The Draw banner for a draw.
	fs.answers["/api/ffc/bot/results"] = answer(200, draw)
	record21(t, b, 932, "111", "222")
	for _, c := range callsTo(g.calls21(), "POST", "/channels/battles/messages") {
		if !strings.Contains(c.Body, `drew **0–0** vs <@222> (1 draw)`) || !strings.Contains(c.Body, "/emojis/502.png") {
			t.Fatal(c.Body)
		}
	}

	// No banner uploaded: the card without a thumbnail.
	uiBannerSet.Store(nil)
	fs.answers["/api/ffc/bot/results"] = answer(200, win)
	record21(t, b, 933, "111", "222")
	for _, c := range callsTo(g.calls21(), "POST", "/channels/battles/messages") {
		if !strings.Contains(c.Body, `"embeds":[{`) || strings.Contains(c.Body, "thumbnail") {
			t.Fatal(c.Body)
		}
	}

	// Reported by the players: posted as text, the card comes with the edit that makes it final.
	setBanners(t, map[string]string{"card_win": "501", "card_draw": "502"})
	fs.answers["/api/ffc/bot/results"] = answer(200, `{"results":[]}`)
	record21(t, b, 934, "111", "222")
	for _, c := range callsTo(g.calls21(), "POST", "/channels/battles/messages") {
		if strings.Contains(c.Body, `"embeds":[{`) {
			t.Fatal("a pending post has no card", c.Body)
		}
	}
	b.onInteraction(b.s, modalSubmit(testMain, member("111"), 934, "2", "1", ""))
	b.onInteraction(b.s, modalSubmit(testMain, member("222"), 934, "1", "2", ""))
	m, err := s.Match(ctx, 934)
	if err != nil || m.Report.State != StateFinal {
		t.Fatal(err, m.Report.State)
	}
	edited := false
	for _, c := range g.calls21() {
		if c.Method == "PATCH" && strings.Contains(c.Body, `<@111> won **2–1** vs <@222>`) {
			edited = true
			if !strings.Contains(c.Body, "/emojis/501.png") || !strings.Contains(c.Body, `"allowed_mentions":{"parse":[],`) {
				t.Fatal(c.Body)
			}
		}
	}
	if !edited {
		t.Fatal("no edit with the card")
	}
	// A void removes the card again (text state).
	m.Report.State, m.Report.VoidedBy = StateVoid, "4242"
	b.render(ctx, m)
	voided := 0
	for _, c := range g.calls21() {
		if c.Method == "PATCH" && strings.Contains(c.Body, "cancelled by a mod") {
			voided++
			if !strings.Contains(c.Body, `"embeds":[]`) {
				t.Fatal(c.Body)
			}
		}
	}
	if voided == 0 {
		t.Fatal("no edit after the void")
	}
}

// Batch 36 (owner): /error 91010 has its own row (just that code): added to a database seeded before, a row a mod
// made for 91010 is kept as they wrote it.
func TestBatch36Error91010Postgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, "DELETE FROM error_codes"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM error_codes") })
	// A database seeded before batch 36 (every row but 91010).
	var before []ErrorEntry
	for _, e := range ErrorTable {
		if e.From != 91010 {
			before = append(before, e)
		}
	}
	if err := s.SeedErrorCodes(ctx, before); err != nil {
		t.Fatal(err)
	}
	b.b17.errSeeded, b.b17.errTable = false, nil
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "error", strOpt("code", "91010")))
	out := sentText(fd.take())
	if !strings.Contains(out, "Couldn't keep the connection to the friend server") ||
		!strings.Contains(out, "Check your friend roster: delete your own friend code if it's in there. Then restart the game or emulator. "+
			"Don't reset the DS Wi-Fi settings: that gives you a new friend code.") {
		t.Fatal(out)
	}
	rows, _ := s.ErrorRows(ctx)
	if r, ok := ErrorRowFor(rows, 91010); !ok || r.From != 91010 || r.To != 91010 || r.EditedBy != "" {
		t.Fatal(r, ok)
	}
	if _, ok := ErrorRowFor(rows, 91011); ok {
		t.Fatal("the row covers more than 91010")
	}
	// A mod's own 91010 row: the seed leaves it.
	if _, err := s.pool.Exec(ctx, "DELETE FROM error_codes WHERE from_code = 91010"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveErrorRow(ctx, 91010, 91010, "Mod title", "Mod steps", "4242", time.Now()); err != nil {
		t.Fatal(err)
	}
	b.b17.errSeeded, b.b17.errTable = false, nil
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "error", strOpt("code", "91010")))
	if out := sentText(fd.take()); !strings.Contains(out, "Mod title") || strings.Contains(out, "friend server") {
		t.Fatal(out)
	}
}

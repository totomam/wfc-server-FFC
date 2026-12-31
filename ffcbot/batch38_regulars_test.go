package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 38 (owner-approved, 2026-12-15). Database tests (…Postgres) need FFCBOT_TEST_PG.

func TestBatch38QuietRegulars(t *testing.T) {
	days := map[string]map[string]int64{
		"a": {"2026-12-01": 100, "2026-12-02": 100, "2026-12-09": 50},         // regular, last seen 6 days ago
		"b": {"2026-12-01": 100, "2026-12-05": 100, "2026-12-03": 100},        // regular, 10 days
		"c": {"2026-12-01": 100, "2026-12-02": 100},                           // 2 days: not a regular
		"d": {"2026-12-01": 100, "2026-12-02": 100, "2026-12-14": 100},        // seen yesterday
		"e": {"2026-12-01": 100, "2026-12-02": 100, "2026-12-10": 100},        // exactly 5 days
		"f": {"2026-12-01": 100, "2026-12-02": 0, "2026-12-03": 0, "x": 1},    // zero days don't count
		"g": {"2026-11-01": 9, "2026-11-02": 9, "2026-11-03": 9, "bad": 0},    // 42 days
		"h": {"2026-12-01": 100, "2026-12-02": 100, "2026-12-13": 1, "y": -5}, // 2 days ago
	}
	q := QuietRegulars(days, "2026-12-15")
	var got []string
	for _, r := range q {
		got = append(got, fmt.Sprintf("%s:%s:%d", r.ID, r.LastSeen, r.Away))
	}
	if strings.Join(got, ",") != "g:2026-11-03:42,b:2026-12-05:10,a:2026-12-09:6,e:2026-12-10:5" {
		t.Fatal(got)
	}
	text := RegularsText(q)
	if !strings.HasPrefix(text, "**Regulars not seen 5+ days: 4**") || !strings.Contains(text, "<@g> Nov 3 · <@b> Dec 5 · <@a> Dec 9 · <@e> Dec 10") ||
		!strings.Contains(text, "never DMs") || strings.Count(text, "\n") > 4 {
		t.Fatal(text)
	}
	// Many: still 5 lines at most.
	var many []QuietRegular
	for k := 0; k < 40; k++ {
		many = append(many, QuietRegular{ID: fmt.Sprint(1000 + k), LastSeen: "2026-12-01", Away: 14})
	}
	if text := RegularsText(many); strings.Count(text, "\n") > 4 || !strings.Contains(text, "…and 16 more") {
		t.Fatal(text)
	}
	if text := RegularsText(nil); !strings.Contains(text, ": 0**") || strings.Count(text, "\n") > 4 {
		t.Fatal(text)
	}
}

// Batch 43: the regulars count left the mod dashboard (batch 54: /mod bot regulars).
func TestBatch38DashboardRegularsLine(t *testing.T) {
	if out := DashboardText(DashData{Now: t0}); strings.Contains(out, "Regulars") {
		t.Fatal(out)
	}
}

// Batch 54: /mod bot regulars, every mod; a player is refused; the old /admin path says where it moved.
func TestBatch38RegularsModsOnly(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	adm := member("10")
	adm.Permissions = discordgo.PermissionAdministrator
	b.onInteraction(b.s, slash(testMain, adm, "admin", subOpt("regulars")))
	if out := sentText(fd.take()); !strings.Contains(out, "This moved to `/mod bot regulars`.") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("777"), "mod", groupOpt("bot", subOpt("regulars"))))
	if out := sentText(fd.take()); strings.Contains(out, "Regulars not seen") || !strings.Contains(out, "Only members with the") {
		t.Fatal("a player got the list", out)
	}
	if r := fs.take(); len(r) != 0 {
		t.Fatal(r)
	}
}

func TestBatch38RegularsPostgres(t *testing.T) {
	b, fd, fs, s := dbBot(t)
	ctx := context.Background()
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"111","name":"Nate","friend_code":"123456789012"},`+
		`{"profile_id":6,"discord_id":"222","name":"Tyra","friend_code":"123456789013"}]}`)
	old := time.Now().AddDate(0, 0, -20)
	days := fmt.Sprintf(`{"%s":600,"%s":600,"%s":600}`, old.Format("2006-01-02"), old.AddDate(0, 0, 1).Format("2006-01-02"), old.AddDate(0, 0, 2).Format("2006-01-02"))
	fs.answers["/api/ffc/bot/playtime"] = answer(200, `{"all":{"active_s":1800},"days":`+days+`}`)
	b.onInteraction(b.s, slash(testOff, member("5151", testModRole), "mod", groupOpt("bot", subOpt("regulars")))) // batch 54: a plain mod
	calls := fd.take()
	checkPrivate(t, calls)
	out := sentText(calls)
	if !strings.Contains(out, "Regulars not seen 5+ days: 2") || !strings.Contains(out, `"allowed_mentions":{"parse":[]`) {
		t.Fatal(out)
	}
	// Batch 43: the dashboard no longer shows the count (owner-only) and doesn't ask for it.
	fs.take()
	_ = s.SetMeta(ctx, "dashboard_channel:"+testMain, "dash")
	b.dashboardTick()
	if r := fs.take(); strings.Contains(strings.Join(r, " "), "playtime") {
		t.Fatal("asked again", r)
	}
	if out := sentText(fd.take()); strings.Contains(out, "Regulars") || strings.Contains(out, "<@111>") {
		t.Fatal(out)
	}
	_ = s.SetMeta(ctx, "dashboard_channel:"+testMain, "")
}

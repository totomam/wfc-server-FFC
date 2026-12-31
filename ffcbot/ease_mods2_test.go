package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// dashBot: a server with a dashboard in "dash" (its message is the last one there), nothing for the mods yet.
func dashBot(t *testing.T) (*Bot, *stickyDiscord, *Store, *stickyClock) {
	t.Helper()
	b, _, fs, s := b57Bot(t)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, `{"reviews":[]}`)
	sd := newStickyDiscord()
	b.s.Client = &http.Client{Transport: sd}
	ctx := context.Background()
	clk := &stickyClock{t: time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)}
	b.now = clk.now
	if _, err := s.pool.Exec(ctx, "DELETE FROM matches"); err != nil {
		t.Fatal(err)
	}
	set := func(k, v string) {
		if err := s.SetMeta(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	set(metaDashItems+testMain, "")
	set("dashboard_msg:"+testMain, "")
	set("dashboard_channel:"+testMain, "dash")
	t.Cleanup(func() {
		_ = s.SetMeta(ctx, "dashboard_channel:"+testMain, "")
		_ = s.SetMeta(ctx, "dashboard_msg:"+testMain, "")
	})
	b.stickyChannelsChanged()
	b.refreshDashboard()
	clk.add(2 * time.Minute)
	b.stickyDue()
	sd.take()
	return b, sd, s, clk
}

func dispute(t *testing.T, s *Store, id int64, at time.Time) {
	t.Helper()
	m := &Match{ID: id, A: "111", B: "222", StartedAt: at, EndedAt: at.Add(10 * time.Minute), DurationS: 600}
	m.Report = Report{EndedAt: m.EndedAt, State: StateDisputed, ClaimA: sc(1, 0, 0), ClaimB: sc(0, 1, 0), DisputedAt: at}
	if _, err := s.InsertMatch(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReport(context.Background(), m); err != nil {
		t.Fatal(err)
	}
}

// Something new moves the dashboard once, below what members wrote; the old copy goes after the new one is there.
func TestDashboardMovesForNewsPostgres(t *testing.T) {
	b, sd, s, clk := dashBot(t)
	ctx := context.Background()
	old, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	posts := func(calls []discordCall) int { return len(callsTo(calls, "POST", "/channels/dash/messages")) }
	step := func() []discordCall {
		b.refreshDashboard()
		clk.add(61 * time.Second)
		b.stickyDue()
		return sd.take()
	}
	// It is the last message: edited, not moved.
	dispute(t, s, 19901, clk.now())
	if c := step(); posts(c) != 0 || len(callsTo(c, "PATCH", "/channels/dash/messages/"+old)) != 1 {
		t.Fatal(sentText(c))
	}
	// Members wrote below; two new things: one move.
	sd.memberPosts("dash", "9999")
	dispute(t, s, 19902, clk.now())
	b.refreshDashboard()
	dispute(t, s, 19903, clk.now())
	c := step()
	cur, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	post, del := indexOf(c, "POST", "/channels/dash/messages"), indexOf(c, "DELETE", "/channels/dash/messages/"+old)
	if posts(c) != 1 || del < post || cur == old || cur != sd.lastOf("dash") || !strings.Contains(sentText(c), `"flags":4096`) || strings.Contains(sentText(c), `"users":["`) {
		t.Fatal(sentText(c))
	}
	// Solved, or the same list after a restart: no move.
	sd.memberPosts("dash", "9999")
	if _, err := s.pool.Exec(ctx, "UPDATE matches SET state = 'void' WHERE id = 19901"); err != nil {
		t.Fatal(err)
	}
	b.dash.hash = nil
	if c := step(); posts(c) != 0 {
		t.Fatal(sentText(c))
	}
	// A refused delete: the id is kept and the copy goes at the next move.
	sd.failDelete = true
	dispute(t, s, 19904, clk.now())
	if c := step(); posts(c) != 1 {
		t.Fatal(sentText(c))
	}
	sd.failDelete = false
	sd.memberPosts("dash", "9999")
	dispute(t, s, 19905, clk.now())
	if c := step(); posts(c) != 1 || len(callsTo(c, "DELETE", "/channels/dash/messages/"+cur)) != 1 {
		t.Fatal(sentText(c))
	}
}

// A copy left by a crash goes at the start; a source that doesn't answer makes nothing new when it is back.
func TestDashboardNeverTwicePostgres(t *testing.T) {
	b, sd, s, _ := dashBot(t)
	ctx := context.Background()
	cur, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	b.cfg().AppID = "app"
	menu := `"components":[{"type":1,"components":[{"type":3,"custom_id":"x57:mt","options":[]}]}]`
	sd.routes["GET /channels/dash/messages"] = `[{"id":"` + cur + `","author":{"id":"app"},` + menu + `},{"id":"77","author":{"id":"app"},` + menu + `},
		{"id":"78","author":{"id":"app"},"components":[]},{"id":"79","author":{"id":"5"},` + menu + `}]`
	b.stickyStartup()
	c := sd.take()
	if len(callsTo(c, "DELETE", "/channels/dash/messages/77")) != 1 || strings.Count(sentText(c), "DELETE") != 1 {
		t.Fatal(sentText(c))
	}
	d := DashData{Reviews: []RestoreReview{{ID: 5}}}
	b.dashNews(ctx, testMain, "dash", d, false)
	b.dashNews(ctx, testMain, "dash", DashData{Unread: []string{dashKeyRestore}}, false)
	b.sticky.mu.Lock()
	b.sticky.dirty = nil
	b.sticky.mu.Unlock()
	b.dashNews(ctx, testMain, "dash", d, false)
	b.sticky.mu.Lock()
	defer b.sticky.mu.Unlock()
	if len(b.sticky.dirty) != 0 {
		t.Fatal("moved for something old")
	}
}

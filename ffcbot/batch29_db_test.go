package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 29 database tests (FFCBOT_TEST_PG): the mod dashboard stays the last message of #mod; one sticky message per channel.

// The mod dashboard is the sticky message of #mod: a dispute or mod-log post there moves it to the bottom; the panel,
// the board and the dashboard each hold their own channel.
func TestBatch29DashboardStickyPostgres(t *testing.T) {
	b, _, _, s := bot17b(t)
	sd := newStickyDiscord()
	b.s.Client = &http.Client{Transport: sd}
	ctx := context.Background()
	clk := &stickyClock{t: time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)}
	b.now = clk.now
	t.Cleanup(func() { b.dash.run.Lock(); b.dash.run.Unlock() })
	b.dash.run.Lock()
	if msg := b.setupDashboard(b.guild(testMain), "modch"); msg != "" {
		t.Fatal(msg)
	}
	b.dash.run.Unlock()
	waitMeta18(t, s, "dashboard_msg:"+testMain)
	b.dash.run.Lock() // the background refresh is done
	b.dash.run.Unlock()
	old, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	if old != sd.lastOf("modch") {
		t.Fatal(old, sd.lastOf("modch"))
	}
	_ = s.SetMeta(ctx, "lfb_channel:"+testMain, "battlesch")
	_ = s.SetMeta(ctx, "lfb_msg:"+testMain, "B1")
	refs := b.stickyRefs(ctx, "")
	per := map[string]int{}
	for _, r := range refs {
		if r.guildID == testMain {
			per[r.channel]++
		}
	}
	if per["modch"] != 1 || per["battlesch"] != 1 {
		t.Fatal(per)
	}
	sd.take()
	// A mod-log line in #mod: the dashboard moves after the quiet time.
	if _, err := b.postMessage("modch", &discordgo.MessageSend{Content: "x mod log line", AllowedMentions: noMentions()}); err != nil {
		t.Fatal(err)
	}
	clk.add(61 * time.Second)
	b.stickyDue()
	calls := sd.take()
	posts := callsTo(calls, "POST", "/channels/modch/messages")
	del := indexOf(calls, "DELETE", "/channels/modch/messages/"+old)
	if len(posts) != 2 || del < 0 || indexOf(calls, "GET", "/channels/modch") > del {
		t.Fatal(sentText(calls))
	}
	cur, _ := s.Meta(ctx, "dashboard_msg:"+testMain)
	// Batch 52 (bot audit UX-8): the moved dashboard has no "Updated" line (batch 43 dropped it).
	if cur == old || cur != sd.lastOf("modch") || strings.Contains(callsTo(calls, "POST", "/channels/modch/messages")[1].Body, "Updated") {
		t.Fatal(cur, old, sd.lastOf("modch"), sentText(calls))
	}
	// Already last: nothing moves.
	clk.add(2 * time.Minute)
	b.stickyMove(ctx, "modch", clk.now())
	if c := callsTo(sd.take(), "POST", "/channels/modch/messages"); len(c) != 0 {
		t.Fatal(sentText(c))
	}
}

// unesc29: Discord's JSON escapes of < > & undone.
func unesc29(s string) string {
	return strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(s)
}

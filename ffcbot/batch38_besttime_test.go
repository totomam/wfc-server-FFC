package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 38 (owner-approved, 2026-12-15). Database tests (…Postgres) need FFCBOT_TEST_PG.

func buckets38(now time.Time, days, base, peak int) map[string]HourBucket {
	m := map[string]HourBucket{}
	for d := 0; d < days; d++ {
		day := now.In(bestTimeLoc).AddDate(0, 0, -d)
		for h := 0; h < 24; h++ {
			n := base
			if h == 21 || h == 22 {
				n = peak
			}
			m[fmt.Sprintf("%sT%02d", day.Format("2006-01-02"), h)] = HourBucket{Sum: n * 60, N: 60}
		}
	}
	return m
}

func TestBatch38BestTime(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	if s, ok := BestTime(buckets38(now, 7, 1, 5), now); !ok || s != "9–11 PM ET" {
		t.Fatal(s, ok)
	}
	// Not enough days (4 of the last 7 sampled): nothing shown.
	if s, ok := BestTime(buckets38(now, 4, 1, 5), now); ok {
		t.Fatal("shown with 4 days", s)
	}
	// Exactly the minimum (5 days): shown.
	if _, ok := BestTime(buckets38(now, bestTimeMinDays, 1, 5), now); !ok {
		t.Fatal("not shown with the minimum")
	}
	// Nobody usually on: nothing shown.
	m0 := buckets38(now, 7, 0, 1)
	for k, v := range m0 {
		v.N *= 2 // half a player on average at the peak
		m0[k] = v
	}
	if s, ok := BestTime(m0, now); ok {
		t.Fatal("shown with under one player", s)
	}
	// Samples older than the 7-day window don't count.
	m := buckets38(now.AddDate(0, 0, -7), 7, 1, 5)
	if _, ok := BestTime(m, now); ok {
		t.Fatal("old samples counted")
	}
	// A peak across midnight.
	m = map[string]HourBucket{}
	for d := 0; d < 7; d++ {
		day := now.In(bestTimeLoc).AddDate(0, 0, -d).Format("2006-01-02")
		for h := 0; h < 24; h++ {
			n := 1
			if h == 23 || h == 0 {
				n = 9
			}
			m[fmt.Sprintf("%sT%02d", day, h)] = HourBucket{Sum: n, N: 1}
		}
	}
	if s, ok := BestTime(m, now); !ok || s != "11 PM–1 AM ET" {
		t.Fatal(s, ok)
	}
	for _, c := range []struct {
		f, to int
		want  string
	}{{21, 23, "9–11 PM"}, {23, 1, "11 PM–1 AM"}, {12, 14, "12–2 PM"}, {0, 2, "12–2 AM"}, {11, 13, "11 AM–1 PM"}} {
		if got := HourRange(c.f, c.to); got != c.want {
			t.Errorf("%d-%d: %q", c.f, c.to, got)
		}
	}
	// Prune: 14 days kept.
	m = buckets38(now, 20, 1, 5)
	PruneHourBuckets(m, now)
	if len(m) != 14*24 {
		t.Fatal(len(m))
	}
}

func TestBatch38WithBestTime(t *testing.T) {
	if WithBestTime(nil, "") != nil {
		t.Fatal("an empty embed")
	}
	e := WithBestTime(nil, "**Busiest time:** 9–11 PM ET (last 7 days)")
	if e == nil || e.Title != "This week's highlights" || e.Description != "**Busiest time:** 9–11 PM ET (last 7 days)" {
		t.Fatal(e)
	}
	orig := &discordgo.MessageEmbed{Title: "This week's highlights", Description: "**Most active:** <@1> · 3 matches"}
	e = WithBestTime(orig, "**Busiest time:** 9–11 PM ET (last 7 days)")
	if e.Description != "**Most active:** <@1> · 3 matches\n**Busiest time:** 9–11 PM ET (last 7 days)" || orig.Description == e.Description {
		t.Fatal(e.Description)
	}
	long := &discordgo.MessageEmbed{Description: strings.Repeat("x", 4000)}
	if d := WithBestTime(long, "**Busiest time:** x").Description; len([]rune(d)) > 4000 || !strings.HasSuffix(d, "**Busiest time:** x") {
		t.Fatal(len(d))
	}
}

func TestBatch38BestTimePostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 18, 0, 30, 0, time.UTC)
	b.now = func() time.Time { return now }
	if b.bestTimeLine() != "" {
		t.Fatal("a line with no data")
	}
	b.onlineSample(3, true)
	b.onlineSample(99, false) // the game server didn't answer: not counted
	now = now.Add(time.Minute)
	b.onlineSample(5, true)
	now = now.Add(time.Hour) // a new hour: saved
	b.onlineSample(1, true)
	v, _ := s.Meta(ctx, onlineMetaKey)
	var saved map[string]HourBucket
	if err := json.Unmarshal([]byte(v), &saved); err != nil {
		t.Fatal(v, err)
	}
	if saved["2026-12-15T13"] != (HourBucket{Sum: 8, N: 2}) || saved["2026-12-15T14"] != (HourBucket{Sum: 1, N: 1}) {
		t.Fatal(saved)
	}
	// Enough data: a fresh bot reads it back and the weekly highlights carry the line.
	b2, _, _, _ := dbBot(t) // (wipes meta: the profile is written after)
	b2.now = b.now
	raw, _ := json.Marshal(buckets38(now, 7, 1, 5))
	_ = s.SetMeta(ctx, onlineMetaKey, string(raw))
	// Batch 55 (U22): Discord times (each reader's own zone), the next 9–11 PM New York time.
	want := "**Busiest time:** " + BestTimeLocal(21, now) + " (last 7 days)"
	if line := b2.bestTimeLine(); line != want || !strings.Contains(line, "<t:") || strings.Contains(line, "ET") {
		t.Fatal(line)
	}
	if es, _ := b2.weeklyEmbeds17b(ctx, b2.cfg().Guilds[0], b2.now()); len(es) != 0 { // the line alone is no reason to post
		t.Fatal(es)
	}
	finalMatch(t, s, 1, "111", "222", 2, 1, b2.now().Add(-24*time.Hour))
	es, _ := b2.weeklyEmbeds17b(ctx, b2.cfg().Guilds[0], b2.now())
	if len(es) != 1 || !strings.Contains(es[0].Description, want) {
		t.Fatal(es)
	}
}

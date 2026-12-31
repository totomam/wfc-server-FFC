package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Batch 38 (owner-approved, 2026-12-15). Database tests (…Postgres) need FFCBOT_TEST_PG.

func TestBatch38CommandUsageName(t *testing.T) {
	grp := &discordgo.ApplicationCommandInteractionDataOption{Name: "restore", Type: discordgo.ApplicationCommandOptionSubCommandGroup,
		Options: []*discordgo.ApplicationCommandInteractionDataOption{subOpt("resolve", strOpt("request", "R-12"), intOpt("save", 1900000001))}}
	for _, c := range []struct {
		d    discordgo.ApplicationCommandInteractionData
		want string
	}{
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{grp}}, "mod restore resolve"},
		{discordgo.ApplicationCommandInteractionData{Name: "help", Options: []*discordgo.ApplicationCommandInteractionDataOption{strOpt("error", "91010")}}, "help"},
		{discordgo.ApplicationCommandInteractionData{Name: "mod", Options: []*discordgo.ApplicationCommandInteractionDataOption{subOpt("regulars")}}, "mod regulars"},
		{discordgo.ApplicationCommandInteractionData{Name: "profile", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "player", Type: discordgo.ApplicationCommandOptionUser, Value: "731900000000000111"}}}, "profile"},
	} {
		if got := CommandUsageName(c.d); got != c.want {
			t.Errorf("%s: %q, want %q", c.d.Name, got, c.want)
		}
	}
}

func TestBatch38CustomIDKind(t *testing.T) {
	for id, want := range map[string]string{
		"rep:123:a":                         "rep",
		"lfb:on":                            "lfb:on",
		"lfb:tier:5":                        "lfb:tier",
		"forget:731900000000000111:yes":     "forget",
		"rrv:resolve:12:1900000001:4242:17": "rrv:resolve",
		"123":                               "other",
		"":                                  "other",
		"a:b:c:d:e":                         "other", // batch 52 (bot audit R10): not a prefix the bot routes
		"ux:lb:g:r:1":                       "ux:lb:g",
		"x@y:z":                             "other",
	} {
		if got := CustomIDKind(id); got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
		if strings.ContainsAny(CustomIDKind(id), "0123456789") {
			t.Errorf("%q: a digit got in", id)
		}
	}
}

func TestBatch38ErrorCodeUsageName(t *testing.T) {
	for typed, want := range map[string]string{
		"91010":            "91010",
		"error 60000":      "60000",
		"12345":            "12345", // a 5-digit code without fix steps: kept (Nintendo's format)
		"0031234":          "003-1234",
		"hello":            "other",
		"1234567":          "other",
		"123456 789012":    "other", // a friend code is never counted
		"<@123456789012>.": "other",
	} {
		if got := ErrorCodeUsageName(ErrorTable, typed); got != want {
			t.Errorf("%q: %q, want %q", typed, got, want)
		}
	}
}

func b38Clean(t *testing.T, s *Store) {
	t.Helper()
	for _, tb := range []string{"bot_events", "usage_daily", "coverage_daily", "lfb_entries"} {
		if _, err := s.pool.Exec(context.Background(), "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
}

func noIDs(t *testing.T, s *Store, ids ...string) {
	t.Helper()
	ctx := context.Background()
	var dump string
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(string_agg(day::text || kind || name || n::text, '|'), '') FROM usage_daily`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	var data string
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(string_agg(data::text, '|'), '') FROM bot_events`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if strings.Contains(dump, id) || strings.Contains(data, id) {
			t.Fatalf("id %s stored: %s / %s", id, dump, data)
		}
	}
}

func TestBatch38UsageCountsPostgres(t *testing.T) {
	b, fd, _, s := dbBot(t)
	b38Clean(t, s)
	ctx := context.Background()
	const user = "731900000000000111"
	b.onInteraction(b.s, slash(testMain, member(user), "help", strOpt("error", "91010")))
	b.onInteraction(b.s, slash(testMain, member("731900000000000222"), "help", strOpt("error", "123456 789012"))) // a friend code
	b.onInteraction(b.s, slash(testMain, member("731900000000000333"), "error", strOpt("code", "60000")))
	b.onInteraction(b.s, slash(testMain, member(user), "help"))
	b.onInteraction(b.s, button(testMain, member(user), "forget:"+user+":no"))
	b.onInteraction(b.s, button(testMain, member(user), "lfb:off"))
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "mod", subOpt("stats")))
	fd.take()
	b.flushUsage(ctx)
	day := b.cfg().DayOf()(b.now())
	got, err := s.Usage(ctx, day)
	if err != nil {
		t.Fatal(err)
	}
	want := map[UsageKey]int{
		{day, UsageCommand, "help"}: 3, {day, UsageCommand, "error"}: 1, {day, UsageCommand, "mod stats"}: 1,
		{day, UsageButton, "forget"}: 1, {day, UsageButton, "lfb:off"}: 1,
		{day, UsageErrorCode, "91010"}: 1, {day, UsageErrorCode, "60000"}: 1, {day, UsageErrorCode, "other"}: 1,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v\nwant %v", got, want)
	}
	// Counted again: added up.
	b.onInteraction(b.s, slash(testMain, member(user), "help"))
	fd.take()
	b.flushUsage(ctx)
	if got, _ := s.Usage(ctx, day); got[UsageKey{day, UsageCommand, "help"}] != 4 {
		t.Fatal(got)
	}
	// The database is away: the counts wait for the next flush.
	b.countUsage(UsageCommand, "code")
	if _, err := s.pool.Exec(ctx, `ALTER TABLE usage_daily RENAME TO usage_daily_away`); err != nil {
		t.Fatal(err)
	}
	b.flushUsage(ctx)
	if _, err := s.pool.Exec(ctx, `ALTER TABLE usage_daily_away RENAME TO usage_daily`); err != nil {
		t.Fatal(err)
	}
	b.flushUsage(ctx)
	if got, _ := s.Usage(ctx, day); got[UsageKey{day, UsageCommand, "code"}] != 1 {
		t.Fatal("lost on a failed flush", got)
	}
	noIDs(t, s, user, "731900000000000222", "731900000000000333", testMod, "123456")
}

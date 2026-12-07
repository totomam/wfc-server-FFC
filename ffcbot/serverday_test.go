package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func utc(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestServerDayBoundaries(t *testing.T) {
	for _, c := range []struct{ at, want string }{
		// Winter (EST, UTC-5): reset at 11:00 UTC.
		{"2026-12-07 10:59", "2026-12-06"},
		{"2026-12-07 11:00", "2026-12-07"},
		{"2026-12-07 04:59", "2026-12-06"}, // just before local midnight: still the previous server day
		{"2026-12-07 23:59", "2026-12-07"},
		// Summer (EDT, UTC-4): reset at 10:00 UTC.
		{"2027-07-01 09:59", "2027-06-30"},
		{"2027-07-01 10:00", "2027-07-01"},
		// Spring forward, Sunday 2027-03-14 02:00 EST -> 03:00 EDT: that day's reset is 06:00 EDT = 10:00 UTC.
		{"2027-03-13 10:59", "2027-03-12"}, // Saturday still EST: reset 11:00 UTC
		{"2027-03-13 11:00", "2027-03-13"},
		{"2027-03-14 09:59", "2027-03-13"},
		{"2027-03-14 10:00", "2027-03-14"},
		// Fall back, Sunday 2026-11-01 02:00 EDT -> 01:00 EST: that day's reset is 06:00 EST = 11:00 UTC.
		{"2026-10-31 09:59", "2026-10-30"}, // Saturday still EDT: reset 10:00 UTC
		{"2026-10-31 10:00", "2026-10-31"},
		{"2026-11-01 10:59", "2026-10-31"},
		{"2026-11-01 11:00", "2026-11-01"},
	} {
		if got := defaultServerDay(utc(c.at)); got != c.want {
			t.Errorf("%s UTC -> %s, want %s", c.at, got, c.want)
		}
	}
}

func TestServerDayCustomAndErrors(t *testing.T) {
	f, err := ServerDay("UTC", 0)
	if err != nil || f(utc("2026-12-07 00:00")) != "2026-12-07" || f(utc("2026-12-06 23:59")) != "2026-12-06" {
		t.Fatal(err)
	}
	if _, err := ServerDay("Mars/Olympus", 6); err == nil {
		t.Fatal("bad zone accepted")
	}
	if _, err := ServerDay(DefaultDayZone, 24); err == nil {
		t.Fatal("bad hour accepted")
	}
}

func TestReplayCapsFollowServerDay(t *testing.T) {
	// Winter: server day 2026-12-06 runs to 2026-12-07 11:00 UTC. Three sessions late in that server day (all after UTC
	// midnight) fill the pair's budget; a 4th at 10:59 UTC is capped, a 5th at 11:00 UTC is a new server day.
	in := []RatedInput{
		m(1, "x", "y", sc(1, 0, 0), utc("2026-12-07 01:00")),
		m(2, "x", "y", sc(1, 0, 0), utc("2026-12-07 05:00")),
		m(3, "x", "y", sc(0, 1, 0), utc("2026-12-07 09:00")),
		m(4, "x", "y", sc(1, 0, 0), utc("2026-12-07 10:59")),
		m(5, "x", "y", sc(1, 0, 0), utc("2026-12-07 11:00")),
	}
	_, d := Replay(in)
	if !d[3].Rated || d[4].Rated || !d[4].Capped || !d[5].Rated {
		t.Fatal(d[3], d[4], d[5])
	}
	// The same sessions with a UTC-midnight day: 1-4 are one day (4 capped), 5 is the same UTC day -> capped too.
	utcDay, _ := ServerDay("UTC", 0)
	_, du := ReplayWith(in, utcDay)
	if du[4].Rated || du[5].Rated {
		t.Fatal("UTC day", du[4], du[5])
	}
	// Spring-forward Sunday: the reset is 10:00 UTC, so 09:59 and 10:00 UTC are different server days.
	dst := []RatedInput{
		m(10, "x", "y", sc(1, 0, 0), utc("2027-03-14 07:00")),
		m(11, "x", "y", sc(1, 0, 0), utc("2027-03-14 08:00")),
		m(12, "x", "y", sc(1, 0, 0), utc("2027-03-14 09:00")),
		m(13, "x", "y", sc(1, 0, 0), utc("2027-03-14 09:59")),
		m(14, "x", "y", sc(1, 0, 0), utc("2027-03-14 10:00")),
	}
	_, dd := Replay(dst)
	if dd[13].Rated || !dd[14].Rated {
		t.Fatal("DST", dd[13], dd[14])
	}
}

func TestConfigRatingDay(t *testing.T) {
	base := `{"app_id":"1579236768094617702","api_base":"http://127.0.0.1","database_url":"x",
	"guilds":[{"guild_id":"1579260158918533210","links_channel":"1579261255921836132","battle_channel":"1579262046266990698",
	"leaderboard_channel":"1579262434668060794","modqueue_channel":"1579262626985148606","mod_role":"1579260848072032417"}]`
	p := filepath.Join(t.TempDir(), "c.json")
	load := func(extra string) (*Config, error) {
		os.WriteFile(p, []byte(base+extra+"}"), 0o600) //nolint:errcheck
		return LoadConfig(p)
	}
	c, err := load("") // no rating_day: 06:00 America/New_York
	if err != nil || c.DayOf()(utc("2026-12-07 10:59")) != "2026-12-06" || c.DayOf()(utc("2026-12-07 11:00")) != "2026-12-07" {
		t.Fatal(err)
	}
	c, err = load(`,"rating_day":{"zone":"Europe/London","reset_hour":0}`)
	if err != nil || c.DayOf()(utc("2026-12-07 00:00")) != "2026-12-07" {
		t.Fatal(err)
	}
	c, err = load(`,"rating_day":{"reset_hour":0}`) // zone defaults, hour 0 kept (not replaced by 6)
	if err != nil || c.DayOf()(utc("2026-12-07 05:00")) != "2026-12-07" || c.DayOf()(utc("2026-12-07 04:59")) != "2026-12-06" {
		t.Fatal(err)
	}
	if _, err := load(`,"rating_day":{"zone":"Nowhere/Zone"}`); err == nil || !strings.Contains(err.Error(), "rating_day") {
		t.Fatal(err)
	}
	if _, err := load(`,"rating_day":{"reset_hour":25}`); err == nil {
		t.Fatal("hour 25 accepted")
	}
}

func TestWeeklyPostZone(t *testing.T) {
	base := `{"app_id":"1579236768094617702","api_base":"http://127.0.0.1","database_url":"x",
	"guilds":[{"guild_id":"1579260158918533210","links_channel":"1579261255921836132","battle_channel":"1579262046266990698",
	"leaderboard_channel":"1579262434668060794","modqueue_channel":"1579262626985148606","mod_role":"1579260848072032417"}],`
	p := filepath.Join(t.TempDir(), "c.json")
	load := func(w string) *Config {
		os.WriteFile(p, []byte(base+`"weekly_post":`+w+"}"), 0o600) //nolint:errcheck
		c, err := LoadConfig(p)
		if err != nil {
			t.Fatal(w, err)
		}
		return c
	}
	// Default: Monday 13:00 America/New_York = 18:00 UTC in winter, 17:00 UTC in summer.
	c := load(`{"enabled":true,"weekday":"Monday"}`)
	for _, x := range []struct {
		at  string
		due bool
	}{
		{"2026-12-07 17:59", false}, {"2026-12-07 18:00", true}, // Monday, EST
		{"2027-07-05 16:59", false}, {"2027-07-05 17:00", true}, // Monday, EDT
		{"2026-12-08 18:00", false}, // Tuesday
		{"2026-12-08 04:00", true},  // still Monday 23:00 in New York
	} {
		key, due := c.WeeklyPost.Due(utc(x.at))
		if due != x.due {
			t.Errorf("%s: due %v, want %v (key %s)", x.at, due, x.due, key)
		}
	}
	if key, _ := c.WeeklyPost.Due(utc("2026-12-08 04:00")); key != "2026-12-07" {
		t.Fatal(key) // the once-a-week key is the local date
	}
	// The old setting still works: hour_utc alone = that hour in UTC.
	old := load(`{"enabled":true,"weekday":"Monday","hour_utc":18}`)
	if _, due := old.WeeklyPost.Due(utc("2026-12-07 18:00")); !due {
		t.Fatal("hour_utc")
	}
	if _, due := old.WeeklyPost.Due(utc("2026-12-08 04:00")); due {
		t.Fatal("hour_utc is UTC, Tuesday 04:00 UTC is not Monday")
	}
	os.WriteFile(p, []byte(base+`"weekly_post":{"enabled":true,"weekday":"Monday","zone":"Nowhere/X"}}`), 0o600) //nolint:errcheck
	if _, err := LoadConfig(p); err == nil {
		t.Fatal("bad zone accepted")
	}
}

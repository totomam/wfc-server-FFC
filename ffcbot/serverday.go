package main

import (
	"fmt"
	"time"
	_ "time/tzdata" // zone data inside the binary: the systemd sandbox may not expose /usr/share/zoneinfo
)

// Server day (owner decision 2026-12-07): the rating caps (PairDailyRated, PlayerDailyRated) count per SERVER day,
// which starts at ResetHour:00 local time in Zone (default 06:00 America/New_York: 11:00 UTC in winter, 10:00 UTC in
// summer, following daylight saving). A session belongs to the server day in which it STARTED.
//
// The rating caps use it here. The playtime-XP cap (XPPerDayCap) follows the game server's ffc_playtime_daily rows,
// which use the same server day (config.xml <discordBot><dayResetZone>/<dayResetHour>; rows from before that change
// are UTC days). The weekly post has its own zone setting (weekly_post.zone, default America/New_York). Times shown in
// posts are Discord timestamps, which every viewer sees in their own time zone.

const (
	DefaultDayZone      = "America/New_York"
	DefaultDayResetHour = 6
)

// DayFunc maps a session start to its server-day key ("2006-01-02" of the day it belongs to).
type DayFunc func(time.Time) string

// ServerDay returns the DayFunc for a reset at resetHour:00 in zone.
func ServerDay(zone string, resetHour int) (DayFunc, error) {
	if resetHour < 0 || resetHour > 23 {
		return nil, fmt.Errorf("reset hour %d must be 0..23", resetHour)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("time zone %q: %w", zone, err)
	}
	return func(t time.Time) string {
		l := t.In(loc)
		day := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
		if l.Hour() < resetHour {
			day = day.AddDate(0, 0, -1) // before today's reset: still yesterday's server day
		}
		return day.Format("2006-01-02")
	}, nil
}

// defaultServerDay: 06:00 America/New_York (the embedded zone data makes this infallible).
var defaultServerDay = func() DayFunc {
	f, err := ServerDay(DefaultDayZone, DefaultDayResetHour)
	if err != nil {
		panic(err)
	}
	return f
}()

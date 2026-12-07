package common

import (
	"fmt"
	"os"
	"sync"
	"time"
	_ "time/tzdata" // zone data inside the binary: the systemd sandbox may not expose /usr/share/zoneinfo
)

// Server day (owner decision 2026-12-07): the FFC server's "day" starts at 06:00 America/New_York (DST-aware: 11:00
// UTC in winter, 10:00 UTC in summer). config.xml <discordBot><dayResetZone>/<dayResetHour> change it. The Discord
// data (ffc_playtime_daily rows, the bot API's today / last-7-days playtime) uses it; the bot uses the same rule for
// its rating caps.

const (
	DefaultDayResetZone = "America/New_York"
	DefaultDayResetHour = 6
)

// ServerDay is a day rule: a day starts at Hour:00 local time in Loc.
type ServerDay struct {
	Loc  *time.Location
	Hour int
}

// NewServerDay builds the rule for zone (IANA name) and hour (0..23).
func NewServerDay(zone string, hour int) (ServerDay, error) {
	if hour < 0 || hour > 23 {
		return ServerDay{}, fmt.Errorf("day reset hour %d must be 0..23", hour)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return ServerDay{}, fmt.Errorf("day reset zone %q: %w", zone, err)
	}
	return ServerDay{Loc: loc, Hour: hour}, nil
}

// start: the reset that begins the server day containing t.
func (d ServerDay) start(t time.Time) time.Time {
	l := t.In(d.Loc)
	s := time.Date(l.Year(), l.Month(), l.Day(), d.Hour, 0, 0, 0, d.Loc)
	if l.Before(s) {
		p := l.AddDate(0, 0, -1)
		s = time.Date(p.Year(), p.Month(), p.Day(), d.Hour, 0, 0, 0, d.Loc)
	}
	return s
}

// Date: the server day containing t, as UTC midnight of its date (the form a DATE column and "2006-01-02" use).
func (d ServerDay) Date(t time.Time) time.Time {
	s := d.start(t)
	return time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, time.UTC)
}

// Bounds: the start (inclusive) and end (exclusive) instants of the server day containing t.
func (d ServerDay) Bounds(t time.Time) (from, to time.Time) {
	return d.start(t), d.NextReset(t)
}

// NextReset: the first reset strictly after t.
func (d ServerDay) NextReset(t time.Time) time.Time {
	s := d.start(t)
	n := s.AddDate(0, 0, 1)
	return time.Date(n.Year(), n.Month(), n.Day(), d.Hour, 0, 0, 0, d.Loc)
}

var (
	serverDayMu sync.RWMutex
	serverDay   = mustServerDay(DefaultDayResetZone, DefaultDayResetHour)
)

func mustServerDay(zone string, hour int) ServerDay {
	d, err := NewServerDay(zone, hour)
	if err != nil {
		panic(err)
	}
	return d
}

// SetServerDay replaces the process-wide day rule (GetConfig calls it).
func SetServerDay(d ServerDay) {
	serverDayMu.Lock()
	serverDay = d
	serverDayMu.Unlock()
}

// CurrentServerDay: the process-wide day rule.
func CurrentServerDay() ServerDay {
	serverDayMu.RLock()
	defer serverDayMu.RUnlock()
	return serverDay
}

// applyDayConfig fills the <discordBot> day defaults and installs the rule; a bad value keeps the default and is
// reported on stderr (the server still starts).
func applyDayConfig(c *DiscordBotConfig) {
	if c.DayResetZone == "" {
		c.DayResetZone = DefaultDayResetZone
	}
	if c.DayResetHour == nil {
		h := DefaultDayResetHour
		c.DayResetHour = &h
	}
	d, err := NewServerDay(c.DayResetZone, *c.DayResetHour)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config.xml <discordBot>:", err, "- using", DefaultDayResetZone, DefaultDayResetHour)
		d = mustServerDay(DefaultDayResetZone, DefaultDayResetHour)
	}
	SetServerDay(d)
}

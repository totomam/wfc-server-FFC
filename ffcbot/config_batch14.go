package main

import (
	"errors"
	"net"
	"time"
)

// Batch 14 config keys (all optional; embedded in Config, so they sit at the top level of ffcbot.json):
//
//	"dns_ip": "66.42.113.101"            /dns and the DNS error codes show it; empty = "ask a mod"
//	"leaderboard_inactive_days": 30      no rated session in this many days = off the leaderboard (rating kept)
//	"rating_decay": {"enabled": false, "points_per_week": 5, "floor": 1000}
//	                                     OFF by default: past the inactive days, a rating above floor loses
//	                                     points_per_week for every full week, applied when the player plays again
//	"integrity_summary": {...}           the weekly integrity summary in the main mod log (integrity.go)
//	"watchdog_minutes": 5                exit (systemd restarts the bot) when the gateway was silent this long
type Batch14 struct {
	DNSIP                   string           `json:"dns_ip,omitempty"`
	LeaderboardInactiveDays int              `json:"leaderboard_inactive_days,omitempty"`
	RatingDecay             RatingDecay      `json:"rating_decay"`
	Integrity               IntegritySummary `json:"integrity_summary"`
	WatchdogMinutes         int              `json:"watchdog_minutes,omitempty"`
}

// RatingDecay: the optional slow decay of inactive ratings (off by default).
type RatingDecay struct {
	Enabled       bool    `json:"enabled"`
	PointsPerWeek float64 `json:"points_per_week,omitempty"` // default 5
	Floor         float64 `json:"floor,omitempty"`           // default StartRating; a rating at or under it never decays
}

const (
	DefaultInactiveDays    = 30
	DefaultDecayPerWeek    = 5.0
	DefaultWatchdogMinutes = 5
)

func (c *Config) validateBatch14() []error {
	var errs []error
	if c.DNSIP != "" {
		if ip := net.ParseIP(c.DNSIP); ip == nil || ip.To4() == nil {
			errs = append(errs, errors.New("dns_ip must be an IPv4 address (the DS has no IPv6)"))
		}
	}
	if d := c.LeaderboardInactiveDays; d < 0 || d > 3650 {
		errs = append(errs, errors.New("leaderboard_inactive_days must be 1..3650 (0 or missing = 30)"))
	}
	if d := c.RatingDecay; d.PointsPerWeek < 0 || d.PointsPerWeek > 100 || d.Floor < 0 {
		errs = append(errs, errors.New("rating_decay: points_per_week must be 0..100 and floor >= 0"))
	}
	if m := c.WatchdogMinutes; m != 0 && (m < 2 || m > 60) {
		errs = append(errs, errors.New("watchdog_minutes must be 2..60 (0 or missing = 5)"))
	}
	errs = append(errs, c.Integrity.validate()...)
	return errs
}

// InactiveWindow: how long without a rated session before a player leaves the leaderboard.
func (c *Config) InactiveWindow() time.Duration {
	d := c.LeaderboardInactiveDays
	if d <= 0 {
		d = DefaultInactiveDays
	}
	return time.Duration(d) * 24 * time.Hour
}

// InactiveDays: InactiveWindow in days, for texts.
func (c *Config) InactiveDays() int { return int(c.InactiveWindow() / (24 * time.Hour)) }

// Decay: the decay rule with its defaults (Enabled false = no decay).
func (c *Config) Decay() DecayRule {
	d := c.RatingDecay
	r := DecayRule{Enabled: d.Enabled, PerWeek: d.PointsPerWeek, Floor: d.Floor, After: c.InactiveWindow()}
	if r.PerWeek == 0 {
		r.PerWeek = DefaultDecayPerWeek
	}
	if r.Floor == 0 {
		r.Floor = StartRating
	}
	return r
}

// Watchdog: the gateway silence that makes the bot exit.
func (c *Config) Watchdog() time.Duration {
	m := c.WatchdogMinutes
	if m == 0 {
		m = DefaultWatchdogMinutes
	}
	return time.Duration(m) * time.Minute
}

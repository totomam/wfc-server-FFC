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
//	"integrity_summary": {...}           the weekly integrity summary in the main mod log (integrity.go)
//	"watchdog_minutes": 5                exit (systemd restarts the bot) when the gateway was silent this long
type Batch14 struct {
	DNSIP                   string           `json:"dns_ip,omitempty"`
	LeaderboardInactiveDays int              `json:"leaderboard_inactive_days,omitempty"`
	Integrity               IntegritySummary `json:"integrity_summary"`
	WatchdogMinutes         int              `json:"watchdog_minutes,omitempty"`
}

// rating_decay was removed in batch 16 (owner; it was pending and off): an inactive rating stays as it is.

const (
	DefaultInactiveDays    = 30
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

// Watchdog: the gateway silence that makes the bot exit.
func (c *Config) Watchdog() time.Duration {
	m := c.WatchdogMinutes
	if m == 0 {
		m = DefaultWatchdogMinutes
	}
	return time.Duration(m) * time.Minute
}

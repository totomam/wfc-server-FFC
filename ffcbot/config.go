package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config is /etc/ffc/ffcbot.json (non-secret). Secrets are files: the Discord bot token and the server's bot API key,
// read from systemd credentials ($CREDENTIALS_DIRECTORY/discord-token, .../bot-api-key) when present, else from
// TokenFile / APIKeyFile.
type Config struct {
	AppID         string        `json:"app_id"`
	TokenFile     string        `json:"token_file"`
	APIBase       string        `json:"api_base"`
	APIKeyFile    string        `json:"api_key_file"`
	DatabaseURL   string        `json:"database_url"`
	AnnounceLinks bool          `json:"announce_links"`
	WeeklyPost    WeeklyPost    `json:"weekly_post"`
	RatingDay     RatingDay     `json:"rating_day"`
	Seasons       Seasons       `json:"seasons"`
	RankXPTable   []int         `json:"rank_xp,omitempty"` // season XP for Rank 1..10; empty = DefaultRankXP
	Guilds        []GuildConfig `json:"guilds"`

	dayOf   DayFunc    // from RatingDay, set by Validate
	seasons SeasonRule // from RatingDay + Seasons, set by Validate
}

// Seasons: XP seasons (ranks.go). Quarters start at the rating day's reset (06:00 America/New_York by default);
// Season 1 runs from launch to FirstSeasonEnd ("YYYY-MM-DD", a quarter start; default 2027-04-01).
type Seasons struct {
	FirstSeasonEnd string `json:"first_season_end"`
}

const DefaultFirstSeasonEnd = "2027-04-01"

// SeasonRule: the configured season rule (the default one before Validate).
func (c *Config) SeasonRule() SeasonRule {
	if c.seasons.Loc == nil {
		r, err := NewSeasonRule(DefaultDayZone, DefaultDayResetHour, DefaultFirstSeasonEnd)
		if err != nil {
			panic(err)
		}
		return r
	}
	return c.seasons
}

// RatingDay: when the server day of the rating caps starts (serverday.go). Missing fields take the defaults
// ("America/New_York", 6).
type RatingDay struct {
	Zone      string `json:"zone"`
	ResetHour *int   `json:"reset_hour"`
}

// DayOf: the server-day function (the default one before Validate).
func (c *Config) DayOf() DayFunc {
	if c.dayOf == nil {
		return defaultServerDay
	}
	return c.dayOf
}

// WeeklyPost: the weekly leaderboard post, at Hour:00 on Weekday in Zone (default Monday 13:00 America/New_York, the
// server's own time zone). The old "hour_utc" key is still read: alone, it means that hour in UTC.
type WeeklyPost struct {
	Enabled bool   `json:"enabled"`
	Weekday string `json:"weekday"` // e.g. "Monday"
	Hour    *int   `json:"hour"`    // 0..23, local to Zone
	Zone    string `json:"zone"`    // IANA zone
	HourUTC *int   `json:"hour_utc,omitempty"`

	loc  *time.Location
	hour int
}

const (
	DefaultWeeklyHour = 13
	DefaultWeeklyZone = "America/New_York"
)

// GuildConfig: the only servers the bot stays in (the ALLOWLIST), and whether each is trusted. Channel and role ids
// may be left out here and set in the server with /setup (stored in the bot database; /setup values win). Every id
// is a Discord snowflake.
//
// Trusted (2026-12-09, multi-server): ratings, levels and XP are global, so only trusted servers may change results:
// #mod-queue dispute posts, /void, the mod-queue buttons, /unlink-player and the tournament mod commands. Other
// (partner) servers show battle posts, leaderboards and level roles only.
type GuildConfig struct {
	GuildID            string `json:"guild_id"`
	Trusted            bool   `json:"trusted"`
	LinksChannel       string `json:"links_channel,omitempty"`
	BattleChannel      string `json:"battle_channel,omitempty"`
	LeaderboardChannel string `json:"leaderboard_channel,omitempty"`
	ModQueueChannel    string `json:"modqueue_channel,omitempty"`
	TournamentChannel  string `json:"tournament_channel,omitempty"`
	ModRole            string `json:"mod_role,omitempty"`
}

func isSnowflake(s string) bool {
	if len(s) < 15 || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, c.Validate()
}

func (c *Config) Validate() error {
	var errs []error
	if !isSnowflake(c.AppID) {
		errs = append(errs, errors.New("app_id is not a Discord id"))
	}
	if !strings.HasPrefix(c.APIBase, "http://127.0.0.1") && !strings.HasPrefix(c.APIBase, "http://[::1]") && !strings.HasPrefix(c.APIBase, "http://localhost") {
		errs = append(errs, errors.New("api_base must be a loopback http URL (the bot API answers loopback only)"))
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("database_url is empty"))
	}
	if len(c.Guilds) == 0 {
		errs = append(errs, errors.New("no guilds"))
	}
	seen := map[string]bool{}
	for i, g := range c.Guilds {
		if !isSnowflake(g.GuildID) {
			errs = append(errs, fmt.Errorf("guilds[%d].guild_id is not a Discord id", i))
		}
		for name, v := range map[string]string{"links_channel": g.LinksChannel, "battle_channel": g.BattleChannel,
			"leaderboard_channel": g.LeaderboardChannel, "modqueue_channel": g.ModQueueChannel,
			"tournament_channel": g.TournamentChannel, "mod_role": g.ModRole} {
			if v != "" && !isSnowflake(v) {
				errs = append(errs, fmt.Errorf("guilds[%d].%s is not a Discord id", i, name))
			}
		}
		if seen[g.GuildID] {
			errs = append(errs, fmt.Errorf("guilds[%d]: duplicate guild", i))
		}
		seen[g.GuildID] = true
	}
	zone, hour := c.RatingDay.Zone, DefaultDayResetHour
	if zone == "" {
		zone = DefaultDayZone
	}
	if c.RatingDay.ResetHour != nil {
		hour = *c.RatingDay.ResetHour
	}
	if f, err := ServerDay(zone, hour); err != nil {
		errs = append(errs, fmt.Errorf("rating_day: %w", err))
	} else {
		c.dayOf = f
	}
	if len(c.RankXPTable) > 0 {
		if err := ValidRankXP(c.RankXPTable); err != nil {
			errs = append(errs, err)
		}
	}
	first := c.Seasons.FirstSeasonEnd
	if first == "" {
		first = DefaultFirstSeasonEnd
	}
	if r, err := NewSeasonRule(zone, hour, first); err != nil {
		errs = append(errs, fmt.Errorf("seasons: %w", err))
	} else {
		c.seasons = r
	}
	if w := &c.WeeklyPost; w.Enabled {
		if _, ok := weekdays[strings.ToLower(w.Weekday)]; !ok {
			errs = append(errs, errors.New("weekly_post.weekday is not a weekday name"))
		}
		zone, hour := w.Zone, DefaultWeeklyHour
		switch {
		case w.Hour != nil:
			hour = *w.Hour
		case w.HourUTC != nil: // old config: an hour in UTC
			hour = *w.HourUTC
			if zone == "" {
				zone = "UTC"
			}
		}
		if zone == "" {
			zone = DefaultWeeklyZone
		}
		if hour < 0 || hour > 23 {
			errs = append(errs, errors.New("weekly_post.hour must be 0..23"))
		}
		if loc, err := time.LoadLocation(zone); err != nil {
			errs = append(errs, fmt.Errorf("weekly_post.zone: %w", err))
		} else {
			w.loc, w.hour = loc, hour
		}
	}
	return errors.Join(errs...)
}

var weekdays = map[string]time.Weekday{"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday,
	"wednesday": time.Wednesday, "thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday}

func (c *Config) Guild(id string) *GuildConfig {
	for i := range c.Guilds {
		if c.Guilds[i].GuildID == id {
			return &c.Guilds[i]
		}
	}
	return nil
}

// readSecret: systemd credential name first, then the configured file. Never logged.
func readSecret(credName, file string) (string, error) {
	if dir := os.Getenv("CREDENTIALS_DIRECTORY"); dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, credName)); err == nil {
			if s := strings.TrimSpace(string(b)); s != "" {
				return s, nil
			}
		}
	}
	if file == "" {
		return "", fmt.Errorf("no %s credential and no file configured", credName)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", credName, err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("%s is empty", credName)
	}
	return s, nil
}

// Due: whether the weekly post is due at now (the configured weekday, at or after the hour, in the configured zone),
// and that local date as the once-a-week key. Validate must have run.
func (w *WeeklyPost) Due(now time.Time) (string, bool) {
	if !w.Enabled || w.loc == nil {
		return "", false
	}
	l := now.In(w.loc)
	return l.Format("2006-01-02"), l.Weekday() == weekdays[strings.ToLower(w.Weekday)] && l.Hour() >= w.hour
}

// RankTable: the rank thresholds to use (the config's rank_xp, else DefaultRankXP). Validate must have accepted it.
func (c *Config) RankTable() [MaxRank]int {
	if len(c.RankXPTable) != MaxRank {
		return DefaultRankXP
	}
	var t [MaxRank]int
	copy(t[:], c.RankXPTable)
	return t
}

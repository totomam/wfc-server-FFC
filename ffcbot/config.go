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
	Guilds        []GuildConfig `json:"guilds"`
}

type WeeklyPost struct {
	Enabled bool   `json:"enabled"`
	Weekday string `json:"weekday"`  // e.g. "Monday"
	HourUTC int    `json:"hour_utc"` // 0..23
}

// GuildConfig: the only servers the bot stays in. Every id is a Discord snowflake.
type GuildConfig struct {
	GuildID            string `json:"guild_id"`
	LinksChannel       string `json:"links_channel"`
	BattleChannel      string `json:"battle_channel"`
	LeaderboardChannel string `json:"leaderboard_channel"`
	ModQueueChannel    string `json:"modqueue_channel"`
	ModRole            string `json:"mod_role"`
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
		for name, v := range map[string]string{"guild_id": g.GuildID, "links_channel": g.LinksChannel, "battle_channel": g.BattleChannel,
			"leaderboard_channel": g.LeaderboardChannel, "modqueue_channel": g.ModQueueChannel, "mod_role": g.ModRole} {
			if !isSnowflake(v) {
				errs = append(errs, fmt.Errorf("guilds[%d].%s is not a Discord id", i, name))
			}
		}
		if seen[g.GuildID] {
			errs = append(errs, fmt.Errorf("guilds[%d]: duplicate guild", i))
		}
		seen[g.GuildID] = true
	}
	if c.WeeklyPost.Enabled {
		if _, ok := weekdays[strings.ToLower(c.WeeklyPost.Weekday)]; !ok {
			errs = append(errs, errors.New("weekly_post.weekday is not a weekday name"))
		}
		if c.WeeklyPost.HourUTC < 0 || c.WeeklyPost.HourUTC > 23 {
			errs = append(errs, errors.New("weekly_post.hour_utc must be 0..23"))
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

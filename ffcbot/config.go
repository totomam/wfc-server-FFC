package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config is /etc/ffcbot/ffcbot.json (non-secret). Secrets are files: the Discord bot token and the server's bot API key,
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
	RankXPTable   []int         `json:"rank_xp,omitempty"` // season XP for Rank 1..6; empty = DefaultRankXP
	Guilds        []GuildConfig `json:"guilds"`
	// MainInviteURL: legacy (batch 21: no longer shown; every server is equal). Still accepted so old configs load.
	MainInviteURL string `json:"main_invite_url,omitempty"`
	Batch14              // dns_ip, leaderboard_inactive_days, integrity_summary, watchdog_minutes (config_batch14.go)
	Batch16              // restore_url (config_batch16.go)
	Batch17A             // player UX keys (config_batch17a.go)
	Batch17b             // batch 17b social features: lfb, rating_tiers (config_batch17b.go)
	Batch17C             // tournament_role, tournament_threads, ... (config_batch17c.go)
	Batch22              // tier_labels, vivosaur_names (config_batch22.go)
	Batch27              // owner_contact_name (config_batch27.go)
	Batch125             // rating_modes (modes.go)
	Batch202             // japanese_off (lang.go)
	Batch177             // server_finals (serverfinal.go)
	Batch178             // replay_videos (video.go)
	Batch42              // pair_weekly_rated, established_* (rules42.go)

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

// GuildConfig: the only servers the bot stays in (the ALLOWLIST). Channel and role ids may be left out here and set in
// the server with /setup (stored in the bot database; /setup values win). Every id is a Discord snowflake.
//
// Batch 21 (owner: "Is there any way to remove the main and side server divide?", approved "Yes"): every approved
// server is EQUAL. Ratings, levels and XP are combined across all of them; battle reports are posted in every
// approved server where either player is a member and ping each player only in their home server; mods of any
// approved server settle disputes and run /match, /mod and /restore (the first decision wins); every server keeps
// its own leaderboard view, level roles and tournaments. "main" is optional and legacy: it only supplies defaults
// (the home server of players linked before batch 21 whose server is unknown, and the server whose Administrators
// may use /admin). "trusted" is the older key for it.
type GuildConfig struct {
	GuildID            string `json:"guild_id"`
	Main               bool   `json:"main,omitempty"`    // legacy (batch 21): only for defaults (see above)
	Trusted            bool   `json:"trusted,omitempty"` // legacy (fd767ea): read only to pick the legacy main server
	LinksChannel       string `json:"links_channel,omitempty"`
	BattleChannel      string `json:"battle_channel,omitempty"`
	LeaderboardChannel string `json:"leaderboard_channel,omitempty"`
	ModQueueChannel    string `json:"modqueue_channel,omitempty"`
	TournamentChannel  string `json:"tournament_channel,omitempty"`
	ModRole            string `json:"mod_role,omitempty"`
	// ModRoles (batch 199): more mod roles (modroles199.go).
	ModRoles []string `json:"mod_roles,omitempty"`
	// LogChannel: the mod log (every mod action of every server, season rollovers, bans; batch 43: no longer the bot's
	// start or health alerts, which are journal-only). Optional; /mod setup can set it.
	LogChannel string `json:"log_channel,omitempty"`
	// UpdatesChannel (batch 63): the bot keeps one feature-list post there (updates63.go). Optional.
	UpdatesChannel string `json:"updates_channel,omitempty"`
	// WeeklyScope: the weekly leaderboard post in this server: "global" (everyone) or "server" (only this server's
	// members). Empty = global (batch 21: the same default everywhere). /setup can override it.
	WeeklyScope string `json:"weekly_scope,omitempty"`
	// HeadModRole (batch 21): was the head-mod role. Batch 54 (owner: "There are no owner and head mods, just mods"):
	// read so old configs still load (any value), never used.
	HeadModRole string `json:"head_mod_role,omitempty"`
	GuildUX            // linked_role (config_batch17a.go)
	// TournamentsOff: turned off with /mod setup turn-off (turnoff198.go), never in the file.
	TournamentsOff bool `json:"-"`
}

const (
	ScopeGlobal = "global"
	ScopeServer = "server"
)

// EffectiveWeeklyScope: the weekly post scope with the default (batch 21: global in every server; was global in the
// main server, server-only elsewhere).
func (g GuildConfig) EffectiveWeeklyScope() string {
	switch g.WeeklyScope {
	case ScopeGlobal, ScopeServer:
		return g.WeeklyScope
	}
	return ScopeGlobal
}

// MainGuild: the legacy main server's entry (nil when none is flagged).
func (c *Config) MainGuild() *GuildConfig {
	for k := range c.Guilds {
		if c.Guilds[k].Main {
			return &c.Guilds[k]
		}
	}
	return nil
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

// loopbackURL: a plain http address of this machine (the API key is sent to it unencrypted).
func loopbackURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.User != nil {
		return false
	}
	h := u.Hostname()
	return h == "127.0.0.1" || h == "::1" || h == "localhost"
}

func (c *Config) Validate() error {
	var errs []error
	if !isSnowflake(c.AppID) {
		errs = append(errs, errors.New("app_id is not a Discord id"))
	}
	if !loopbackURL(c.APIBase) {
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
			"tournament_channel": g.TournamentChannel, "mod_role": g.ModRole, "log_channel": g.LogChannel, "updates_channel": g.UpdatesChannel} { // batch 54: head_mod_role unchecked (unused)
			if v != "" && !isSnowflake(v) {
				errs = append(errs, fmt.Errorf("guilds[%d].%s is not a Discord id", i, name))
			}
		}
		for _, r := range g.ModRoles {
			if !isSnowflake(r) {
				errs = append(errs, fmt.Errorf("guilds[%d].mod_roles: %q is not a Discord id", i, r))
			}
		}
		if seen[g.GuildID] {
			errs = append(errs, fmt.Errorf("guilds[%d]: duplicate guild", i))
		}
		seen[g.GuildID] = true
		if g.WeeklyScope != "" && g.WeeklyScope != ScopeGlobal && g.WeeklyScope != ScopeServer {
			errs = append(errs, fmt.Errorf("guilds[%d].weekly_scope must be %q or %q", i, ScopeGlobal, ScopeServer))
		}
	}
	if err := c.pickMain(); err != nil {
		errs = append(errs, err)
	}
	if u := c.MainInviteURL; u != "" && !strings.HasPrefix(u, "https://discord.gg/") && !strings.HasPrefix(u, "https://discord.com/invite/") {
		errs = append(errs, errors.New("main_invite_url must be a https://discord.gg/ or https://discord.com/invite/ link"))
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
	errs = append(errs, c.validateBatch14()...)
	errs = append(errs, c.validateBatch16()...)
	errs = append(errs, c.validateBatch17A()...)
	errs = append(errs, c.validateBatch17b()...)
	errs = append(errs, c.validateBatch17C()...)
	errs = append(errs, c.validateBatch22()...)
	errs = append(errs, c.validateBatch27()...)
	errs = append(errs, c.validateBatch42()...)
	errs = append(errs, c.validateBatch177()...)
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

// pickMain: the legacy main server (batch 21: optional, only used for defaults). At most one guild may say "main":
// true. With none, the first "trusted" guild (the older key) is taken, or the only guild when there is just one;
// several guilds and neither key = no legacy main server, which is fine.
func (c *Config) pickMain() error {
	n := 0
	for _, g := range c.Guilds {
		if g.Main {
			n++
		}
	}
	switch {
	case n == 1:
		return nil
	case n > 1:
		return errors.New("more than one guild has \"main\": true (it is optional; at most one)")
	}
	for k := range c.Guilds {
		if c.Guilds[k].Trusted {
			c.Guilds[k].Main = true
			log.Printf("config: using the first trusted guild %s as the legacy main server (defaults only)", c.Guilds[k].GuildID)
			return nil
		}
	}
	if len(c.Guilds) == 1 {
		c.Guilds[0].Main = true
	}
	return nil
}

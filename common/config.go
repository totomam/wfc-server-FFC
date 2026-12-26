package common

import (
	"encoding/xml"
	"fmt"
	"os"
	"strings"
	"wwfc/logging"

	"github.com/linkdata/deadlock"
)

type Config struct {
	Username        string `xml:"username"`
	Password        string `xml:"password"`
	DatabaseAddress string `xml:"databaseAddress"`
	DatabaseName    string `xml:"databaseName"`

	DefaultAddress       string  `xml:"address"`
	GameSpyAddress       *string `xml:"gsAddress,omitempty"`
	NASAddress           *string `xml:"nasAddress,omitempty"`
	NASPort              string  `xml:"nasPort"`
	NASAddressHTTPS      *string `xml:"nasAddressHttps,omitempty"`
	NASPortHTTPS         string  `xml:"nasPortHttps"`
	PayloadServerAddress string  `xml:"payloadServerAddress"`

	FrontendAddress        string `xml:"frontendAddress"`
	FrontendBackendAddress string `xml:"frontendBackendAddress"`
	BackendAddress         string `xml:"backendAddress"`
	BackendFrontendAddress string `xml:"backendFrontendAddress"`

	EnableHTTPS           bool  `xml:"enableHttps"`
	EnableHTTPSExploitWii *bool `xml:"enableHttpsExploitWii,omitempty"`
	EnableHTTPSExploitDS  *bool `xml:"enableHttpsExploitDS,omitempty"`

	LogLevel  *int   `xml:"logLevel"`
	LogOutput string `xml:"logOutput"`

	CertPath      string `xml:"certPath"`
	KeyPath       string `xml:"keyPath"`
	CertPathWii   string `xml:"certDerPathWii"`
	KeyPathWii    string `xml:"keyPathWii"`
	CertPathDS    string `xml:"certDerPathDS"`
	WiiCertPathDS string `xml:"wiiCertDerPathDS"`
	KeyPathDS     string `xml:"keyPathDS"`

	APISecret string `xml:"apiSecret"`

	// FFC-DECOMP AUD-05 (#266): comma list of 3-letter game code prefixes allowed to log in (NAS login), e.g. "VDE" for
	// Fossil Fighters: Champions. Empty = every game (upstream behaviour). The GameSpy login needs the NAS token, so this
	// also closes GP/Sake for other games.
	AllowedGameCodes string `xml:"allowedGameCodes"`

	AllowDefaultDolphinKeys     bool   `xml:"allowDefaultDolphinKeys"`
	AllowMultipleDeviceIDs      string `xml:"allowMultipleDeviceIDs"`
	AllowConnectWithoutDeviceID bool   `xml:"allowConnectWithoutDeviceID"`

	ServerName string `xml:"serverName,omitempty"`

	EventReporting EventReportingConfig `xml:"eventReporting"`

	// PersonalDataRetentionDays (NET-22): `wwfc purge` clears IP addresses older than this (batch 28, owner: "I agree
	// with your suggestions": friend codes, names, raw result reports, device IDs and ownership checks are kept).
	// Absent = DefaultRetentionDays; 0 or less = purge disabled.
	PersonalDataRetentionDays *int `xml:"personalDataRetentionDays"`

	// ResultPairWindowMinutes (NET-10): a PvP result report is accepted only for two profiles that were in one QR2
	// group within this many minutes (absent or <= 0 = qr2.DefaultPairWindow, 30).
	ResultPairWindowMinutes *int `xml:"resultPairWindowMinutes"`
	// ResultForfeitMinutes (NET-35): a match row with one report (status single) older than this counts as a loss for
	// the side that did not report (absent = database.DefaultForfeitAfter, 15; 0 or less = never).
	ResultForfeitMinutes *int `xml:"resultForfeitMinutes"`

	// OwnerContactName (batch 28, owner: "Instead of a mod it has to be specifically me"; "My username is @totomam"):
	// who the restore page tells players to message in the Discord (plain text, never a link or markup). Absent =
	// DefaultOwnerContactName. Same name as the bot's owner_contact_name.
	OwnerContactName string `xml:"ownerContactName"`
	// PrivacyEmail (batch 171): the address the privacy policy names besides Discord. Absent = Discord only.
	PrivacyEmail string `xml:"privacyEmail"`

	// SelfRestoreEnabled (audit 2026-11-30): kill switch for the public self-service friend-code restore
	// (/ffc/restore_fc, /api/ffc/restore_fc). Absent or false = both return 404; the owner turns it on explicitly.
	// The admin-only /api/ffc/admin/restore_fc (and its undo/requests endpoints) are unaffected either way.
	SelfRestoreEnabled *bool `xml:"selfRestoreEnabled"`
	// SelfRestoreDeviceLimit / SelfRestoreDeviceDays (batch 24, owner): one console may complete at most this many
	// self-service restores in any rolling this-many days; a further valid attempt becomes a pending mod review
	// (needs_admin + R-code), never a refusal. Absent or 0 or less = 3 per 7 days. The admin restore_fc and a mod's
	// review pick are not limited.
	SelfRestoreDeviceLimit *int `xml:"selfRestoreDeviceLimit"`
	SelfRestoreDeviceDays  *int `xml:"selfRestoreDeviceDays"`

	// FFCPatchDir (rollout 2026-11-30): data folder (not in git) for the player patch page /ffc/patch. It holds
	// exactly one patch file (*.xdelta, *.bps or *.ips) and an optional notes.txt shown on the page. Absent = "ffc_patch"
	// in the server working dir. No file there = the page and download are 404.
	FFCPatchDir string `xml:"ffcPatchDir"`

	// AdminLoopbackOnly (ops audit 2026-12-02): true = the admin routes (/api/ban, /api/unban, /api/kick,
	// /api/ffc/admin/...) answer 404 unless the TCP peer is loopback (RemoteAddr only; X-Forwarded-For is ignored).
	// Absent or false keeps the old behavior (reachable on the public HTTP port with the API secret).
	AdminLoopbackOnly bool `xml:"adminLoopbackOnly"`

	// SourceURL (AGPL-3.0 section 13): repository linked from the footer of the served HTML pages. Absent = the
	// default below. The running commit is appended automatically (build info or -ldflags).
	// "request" = the repository is private: the footer offers the source on request in the Discord instead (owner 2026-12-12).
	SourceURL string `xml:"sourceURL"`

	// QR2StrictIP (code audit of release 2dcfbc3, tier 1 item 2): when true, qr2.setProfileID rejects a dwc_pid
	// claim whose UDP source IP doesn't match that profile's own logged-in GPPublicIP (the TCP/GP address).
	// Absent or false (the default) only logs the mismatch and still accepts the claim, as before - players
	// behind carrier-grade NAT or a hotspot can legitimately have different UDP and TCP public addresses, so
	// this is meant to run log-only first to gauge the false-positive rate before anyone turns on enforcement.
	QR2StrictIP *bool `xml:"qr2StrictIP"`
	// QR2IPCheck (batch 37, red team S1): off | watch | enforce. A dwc_pid claim from a QR2 address outside the /24
	// (IPv6: /64) of the profile's GP login: watch (absent = watch) logs and counts it (profile id only), enforce
	// refuses it. qr2/ip_check.go.
	QR2IPCheck string `xml:"qr2IPCheck"`
	// QR2ChallengeCheck (batch 37, red team S1): absent or "enforce" = a QR2 session is authenticated only by the
	// correct gsmsalg challenge reply; "log" = the old behaviour (any reply, the result only logged). A rollback
	// switch in case a real client fails the check. qr2/challenge_verify.go.
	QR2ChallengeCheck string `xml:"qr2ChallengeCheck"`

	// LockdownNewConsoles (ops 2026-12-05): emergency switch, see package ffclockdown. true = NAS login only admits
	// consoles that already have a profile here; new consoles are refused. Absent or false = normal. Read at backend
	// start; POST /api/ffc/admin/lockdown changes it live until the next start.
	LockdownNewConsoles bool `xml:"lockdownNewConsoles"`

	// BalanceEditor: the owner's balance editor page (own HTTPS listener, password login; package editor). Disabled
	// unless <enabled>true</enabled>. CatalogDir is also read by POST /api/ffc/admin/table for the full overlay check.
	BalanceEditor BalanceEditorConfig `xml:"balanceEditor"`

	// DiscordBot: battle records, active playtime and Discord links for the FFC Discord bot (package ffcplay,
	// api/ffc_bot.go). Off unless <enabled>true</enabled>. APIKeyPath: file holding the bot's own API key (header
	// X-Bot-Key on /api/ffc/bot/*, loopback only); no file or an empty one = the bot API answers 404.
	DiscordBot DiscordBotConfig `xml:"discordBot"`

	// FFCStats: aggregate statistics for the ops dashboard (packages ffccollect and ffcplay; FFC.md "Stats
	// collection"). Off unless <enabled>true</enabled>. Records matchmaking searches, battle end details, Bonus
	// Data / boot / news downloads per item, restore page funnel counts, a daily snapshot and (only with
	// <countryDB>) daily login totals per country. Nothing per IP is stored.
	FFCStats FFCStatsConfig `xml:"ffcStats"`
}

// FFCStatsConfig: every key optional; GetConfig fills BackupDir and BackupGlob.
type FFCStatsConfig struct {
	Enabled bool `xml:"enabled"`
	// The daily snapshot's newest-backup age: newest file matching BackupGlob in BackupDir (read-only; only names
	// and modification times are read). Defaults /var/backups and wwfc-*.sql.gz.
	BackupDir  string `xml:"backupDir"`
	BackupGlob string `xml:"backupGlob"`
	// CountryDB: path of an OFFLINE MaxMind-format (.mmdb) country or city database, e.g. DB-IP Lite. Empty (the
	// default) = no country totals. Looked up in memory at login; only per-day per-country counts are stored.
	CountryDB string `xml:"countryDB"`
}

type DiscordBotConfig struct {
	Enabled    bool   `xml:"enabled"`
	APIKeyPath string `xml:"apiKeyPath"`
	// The server day for playtime rows and the bot API's today/7-day totals (serverday.go): starts at DayResetHour:00 in
	// DayResetZone (IANA). Defaults America/New_York and 6.
	DayResetZone string `xml:"dayResetZone"`
	DayResetHour *int   `xml:"dayResetHour"`
}

// BalanceEditorConfig: every key optional; GetConfig fills the defaults below.
type BalanceEditorConfig struct {
	Enabled          bool   `xml:"enabled"`
	Address          string `xml:"address"`          // default 127.0.0.1
	Port             int    `xml:"port"`             // default 8443
	CertPath         string `xml:"certPath"`         // TLS certificate (PEM); required to start
	KeyPath          string `xml:"keyPath"`          // TLS key (PEM); required to start
	PasswordHashPath string `xml:"passwordHashPath"` // argon2id PHC string (sudo -u <service user> wwfc -editor-passwd FILE)
	CatalogDir       string `xml:"catalogDir"`       // <game>[.<mode>].base.json, not in git
	Dir              string `xml:"dir"`              // where publish writes overlays + history; empty = the live table dir
	IdleMinutes      int    `xml:"idleMinutes"`      // session idle timeout, default 15
	MaxHours         int    `xml:"maxHours"`         // session absolute lifetime, default 8
	MaxConns         int    `xml:"maxConns"`         // concurrent connections to the listener, default 32 (more: closed at once)
	MaxConnsPerIP    int    `xml:"maxConnsPerIP"`    // of those, per IPv4 address / IPv6 /64, default 4
}

// Balance editor defaults.
const (
	DefaultEditorAddress       = "127.0.0.1"
	DefaultEditorPort          = 8443
	DefaultEditorPasswordHash  = "/opt/wfc/editor/passwd.hash"
	DefaultEditorCatalogDir    = "/opt/wfc/balance/catalog"
	DefaultEditorIdleMinutes   = 15
	DefaultEditorMaxHours      = 8
	DefaultEditorMaxConns      = 32
	DefaultEditorMaxConnsPerIP = 4
)

// SetDefaults fills the unset balance editor keys.
func (b *BalanceEditorConfig) SetDefaults() {
	if b.Address == "" {
		b.Address = DefaultEditorAddress
	}
	if b.Port <= 0 {
		b.Port = DefaultEditorPort
	}
	if b.PasswordHashPath == "" {
		b.PasswordHashPath = DefaultEditorPasswordHash
	}
	if b.CatalogDir == "" {
		b.CatalogDir = DefaultEditorCatalogDir
	}
	if b.IdleMinutes <= 0 {
		b.IdleMinutes = DefaultEditorIdleMinutes
	}
	if b.MaxHours <= 0 {
		b.MaxHours = DefaultEditorMaxHours
	}
	if b.MaxConns <= 0 {
		b.MaxConns = DefaultEditorMaxConns
	}
	if b.MaxConnsPerIP <= 0 {
		b.MaxConnsPerIP = DefaultEditorMaxConnsPerIP
	}
}

// DefaultRetentionDays is the personal-data retention period when config.xml sets none (NET-22; policy, see
// ffc-decomp docs/sessions/fix03/NET-22.md; human decision 2026-11-10: 1 year).
const DefaultRetentionDays = 365

// DefaultOwnerContactName: the owner's Discord username, the restore page's contact (batch 28).
const DefaultOwnerContactName = "@totomam"

// Self-service restore per-console speed limit defaults (batch 24, owner): 3 restores per rolling 7 days.
const (
	DefaultSelfRestoreDeviceLimit = 3
	DefaultSelfRestoreDeviceDays  = 7
)

type EventReportingConfig struct {
	LogToDatabase bool                    `xml:"logToDatabase"`
	Webhooks      []logging.WebhookConfig `xml:"discord>webhook"`
}

var (
	config       Config
	configLoaded bool
	cmutex       = deadlock.Mutex{}
)

func GetConfig() Config {
	cmutex.Lock()
	defer cmutex.Unlock()

	if configLoaded {
		return config
	}

	data, err := os.ReadFile("config.xml")
	if err != nil {
		panic(err)
	}

	config.AllowDefaultDolphinKeys = true
	config.AllowMultipleDeviceIDs = "never"
	config.AllowConnectWithoutDeviceID = false
	config.ServerName = "WiiLink"

	err = xml.Unmarshal(data, &config)
	if err != nil {
		panic(err)
	}

	if err = checkSecrets(config); err != nil {
		panic(err)
	}

	if config.GameSpyAddress == nil {
		config.GameSpyAddress = &config.DefaultAddress
	}

	if config.NASAddress == nil {
		config.NASAddress = &config.DefaultAddress
	}

	if config.NASAddressHTTPS == nil {
		if config.NASAddress != nil {
			config.NASAddressHTTPS = config.NASAddress
		} else {
			config.NASAddressHTTPS = &config.DefaultAddress
		}
	}

	if config.EnableHTTPSExploitWii == nil {
		enable := true
		config.EnableHTTPSExploitWii = &enable
	}

	if config.EnableHTTPSExploitDS == nil {
		enable := true
		config.EnableHTTPSExploitDS = &enable
	}

	if config.LogLevel == nil {
		level := 4
		config.LogLevel = &level
	}

	if config.PersonalDataRetentionDays == nil {
		days := DefaultRetentionDays
		config.PersonalDataRetentionDays = &days
	}

	if config.OwnerContactName == "" {
		config.OwnerContactName = DefaultOwnerContactName
	}

	if config.SelfRestoreEnabled == nil {
		disabled := false
		config.SelfRestoreEnabled = &disabled
	}
	if config.SelfRestoreDeviceLimit == nil || *config.SelfRestoreDeviceLimit <= 0 {
		limit := DefaultSelfRestoreDeviceLimit
		config.SelfRestoreDeviceLimit = &limit
	}
	if config.SelfRestoreDeviceDays == nil || *config.SelfRestoreDeviceDays <= 0 {
		days := DefaultSelfRestoreDeviceDays
		config.SelfRestoreDeviceDays = &days
	}

	if config.FFCPatchDir == "" {
		config.FFCPatchDir = "ffc_patch"
	}

	if config.QR2StrictIP == nil {
		logOnly := false
		config.QR2StrictIP = &logOnly
	}

	config.BalanceEditor.SetDefaults()

	applyDayConfig(&config.DiscordBot)

	if config.FFCStats.BackupDir == "" {
		config.FFCStats.BackupDir = "/var/backups"
	}
	if config.FFCStats.BackupGlob == "" {
		config.FFCStats.BackupGlob = "wwfc-*.sql.gz"
	}

	if config.LogOutput == "" {
		config.LogOutput = "StdOutAndFile"
	}

	if config.FrontendAddress == "" {
		config.FrontendAddress = "127.0.0.1:29998"
	}

	if config.BackendAddress == "" {
		config.BackendAddress = "127.0.0.1:29999"
	}

	if config.FrontendBackendAddress == "" {
		config.FrontendBackendAddress = config.BackendAddress
	}

	if config.BackendFrontendAddress == "" {
		config.BackendFrontendAddress = config.FrontendAddress
	}

	if config.AllowMultipleDeviceIDs == "true" || config.AllowMultipleDeviceIDs == "yes" {
		config.AllowMultipleDeviceIDs = "always"
	} else if config.AllowMultipleDeviceIDs != "SameIPAddress" {
		config.AllowMultipleDeviceIDs = "never"
	}

	configLoaded = true

	return config
}

func (c Config) RegisterWebhooks() {
	for _, webhook := range c.EventReporting.Webhooks {
		webhook.RegisterWebhook()
	}
}

// exampleSecrets are values shipped in config_example.xml, now or before (NET-33).
var exampleSecrets = map[string]bool{
	"password":           true,
	"hQ3f57b3tW2WnjJH3v": true,
}

// checkSecrets refuses a config that still has a placeholder or example DB password or API secret.
func checkSecrets(c Config) error {
	for name, value := range map[string]string{"password": c.Password, "apiSecret": c.APISecret} {
		if strings.HasPrefix(value, "CHANGE_ME") || exampleSecrets[value] {
			return fmt.Errorf("config.xml: <%s> is still the example value %q; set a real one", name, value)
		}
	}
	return nil
}

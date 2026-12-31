package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// cfg: the current config (replaced as a whole on reload; never modified in place).
func (b *Bot) cfg() *Config { return b.cfgp.Load() }

type Bot struct {
	cfgp    atomic.Pointer[Config] // swapped by a SIGHUP reload (main.go)
	cfgPath string
	s       *discordgo.Session
	api     *ServerAPI
	store   *Store
	now     func() time.Time

	battlesRead atomic.Pointer[time.Time] // batch 124: battlesReadAt (serverresults.go)
	resultsRead atomic.Pointer[time.Time] // batch 198: when the server's results were last read, nil = they can't be (holdPost)
	pastDue     atomic.Bool               // batch 177: older battles to add (pastbattles.go)

	mu     sync.Mutex // match state changes (buttons, mod actions, ticker) one at a time
	postMu sync.Mutex // battle posts one at a time (the poll loop and the retry in tick)
	rankMu sync.Mutex // rank role syncs one at a time (the 15-min loop and a season rollover)

	namesMu sync.Mutex
	names   map[string]nameEntry // guild:user -> display name

	gmu    sync.RWMutex             // effective per-server settings (guilds.go)
	gs     map[string]GuildConfig   // allowlisted server -> config file + /setup overrides
	gorder []string                 // config order
	gset   map[string]GuildSettings // raw /setup rows (champion role and holder)

	health healthState   // game API / polling health for the mod log (health.go)
	status statusState   // batch 14: presence and status embed (status.go)
	wd     watchdogState // batch 14: gateway watchdog (watchdog.go)

	cacheMu   sync.Mutex
	banned    map[string]bool   // Discord ids with a banned linked profile (cached, bans.go)
	ignOf     map[string]string // Discord id -> in-game name (cached)
	codeOf    map[string]string // Discord id -> friend code of the first linked profile (cached)
	cacheAt   time.Time
	syncCount int // rank syncs since start (every 4th also re-checks members whose rank didn't change)

	// cacheFail (batch 52, bot audit UX-12): when a refresh with no ban list at all last failed; the next one waits
	// bannedRetry (every caller waited the full API timeout while the game server was down).
	cacheFail time.Time
	// cacheBg (batch 52, bot audit T1): a background refresh started by cachedCodeMap is running
	cacheBg atomic.Bool
	// rankAbsent (batch 52, bot audit B10): "guild:user" of linked players who aren't in that server, so the
	// syncs between two full ones don't look them up again; cleared by every full sync. Under rankMu.
	rankAbsent map[string]bool

	noPace bool // tests: no pause between the edits of a bulk re-render (features.go pace)

	linkCards linkCards // batch 198: the cards with a link code (linkcard.go)

	cool   cooldowns   // batch 16: per-user cooldowns on public answers (cooldown.go)
	ux     uxState     // batch 17a: player UX (ux.go)
	b17    social17b   // batch 17b: social features (hooks17b.go)
	dash   dashState   // batch 17c: the mod dashboard (mod_dashboard.go)
	b58    b58State    // batch 58: the waiting "Add a match" cards (fix58.go)
	b59    b59State    // batch 59: the waiting tournament create / edit cards and nudge times (tourn59.go)
	b60    b60State    // batch 60: one challenge sent at a time (find60.go)
	sticky stickyState // batch 19: the panel and boards stay at the bottom (sticky.go)

	cdn *http.Client // batch 23: downloads of a mod's tier-list image (tierimage.go); nil = a client with a timeout

	vivoEmoji atomic.Pointer[VivoIcons] // batch 25: the icon emojis of /vivo (vivo_emoji.go); nil = plain labels

	acProf acProfileCache // batch 31: autocomplete's last answer per player (pickers.go)
	usage  usageState     // batch 38: command and button counts, no user ids (batch38_usage.go)
	online onlineState    // batch 38: the hourly online profile for "Busiest" (batch38_besttime.go)
	regs   regularsState  // batch 38: regulars not seen lately, cached (batch38_regulars.go)
}

type nameEntry struct {
	name string
	at   time.Time
}

const (
	pollBattlesEvery = 10 * time.Second
	pollLinksEvery   = 2 * time.Second
	tickEvery        = time.Minute
	rankSyncEvery    = 15 * time.Minute
	nameTTL          = 10 * time.Minute
	nameRetry        = 30 * time.Second // batch 52 (bot audit B15): how long a name from a failed lookup is kept
)

func (b *Bot) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}

// ---------------------------------------------------------------- commands

// Command list (batch 16, owner): player commands first; the mod commands are grouped (/match, /mod, /restore,
// /tournament-admin) and hidden from regular members with DefaultMemberPermissions (Manage Messages; /setup: Manage
// Server). That is only what Discord SHOWS: server admins can change it under Server Settings > Integrations, and
// the bot's own checks (CanModerate, CanRunTournament, CanSetup) stay the real gate. Every server gets this exact
// list by a bulk overwrite (onGuildCreate, reloadConfig), so commands removed here disappear from Discord.
//
// Batch 31: /mod (with the setup group since batch 29) stays at Manage Messages. Discord's default_member_permissions
// needs ALL of its bits and is per command, not per subcommand, so "Manage Messages or Manage Server" can't be said:
// Manage Server would hide /mod from mods who only have Manage Messages (the many), no default would show it to every
// player. Administrators and the owner always see it; a mod role without Manage Messages gets a note in the setup answer
// (setup_check.go; a server can also allow /mod under Server Settings > Integrations).
var (
	permModOnly   int64 = discordgo.PermissionManageMessages
	permSetupOnly int64 = discordgo.PermissionManageGuild
)

var commands = []*discordgo.ApplicationCommand{
	{Name: "link", Description: "Link your game to Discord (asks for your friend code)", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "friend_code", Description: "Your in-game friend code (12 digits), e.g. 123456 789012", Required: true},
	}},
	{Name: "code", Description: "Show your friend code, for friends with the US and the Japanese game", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "name", Description: "Which in-game name (if you linked more than one)", Autocomplete: true},
	}},

	// Batch 29: /profile absorbs /h2h (player, versus) and /reports (your waiting matches with Report buttons).
	{Name: "profile", Description: "Your card, or a player's (with your record vs them)", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionUser, Name: "player", Description: "A player: their card and your record against them"},
		{Type: discordgo.ApplicationCommandOptionUser, Name: "versus", Description: "Compare the first player with this one instead of you"},
	}},
	{Name: "leaderboard", Description: "The rating leaderboard", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "scope", Description: "Everyone (default) or only this server's members",
			Choices: []*discordgo.ApplicationCommandOptionChoice{{Name: "Everyone", Value: "global"}, {Name: "This server", Value: "here"}}},
		{Type: discordgo.ApplicationCommandOptionInteger, Name: "page", Description: "Page (20 players each)", MinValue: ptrF(1)},
		{Type: discordgo.ApplicationCommandOptionString, Name: "tier", Description: "All tiers, or only one",
			Choices: leaderboardTierChoices()}, // batch 44
	}},
	helpCommand,
	{Name: "settings", Description: "Ranked or Casual, leaderboards, home server; unlink a game or delete your data", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionBoolean, Name: "hide_from_leaderboard", Description: "Hide you from the leaderboards (your rating is kept)"},
		// Batch 29: /unlink and /forget-me folded in (their confirm steps unchanged).
		{Type: discordgo.ApplicationCommandOptionString, Name: "unlink", Description: "Unlink one of your games (pick its friend code)", Autocomplete: true},
		{Type: discordgo.ApplicationCommandOptionBoolean, Name: "forget_me", Description: "Delete your FFC BOT data and unlink your games (asks first)"},
	}},
	tournamentCommand,
	// Mods: one command (batch 29): /mod with the groups match, restore, tournament and rating (zmod_groups.go).
	modCommand,
	// Batch 43: the owner's server and bot tools (Administrator; admin43.go).
	adminCommand,
}

// setupCommand: the old /setup's options; since batch 29 they are /mod setup channels (batch 54; mod_role is
// /admin mod-role; zmod_groups.go builds the group). Kept as a command value so the batches that add options (hooks17b.go) still append here.
var setupCommand = &discordgo.ApplicationCommand{Name: "setup", Description: "Server admins: set this server's FFC BOT channels and mod role", DefaultMemberPermissions: &permSetupOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "links_channel", Description: "Link posts: who linked a game", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "battle_channel", Description: "Match posts: every match with its score", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "leaderboard_channel", Description: "Monday leaderboard and highlights", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "modqueue_channel", Description: "Notes for mods: tournaments, and matches that wait for a mod", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "tournament_channel", Description: "Tournaments: sign-ups, brackets and sets", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionRole, Name: "mod_role", Description: "The mod role"},
		{Type: discordgo.ApplicationCommandOptionString, Name: "weekly_scope", Description: "Weekly leaderboard: everyone, or only this server's members",
			Choices: []*discordgo.ApplicationCommandOptionChoice{{Name: "Everyone", Value: ScopeGlobal}, {Name: "This server only", Value: ScopeServer}}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "log_channel", Description: "Mod log: what the mods did, with Undo", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		statusChannelOption, // batch 14: status.go
		panelOption,         // batch 17a: panel.go
		liveBoardOption,     // batch 17a: livelb.go
		modDashboardOption,  // batch 17c: mod_dashboard.go
	}}

// modCommand: match fixes, restores, tournaments, the rating allow-list, the tier list and unlinking a player on
// request; batch 54 (owner: "Mods should be able to do just about anything related to the discord bot"): also the bot
// tools (/mod bot) and this server's setup (/mod setup), which batch 43 had moved to /admin (zmod_groups.go).
var modCommand = &discordgo.ApplicationCommand{
	Name: "mod", Description: "Mods: matches, restores, tournaments, tier list, bot and setup", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "unlink-player", Description: "Unlink a player's game (they can also do it themselves: /settings unlink)",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "The player", Required: true},
				// Batch 55 (U26, wording audit M65): pick one of their games from the list (or "All their games"); no silent "all".
				{Type: discordgo.ApplicationCommandOptionString, Name: "friend_code", Description: "Which game: pick from the list", Required: true, Autocomplete: true},
			}},
	},
}

// cmdMod: /mod <sub>, /mod bot <sub> and /admin export (zmod_groups.go and admin43.go unwrap them into this shape).
// Each handler checks its own gate: CanModerate, and isOwnerAdmin for export (batch 54).
func (b *Bot) cmdMod(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData) {
	sub, opts := subOpts(d)
	switch sub {
	case "unlink-player":
		b.cmdUnlinkPlayer(i, g, opts)
	case "transfer": // batch 54: /mod bot transfer (batch 43: /admin)
		b.cmdTransfer(i, g, opts)
	case "export": // batch 43: /admin export (the owner's)
		b.cmdExport(i, g)
	case "stats": // batch 54: /mod bot stats (batch 43: /admin)
		b.cmdStats(i, g)
	case "regulars": // batch 38: batch38_regulars.go; batch 54: /mod bot regulars
		b.cmdRegulars(i, g)
	case "tier-set", "tier-remove": // batch 22: tierlist.go
		b.cmdTierMod(i, g, sub, opts)
	case "tier-image": // batch 23: tierimage.go
		b.cmdTierImage(i, g, d, opts)
	case ratingGroup: // batch 42: mod_rating42.go
		b.cmdRatingPair(i, g, opts)
	case playerGroup: // batch 57: tools57.go
		b.cmdPlayer57(i, g, opts)
	}
}

func (b *Bot) onReady(s *discordgo.Session, r *discordgo.Ready) {
	log.Printf("connected as %s, in %d servers", r.User.ID, len(r.Guilds))
}

// onGuildCreate: leave any server not configured; register commands in the configured ones.
func (b *Bot) onGuildCreate(s *discordgo.Session, g *discordgo.GuildCreate) {
	if b.guild(g.ID) == nil {
		log.Printf("leaving server %s: not in the configured guild list", g.ID)
		b.leaveWithNote(g)
		return
	}
	if _, err := s.ApplicationCommandBulkOverwrite(b.cfg().AppID, g.ID, commandList(b.cfg())); err != nil {
		log.Printf("register commands in %s: %v", g.ID, err)
	}
	b.hello(g.ID, g.SystemChannelID)
}

func optString(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) string {
	for _, o := range opts {
		if o.Name == name && o.Type == discordgo.ApplicationCommandOptionString {
			return strings.TrimSpace(o.StringValue())
		}
	}
	return ""
}

// optUser: a user option (only its ID is used). Batch 16: no user lookup (UserValue asked Discord's REST API
// every time, before the 3 s answer).
func optUser(_ *discordgo.Session, opts []*discordgo.ApplicationCommandInteractionDataOption, name string) *discordgo.User {
	if id := optUserID(opts, name); id != "" {
		return &discordgo.User{ID: id}
	}
	return nil
}

func optInt(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) int64 {
	for _, o := range opts {
		if o.Name == name && o.Type == discordgo.ApplicationCommandOptionInteger {
			return o.IntValue()
		}
	}
	return 0
}

// silent sends m as a Discord "silent" message: it shows up, but nobody's notification settings fire for it.
// Used for the messages the bot keeps at the bottom of a channel (board, panel, dashboard): each move is a new
// message, and without this every move notified people who get notified for all messages in that channel.
func silent(m *discordgo.MessageSend) *discordgo.MessageSend {
	m.Flags |= discordgo.MessageFlagsSuppressNotifications
	return m
}

func noMentions() *discordgo.MessageAllowedMentions {
	return &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
}

func (b *Bot) replyEphemeral(i *discordgo.InteractionCreate, text string) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions()},
	})
	if err != nil {
		log.Printf("interaction reply: %v", err)
	}
}

func (b *Bot) defer_(i *discordgo.InteractionCreate, ephemeral bool) {
	if b.preDeferred17b(i) { // batch 17b: a context menu already deferred it privately (contextmenu.go)
		return
	}
	var flags discordgo.MessageFlags
	if ephemeral {
		flags = discordgo.MessageFlagsEphemeral
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource, Data: &discordgo.InteractionResponseData{Flags: flags},
	}); err != nil {
		log.Printf("defer: %v", err)
	} else if !ephemeral {
		b.stickyPosted(i.ChannelID) // batch 19: a public answer in the channel (sticky.go)
	}
}

func (b *Bot) editReply(i *discordgo.InteractionCreate, text string) {
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, AllowedMentions: noMentions()}); err != nil {
		log.Printf("edit reply: %v", err)
	}
}

// editReplyComps is editReply with buttons (a deferred confirm prompt). A Mod tools pick on the help card takes the help's
// embed away.
func (b *Bot) editReplyComps(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if comps == nil {
		comps = []discordgo.MessageComponent{} // none: removed (never "components": null)
	}
	edit := &discordgo.WebhookEdit{Content: &text, Components: &comps, AllowedMentions: noMentions()}
	if i.Type == discordgo.InteractionMessageComponent && fromEphemeral(i) && strings.HasPrefix(i.MessageComponentData().CustomID, b57Prefix) {
		edit.Embeds = &[]*discordgo.MessageEmbed{}
	}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, edit); err != nil {
		log.Printf("edit reply: %v", err)
	}
}

// replyPrivateAfterPublicDefer: a command deferred publicly (its normal answer is public) but has to answer privately
// (an error): the public "thinking" answer is deleted and the text goes in an ephemeral followup.
func (b *Bot) replyPrivateAfterPublicDefer(i *discordgo.InteractionCreate, text string) {
	b.replyPrivateAfterPublicDeferComps(i, text, nil)
}

func (b *Bot) replyPrivateAfterPublicDeferComps(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if err := b.s.InteractionResponseDelete(i.Interaction); err != nil {
		log.Printf("delete deferred answer: %v", err)
	}
	if comps == nil {
		b.followup(i, text)
		return
	}
	b.followupComps(i, text, comps)
}

// Commands that call the game API answer within Discord's 3 s by deferring FIRST (ephemeral when the answer is
// ephemeral) and editing the answer afterwards (batch 16, owner: the API timeout is 10 s). Checks that need no
// API (wrong channel, missing option) still answer at once.

func (b *Bot) onInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" || i.Member == nil || i.Member.User == nil {
		return // DMs: not used
	}
	g := b.guild(i.GuildID)
	if g == nil {
		// Batch 52 (bot audit B13): a server that isn't approved (any more) gets an answer instead of
		// "This interaction failed".
		if i.Type != discordgo.InteractionApplicationCommandAutocomplete {
			b.replyEphemeral(i, "FFC BOT isn't set up in this server.")
		}
		return
	}
	own := *g // before the settings are loaded, g is the config's own
	g = &own
	b.dropDeletedModRole(g)
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic in interaction: %v", r)
			b.answerAfterPanic(i) // Batch 52 (bot audit B14): was left unanswered
		}
	}()
	b.countInteraction(i)  // batch 38: counts only (batch38_usage.go)
	if b.adminGate(i, g) { // batch 43: /admin only for the owner (admin43.go); batch 54: moved paths answered there
		return
	}
	unwrapInteraction(i)  // batch 29: /mod <group> ... reads as the old command (zmod_groups.go); batch 43: /admin too
	if b.route17b(i, g) { // batch 17b: hooks17b.go
		return
	}
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		d := i.ApplicationCommandData()
		if cooldownCommands[d.Name] {
			if wait := b.cool.Allow(i.Member.User.ID, d.Name, b.now()); wait > 0 {
				b.replyEphemeral(i, CooldownText(d.Name, wait))
				return
			}
		}
		switch d.Name {
		case "link":
			b.cmdLink(i, g, d.Options)
		case "code", "crosscode": // crosscode is gone since batch 198 (Discord may still show it for a while)
			b.cmdCode(i, d.Options)
		case "unlink":
			b.cmdUnlink(i, d.Options)
		case "profile": // batch 29: with versus, the head-to-head (was /h2h)
			if optUserID(d.Options, "versus") != "" {
				b.cmdH2H(i, g, d.Options)
			} else {
				b.cmdProfile(i, g, d.Options)
			}
		case "leaderboard":
			b.cmdLeaderboardTier(i, g, optString(d.Options, "scope"), int(optInt(d.Options, "page")), optString(d.Options, "tier"))
		case "help":
			if code := optString(d.Options, "error"); code != "" { // batch 29: was /error
				b.cmdError(i, []*discordgo.ApplicationCommandInteractionDataOption{{Name: "code", Type: discordgo.ApplicationCommandOptionString, Value: code}})
				return
			}
			b.cmdHelp(i, g, optString(d.Options, "topic"))
		case "error":
			b.cmdError(i, d.Options)
		case "dns":
			b.cmdDNS(i)
		case "h2h":
			b.cmdH2H(i, g, d.Options)
		case "settings": // batch 29: unlink (was /unlink) and forget_me (was /forget-me), each on its own
			// batch 31: forget_me:False is the same as not giving it (it isn't a second option next to unlink)
			opts := make([]*discordgo.ApplicationCommandInteractionDataOption, 0, len(d.Options))
			for _, o := range d.Options {
				if !(o.Name == "forget_me" && o.Type == discordgo.ApplicationCommandOptionBoolean && !o.BoolValue()) {
					opts = append(opts, o)
				}
			}
			unlink, forget := optString(opts, "unlink"), false
			if v, ok := optBool(opts, "forget_me"); ok {
				forget = v
			}
			switch {
			case (unlink != "" || forget) && len(opts) > 1:
				b.replyEphemeral(i, "Use `unlink` or `forget_me` on its own.")
			case unlink != "":
				b.cmdUnlink(i, []*discordgo.ApplicationCommandInteractionDataOption{{Name: "friend_code", Type: discordgo.ApplicationCommandOptionString, Value: unlink}})
			case forget:
				b.cmdForgetMe(i)
			default:
				b.cmdSettings(i, opts)
			}
		case "forget-me":
			b.cmdForgetMe(i)
		case "reports":
			b.cmdReports(i)
		case "match":
			b.cmdMatch(i, g, d)
		case "mod":
			b.cmdMod(i, g, d)
		case "setup":
			b.cmdSetup(i, g, d.Options)
		case "tournament":
			b.cmdTournament(i, g, d, false)
		case "tournament-admin":
			b.cmdTournament(i, g, d, true)
		case "restore":
			b.cmdRestore(i, g, d)
		case "tierlist": // batch 22: tierlist.go
			b.cmdTierList(i)
		case "vivo": // batch 25: vivo.go
			b.cmdVivo(i, d.Options)
		case "video": // batch 178: video.go
			b.cmdVideo(i)
		}
	case discordgo.InteractionApplicationCommandAutocomplete:
		if d := i.ApplicationCommandData(); d.Name == "code" {
			b.autocompleteCode(i, optString(d.Options, "name"))
		} else {
			b.autocompletePickers(i, g, d) // batch 17c: pickers.go
		}
	case discordgo.InteractionMessageComponent:
		id := i.MessageComponentData().CustomID
		switch {
		case strings.HasPrefix(id, "rep:"):
			b.onReportButton(i, id)
		case strings.HasPrefix(id, "mod:"):
			b.onModButton(i, g, id)
		case strings.HasPrefix(id, "trn:"):
			b.onReadyButton(i, id)
		case strings.HasPrefix(id, "tci:"):
			b.onCheckInButton(i, id)
		case strings.HasPrefix(id, "forget:"):
			b.onForgetConfirm(i, id)
		case strings.HasPrefix(id, historyPrefix):
			b.onHistoryButton(i, g, id)
		case strings.HasPrefix(id, transferPrefix):
			b.onTransferConfirm(i, g, id)
		case strings.HasPrefix(id, restoreConfirmPrefix):
			b.onRestoreConfirm(i, g, id)
		case strings.HasPrefix(id, uxPrefix): // batch 17a: ux.go
			b.onUXComponent(i, g, id)
		case strings.HasPrefix(id, consolidatePrefix): // batch 29: consolidate.go
			b.onConsolidateButton(i, g, id)
		case strings.HasPrefix(id, createChannelsPrefix): // batch 18: setup_channels.go
			b.onCreateChannelsButton(i, g, id)
		case strings.HasPrefix(id, b17Prefix):
			b.onB17Button(i, g, id) // batch 17c: buttons17c.go
		case strings.HasPrefix(id, b57Prefix):
			b.onB57Component(i, g, id) // batch 57: mod57.go, tools57.go
		case strings.HasPrefix(id, b58Prefix):
			b.onB58Component(i, g, id) // batch 58: fix58.go
		case strings.HasPrefix(id, b59Prefix):
			b.onB59Component(i, g, id) // batch 59: tourn59.go
		case strings.HasPrefix(id, b60Prefix):
			b.onB60Component(i, g, id) // batch 60: find60.go
		case id == dnsSelectID: // batch 27: dns.go
			b.onDNSSelect(i)
		case strings.HasPrefix(id, tierListPrefix):
			b.onTierListButton(i) // batch 22 buttons on old messages: tierlist.go
		case strings.HasPrefix(id, videoPrefix): // batch 178: video.go
			b.onVideoPick(i)
		case strings.HasPrefix(id, vivoPrefix):
			b.onVivoComponent(i, id) // batch 25: vivo.go
		}
	case discordgo.InteractionModalSubmit:
		d := i.ModalSubmitData()
		if strings.HasPrefix(d.CustomID, scoreModalPrefix) {
			b.onScoreSubmit(i, d)
		} else if strings.HasPrefix(d.CustomID, contestModalPrefix) { // batch 198: contest.go
			b.onContestForm(i, d)
		} else if strings.HasPrefix(d.CustomID, uxPrefix) { // batch 17a: ux.go
			b.onUXModal(i, g, d)
		} else if strings.HasPrefix(d.CustomID, b57Prefix) { // batch 57: tools57.go forms
			b.onB57Component(i, g, d.CustomID)
		} else if strings.HasPrefix(d.CustomID, b58Prefix) { // batch 58: fix58.go forms
			b.onB58Component(i, g, d.CustomID)
		} else if strings.HasPrefix(d.CustomID, b59Prefix) { // batch 59: tourn59.go forms
			b.onB59Component(i, g, d.CustomID)
		}
	}
}

// answerAfterPanic (batch 52, bot audit B14): after a recovered panic the user is told to try again: a private
// answer, or a followup when the interaction was already answered. A panic in here is only logged.
func (b *Bot) answerAfterPanic(i *discordgo.InteractionCreate) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic answer: %v", r)
		}
	}()
	if i.Type == discordgo.InteractionApplicationCommandAutocomplete {
		return
	}
	const text = "Something went wrong. Try again."
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions()},
	})
	if err != nil {
		b.followup(i, text)
	}
}

var linkErrors = map[string]string{
	"bad_friend_code":         "That isn't a valid friend code. Type your own 12 digits from the game, like 123456 789012.",
	"unknown_profile":         "Our game server hasn't seen this code yet. Is it right? Then go online in the game once and select **Try again**.",
	"linked_to_other_account": "That game is already linked to another Discord account. If it's yours, ask a mod: they can move it.", // batch 54: /mod bot transfer
	"too_many_requests":       "That's too many link codes for now. Add one you already have, or try again in 15 minutes. Still not working? Try tomorrow, or ask a mod.",
	"no_free_challenge":       "Linking is down right now. Please tell @totomam.",
	"bad_discord_id":          "Linking is down right now. Please tell @totomam.",
}

// LinkStepsText: the private card with the link code. It turns into the "linked" answer by itself (linkcard.go).
func LinkStepsText(name, code string) string {
	return fmt.Sprintf("**Link %s: do this within 15 minutes**\n"+
		"1. In the game, add this friend code to your friend roster:\n"+
		"# %s\n"+
		"2. Go online from the Wi-Fi menu (no need to battle). This card then says you're linked. If not, select **Check again**.\n"+
		"-# Never add a link code from somebody else: it links your game to them. You can delete this friend afterwards.", // batch 36 (red team)
		escapeName(name), fmtFC(code))
}

// pickProfile: the profile matching friendCode, or the only one when friendCode is empty.
func pickProfile(ps []Profile, friendCode string) (*Profile, string) {
	if len(ps) == 0 {
		return nil, "No game linked."
	}
	if friendCode == "" {
		if len(ps) == 1 {
			return &ps[0], ""
		}
		var lines []string
		for _, p := range ps {
			lines = append(lines, fmt.Sprintf("• %s · %s", escapeName(p.Name), fmtFC(p.FriendCode)))
		}
		return nil, "You linked more than one game. Pick one by friend code:\n" + strings.Join(lines, "\n")
	}
	for k := range ps {
		if fcDigits(ps[k].FriendCode) == fcDigits(friendCode) {
			return &ps[k], ""
		}
	}
	return nil, "None of your linked games has that friend code."
}

func (b *Bot) cmdUnlink(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	user := i.Member.User.ID
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		log.Printf("unlink %s: profiles: %v", user, err)
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	p, msg := pickProfile(ps, optString(opts, "friend_code"))
	if p == nil {
		b.editReply(i, msg)
		return
	}
	text, comps := unlinkOwnPrompt(*p, user, len(ps)) // batch 198: the command asks first, as the settings card does (players56.go)
	b.editReplyComps(i, text, comps)
}

// unlinkAll: the friend_code value of "All their games" in the /mod unlink-player list (batch 55, U26).
const unlinkAll = "all"

// cmdUnlinkPlayer: /mod unlink-player user friend_code asks first (batch 55, U5): "Unlink Toto (123456 789012) from
// @Nate?" with Yes, unlink and Don't unlink; unlinkPlayerDo runs it.
func (b *Bot) cmdUnlinkPlayer(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	u := optUser(b.s, opts, "user")
	if u == nil {
		b.replyEphemeral(i, "Pick a player.")
		return
	}
	fc := optString(opts, "friend_code")
	if fc == "" {
		b.replyEphemeral(i, "Pick the game from the list (or **All their games**).")
		return
	}
	// Batch 52 (bot audit B17): deferred before the head-mod check (REST lookups in the other servers).
	b.defer_(i, true)
	if u.ID != i.Member.User.ID && !b.headModDeferred(i, g) { // batch 36 (red team): unlinking anyone else is a head mod's
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, u.ID)
	if err != nil {
		log.Printf("mod unlink-player %s: profiles: %v", u.ID, err)
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if len(ps) == 0 {
		// Nothing linked, nothing changed: no role change and no mod-log line.
		log.Printf("mod %s unlink-player %s: no linked profile", i.Member.User.ID, u.ID)
		b.editReply(i, fmt.Sprintf("%s has no linked game.", mention(u.ID)))
		return
	}
	text, comps := UnlinkPrompt(ps, u.ID, fc, i.Member.User.ID) // batch 57: shared with the player lookup (tools57.go)
	b.editReplyComps(i, text, comps)
}

// unlinkPlayerDo: the unlink after Yes on the prompt: player's game pid (0 = every game they have now).
func (b *Bot) unlinkPlayerDo(i *discordgo.InteractionCreate, g *GuildConfig, player string, pid uint32) {
	if player != i.Member.User.ID && !b.headModDeferred(i, g) {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, player)
	if err != nil {
		log.Printf("mod unlink-player %s: profiles: %v", player, err)
		b.editReply(i, "The game server didn't answer. Nothing was unlinked; try again in a minute.")
		return
	}
	var targets []Profile
	for _, p := range ps {
		if pid == 0 || p.ProfileID == pid {
			targets = append(targets, p)
		}
	}
	if player == i.Member.User.ID {
		for _, p := range targets {
			if p.Banned { // batch 168: as for every player's own unlink
				b.editReply(i, BannedUnlinkText)
				return
			}
		}
	}
	if len(targets) == 0 {
		log.Printf("mod %s unlink-player %s: no linked profile", i.Member.User.ID, player)
		if pid == 0 {
			b.editReply(i, fmt.Sprintf("%s has no linked game.", mention(player)))
		} else {
			b.editReply(i, "That game isn't linked to "+mention(player)+" any more.")
		}
		return
	}
	// Batch 31: every failed unlink is logged and named in the reply (it was dropped, so a failure read as
	// "Unlinked 0 profile(s)").
	var gone []uint32
	var failed []string
	for _, p := range targets {
		ok, err := b.api.Unlink(ctx, i.Member.User.ID, p.ProfileID, true)
		if err == nil && ok {
			gone = append(gone, p.ProfileID)
			continue
		}
		if err == nil {
			err = errors.New("not unlinked (no such link any more)")
		}
		log.Printf("mod %s unlink-player %s: profile %d: %v", i.Member.User.ID, player, p.ProfileID, err)
		failed = append(failed, fmt.Sprintf("**%s** (%s)", escapeName(p.Name), fmtFC(p.FriendCode)))
	}
	n := len(gone)
	all := n == len(ps) // nothing linked any more
	if all {
		b.dropLinkedRole(ctx, player) // batch 17a
		b.dropModeRoles(ctx, player)  // batch 198: modes.go
	}
	if n > 0 {
		b.lfbUnlinked(ctx, player, gone, all) // batch 17: integration17.go
	}
	log.Printf("mod %s unlinked %d profile(s) of %s, %d failed", i.Member.User.ID, n, player, len(failed))
	line := fmt.Sprintf("%s unlinked %s of %s (in %s).", mention(i.Member.User.ID), plural(n, "game", "games"), mention(player), b.serverLabel(g.GuildID))
	if len(failed) > 0 {
		line += fmt.Sprintf(" %d failed.", len(failed))
	}
	b.modAct(ctx, true, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActUnlink, A: player}, line)
	text := fmt.Sprintf("Unlinked %s from %s.", plural(n, "game", "games"), mention(player))
	if len(failed) > 0 {
		text += "\nCouldn't unlink: " + strings.Join(failed, ", ") + ". Try again in a minute."
	}
	b.editReply(i, text)
}

// displayName: server nickname, else global display name, else username. Cached for nameTTL.
func (b *Bot) displayName(guildID, userID string) string {
	if IsTombstone(userID) {
		return "(deleted player)"
	}
	if userID == "" { // batch 31: no lookup ("GET /guilds/{g}/members/" with no id is List Members on Discord)
		return ""
	}
	key := guildID + ":" + userID
	b.namesMu.Lock()
	if e, ok := b.names[key]; ok && b.now().Sub(e.at) < nameTTL {
		b.namesMu.Unlock()
		return e.name
	}
	b.namesMu.Unlock()
	name := ""
	at := b.now()
	if m, err := b.s.GuildMember(guildID, userID); err == nil && m.User != nil {
		switch {
		case m.Nick != "":
			name = m.Nick
		case m.User.GlobalName != "":
			name = m.User.GlobalName
		default:
			name = m.User.Username
		}
	} else {
		if err != nil && !isNotFound(err) {
			// Batch 52 (bot audit B15): a failed lookup (429, 5xx, timeout) is not a "left the server": its
			// fallback name is kept for nameRetry only, not nameTTL.
			at = at.Add(nameRetry - nameTTL)
		}
		if u, err := b.s.User(userID); err == nil {
			name = u.GlobalName
			if name == "" {
				name = u.Username
			}
		}
	}
	if name == "" {
		name = "(left the server)"
	}
	b.namesMu.Lock()
	if len(b.names) > 5000 {
		b.names = map[string]nameEntry{}
	}
	b.names[key] = nameEntry{name: name, at: at}
	b.namesMu.Unlock()
	return name
}

// cmdProfile: profile_card.go (batch 17a).

// boardTextScope: the board for a server's weekly post: global, or only that server's members (ScopeServer). "" = nobody on it.
func (b *Bot) boardTextScope(ctx context.Context, guildID, scope string, limit int) (string, error) {
	board, err := b.visibleBoard(ctx, guildID, scope == ScopeServer)
	if err != nil {
		return "", err
	}
	if len(board) == 0 {
		return "", nil
	}
	tops, err := b.weeklyTierTops(ctx, guildID, scope == ScopeServer)
	if err != nil {
		return "", err
	}
	names, igns := b.boardNames(ctx, guildID, board, 1, limit)
	title := ""
	if scope == ScopeServer {
		title = "**This server's players**\n"
	}
	// batch 31: the weekly post has no page buttons, so no "page 1/2": "top 20 of N" and /leaderboard for the rest
	return title + LeaderboardPageOf(board, names, igns, 1, limit, "", 0, BoardView{Days: b.cfg().InactiveDays(), Top: true,
		TierTops: tops}), nil
}

// weeklyTierTops: the weekly post's tier lines (batch 44): "A tier: #1 Nate" for each tier with a rated match in the
// last 7 days and someone on its board (the same people left out as on the combined board). Batch 51 (bot audit
// R1): an error when who is hidden can't be read (the post waits for the next round).
func (b *Bot) weeklyTierTops(ctx context.Context, guildID string, serverOnly bool) ([]string, error) {
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		return nil, nil
	}
	var out []string
	for _, t := range FormatTiers {
		tp := TierBoardPlayers(ratings, t)
		if !PlayedSince(tp, b.now().Add(-7*24*time.Hour)) {
			continue
		}
		board, err := b.visibleBoardFrom(ctx, guildID, serverOnly, tp)
		if err != nil {
			return nil, err
		}
		if len(board) > 0 {
			out = append(out, TierTopLine(t, b.displayName(guildID, board[0].DiscordID)))
		}
	}
	return out, nil
}

// visibleBoard: the leaderboard without banned players, players who chose to be hidden, and deleted (forgotten)
// accounts; serverOnly keeps only guildID's members.
func (b *Bot) visibleBoard(ctx context.Context, guildID string, serverOnly bool) ([]*PlayerRating, error) {
	return b.visibleBoardTier(ctx, guildID, serverOnly, "")
}

// visibleBoardTier is visibleBoard for one tier's board (batch 44; "" = combined): the tier ratings, established by
// opponents in that tier, the same inactivity window and the same people left out.
func (b *Bot) visibleBoardTier(ctx context.Context, guildID string, serverOnly bool, tier string) ([]*PlayerRating, error) {
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		return nil, err
	}
	if tier != "" {
		ratings = TierBoardPlayers(ratings, tier)
	}
	return b.visibleBoardFrom(ctx, guildID, serverOnly, ratings)
}

// visibleBoardFrom is visibleBoard for given ratings, without players inactive for longer than
// leaderboard_inactive_days. An error (and no board) when who is hidden can't be read (boardShown).
func (b *Bot) visibleBoardFrom(ctx context.Context, guildID string, serverOnly bool, ratings map[string]*PlayerRating) ([]*PlayerRating, error) {
	shown, err := b.boardShown(ctx)
	if err != nil {
		return nil, err
	}
	board := FilterBoard(BoardRules(ratings, b.now(), b.cfg().InactiveWindow(), b.cfg().RatingRules()), shown) // batch 42: established
	if serverOnly {
		board = FilterBoard(board, func(id string) bool { return b.isMember(guildID, id) })
	}
	return board, nil
}

// boardShown: who may appear on any public ranking (the leaderboards and the season-end top 10): not banned, not
// hidden by their own /settings, not a deleted (forgotten) account. Batch 51 (bot audit R1): fails closed: when
// the hidden players can't be read it returns the error and a filter that shows no one, so the caller skips its
// post this round (was: the error was dropped and players who hid themselves were shown).
func (b *Bot) boardShown(ctx context.Context) (func(id string) bool, error) {
	hidden, err := b.store.HiddenFromBoard(ctx)
	if err != nil {
		log.Printf("hidden players: %v", err)
		return func(string) bool { return false }, err
	}
	banned := b.bannedSet(ctx)
	return func(id string) bool { return !hidden[id] && !banned[id] && !IsTombstone(id) }, nil
}

// boardNames resolves the Discord names (this server's nicknames) and in-game names of one page of the board.
func (b *Bot) boardNames(ctx context.Context, guildID string, board []*PlayerRating, page, per int) (map[string]string, map[string]string) {
	names, igns := map[string]string{}, map[string]string{}
	ign := b.ignMap(ctx)
	for i := (page - 1) * per; i < len(board) && i < page*per; i++ {
		id := board[i].DiscordID
		names[id] = b.displayName(guildID, id)
		igns[id] = ign[id]
	}
	return names, igns
}

// cmdStats: /mod bot stats: mods of any approved server (the counts cover every server); each bot event in the last 7 days.
func (b *Bot) cmdStats(i *discordgo.InteractionCreate, g *GuildConfig) {
	if !b.requireBotMod(i, g) { // batch 54: every mod (was /admin, admin43.go)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	counts, err := b.store.EventCounts(ctx, b.now().Add(-7*24*time.Hour))
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the stats. Try again in a minute.")
		return
	}
	b.replyEphemeral(i, StatsText(counts))
}

// ---------------------------------------------------------------- match posts

// render edits every post of match m.
func (b *Bot) render(ctx context.Context, m *Match) {
	posts, err := b.store.Posts(ctx, m.ID)
	if err != nil {
		log.Printf("posts of %d: %v", m.ID, err)
		return
	}
	label := b.tournamentLabel(ctx, m) + b.capNote(ctx, m) // batch 17a: capnote.go
	for _, p := range posts {
		var text string
		var comps []discordgo.MessageComponent
		var embeds *[]*discordgo.MessageEmbed
		if p.Kind == "battle" {
			nameA, nameB := b.displayName(p.GuildID, m.A), b.displayName(p.GuildID, m.B)
			var card *discordgo.MessageEmbed
			text, card = BattlePost(m, nameA, nameB) // batch 36: a final result is a card (result_card.go)
			comps = BattleButtons(m, nameA, nameB)
			comps = b.withRematch(ctx, m, p.GuildID, comps) // batch 17b: rematch.go
			if label != "" {
				text = fillNoteNames(label, nameA, nameB) + "\n" + text
			}
			es := postEmbeds(card) // none: removes a card shown before
			embeds = &es
		} else {
			text, comps = modQueuePost(m, b.serverLabel(m.DecidedIn), b.contestNote(ctx, m), b.displayName(p.GuildID, m.A), b.displayName(p.GuildID, m.B)) // batch 21: which server decided it
		}
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID: p.MessageID, Channel: p.ChannelID, Content: &text, Components: &comps, Embeds: embeds, AllowedMentions: noMentions(),
		}); err != nil {
			log.Printf("edit post %s of match %d: %v", p.MessageID, m.ID, err)
		}
	}
}

// pollBattles records new battles between two linked players (different accounts) and posts them. The cursor only
// moves past a battle once it is stored (a database error stops the round; the same battles come again next time);
// a stored session whose post failed is retried by retryPosts every minute.
func (b *Bot) pollBattles() {
	ctx, cancel := b.ctx()
	defer cancel()
	cur, err := b.store.Meta(ctx, "battle_cursor")
	if err != nil {
		log.Printf("cursor: %v", err)
		b.healthFail(ctx, "bot database", err)
		return
	}
	after, _ := strconv.ParseInt(cur, 10, 64)
	start := b.now()
	bs, err := b.api.Battles(ctx, after, 100)
	if err != nil {
		log.Printf("battles: %v", err)
		b.healthFail(ctx, "game server API", err)
		return
	}
	b.healthOK(ctx)
	for _, sb := range bs {
		if !b.pollBattle(sb) {
			return
		}
	}
	if len(bs) < 100 {
		b.battlesRead.Store(&start)
	}
}

// pollBattle records and posts one server session, then moves the cursor past it; false stops the round.
// Batch 51 (bot audit B1): each session gets its own context (was: one 15 s context for the whole batch of up to
// 100, so a late session's post was sent but its row not saved, and retryPosts posted and pinged it again).
func (b *Bot) pollBattle(sb ServerBattle) bool {
	ctx, cancel := b.ctx()
	defer cancel()
	if sb.HostDiscord != "" && sb.GuestDiscord != "" && sb.HostDiscord != sb.GuestDiscord {
		if err := b.recordBattle(ctx, sb); err != nil {
			log.Printf("record battle %d: %v (retried next poll)", sb.ID, err)
			return false
		}
	}
	if err := b.store.SetMeta(ctx, "battle_cursor", strconv.FormatInt(sb.ID, 10)); err != nil {
		log.Printf("cursor save: %v", err)
		return false
	}
	b.countCoverage(ctx, sb) // batch 38: every session, linked or not, once (after the cursor moved past it)
	return true
}

// countCoverage (batch 38 item 2): one server session in coverage_daily by how many of its players are linked.
func (b *Bot) countCoverage(ctx context.Context, sb ServerBattle) {
	if err := b.store.AddCoverage(ctx, b.cfg().DayOf()(sb.StartedAt), LinkedCount(sb)); err != nil {
		log.Printf("coverage %d: %v", sb.ID, err)
	}
}

// LinkedCount: how many of the session's two players are linked (0, 1 or 2; one account on both sides counts 2).
func LinkedCount(sb ServerBattle) int {
	n := 0
	if sb.HostDiscord != "" {
		n++
	}
	if sb.GuestDiscord != "" {
		n++
	}
	return n
}

// NewMatch turns a server battle into the bot's session row: pending, or skipped (too short, or a banned player).
func NewMatch(sb ServerBattle) *Match {
	m := &Match{ID: sb.ID, A: sb.HostDiscord, B: sb.GuestDiscord, APID: sb.HostPID, BPID: sb.GuestPID, MType: sb.MType,
		StartedAt: sb.StartedAt, EndedAt: sb.EndedAt, DurationS: int(sb.DurationS), SameOrigin: sb.SameConsole || sb.SameNetwork,
		NoRecord: sb.NoRecord}
	m.Report = Report{EndedAt: sb.EndedAt, State: StatePending}
	switch {
	case sb.HostBanned || sb.GuestBanned:
		m.Report.State, m.SkipReason = StateSkipped, "banned" // never posted, never rated
	case m.DurationS < MinSessionS:
		m.Report.State, m.SkipReason = StateSkipped, "short" // a connect-and-drop, not a battle
	}
	return m
}

// recordBattle stores a battle (idempotent) and posts it if it still needs a post.
func (b *Bot) recordBattle(ctx context.Context, sb ServerBattle) error {
	m := NewMatch(sb)
	if m.Report.State != StateSkipped { // batch 125 (modes.go)
		casual, err := b.isCasual(ctx, m)
		if err != nil {
			return err
		}
		if casual {
			m.Report.State, m.SkipReason = StateSkipped, SkipCasual
		}
	}
	if m.Report.State != StateSkipped {
		m.BoardTier = b.boardTierAt(ctx, m) // batch 44: before lfbBattle takes them off the board (tiers44.go)
	}
	// Batch 21: long_window is no longer set (everyone is pinged in their home server: 24 h for everyone).
	if _, err := b.store.InsertMatch(ctx, m); err != nil {
		return err
	}
	if m.SkipReason != "short" {
		b.lfbBattle(ctx, m.A, m.B, m.StartedAt, m.EndedAt) // batch 17b: they played; off the looking-for-battle board (lfb.go)
	}
	if m.Report.State == StateSkipped {
		return nil
	}
	// Batch 198: the set first: the server's result can be there before the post.
	b.mu.Lock()
	stored, err := b.store.Match(ctx, m.ID)
	if err == nil && stored.TID == 0 && !stored.Posted {
		b.tournamentForSession(ctx, stored)
	}
	b.mu.Unlock()
	if err != nil {
		return err
	}
	if !stored.Posted {
		b.postMatch(ctx, stored)
	}
	return nil
}

// retryPosts posts every stored session whose post is still missing (last RetryPostsFor).
func (b *Bot) retryPosts(ctx context.Context) {
	ms, err := b.store.UnpostedMatches(ctx, b.now().Add(-RetryPostsFor))
	if err != nil {
		return
	}
	for _, m := range ms {
		b.postMatch(ctx, m)
	}
}

// postMatch attaches a new session to a tournament set, applies a modded-ROM result, then posts it to every target
// server that doesn't have it yet. Posted (no more retries) once every copy that pings someone exists, and at least
// one copy (batch 21; was: the main server's). One at a time (postMu). Batch 198: it waits a little for the server's result
// (holdPost), so the post is the result; a session in which no battle was played gets none.
func (b *Bot) postMatch(ctx context.Context, m *Match) {
	b.postMu.Lock()
	defer b.postMu.Unlock()
	if fresh, err := b.store.Match(ctx, m.ID); err == nil {
		*m = *fresh
	}
	if m.Posted || m.Report.State == StateSkipped || b.holdPost(ctx, m) {
		return
	}
	if noBattlePlayed(m) {
		if posts, err := b.store.Posts(ctx, m.ID); err == nil && len(posts) == 0 {
			m.Posted = true
			if err := b.store.SetMatchFlags(ctx, m); err != nil {
				log.Printf("posted flag %d: %v", m.ID, err)
			}
			return
		}
	}
	// Batch 51 (bot audit B3): the game API call (Results, up to 10 s) runs before b.mu; under the lock the session
	// is read again, then the result is applied and saved.
	rs, rerr := b.moddedResults(ctx, m)
	b.mu.Lock()
	if fresh, err := b.store.Match(ctx, m.ID); err == nil {
		*m = *fresh
	}
	if m.TID == 0 {
		b.tournamentForSession(ctx, m)
	}
	b.applyModdedResults(ctx, m, rs, rerr)
	b.mu.Unlock()
	label := b.tournamentLabel(ctx, m) + b.capNote(ctx, m) // batch 17a: capnote.go
	have := map[string]bool{}
	if posts, err := b.store.Posts(ctx, m.ID); err == nil {
		for _, p := range posts {
			if p.Kind == "battle" {
				have[p.GuildID] = true
			}
		}
	}
	homes := map[string]string{m.A: b.homeOf(ctx, m.A), m.B: b.homeOf(ctx, m.B)}
	posted, pingsMissing := len(have) > 0, false
	for _, tg := range PostTargets(b.guildList(), b.isMember, func(u string) string { return homes[u] }, m.A, m.B) {
		g := b.guild(tg.GuildID)
		if g == nil {
			continue
		}
		if have[g.GuildID] {
			continue
		}
		nameA, nameB := b.displayName(g.GuildID, m.A), b.displayName(g.GuildID, m.B)
		text, card := BattlePost(m, nameA, nameB) // batch 36: a final result (modded ROM) is a card; the head line pings
		if label != "" {
			text = fillNoteNames(label, nameA, nameB) + "\n" + text
		}
		comps := b.withRematch(ctx, m, g.GuildID, BattleButtons(m, nameA, nameB)) // batch 17b
		msg, err := b.sendPost(g.BattleChannel, text, card, comps, tg.Mentions)
		if err != nil {
			log.Printf("post match %d in %s: %v", m.ID, g.GuildID, err)
			pingsMissing = pingsMissing || len(tg.Mentions) > 0
			continue
		}
		// Batch 51 (bot audit B1): the post row is saved right after the send with its own short context (the
		// caller's may be spent by now), so a sent post is not posted and pinged again by retryPosts.
		if err := b.savePost(Post{MatchID: m.ID, GuildID: g.GuildID, Kind: "battle", ChannelID: msg.ChannelID, MessageID: msg.ID}); err != nil {
			log.Printf("save post: %v", err)
			pingsMissing = pingsMissing || len(tg.Mentions) > 0
			continue
		}
		posted = true
		b.event(ctx, EventReportPosted, m.ID, g.GuildID)
	}
	if posted && !pingsMissing {
		m.Posted = true
		if err := b.store.SetMatchFlags(ctx, m); err != nil {
			log.Printf("posted flag %d: %v", m.ID, err)
		}
	}
}

// savePost stores a sent post with a fresh 5 s context (batch 51, bot audit B1).
func (b *Bot) savePost(p Post) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return b.store.AddPost(ctx, p)
}

// moddedResults: the game server's modded-ROM results for session m (nil when it can't have any). Only reads, so
// postMatch calls it before taking b.mu (batch 51, bot audit B3).
func (b *Bot) moddedResults(ctx context.Context, m *Match) ([]ModdedResult, error) {
	if m.Report.State != StatePending || m.APID == 0 || m.BPID == 0 || m.ID < 0 {
		return nil, nil
	}
	return b.api.Results(ctx, m.APID, m.BPID, m.StartedAt.Add(-time.Minute), m.EndedAt.Add(3*time.Minute))
}

// applyModdedResults settles m with the score both consoles' modded ROM reported (fetched by moddedResults), before it is
// posted; players can say it's wrong for 24 h. Under b.mu.
func (b *Bot) applyModdedResults(ctx context.Context, m *Match, rs []ModdedResult, err error) {
	if m.Report.State != StatePending || m.APID == 0 || m.BPID == 0 || m.ID < 0 {
		return
	}
	if err != nil {
		// batch 31: logged; the session stays open for the players' own report
		log.Printf("modded results of match %d: %v", m.ID, err)
		return
	}
	if len(rs) == 0 {
		return
	}
	sc, ok := ModdedScore(rs, m.APID, m.BPID)
	if !ok {
		return
	}
	prev := m.Report.State
	if !m.Report.AutoFinal(sc.Claim(), b.now()) {
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		log.Printf("save modded result %d: %v", m.ID, err)
		return
	}
	b.event(ctx, EventAutoFinal, m.ID, "")
	b.afterChange(ctx, m, prev)
}

// moddedSuggestion: the modded ROM's confirmed score for the session (A/B frame), to prefill the score form; ""
// when there is none. Bounded to 1 s (the form must open within Discord's 3 s).
func (b *Bot) moddedSuggestion(m *Match) string {
	if m.APID == 0 || m.BPID == 0 || m.ID < 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rs, err := b.api.Results(ctx, m.APID, m.BPID, m.StartedAt.Add(-time.Minute), m.EndedAt.Add(3*time.Minute))
	if err != nil {
		log.Printf("modded score suggestion for match %d: %v", m.ID, err) // batch 31; the form opens empty
		return ""
	}
	if sc, ok := ModdedScore(rs, m.APID, m.BPID); ok {
		return sc.Claim()
	}
	return ""
}

// event records a bot event; a failure is only logged.
func (b *Bot) event(ctx context.Context, kind string, matchID int64, guildID string) {
	if err := b.store.AddEvent(ctx, kind, matchID, guildID); err != nil {
		log.Printf("event %s: %v", kind, err)
	}
}

func parseCustomID(id string) (kind string, matchID int64, arg string, ok bool) {
	parts := strings.Split(id, ":")
	if len(parts) != 3 {
		return "", 0, "", false
	}
	n, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", 0, "", false
	}
	return parts[0], n, parts[2], true
}

func (b *Bot) followup(i *discordgo.InteractionCreate, text string) {
	if _, err := b.s.FollowupMessageCreate(i.Interaction, false, &discordgo.WebhookParams{
		Content: text, Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions(),
	}); err != nil {
		log.Printf("followup: %v", err)
	}
}

// updateComponentMessage answers a button by updating the message it is on (UpdateMessage): text, and comps in
// place of its buttons (none: removed), so a prompt's buttons can't be pressed again (batch 31).
func (b *Bot) updateComponentMessage(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseUpdateMessage,
		Data: &discordgo.InteractionResponseData{Content: text, Components: comps, AllowedMentions: noMentions()}}); err != nil {
		log.Printf("update message: %v", err)
	}
}

// editComponentMessage edits the message a button was on, after updateComponentMessage: text, and comps as its
// buttons (none: removed).
func (b *Bot) editComponentMessage(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, Components: &comps,
		AllowedMentions: noMentions()}); err != nil {
		log.Printf("edit message: %v", err)
	}
}

// promptButtons: the buttons of the message a button was on (to put back when the action can be tried again).
func promptButtons(i *discordgo.InteractionCreate) []discordgo.MessageComponent {
	if i.Message == nil {
		return nil
	}
	return i.Message.Components
}

func (b *Bot) ackUpdate(i *discordgo.InteractionCreate) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredMessageUpdate}); err != nil {
		log.Printf("ack: %v", err)
	}
}

// onReportButton: "score" opens the score form (a modal must be the first response, so no ack before it);
// "dnf" records Didn't finish. Checks first (answer within Discord's 3 s), then the change under b.mu.
func (b *Bot) onReportButton(i *discordgo.InteractionCreate, customID string) {
	_, id, answer, ok := parseCustomID(customID)
	shown, saw := strings.CutPrefix(answer, sawAnswer) // batch 172: the server's score, in the button
	if _, score := ParseClaim(shown); saw && score {
		answer = sawAnswer
	}
	switch answer {
	case sawAnswer, "score", "dnf", "dispute", "disputeok", "disputekeep", "cpick", "cvoid", "cyes", "cno", "agreea", "agreeb", "fix", "mods":
	default:
		ok = false
	}
	if !ok {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit B13): was no answer
		return
	}
	if answer == "disputeok" { // the prompt of before batch 198
		answer = "dispute"
	}
	if answer == "disputekeep" { // "Never mind" on the contest card
		b.updateComponentMessage(i, "Nothing was sent. The result stays.", nil)
		return
	}
	// Batch 52 (bot audit B9): the read must fit in Discord's 3 s (a modal can't be deferred), and a DB error is
	// not "I can't find that match".
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, matchReadText(err))
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, NotYourMatchText(m))
		return
	}
	switch answer {
	case "dispute", "cpick", "cvoid", "cyes", "cno": // batch 198: contest.go
		b.onContest(i, m, side, answer)
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, ClosedText(m.Report))
		return
	}
	switch answer {
	case sawAnswer:
		if !saw || shown == "" {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.onSawButton(i, id, side, shown)
		return
	case "agreea", "agreeb": // batch 16: one press to agree with the other player's answer
		by, claim := ClaimA, m.Report.ClaimA
		if answer == "agreeb" {
			by, claim = ClaimB, m.Report.ClaimB
		}
		if side == by {
			b.replyEphemeral(i, "That's your own answer. To change it, select **Report score**.")
			return
		}
		if claim == ClaimNone {
			b.replyEphemeral(i, "There's nothing to agree with any more.")
			return
		}
		b.ackUpdate(i)
		changed := false
		if b.applyClaimWith(i, id, side, func(fresh *Match) string { // only with the answer read above
			now := fresh.Report.ClaimA
			if by == ClaimB {
				now = fresh.Report.ClaimB
			}
			if changed = fresh.Report.Open() && now != claim; changed {
				return claimKeep
			}
			return claim
		}) {
			b.followup(i, "It's final now.")
		} else if changed {
			b.followup(i, "Their answer changed in the meantime. Nothing was saved for you. Look at the post again.")
		}
		return
	case "mods": // batch 16: "Send to mods" from the private mismatch prompt
		b.updateComponentMessage(i, "Sending it to the mods…", nil) // batch 31: the prompt's buttons go at once
		b.escalate(i, id, side)
		return
	}
	if answer == "score" || answer == "fix" {
		if m.TID == 0 { // batch 17a: who won first (quickreport.go); tournament sets need the battle counts
			b.openResultPicker(i, m)
			return
		}
		prev := m.Report.ClaimA
		if side == ClaimB {
			prev = m.Report.ClaimB
		}
		if prev == ClaimNone {
			prev = b.moddedSuggestion(m)
		}
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseModal, Data: ScoreModal(m.ID, side, prev),
		}); err != nil {
			log.Printf("score form %d: %v", id, err)
		}
		return
	}
	b.ackUpdate(i)
	if b.applyClaim(i, id, side, ClaimDNF) {
		b.afterAnswer(i, id, side, "Saved: it didn't finish.")
	}
}

// NotYourMatchText (batch 53, wording audit W44): says who can report it.
func NotYourMatchText(m *Match) string {
	return "This isn't your match: only " + mention(m.A) + " and " + mention(m.B) + " can do that."
}

// StaleButtonText (batch 52, bot audit B13/M14): the answer to a button or form whose id the bot can't read (an old
// message, or a forged id); it was no answer at all ("This interaction failed").
const StaleButtonText = "This button is too old. Use a newer post, or open it again."

// StaleCardText (batch 52, bot audit M14): a who-won card whose tier isn't offered any more.
const StaleCardText = "This card is out of date. Select **Report score** again."

// BusyText (batch 52, bot audit B9): a read that failed for another reason than "not there".
const BusyText = "The bot is busy. Try again in a moment."

// matchReadText: the answer when a session can't be read (batch 52, bot audit B9).
func matchReadText(err error) string {
	if errors.Is(err, pgx.ErrNoRows) {
		return "That match can't be found."
	}
	log.Printf("read match: %v", err)
	return BusyText
}

// afterAnswer: the private reply after a player's answer was saved (answerReply), as a followup. Batch 51 (bot
// audit B2): its own context (the handler's may have run out while it waited for b.mu).
func (b *Bot) afterAnswer(i *discordgo.InteractionCreate, id int64, side, saved string) {
	ctx, cancel := b.ctx()
	defer cancel()
	text, comps := b.answerReply(ctx, id, side, saved)
	b.followupComps(i, text, comps)
}

// answerReply: the private reply after a player's answer was saved: "saved", or, when it doesn't match the other
// player's answer, the difference with "Fix mine" (the form again) and "Send to mods" (batch 16, owner: no dispute
// at once). Batch 17a: also fills in the who-won card (quickreport.go).
func (b *Bot) answerReply(ctx context.Context, id int64, side, saved string) (string, []discordgo.MessageComponent) {
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return saved, nil
	}
	r := m.Report
	switch {
	case r.State == StateDisputed:
		return "Your scores still differ, so a mod decides. You'll see it on the post.", nil
	case r.State == StateFinal:
		return saved + " You both agree: it's final.", nil
	case !r.Mismatch():
		return saved + " You can change it until it's final.", nil
	}
	mine, theirs, other := r.ClaimA, r.ClaimB, m.B
	if side == ClaimB {
		mine, theirs, other = r.ClaimB, r.ClaimA, m.A
	}
	ids := strconv.FormatInt(id, 10)
	row := []discordgo.MessageComponent{
		discordgo.Button{Label: "Fix mine", Style: discordgo.PrimaryButton, CustomID: "rep:" + ids + ":fix"},
		discordgo.Button{Label: "Send to mods", Style: discordgo.DangerButton, CustomID: "rep:" + ids + ":mods"},
	}
	text := MismatchText(side, mine, theirs, mention(other), r.FirstAt.Add(r.Window()), m.TID == 0)
	if claim, ok := ServerClaim(m, ClaimTier(mine)); ok {
		text = "**The game server saw: " + saysText(side, claim) + ".**\n" + text
		if offered(m, claim) {
			row = append([]discordgo.MessageComponent{sawCardButton(id, "Server's score is right", ClaimTier(claim), claim)}, row...)
		}
	}
	return text, []discordgo.MessageComponent{discordgo.ActionsRow{Components: row}}
}

// MismatchText: the private note to a player whose answer doesn't match the other's (scores from their side). winnerOnly: an answer
// can say only who won (onlyWinner; not in a tournament set).
func MismatchText(side, mine, theirs, otherName string, decideAt time.Time, winnerOnly bool) string {
	// Batch 20: the action first; the deadline last. Batch 53 (wording audit W37): "Sure?" and "No change" were
	// ambiguous; each choice says when to use it.
	head, act := "**Your answer doesn't match "+otherName+"'s.**", "Yours is wrong? Select **Fix mine**."
	if SameScore(mine, theirs) { // batch 44: only the tiers differ
		head = "**Your tier doesn't match " + otherName + "'s.**"
	} else if SameWinner(mine, theirs) { // batch 17a: e.g. "I won" against their 3–1 for you
		head = "**Same winner, but your exact score differs from " + otherName + "'s.**"
	}
	if SameScore(mine, theirs) || SameWinner(mine, theirs) {
		act = "Theirs is right? Select " + iconText("ui_check", "**Agree**") + " on the post. Yours is wrong? Select **Fix mine**."
	}
	return fmt.Sprintf("%s\n• Yours: %s · %s: %s\n%s\nSure you're right? Select **Send to mods**.\n-# If nothing changes, a mod decides %s.",
		head, claimFromSideVs(side, mine, theirs, winnerOnly), otherName, claimFromSideVs(side, theirs, mine, winnerOnly), act, ts(decideAt, "R"))
}

// claimFromSideVs is claimFromSide with the tier (batch 44): "you 3, them 1 (A tier)"; "(no tier)" when only the
// other claim has one.
func claimFromSideVs(side, claim, other string, winnerOnly bool) string {
	t := claimFromSide(side, claim)
	if sc, ok := ParseClaim(claim); ok && winnerOnly && sc.Total() == 1 {
		t = answerSays(side, ClaimWithTier(claim, ""))
	}
	if _, ok := ParseClaim(claim); ok {
		t += tierNote(claim, other)
	}
	return t
}

// claimFromSide: a claim from one player's side: "you 3, them 2 (1 draw)" or "didn't finish".
func claimFromSide(side, claim string) string {
	sc, ok := ParseClaim(claim)
	if !ok {
		if claim == ClaimDNF {
			return "didn't finish"
		}
		return "nothing yet"
	}
	my, their := sc.A, sc.B
	if side == ClaimB {
		my, their = sc.B, sc.A
	}
	t := fmt.Sprintf("you %d, them %d", my, their)
	if sc.D > 0 {
		t += ", " + plural(sc.D, "draw", "draws")
	}
	return t
}

// escalate: "Send to mods" on a mismatch.
func (b *Bot) escalate(i *discordgo.InteractionCreate, id int64, side string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit B2): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		log.Printf("send to mods %d: %v", id, err)
		b.editComponentMessage(i, "Couldn't send that. Try again.", promptButtons(i))
		return
	}
	prev := m.Report.State
	if !m.Report.Escalate(side, b.now()) {
		b.editComponentMessage(i, "Nothing to send: the answers match now, or it's already decided.", nil)
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		log.Printf("send to mods %d: %v", id, err)
		b.editComponentMessage(i, "Couldn't save that. Try again.", promptButtons(i))
		return
	}
	b.afterChange(ctx, m, prev)
	b.editComponentMessage(i, "Sent to the mods. You'll see their decision on the post.", nil)
}

// onScoreSubmit: the score form came back. Validate, then record the claim in the session's A/B frame.
func (b *Bot) onScoreSubmit(i *discordgo.InteractionCreate, d discordgo.ModalSubmitInteractionData) {
	id, tier, ok := ParseScoreModalID(d.CustomID) // batch 44: the tier picked on the who-won card
	if !ok {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit B13): was no answer
		return
	}
	v := ModalValues(d.Components)
	mine, theirs, draws, msg := ParseScoreForm(v[fieldMine], v[fieldTheirs], v[fieldDraws])
	if msg != "" {
		b.replyEphemeral(i, msg+" Select **Report score** again to fix it.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, matchReadText(err)) // batch 52 (bot audit B9)
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, NotYourMatchText(m))
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, ClosedText(m.Report))
		return
	}
	b.ackUpdate(i) // a modal opened from a message button may update that message
	if m.TID != 0 {
		tier = ""
	}
	if b.applyClaim(i, id, side, ClaimWithTier(ScoreClaim(side, mine, theirs, draws), tier)) {
		saved := fmt.Sprintf("Saved: you %d, them %d", mine, theirs)
		if draws > 0 {
			saved += ", " + plural(draws, "draw", "draws")
		}
		if tier != "" {
			saved += ", " + TierName(tier)
		}
		b.afterAnswer(i, id, side, saved+".")
	}
}

// claimKeep: claimOf's answer for "save nothing"; the caller answers the player.
const claimKeep = "keep"

// applyClaim records side's claim on session id under b.mu and re-renders. ok=false when it wasn't recorded (the
// player has been told why).
func (b *Bot) applyClaim(i *discordgo.InteractionCreate, id int64, side, claim string) bool {
	return b.applyClaimWith(i, id, side, func(*Match) string { return claim })
}

// applyClaimWith is applyClaim with the claim made from the session as read under b.mu (batch 52, bot audit M15:
// the quick pick adopts the other player's claim, which may have changed since the card's unlocked read).
func (b *Bot) applyClaimWith(i *discordgo.InteractionCreate, id int64, side string, claimOf func(m *Match) string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit B2): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		log.Printf("save report %d: %v", id, err)
		b.followup(i, "Couldn't save that. Try again.") // batch 51 (bot audit B2): was no answer after the ack
		return false
	}
	prev := m.Report.State
	claim := claimOf(m)
	if claim == claimKeep {
		return false
	}
	claim = m.fitClaim(claim) // batch 177: the teams' tier
	// Batch 21: 24 h for everyone; Answer keeps the window the session has (48 h only for matches recorded with
	// long_window before batch 21).
	if !m.Report.Answer(side, claim, b.now()) {
		b.followup(i, ClosedText(m.Report))
		return false
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		log.Printf("save report %d: %v", id, err)
		b.followup(i, "Couldn't save that. Try again.")
		return false
	}
	b.event(ctx, EventReportAnswered, m.ID, i.GuildID)
	b.afterChange(ctx, m, prev)
	return true
}

// OtherPlayer: the Discord id of the other side of m.
func OtherPlayer(m *Match, side string) string {
	if side == ClaimA {
		return m.B
	}
	return m.A
}

// afterChange: record the state change (prev -> now), replay ratings if a result changed, post to #mod-queue if
// disputed, re-render, and update the tournament set the session belongs to. Caller holds b.mu.
func (b *Bot) afterChange(ctx context.Context, m *Match, prev string) {
	b.afterChangeForce(ctx, m, prev, false)
}

// afterChangeForce is afterChange; force = the outcome changed without a state change (a mod's /match set-score).
func (b *Bot) afterChangeForce(ctx context.Context, m *Match, prev string, force bool) {
	b.afterChangeLater(ctx, m, prev, force, "")
}

// afterChangeLater is afterChangeForce; with later != "" (the change, for the log) the OTHER sessions whose numbers
// the replay changed are re-rendered in the background (rerenderLater: b.mu per session, paced) instead of now,
// under the caller's b.mu. Batch 52 (bot audit: batch 51's open item for void, set-score and the tick's replay).
func (b *Bot) afterChangeLater(ctx context.Context, m *Match, prev string, force bool, later string) {
	if m.Report.State != prev {
		switch m.Report.State {
		case StateFinal:
			b.event(ctx, EventFinal, m.ID, "")
		case StateDisputed:
			b.event(ctx, EventDisputed, m.ID, "")
		case StateExpired:
			b.event(ctx, EventExpired, m.ID, "")
		case StateVoid:
			b.event(ctx, EventVoided, m.ID, "")
		}
	}
	if m.Report.State == StateFinal && (m.Report.State != prev || force) {
		b.calibEvent(ctx, m) // batch 38 item 5: (games, duration) of a final session
	}
	if force || m.Report.State == StateFinal || m.Report.State == StateVoid || prev == StateFinal {
		changed := b.replay(ctx)
		if fresh, err := b.store.Match(ctx, m.ID); err == nil {
			*m = *fresh
		}
		var others []int64
		for _, id := range changed {
			if id == m.ID {
				continue
			}
			if later != "" {
				others = append(others, id)
				continue
			}
			if other, err := b.store.Match(ctx, id); err == nil {
				b.render(ctx, other)
			}
		}
		b.rerenderLater(later, others)
	}
	if m.Report.State == StateDisputed {
		b.postModQueue(ctx, m)
	}
	b.render(ctx, m)
	if m.TID != 0 && (force || m.Report.State != prev) && !m.Report.Contested() { // a contest changes nothing until it is decided
		// Batch 198: true = a result that was there already has changed (a mod, both players, or newer results of the server).
		changed := m.Report.State == StateVoid || strings.HasPrefix(m.Report.FinalBy, "mod:") || m.Report.FinalBy == FinalByAgreed || prev == StateFinal
		b.onTournamentSession(ctx, m, changed)
	}
}

// replay recomputes every rating; returns matches whose numbers changed.
func (b *Bot) replay(ctx context.Context) []int64 {
	finals, err := b.store.FinalMatches(ctx)
	if err != nil {
		log.Printf("replay read: %v", err)
		return nil
	}
	rules, err := b.ratingRules(ctx)
	if err != nil {
		log.Printf("replay rules: %v", err) // retried next tick (NeedsReplay)
		return nil
	}
	players, deltas := ReplayRules(ratedInputs(finals), rules)
	changed, err := b.store.SaveReplay(ctx, players, deltas, finals)
	if err != nil {
		// The sessions stay unfrozen; tick() retries the replay every minute (NeedsReplay).
		log.Printf("replay save: %v", err)
		return nil
	}
	return changed
}

func (b *Bot) postModQueue(ctx context.Context, m *Match) {
	posts, _ := b.store.Posts(ctx, m.ID)
	have := map[string]bool{}
	for _, p := range posts {
		if p.Kind == "modq" {
			have[p.GuildID] = true
		}
	}
	for _, gid := range b.modQueueGuildsFor(ctx, m) {
		g := b.guild(gid)
		if g == nil || have[gid] || b.hasDashboard(ctx, gid) { // batch 58 (U7): decided on the Mod dashboard post there
			continue
		}
		text, comps := modQueuePost(m, "", b.contestNote(ctx, m), b.displayName(gid, m.A), b.displayName(gid, m.B))
		msg, err := b.postMessage(g.ModQueueChannel, &discordgo.MessageSend{Content: text, Components: comps, AllowedMentions: noMentions()})
		if err != nil {
			log.Printf("mod queue post %d: %v", m.ID, err)
			continue
		}
		// Batch 52 (bot audit B7): saved with a fresh context (retried once) and logged, so a failed save doesn't
		// post a second queue copy on the next change.
		p := Post{MatchID: m.ID, GuildID: gid, Kind: "modq", ChannelID: msg.ChannelID, MessageID: msg.ID}
		if err := b.savePost(p); err != nil {
			if err = b.savePost(p); err != nil {
				log.Printf("save mod queue post %d: %v", m.ID, err)
			}
		}
	}
	b.pokeDashboard() // batch 17c: mod_dashboard.go
}

// onModButton: a mod-queue choice. Batch 21: mods of any approved server; the first decision wins in the database
// (SaveReportIf: only while the match is still disputed), a later one is told who decided where; the queue posts in
// every server show the decision (render) and the decision goes to every server's mod log. Batch 55 (U5): the choice
// first shows its effect privately; Yes decides (confirm55.go settleDispute).
func (b *Bot) onModButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	_, id, pick, ok := parseCustomID(customID)
	if !ok || (pick != ClaimA && pick != ClaimB && pick != StateVoid && pick != pickSaw) {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit B13): was no answer
		return
	}
	if pick == pickSaw {
		b.promptServerScore(i, g, id)
		return
	}
	b.promptSettle(i, g, id, pick)
}

// promptServerScore: "The server's score is right": fix-score's preview with that score, Yes sets it (correction.go).
func (b *Bot) promptServerScore(i *discordgo.InteractionCreate, g *GuildConfig, id int64) {
	if fromEphemeral(i) {
		b.ackUpdate(i)
	} else {
		b.defer_(i, true)
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.editReplyComps(i, matchReadText(err), nil)
		return
	}
	claim, ok := ServerClaim(m, "")
	if m.Report.State != StateDisputed || !ok {
		b.editReplyComps(i, "That changed in the meantime. Nothing was saved. Look at the match again.", nil)
		return
	}
	b.previewCorrection(i, g, CorrSetScore, id, claim)
}

func (b *Bot) cmdVoid(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	id := optInt(opts, "match")
	b.defer_(i, true)
	b.previewCorrection(i, g, CorrVoid, id, "") // batch 17c: the effect first, Confirm applies it (correction.go)
}

// applyVoid voids match id for mod, acting in guildID (after the preview's Confirm), and returns the answer for the
// mod. head: the mod is a head mod (batch 21: needed for a match that is already final). The write only lands while
// the match is still in the state read here (first decision wins).
func (b *Bot) applyVoid(mod, guildID string, head bool, id int64) (string, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return "No match with that number.", 0
	}
	if PlayedIn(mod, m.A, m.B) {
		return OwnMatchText, 0
	}
	prev := m.Report.State
	if prev == StateFinal && !head {
		return HeadModOnlyText, 0
	}
	if !head && b.otherServersSet(ctx, m, guildID) { // batch 36 (red team)
		return onlyModsText(b.guild(guildID)), 0
	}
	before := snapOf(m) // batch 57 (M29): what Undo puts back
	if !m.Report.Void(mod, b.now()) {
		return VoidRefusedText, 0
	}
	m.DecidedIn = guildID
	won, err := b.store.SaveReportIf(ctx, m, prev)
	if err != nil {
		return "Couldn't save that. Try again.", 0
	}
	if !won {
		if cur, err := b.store.Match(ctx, id); err == nil && deciderOf(cur) != "" {
			return AlreadyDecidedText(cur, b.serverLabel(cur.DecidedIn)), 0
		}
		return "Someone changed that match just now, so nothing happened. Look at it again.", 0 // batch 53 (wording audit M37)
	}
	log.Printf("mod %s voided match %d in %s", mod, id, guildID)
	b.afterChangeLater(ctx, m, prev, false, fmt.Sprintf("void of #%d", id)) // Batch 52 (bot audit UX-2/M5 follow-up): other posts in the background
	undo := b.modAct(ctx, true, ModAction{Mod: mod, Guild: guildID, Kind: ActCancel, Target: strconv.FormatInt(id, 10), A: m.A, B: m.B,
		Before: before, After: snapOf(m)}, // batch 57 (M29, M25: Undo un-cancels)
		iconPrefix("ui_cross")+fmt.Sprintf("%s cancelled match `#%d` (%s vs %s) in %s.", mention(mod), id, mention(m.A), mention(m.B), b.serverLabel(guildID)))
	return fmt.Sprintf("Match `#%d` cancelled; ratings recalculated.", id), undo
}

// VoidRefusedText: why /match void can't void a match.
const VoidRefusedText = "That match can't be cancelled: it's already cancelled or dropped, or its result is over 7 days old." // batch 53 (wording audit M36)

// tick applies the 24 h / 7 day rules, reminders, the dispute reminder, the end of modded-result dispute windows,
// retries missing posts and failed replays, runs tournament deadlines and check-ins, then the weekly post and the
// season rollover. Each session gets its own context, so one slow Discord edit can't starve the rest.
func (b *Bot) tick() {
	now := b.now()
	lctx, lcancel := b.ctx()
	ms, err := b.store.OpenMatches(lctx)
	lcancel()
	if err != nil {
		log.Printf("open matches: %v", err)
	}
	for _, m := range ms {
		b.tickMatch(m.ID, now)
	}
	b.tickContests(now) // batch 198: contest.go
	b.tickDisputes(now)
	b.tickAutoWindows(now)
	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Minute)
	b.retryPosts(rctx)
	if need, err := b.store.NeedsReplay(rctx); err == nil && need {
		// Batch 52 (bot audit: batch 51's open item): only the replay under b.mu; the changed posts are
		// re-rendered in the background (rerenderLater: b.mu per session, paced).
		b.mu.Lock()
		changed := b.replay(rctx)
		b.mu.Unlock()
		b.rerenderLater("replay", changed)
	}
	func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.tournamentTick(rctx)
		b.checkInTick(rctx)
	}()
	rcancel()
	b.weekly()
	b.integrityWeekly() // batch 14: integrity.go
	b.tick17b()         // batch 17b: hooks17b.go
	b.usageTick()       // batch 38: batch38_usage.go
	b.seasonRollover()
	sctx, scancel := b.ctx()
	b.seasonEndPosts(sctx) // batch 16: retries of failed season-end posts
	scancel()
}

// tickMatch applies the time rules and reminders to one open session.
func (b *Bot) tickMatch(id int64, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit B2): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return
	}
	prev := m.Report.State
	if m.Report.Tick(now) {
		if err := b.store.SaveReport(ctx, m); err != nil {
			log.Printf("save tick %d: %v", m.ID, err)
			return
		}
		b.afterChange(ctx, m, prev)
		return
	}
	if due := m.Report.ReminderDue(now); due != ReminderNone && due != m.Reminder {
		// Batch 16: /settings reminders was cut; the line names the silent player as text (no ping), like the post.
		m.Reminder, m.ReminderNamed = due, true
		if err := b.store.SetMatchFlags(ctx, m); err == nil {
			b.render(ctx, m)
			if due == ReminderWindow {
				b.scoreReminderPing(ctx, m) // batch 60 (P3): one ping, only the player who hasn't answered (find60.go)
			}
		}
	}
}

// tickDisputes posts one reminder in the dispute's mod queues for a dispute open longer than DisputeReminderAfter.
func (b *Bot) tickDisputes(now time.Time) {
	ctx, cancel := b.ctx()
	defer cancel()
	ms, err := b.store.DisputedMatches(ctx)
	if err != nil {
		return
	}
	for _, m := range ms {
		if m.ModqReminded || !m.Report.DisputeReminderDue(now) {
			continue
		}
		sent := false
		for _, gid := range b.modQueueGuildsFor(ctx, m) {
			if g := b.guild(gid); g != nil {
				if _, err := b.sendTo(g.ModQueueChannel, DisputeReminderText(m, b.hasDashboard(ctx, gid)), nil, nil); err == nil { // batch 58 (U7)
					sent = true
				}
			}
		}
		if !sent { // Batch 52 (bot audit B6): no reminder went out: try again next tick
			continue
		}
		m.ModqReminded = true
		if err := b.store.SetMatchFlags(ctx, m); err != nil {
			log.Printf("dispute reminder %d: save flag: %v", m.ID, err)
		}
	}
}

// tickAutoWindows removes the Dispute button of modded results whose 24 h window is over.
func (b *Bot) tickAutoWindows(now time.Time) {
	lctx, lcancel := b.ctx()
	ms, err := b.store.AutoWindowOpen(lctx)
	lcancel()
	if err != nil {
		return
	}
	for _, m := range ms {
		if m.Report.CanDisputeAuto(now) {
			continue
		}
		b.autoWindowDone(m)
	}
}

// autoWindowDone saves and renders one session whose Dispute window is over. Batch 51 (bot audit B2): one
// context per session, made after b.mu (was: one for the whole list, made before waiting for the lock).
func (b *Bot) autoWindowDone(m *Match) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m.AutoWindowDone = true
	if err := b.store.SetMatchFlags(ctx, m); err == nil {
		b.render(ctx, m)
	}
}

// weekly posts the leaderboard in each server once a week. Each server's post is remembered separately and only
// after it was sent, so a failed post is retried on the next tick without posting twice elsewhere.
func (b *Bot) weekly() {
	w := b.cfg().WeeklyPost
	if !w.Enabled {
		return
	}
	today, due := w.Due(b.now())
	if !due {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	for _, g := range b.guildList() {
		if g.LeaderboardChannel == "" {
			continue
		}
		key := "weekly_last:" + g.GuildID
		// Batch 51 (bot audit B4): a failed read skips the round (was: read as "not posted yet", so a DB hiccup
		// posted the board again); a failed save stops it (logged) instead of reposting every minute elsewhere.
		last, err := b.store.Meta(ctx, key)
		if err != nil {
			log.Printf("weekly post: %v (skipped this round)", err)
			return
		}
		if last == today {
			continue
		}
		text, err := b.boardTextScope(ctx, g.GuildID, g.EffectiveWeeklyScope(), 20)
		if err != nil {
			continue
		}
		weekEnd := b.now()
		embeds, err := b.weeklyEmbeds17b(ctx, g, weekEnd) // batch 17b: weekly highlights (highlights.go)
		if err != nil {
			continue // batch 51 (bot audit R1): who is hidden is unknown; retried next tick
		}
		if text != "" || len(embeds) > 0 { // nobody on the board and nothing to show: no post this week
			if _, err := b.postMessage(g.LeaderboardChannel, &discordgo.MessageSend{Content: text, AllowedMentions: noMentions(),
				Embeds: embeds}); err != nil {
				log.Printf("weekly post in %s: %v", g.GuildID, err)
				continue
			}
		}
		if err := b.store.SetMeta(ctx, key, today); err != nil {
			log.Printf("weekly post in %s: save: %v (stopped this round)", g.GuildID, err)
			return
		}
		if err := b.store.SetMeta(ctx, weeklyAtKey+g.GuildID, strconv.FormatInt(weekEnd.Unix(), 10)); err != nil {
			log.Printf("weekly post in %s: save: %v (next week's highlights cover 7 days)", g.GuildID, err)
		}
	}
}

// pollLinks announces finished links.
func (b *Bot) pollLinks() {
	ctx, cancel := b.ctx()
	defer cancel()
	rs, err := b.store.PendingLinkRequests(ctx)
	if err != nil {
		return
	}
	for _, r := range rs {
		st, err := b.api.LinkStatus(ctx, r.RequestID)
		var ae *APIError
		// Batch 52 (bot audit B5): only the server's own "not_found" answer means swept; a bare 404 (a missing
		// route after a rollback) would expire every pending request at once.
		if errors.As(err, &ae) && ae.Status == 404 && ae.Code == "not_found" {
			// The server swept the request (finished or expired long ago): stop polling it.
			st, err = LinkStatus{RequestID: r.RequestID, State: "expired"}, nil
		}
		if err != nil {
			continue
		}
		if st.State == "pending" {
			continue
		}
		// Batch 52 (bot audit B5): the new state is saved BEFORE the link is announced, so a failed save can't
		// announce it again every 2 s (a missed announcement beats a ping loop).
		if err := b.store.SetLinkRequestState(ctx, r.RequestID, st.State); err != nil {
			log.Printf("link request %d: save state %s: %v", r.RequestID, st.State, err)
			continue
		}
		switch st.State {
		case "linked":
			b.event(ctx, EventLinkDone, 0, r.GuildID)
			b.pastDue.Store(true)                                                         // batch 177: pastbattles.go
			if _, err := b.store.SetHomeIfNone(ctx, r.DiscordID, r.GuildID); err != nil { // batch 21: home = where they linked
				log.Printf("home server of %s: %v", r.DiscordID, err)
			}
			b.giveLinkedRole(ctx, r.DiscordID) // batch 17a: linkedrole.go
			b.giveModeRoles(ctx, r.DiscordID)  // batch 198: modes.go
			post := linkPostNone
			if b.cfg().AnnounceLinks {
				post = b.announceLink(ctx, r)
			}
			if err := b.store.SetLinkPost(ctx, r.RequestID, post); err != nil {
				log.Printf("link request %d: save post: %v", r.RequestID, err)
			}
			b.turnLinkCard(ctx, r, true)
		default:
			b.event(ctx, EventLinkExpired, 0, r.GuildID)
			b.turnLinkCard(ctx, r, false)
		}
	}
}

// announceLink posts the link and returns the post ("channel/message", linkPostNone, "" = it may be there).
func (b *Bot) announceLink(ctx context.Context, r LinkRequest) (post string) {
	g := b.guild(r.GuildID)
	post = linkPostNone
	if g == nil || g.LinksChannel == "" {
		return post
	}
	ps, err := b.api.Profiles(ctx, r.DiscordID)
	if err != nil {
		log.Printf("link announce of %s (request %d): profiles: %v; not posted", r.DiscordID, r.RequestID, err) // batch 31
		return post
	}
	found := false
	for _, p := range ps {
		if p.ProfileID != r.ProfileID {
			continue
		}
		found = true
		// Batch 53 (wording audit W11): the next step, the board.
		text := iconPrefix("ui_check") + fmt.Sprintf("%s linked **%s**.", mention(r.DiscordID), escapeName(p.Name))
		if b.store != nil {
			if lfb, _ := b.store.Meta(ctx, "lfb_channel:"+g.GuildID); lfb != "" {
				text += " Find a battle on the board in <#" + lfb + ">."
			}
		}
		msg, err := b.postMessage(g.LinksChannel, &discordgo.MessageSend{
			Content: text, AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{r.DiscordID}},
			Components: LinkedNextButtons(b.cfg().RatingModes), // batch 56 (P46): what next, for the new player (anyone's press is private)
		})
		if post = ""; err != nil {
			log.Printf("link announce: %v", err)
		} else if msg != nil && msg.ID != "" {
			post = g.LinksChannel + "/" + msg.ID
		}
	}
	if !found {
		log.Printf("link announce of %s (request %d): profile %d isn't linked to them any more; not posted", r.DiscordID, r.RequestID, r.ProfileID)
	}
	return post
}

// linkedPlayers: every Discord account with a linked profile.
func (b *Bot) linkedPlayers(ctx context.Context) ([]string, error) {
	ps, err := b.api.Profiles(ctx, "")
	if err != nil {
		return nil, err
	}
	users := map[string]bool{}
	for _, p := range ps {
		users[p.DiscordID] = true
	}
	ids := make([]string, 0, len(users))
	for id := range users {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// seasonXPs: every listed player's XP in season s. With skipFailed a player whose playtime can't be read is left
// out of the map (batch 52, bot audit B10: one failure stopped the whole level sync); otherwise it is an error.
func (b *Bot) seasonXPs(ctx context.Context, s Season, ids []string, skipFailed bool) (map[string]int, error) {
	rule := b.cfg().SeasonRule()
	end := s.End
	counts, err := b.store.RatedSessionXP(ctx, s.Start, end)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, id := range ids {
		pt, err := b.api.Playtime(ctx, id)
		if err != nil {
			if skipFailed && ctx.Err() == nil {
				log.Printf("season xp of %s: %v; their level role stays", id, err)
				continue
			}
			return nil, err
		}
		out[id] = rule.SeasonXP(s, pt.Days, counts[id])
	}
	return out, nil
}

// syncRanks gives each linked member the role of their current rank (exactly one rank role). A member's rank is
// only remembered once every role change succeeded (a failure is retried next time), and every 4th sync (hourly)
// also re-checks members whose rank didn't change (someone who left and rejoined gets the role back). Members with
// a banned profile get no level role. Role changes are paced (rolePace) and Discord rate limits are logged.
func (b *Bot) syncRanks() {
	b.rankMu.Lock()
	defer b.rankMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids, err := b.linkedPlayers(ctx)
	if err != nil {
		return
	}
	season := b.cfg().SeasonRule().At(b.now())
	xps, err := b.seasonXPs(ctx, season, ids, true)
	if err != nil {
		log.Printf("season xp: %v", err)
		return
	}
	banned := b.bannedSet(ctx)
	b.syncCount++
	full := b.syncCount%4 == 1
	if full || b.rankAbsent == nil {
		b.rankAbsent = map[string]bool{}
	}
	for _, g := range b.guildList() {
		roles, err := b.ensureRankRoles(ctx, g.GuildID)
		if err != nil {
			log.Printf("rank roles in %s: %v", g.GuildID, err)
			continue
		}
		for _, id := range ids {
			xp, ok := xps[id]
			if !ok {
				continue // batch 52 (bot audit B10): their playtime couldn't be read; the stored level stays
			}
			rank := RankFor(xp)
			if banned[id] {
				rank = 0 // no level role
			}
			if have, hs, known, _ := b.store.MemberRank(ctx, g.GuildID, id); !full && known && have == rank && hs == season.N {
				continue
			}
			key := g.GuildID + ":" + id
			if b.rankAbsent[key] {
				continue
			}
			mem, err := b.s.GuildMember(g.GuildID, id)
			if err != nil {
				if isNotFound(err) {
					b.rankAbsent[key] = true // batch 52 (bot audit B10): not looked up again until the next full sync
				}
				continue
			}
			if b.applyRank(g.GuildID, mem, roles, rank) {
				_ = b.store.SetMemberRank(ctx, g.GuildID, id, rank, season.N)
			}
		}
		// A banned champion loses the champion role.
		if gs := b.guildSettings(g.GuildID); gs.ChampionRole != "" && gs.ChampionHolder != "" && banned[gs.ChampionHolder] {
			if err := b.s.GuildMemberRoleRemove(g.GuildID, gs.ChampionHolder, gs.ChampionRole); err == nil {
				_ = b.store.SetChampion(ctx, g.GuildID, gs.ChampionRole, "")
				b.reloadGuilds(ctx)
			}
		}
	}
}

// ensureRankRoles: deletes the first system's stored level roles once, creates any missing "FFC Level N" role, renames
// its own old names ("FFC Rank N" -> "FFC Level N") so members keep them and leaves every name a server gave, keeps the top level highest. The roles of levels
// that no longer exist (7-10, batches 195 and 196) are deleted.
func (b *Bot) ensureRankRoles(ctx context.Context, guildID string) (map[int]string, error) {
	existing, err := b.s.GuildRoles(guildID)
	if err != nil {
		return nil, err
	}
	if old, err := b.store.LevelRoles(ctx, guildID); err == nil {
		dels := OldLevelRoles(existing, old)
		failed := false
		for _, id := range dels {
			if err := b.s.GuildRoleDelete(guildID, id); err != nil {
				log.Printf("delete old level role %s in %s: %v", id, guildID, err)
				failed = true
			}
		}
		// Batch 52 (bot audit B10): the stored ids are cleared only once every old role is gone; a role that
		// couldn't be deleted is tried again next sync (it was forgotten and stayed for good).
		if !failed && (len(old) > 0 || len(dels) > 0) {
			_ = b.store.ClearLevelRoles(ctx, guildID)
			if existing, err = b.s.GuildRoles(guildID); err != nil {
				return nil, err
			}
		}
	}
	roles, err := b.store.RankRoles(ctx, guildID)
	if err != nil {
		return nil, err
	}
	present := map[string]bool{}
	for _, r := range existing {
		present[r.ID] = true
	}
	created := false
	names := map[string]string{}
	for _, r := range existing {
		names[r.ID] = r.Name
	}
	everyone := int64(0) // the @everyone role has the server's id
	if r := roleByID(existing, guildID); r != nil {
		everyone = r.Permissions
	}
	for rank, id := range roles {
		if rank <= MaxRank {
			continue
		}
		delete(roles, rank)
		if r := roleByID(existing, id); r != nil && r.Name == RankRoleName(rank) && !r.Managed && r.Permissions&^everyone&staffPermissions == 0 { // a role somebody made into something else stays
			if err := b.s.GuildRoleDelete(guildID, id); err != nil {
				log.Printf("delete role of old level %d in %s: %v", rank, guildID, err)
				continue // the next sync tries again
			}
			log.Printf("deleted the role of old level %d in %s", rank, guildID)
		}
		if err := b.store.DropRankRole(ctx, guildID, rank); err != nil {
			return nil, err
		}
	}
	for rank := 1; rank <= MaxRank; rank++ {
		if id, ok := roles[rank]; ok && present[id] {
			// Until batch 196 the bot named no permissions, so Discord gave these roles a copy of those of @everyone.
			if none, r := int64(0), roleByID(existing, id); r != nil && r.Permissions != 0 && r.Permissions&^everyone == 0 {
				if _, err := b.s.GuildRoleEdit(guildID, id, &discordgo.RoleParams{Permissions: &none}); err != nil {
					log.Printf("level role permissions in %s: %v", guildID, err)
				}
			}
			if want := RankRoleName(rank); names[id] == "FFC Rank "+strconv.Itoa(rank) { // the bot's own old name; a name the server gave stays (batch 195)
				if _, err := b.s.GuildRoleEdit(guildID, id, &discordgo.RoleParams{Name: want}); err != nil {
					log.Printf("rename role %s to %q in %s: %v", id, want, guildID, err)
				}
			}
			continue
		}
		hoist, mentionable, none := false, false, int64(0) // without permissions Discord copies those of @everyone
		r, err := b.s.GuildRoleCreate(guildID, &discordgo.RoleParams{Name: RankRoleName(rank), Hoist: &hoist, Mentionable: &mentionable, Permissions: &none})
		if err != nil {
			return nil, err
		}
		if err := b.store.SetRankRole(ctx, guildID, rank, r.ID); err != nil {
			// Batch 52 (bot audit B10): the new role isn't remembered, so it is deleted (the next sync would make
			// another "FFC Level N").
			if derr := b.s.GuildRoleDelete(guildID, r.ID); derr != nil {
				log.Printf("delete unsaved level role %s in %s: %v", r.ID, guildID, derr)
			}
			return nil, err
		}
		roles[rank] = r.ID
		created = true
	}
	if created {
		if existing, err = b.s.GuildRoles(guildID); err != nil {
			return nil, err
		}
	}
	if order := RankRoleOrder(existing, roles); order != nil {
		if _, err := b.s.GuildRoleReorder(guildID, order); err != nil {
			log.Printf("order rank roles in %s: %v", guildID, err)
		}
	}
	return roles, nil
}

// staffPermissions: what somebody gives a role to make it a staff role. The bot made the level roles without naming permissions, and Discord
// then copies those of @everyone at that moment, so "no permissions at all" is not the sign of an untouched one.
const staffPermissions int64 = discordgo.PermissionAdministrator | discordgo.PermissionManageGuild | discordgo.PermissionManageRoles |
	discordgo.PermissionManageChannels | discordgo.PermissionManageMessages | discordgo.PermissionManageThreads | discordgo.PermissionManageWebhooks |
	discordgo.PermissionManageGuildExpressions | discordgo.PermissionManageEvents | discordgo.PermissionManageNicknames |
	discordgo.PermissionKickMembers | discordgo.PermissionBanMembers | discordgo.PermissionModerateMembers | discordgo.PermissionViewAuditLogs |
	discordgo.PermissionVoiceMuteMembers | discordgo.PermissionVoiceDeafenMembers | discordgo.PermissionVoiceMoveMembers

func roleByID(roles []*discordgo.Role, id string) *discordgo.Role {
	for _, r := range roles {
		if r.ID == id {
			return r
		}
	}
	return nil
}

// rolePace: the pause between two role changes of a bulk sync (season rollover, first sync of a server).
const rolePace = 250 * time.Millisecond

// applyRank: the member ends up with exactly the role of rank among the rank roles (rank 0 = none). ok=false when a
// role change failed (it is retried on the next sync).
func (b *Bot) applyRank(guildID string, mem *discordgo.Member, roles map[int]string, rank int) bool {
	has := map[string]bool{}
	for _, r := range mem.Roles {
		has[r] = true
	}
	ok := true
	for r, rid := range roles {
		switch {
		case r == rank && !has[rid]:
			if err := b.s.GuildMemberRoleAdd(guildID, mem.User.ID, rid); err != nil {
				log.Printf("add rank role: %v", err)
				ok = false
			}
			time.Sleep(rolePace)
		case r != rank && has[rid]:
			if err := b.s.GuildMemberRoleRemove(guildID, mem.User.ID, rid); err != nil {
				log.Printf("remove rank role: %v", err)
				ok = false
			}
			time.Sleep(rolePace)
		}
	}
	return ok
}

// seasonRollover: when a new season has started, store the ended season's final XP and ranks, post its top 10 in
// each leaderboard channel, and move every member to their new rank (Rank 1 at the start).
func (b *Bot) seasonRollover() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rule := b.cfg().SeasonRule()
	cur := rule.At(b.now())
	stored, err := b.store.Meta(ctx, "season")
	if err != nil {
		return
	}
	last, _ := strconv.Atoi(stored)
	if stored == "" || last >= cur.N {
		if stored == "" {
			_ = b.store.SetMeta(ctx, "season", strconv.Itoa(cur.N))
		}
		return
	}
	// Batch 52 (bot audit B11): every season that ended while the bot was down is saved (was: only the stored one,
	// so after a long outage the season in between was never saved). The last one is posted.
	var ended Season
	for n := last; n < cur.N; n++ {
		ended = rule.ByNumber(n)
		if err := b.saveSeason(ctx, ended); err != nil {
			log.Printf("save season %d: %v", ended.N, err)
			return
		}
		if n < cur.N-1 {
			log.Printf("season %d ended while the bot was down: saved, not posted", ended.N)
		}
	}
	if err := b.store.SetMeta(ctx, "season", strconv.Itoa(cur.N)); err != nil {
		return
	}
	// Batch 132 (DF-8): matches of the last day can still be waiting for a score, and they give XP too. So the results are
	// saved again once those are settled (seasonSettle), and the posts wait for that.
	since, saved := b.now(), "final levels saved"
	if at := ended.End.Add(seasonSettleAfter); at.After(since) {
		since, saved = at, "final levels follow in about two days, when the last scores are in"
		_ = b.store.SetMeta(ctx, metaSeasonSettle, SeasonPostsPending{Season: ended.N, Since: since}.String())
	}
	_ = b.store.SetMeta(ctx, metaSeasonPosts, SeasonPostsPending{Season: ended.N, Since: since}.String())

	b.seasonEndPosts(ctx)
	log.Printf("season %d ended, season %d started", ended.N, cur.N)
	b.modLogAll(ctx, fmt.Sprintf("Season %d ended and Season %d started: levels reset to 1, %s.", ended.N, cur.N, saved))
	b.syncRanks()
}

// loop runs f now and then every interval; a panic in one run is logged and the next run comes as usual (safely).
func (b *Bot) loop(every time.Duration, f func()) {
	name := funcName(f)
	tk := time.NewTicker(every)
	defer tk.Stop()
	safely(name, f)
	for range tk.C {
		safely(name, f)
	}
}

// fmtFC shows a friend code the way the game does: two groups of six digits ("123456 789012").
// Anything that isn't 12 digits is returned unchanged.
func fmtFC(code string) string {
	d := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, code)
	if len(d) != 12 {
		return code
	}
	return d[:6] + " " + d[6:]
}

// CodeText: the /code reply for a member's linked profiles. ign "" = all of them; otherwise the profiles whose
// in-game name matches ign (case-insensitive). ok=false means nothing matched (text explains, shown privately). both: also
// the code for the other version of the game (bothCodes).
func CodeText(ps []Profile, ign string, both bool) (string, bool) {
	if len(ps) == 0 {
		return LinkFirstText("use `/code` again"), false // with linkFirstButtons
	}
	sel := ps
	if q := strings.TrimSpace(ign); q != "" {
		sel = nil
		for _, p := range ps {
			if strings.EqualFold(strings.TrimSpace(p.Name), q) {
				sel = append(sel, p)
			}
		}
		if len(sel) == 0 {
			var names []string
			for _, p := range ps {
				names = append(names, escapeName(p.Name))
			}
			return "None of your games is called **" + escapeName(q) + "**. Yours: " + strings.Join(names, ", "), false
		}
	}
	var lines []string
	for _, p := range sel {
		if us, jp, ok := bothCodes(p.FriendCode); both && ok {
			lines = append(lines, fmt.Sprintf("**%s**\nUS game: `%s`\nJapanese game: `%s`", escapeName(p.Name), fmtFC(us), fmtFC(jp)))
			continue
		}
		lines = append(lines, fmt.Sprintf("**%s**: `%s`", escapeName(p.Name), fmtFC(p.FriendCode)))
	}
	if both {
		lines = append(lines, "-# You must add each other.")
	}
	return strings.Join(lines, "\n"), true
}

// bothCodesOn: battles between the two versions of the game work now, so a friend with the other one can use a code. When they are off
// (or that can't be read) nobody is handed one: the battle would connect directly and crash.
func (b *Bot) bothCodesOn(ctx context.Context) bool {
	on, err := b.api.CrossRegionOn(ctx)
	if err != nil {
		log.Printf("friend codes: battles between the versions: %v", err)
	}
	return err == nil && on
}

// cmdCode: /code [ign] posts the member's friend code(s) so they can share them (no pings).
// The answer is public, so it defers publicly; errors go private instead (replyPrivateAfterPublicDefer).
func (b *Bot) cmdCode(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	user := i.Member.User.ID
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.replyPrivateAfterPublicDefer(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	text, ok := CodeText(ps, optString(opts, "name"), len(ps) > 0 && b.bothCodesOn(ctx))
	w := b.waitingLine(ctx, i.GuildID, user) // batch 16: privately, never in the public answer
	if !ok {
		if w != "" {
			text += "\n" + w
		}
		if len(ps) == 0 {
			b.replyPrivateAfterPublicDeferComps(i, text, linkFirstButtons())
			return
		}
		b.replyPrivateAfterPublicDefer(i, text)
		return
	}
	b.editReply(i, text)
	if w != "" {
		b.followup(i, w)
	}
}

// autocompleteCode offers the member's own in-game names for /code.
func (b *Bot) autocompleteCode(i *discordgo.InteractionCreate, typed string) {
	var choices []*discordgo.ApplicationCommandOptionChoice
	if i.Member != nil && i.Member.User != nil {
		// Autocomplete can't be deferred: give the game server pickerTimeout, then answer with the last list it gave
		// (batch 31), else no suggestions.
		ctx, cancel := context.WithTimeout(context.Background(), pickerTimeout)
		defer cancel()
		if ps := b.autocompleteProfiles(ctx, i.Member.User.ID); len(ps) > 0 {
			seen := map[string]bool{}
			for _, p := range ps {
				n := strings.TrimSpace(p.Name)
				if n == "" || seen[strings.ToLower(n)] || !strings.HasPrefix(strings.ToLower(n), strings.ToLower(strings.TrimSpace(typed))) {
					continue
				}
				seen[strings.ToLower(n)] = true
				choices = append(choices, &discordgo.ApplicationCommandOptionChoice{Name: n, Value: n})
				if len(choices) == 25 {
					break
				}
			}
		}
	}
	b.respondChoices(i, choices) // batch 52 (bot audit B16): always sends a choices field
}

// onlyModsText: why a mod action was refused, and who can help (batch 21: mods of every approved server can act). A mod role
// that was deleted counts as none (dropDeletedModRole).
func onlyModsText(g *GuildConfig) string {
	if g == nil || g.ModRole == "" {
		return "This server has no mod role yet, so only its Administrators can do that. " + DefaultOwnerContactName + " can set one."
	}
	return "Only members with the <@&" + g.ModRole + "> role can do that. Ask an admin of this server for it."
}

// dropDeletedModRole: g (a copy) without a mod role that isn't in the server any more, as far as the gateway knows.
func (b *Bot) dropDeletedModRole(g *GuildConfig) {
	if g == nil || g.ModRole == "" || b.s == nil || b.s.State == nil {
		return
	}
	if sg, err := b.s.State.Guild(g.GuildID); err == nil {
		b.s.State.RLock()
		defer b.s.State.RUnlock()
		if len(sg.Roles) > 0 && roleByID(sg.Roles, g.ModRole) == nil {
			g.ModRole = ""
		}
	}
}

// metaSeasonPosts: the season-end posts still to make ("<season>:<unix time of the rollover>"; "" = none).
const metaSeasonPosts = "season_posts_pending"

// Season-end posts are retried every seasonPostRetry for seasonPostGiveUp after the rollover (batch 16).
const (
	seasonPostRetry  = 10 * time.Minute
	seasonPostGiveUp = 24 * time.Hour
)

// seasonSettleAfter: how long after a season's end its last matches can still become final by themselves, and an hour more. The
// first report can come ReportWindow after the match, and a report nobody answers is final ReportWindow after that (batch 148).
const seasonSettleAfter = 2*ReportWindow + time.Hour

// seasonSettleGiveUp: how long saving those results is tried. Half of seasonPostGiveUp, so the posts keep time for their
// own retries.
const seasonSettleGiveUp = seasonPostGiveUp / 2

// metaSeasonSettle: the ended season whose results are saved again, and from when ("<season>:<unix time>"; "" = none).
const metaSeasonSettle = "season_settle_pending"

// seasonSettle saves the ended season's results again once its last matches are settled. It says whether the season's
// posts may go out: not while that is still to come. After seasonSettleGiveUp without success the first results stay.
func (b *Bot) seasonSettle(ctx context.Context) bool {
	v, err := b.store.Meta(ctx, metaSeasonSettle)
	if err != nil {
		return false
	}
	pend, ok := ParseSeasonPosts(v)
	if !ok {
		return true
	}
	if b.now().Before(pend.Since) {
		return false
	}
	if err := b.saveSeason(ctx, b.cfg().SeasonRule().ByNumber(pend.Season)); err != nil {
		if b.now().Sub(pend.Since) < seasonSettleGiveUp {
			log.Printf("season %d: final results: %v (retried)", pend.Season, err)
			return false
		}
		log.Printf("season %d: final results: %v; the results from the season's end stay", pend.Season, err)
	}
	return b.store.SetMeta(ctx, metaSeasonSettle, "") == nil
}

// saveSeason stores every linked player's XP and rank in season s.
func (b *Bot) saveSeason(ctx context.Context, s Season) error {
	ids, err := b.linkedPlayers(ctx)
	if err != nil {
		return err
	}
	xps, err := b.seasonXPs(ctx, s, ids, false)
	if err != nil {
		return err
	}
	var rs []SeasonResult
	for _, id := range ids {
		rs = append(rs, SeasonResult{DiscordID: id, XP: xps[id], Rank: RankFor(xps[id])})
	}
	return b.store.SaveSeasonResults(ctx, s.N, rs)
}

// SeasonPostsPending: which season's top 10 still has to be posted, and since when.
type SeasonPostsPending struct {
	Season int
	Since  time.Time
}

func (p SeasonPostsPending) String() string { return fmt.Sprintf("%d:%d", p.Season, p.Since.Unix()) }

// ParseSeasonPosts reads SeasonPostsPending.String; ok=false for "" or garbage.
func ParseSeasonPosts(v string) (SeasonPostsPending, bool) {
	n, at, ok := strings.Cut(v, ":")
	s, err1 := strconv.Atoi(n)
	u, err2 := strconv.ParseInt(at, 10, 64)
	if !ok || err1 != nil || err2 != nil || s < 1 {
		return SeasonPostsPending{}, false
	}
	return SeasonPostsPending{Season: s, Since: time.Unix(u, 0)}, true
}

// seasonEndPosts posts the ended season's top 10, with everybody's best moment (recap.go), in every server with a leaderboard channel that doesn't have it
// yet (meta season_post:<guild> = the season posted). Servers without a leaderboard channel are skipped. A failed
// post is retried every seasonPostRetry (tick) until seasonPostGiveUp after the rollover; then the pending mark is
// cleared with a log line. The top 10 leaves out banned and hidden players and deleted accounts (boardShown), like
// /leaderboard.
func (b *Bot) seasonEndPosts(ctx context.Context) {
	v, err := b.store.Meta(ctx, metaSeasonPosts)
	if err != nil {
		return
	}
	pend, ok := ParseSeasonPosts(v)
	if !ok || !b.seasonSettle(ctx) {
		return
	}
	last, _ := b.store.Meta(ctx, "season_posts_try")
	if t, err := strconv.ParseInt(last, 10, 64); err == nil && b.now().Sub(time.Unix(t, 0)) < seasonPostRetry {
		return
	}
	_ = b.store.SetMeta(ctx, "season_posts_try", strconv.FormatInt(b.now().Unix(), 10))
	all, err := b.store.SeasonResults(ctx, pend.Season)
	if err != nil {
		log.Printf("season %d results: %v", pend.Season, err)
		return
	}
	shown, err := b.boardShown(ctx)
	if err != nil {
		return // batch 51 (bot audit R1): who is hidden is unknown; retried after seasonPostRetry
	}
	var best map[string]string
	if in, err := b.recapInputs(ctx, pend.Season); err == nil {
		best = BestMoments(in)
	} else if b.now().Sub(pend.Since) < seasonSettleGiveUp {
		log.Printf("season %d best moments: %v (retried)", pend.Season, err)
		return
	} else {
		log.Printf("season %d best moments: %v; posted without them", pend.Season, err)
	}
	var rs []SeasonResult
	for _, r := range all {
		if shown(r.DiscordID) {
			rs = append(rs, r)
		}
	}
	missing := 0
	for _, g := range b.guildList() {
		if g.LeaderboardChannel == "" {
			continue // no leaderboard channel: nothing to post there (not an error)
		}
		key := "season_post:" + g.GuildID
		// Batch 51 (bot audit B4): a failed read skips the round (was: read as "not posted yet": posted twice).
		done, err := b.store.Meta(ctx, key)
		if err != nil {
			log.Printf("season post in %s: %v (skipped this round)", g.GuildID, err)
			return
		}
		if done == strconv.Itoa(pend.Season) {
			continue
		}
		names := map[string]string{}
		for _, r := range TopSeason(rs, 10) {
			names[r.DiscordID] = b.displayName(g.GuildID, r.DiscordID)
		}
		if _, err := b.postMessage(g.LeaderboardChannel, &discordgo.MessageSend{
			Content: SeasonEndText(pend.Season, rs, names, best), AllowedMentions: noMentions(),
		}); err != nil {
			log.Printf("season post in %s: %v (retried)", g.GuildID, err)
			missing++
			continue
		}
		if err := b.store.SetMeta(ctx, key, strconv.Itoa(pend.Season)); err != nil {
			log.Printf("season post in %s: save: %v", g.GuildID, err) // batch 51 (bot audit B4): was ignored
		}
	}
	if missing > 0 && b.now().Sub(pend.Since) < seasonPostGiveUp {
		return
	}
	if missing > 0 {
		log.Printf("season %d posts: gave up on %d server(s) after %v", pend.Season, missing, seasonPostGiveUp)
	}
	_ = b.store.SetMeta(ctx, metaSeasonPosts, "")
}

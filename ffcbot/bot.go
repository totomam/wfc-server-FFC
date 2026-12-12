package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bwmarrin/discordgo"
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

	noPace bool // tests: no pause between the edits of a bulk re-render (features.go pace)

	cool cooldowns // batch 16: per-user cooldowns on public answers (cooldown.go)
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
var (
	permModOnly   int64 = discordgo.PermissionManageMessages
	permSetupOnly int64 = discordgo.PermissionManageGuild
)

var commands = []*discordgo.ApplicationCommand{
	{Name: "link", Description: "Link your Fossil Fighters: Champions profile to this Discord account", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "friend_code", Description: "Your in-game friend code (12 digits), e.g. 123456 789012", Required: true},
	}},
	{Name: "code", Description: "Show your in-game friend code(s)", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "ign", Description: "Which in-game name (if you linked more than one)", Autocomplete: true},
	}},
	{Name: "unlink", Description: "Unlink one of your profiles", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "friend_code", Description: "Which profile (needed when you linked more than one)"},
	}},
	{Name: "profile", Description: "Rating, record, playtime, level and your last matches", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "Someone else (default: you)"},
	}},
	{Name: "leaderboard", Description: "The rating leaderboard", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "scope", Description: "Everyone (default) or only this server's members",
			Choices: []*discordgo.ApplicationCommandOptionChoice{{Name: "Everyone", Value: "global"}, {Name: "This server", Value: "here"}}},
		{Type: discordgo.ApplicationCommandOptionInteger, Name: "page", Description: "Page (20 players each)", MinValue: ptrF(1)},
	}},
	helpCommand,
	errorCommand, dnsCommand, // batch 14: errorcodes.go, dns.go
	{Name: "h2h", Description: "Head-to-head record against another player", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "The other player", Required: true},
		{Type: discordgo.ApplicationCommandOptionUser, Name: "vs", Description: "Compare two other players instead of you"},
	}},
	{Name: "settings", Description: "Your FFC BOT settings", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionBoolean, Name: "hide_from_leaderboard", Description: "Leave you off leaderboards (your rating is kept)"},
	}},
	{Name: "forget-me", Description: "Delete your FFC BOT data and unlink your profiles"},
	reportsCommand, // batch 16: reports.go
	tournamentCommand,
	// Mods.
	matchCommand,
	modCommand,
	restoreCommand, // restore.go
	tournamentAdminCommand,
	{Name: "setup", Description: "Server admins: set this server's FFC BOT channels and mod role", DefaultMemberPermissions: &permSetupOnly,
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionChannel, Name: "links_channel", Description: "Where /link is used", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
			{Type: discordgo.ApplicationCommandOptionChannel, Name: "battle_channel", Description: "Battle reports", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
			{Type: discordgo.ApplicationCommandOptionChannel, Name: "leaderboard_channel", Description: "Weekly leaderboard", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
			{Type: discordgo.ApplicationCommandOptionChannel, Name: "modqueue_channel", Description: "Private mod queue", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
			{Type: discordgo.ApplicationCommandOptionChannel, Name: "tournament_channel", Description: "Tournament brackets and pairings", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
			{Type: discordgo.ApplicationCommandOptionRole, Name: "mod_role", Description: "The mod role"},
			{Type: discordgo.ApplicationCommandOptionString, Name: "weekly_scope", Description: "Weekly leaderboard: everyone, or only this server's members",
				Choices: []*discordgo.ApplicationCommandOptionChoice{{Name: "Everyone", Value: ScopeGlobal}, {Name: "This server only", Value: ScopeServer}}},
			{Type: discordgo.ApplicationCommandOptionChannel, Name: "log_channel", Description: "Mod log (every mod action)", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
			{Type: discordgo.ApplicationCommandOptionBoolean, Name: "post_rules", Description: "Post the rules in the link and battle channels (and pin them if allowed)"},
			statusChannelOption, // batch 14: status.go
		}},
}

// modCommand: main-server mod tools that were separate commands before batch 16.
var modCommand = &discordgo.ApplicationCommand{
	Name: "mod", Description: "Main-server mods: player accounts, export and stats", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "unlink-player", Description: "Unlink a player's profile",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "The player", Required: true},
				{Type: discordgo.ApplicationCommandOptionString, Name: "friend_code", Description: "Which profile (default: all of theirs)"},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "transfer", Description: "Move a player's profiles and history to a new Discord account",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionUser, Name: "old", Description: "The old account", Required: true},
				{Type: discordgo.ApplicationCommandOptionUser, Name: "new", Description: "The new account", Required: true},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "export", Description: "Ratings and matches as CSV"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "stats", Description: "Bot activity in the last 7 days"},
	},
}

// cmdMod: /mod <sub> (the main-server mod gate is in each handler).
func (b *Bot) cmdMod(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData) {
	sub, opts := subOpts(d)
	switch sub {
	case "unlink-player":
		b.cmdUnlinkPlayer(i, g, opts)
	case "transfer":
		b.cmdTransfer(i, g, opts)
	case "export":
		b.cmdExport(i, g)
	case "stats":
		b.cmdStats(i, g)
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
	if _, err := s.ApplicationCommandBulkOverwrite(b.cfg().AppID, g.ID, commands); err != nil {
		log.Printf("register commands in %s: %v", g.ID, err)
	}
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
	var flags discordgo.MessageFlags
	if ephemeral {
		flags = discordgo.MessageFlagsEphemeral
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource, Data: &discordgo.InteractionResponseData{Flags: flags},
	}); err != nil {
		log.Printf("defer: %v", err)
	}
}

func (b *Bot) editReply(i *discordgo.InteractionCreate, text string) {
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, AllowedMentions: noMentions()}); err != nil {
		log.Printf("edit reply: %v", err)
	}
}

// editReplyComps is editReply with buttons (a deferred confirm prompt).
func (b *Bot) editReplyComps(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, Components: &comps,
		AllowedMentions: noMentions()}); err != nil {
		log.Printf("edit reply: %v", err)
	}
}

// replyPrivateAfterPublicDefer: a command deferred publicly (its normal answer is public) but has to answer privately
// (an error): the public "thinking" answer is deleted and the text goes in an ephemeral followup.
func (b *Bot) replyPrivateAfterPublicDefer(i *discordgo.InteractionCreate, text string) {
	if err := b.s.InteractionResponseDelete(i.Interaction); err != nil {
		log.Printf("delete deferred answer: %v", err)
	}
	b.followup(i, text)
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
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic in interaction: %v", r)
		}
	}()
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
		case "code":
			b.cmdCode(i, d.Options)
		case "unlink":
			b.cmdUnlink(i, d.Options)
		case "profile":
			b.cmdProfile(i, g, d.Options)
		case "leaderboard":
			b.cmdLeaderboardScoped(i, g, optString(d.Options, "scope"), int(optInt(d.Options, "page")))
		case "help":
			b.cmdHelp(i, g, optString(d.Options, "topic"))
		case "error":
			b.cmdError(i, d.Options)
		case "dns":
			b.cmdDNS(i)
		case "h2h":
			b.cmdH2H(i, g, d.Options)
		case "settings":
			b.cmdSettings(i, d.Options)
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
		}
	case discordgo.InteractionApplicationCommandAutocomplete:
		if d := i.ApplicationCommandData(); d.Name == "code" {
			b.autocompleteCode(i, optString(d.Options, "ign"))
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
		}
	case discordgo.InteractionModalSubmit:
		d := i.ModalSubmitData()
		if strings.HasPrefix(d.CustomID, scoreModalPrefix) {
			b.onScoreSubmit(i, d)
		}
	}
}

var linkErrors = map[string]string{
	"bad_friend_code":         "That isn't a valid friend code. Enter your own 12-digit friend code from the game, e.g. 123456 789012.",
	"unknown_profile":         "No profile with that friend code has connected to this server yet. Connect once, then try again.",
	"linked_to_other_account": "That profile is linked to another Discord account. If it's yours, ask a mod.",
	"too_many_requests":       "You have 3 link attempts open. Finish one or wait 15 minutes.",
	"no_free_challenge":       "The server ran out of link codes. Please tell a mod.",
	"bad_discord_id":          "Something went wrong with your account id. Please tell a mod.",
}

func (b *Bot) cmdLink(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if g.LinksChannel != "" && i.ChannelID != g.LinksChannel {
		b.replyEphemeral(i, "Please use /link in <#"+g.LinksChannel+">.")
		return
	}
	user := i.Member.User.ID
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	res, err := b.api.LinkStart(ctx, user, optString(opts, "friend_code"))
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && linkErrors[ae.Code] != "" {
			b.editReply(i, linkErrors[ae.Code])
			return
		}
		log.Printf("link start: %v", err)
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if res.AlreadyYours {
		text := fmt.Sprintf("**%s** is already linked to you.", escapeName(res.Name))
		if w := b.waitingLine(ctx, i.GuildID, user); w != "" {
			text += "\n" + w
		}
		b.editReply(i, text)
		return
	}
	if err := b.store.AddLinkRequest(ctx, LinkRequest{RequestID: res.RequestID, DiscordID: user, GuildID: i.GuildID, ProfileID: res.ProfileID, CreatedAt: b.now()}); err != nil {
		log.Printf("store link request: %v", err)
	}
	b.event(ctx, EventLinkStarted, 0, i.GuildID)
	text := LinkStepsText(g, b.mainGuild(), res.Name, res.ChallengeCode, b.cfg().AnnounceLinks, b.cfg().MainInviteURL)
	if w := b.waitingLine(ctx, i.GuildID, user); w != "" {
		text += "\n" + w
	}
	b.editReply(i, truncRunes(text, 1990))
}

// mainGuild: the main server's effective settings (nil when none is configured).
func (b *Bot) mainGuild() *GuildConfig {
	for _, g := range b.guildList() {
		if g.Main {
			return &g
		}
	}
	return nil
}

// LinkStepsText: the private /link answer. Step 3 matches the configuration (batch 16): the ✅ post only exists when
// announce_links is on and this server has a links channel; otherwise the player checks /profile. The battle channel
// named is where this player's reports appear: this server's, else the main server's, else no channel at all (never
// a broken "<#>").
func LinkStepsText(g, main *GuildConfig, name, code string, announce bool, invite string) string {
	step3 := "**3.** After a minute, run `/profile`: once the link is done it shows your in-game name."
	if announce && g.LinksChannel != "" {
		step3 = "**3.** Wait for the ✅ message in <#" + g.LinksChannel + ">. It appears within a minute of you connecting."
	}
	where := "in the battle-report channel"
	switch {
	case g.BattleChannel != "":
		where = "in <#" + g.BattleChannel + ">"
	case main != nil && main.BattleChannel != "":
		where = "in the main FFC server's battle-report channel"
	}
	return fmt.Sprintf("**Link %s to your Discord: 3 steps, within 15 minutes**\n"+
		"**1.** In Fossil Fighters: Champions, add this friend code to your friend roster:\n"+
		"# %s\n"+
		"**2.** Go online: connect to Nintendo Wi-Fi Connection from the game's Wi-Fi menu. Reaching the online menu is enough; you don't need to battle.\n"+
		"%s\n"+
		"If 15 minutes pass first, run /link again for a new code. You can delete this friend afterwards.\n"+
		"ℹ️ Once linked, your battles against other linked players are posted %s and count for the public leaderboard.",
		escapeName(name), fmtFC(code), step3, where) + LinkHint(g, invite)
}

// linkWhere: "/link" with the channel to use it in, when the server has a links channel.
func linkWhere(g *GuildConfig) string {
	if g != nil && g.LinksChannel != "" {
		return "/link in <#" + g.LinksChannel + ">"
	}
	return "/link"
}

// pickProfile: the profile matching friendCode, or the only one when friendCode is empty.
func pickProfile(ps []Profile, friendCode string) (*Profile, string) {
	digits := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, s)
	}
	if len(ps) == 0 {
		return nil, "No linked profiles."
	}
	if friendCode == "" {
		if len(ps) == 1 {
			return &ps[0], ""
		}
		var lines []string
		for _, p := range ps {
			lines = append(lines, fmt.Sprintf("• %s · %s", escapeName(p.Name), fmtFC(p.FriendCode)))
		}
		return nil, "More than one profile is linked; say which friend code:\n" + strings.Join(lines, "\n")
	}
	for k := range ps {
		if digits(ps[k].FriendCode) == digits(friendCode) {
			return &ps[k], ""
		}
	}
	return nil, "None of the linked profiles has that friend code."
}

func (b *Bot) cmdUnlink(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	user := i.Member.User.ID
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	p, msg := pickProfile(ps, optString(opts, "friend_code"))
	if p == nil {
		b.editReply(i, msg)
		return
	}
	if ok, err := b.api.Unlink(ctx, user, p.ProfileID, false); err != nil || !ok {
		b.editReply(i, "Couldn't unlink that profile. Try again in a minute.")
		return
	}
	b.editReply(i, fmt.Sprintf("Unlinked **%s** (%s). Your rating and match history stay.", escapeName(p.Name), fmtFC(p.FriendCode)))
}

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
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, u.ID)
	if err != nil {
		b.editReply(i, "The game server didn't answer.")
		return
	}
	fc := optString(opts, "friend_code")
	var targets []Profile
	if fc == "" {
		targets = ps
	} else if p, msg := pickProfile(ps, fc); p != nil {
		targets = []Profile{*p}
	} else {
		b.editReply(i, msg)
		return
	}
	n := 0
	for _, p := range targets {
		if ok, err := b.api.Unlink(ctx, i.Member.User.ID, p.ProfileID, true); err == nil && ok {
			n++
		}
	}
	log.Printf("mod %s unlinked %d profile(s) of %s", i.Member.User.ID, n, u.ID)
	b.modLogMain(ctx, fmt.Sprintf("🔗 %s unlinked %d profile(s) of %s.", mention(i.Member.User.ID), n, mention(u.ID)))
	b.editReply(i, fmt.Sprintf("Unlinked %d profile(s) from %s.", n, mention(u.ID)))
}

// displayName: server nickname, else global display name, else username. Cached for nameTTL.
func (b *Bot) displayName(guildID, userID string) string {
	if IsTombstone(userID) {
		return "(deleted player)"
	}
	key := guildID + ":" + userID
	b.namesMu.Lock()
	if e, ok := b.names[key]; ok && b.now().Sub(e.at) < nameTTL {
		b.namesMu.Unlock()
		return e.name
	}
	b.namesMu.Unlock()
	name := ""
	if m, err := b.s.GuildMember(guildID, userID); err == nil && m.User != nil {
		switch {
		case m.Nick != "":
			name = m.Nick
		case m.User.GlobalName != "":
			name = m.User.GlobalName
		default:
			name = m.User.Username
		}
	} else if u, err := b.s.User(userID); err == nil {
		name = u.GlobalName
		if name == "" {
			name = u.Username
		}
	}
	if name == "" {
		name = "(left the server)"
	}
	b.namesMu.Lock()
	if len(b.names) > 5000 {
		b.names = map[string]nameEntry{}
	}
	b.names[key] = nameEntry{name: name, at: b.now()}
	b.namesMu.Unlock()
	return name
}

func (b *Bot) cmdProfile(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	target := i.Member.User.ID
	if id := optUserID(opts, "user"); id != "" {
		target = id
	}
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, target)
	if err != nil {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if len(ps) == 0 {
		b.editReply(i, escapeName(b.displayName(g.GuildID, target))+" hasn't linked a profile yet ("+linkWhere(g)+").")
		return
	}
	// A failed playtime lookup doesn't fail /profile (batch 16): the playtime line says so and XP counts matches only.
	pt, err := b.api.Playtime(ctx, target)
	ptOK := err == nil
	if err != nil {
		log.Printf("profile playtime %s: %v", target, err)
	}
	ratings, _ := b.store.Ratings(ctx)
	p := ratings[target]
	season := b.cfg().SeasonRule().At(b.now())
	counts, _ := b.store.RatedSessionXP(ctx, season.Start, season.End)
	xp := b.cfg().SeasonRule().SeasonXP(season, pt.Days, counts[target])
	rank := RankFor(xp)
	board, _ := b.visibleBoard(ctx, g.GuildID, false)
	var sb strings.Builder
	fmt.Fprintf(&sb, "**%s**\n", escapeName(b.displayName(g.GuildID, target)))
	sb.WriteString(b.profileRatingText(target, p, board))
	if p != nil && p.BattleWins+p.BattleLosses+p.BattleDraws > 0 {
		fmt.Fprintf(&sb, "Battles won–lost–drawn: %d–%d–%d\n", p.BattleWins, p.BattleLosses, p.BattleDraws)
	}
	// Batch 16 (owner): someone else's /profile is public, so a player who hid from the leaderboard keeps their
	// playtime private (their own /profile still shows it).
	hidePlaytime := false
	if target != i.Member.User.ID {
		if st, err := b.store.Settings(ctx, target); err != nil || st.HideBoard {
			hidePlaytime = true
		}
	}
	switch {
	case hidePlaytime:
		sb.WriteString("Playtime: private\n")
	case ptOK:
		fmt.Fprintf(&sb, "Playtime: %.1f h (%.1f h in the last 7 days)\n", float64(pt.All.ActiveS)/3600, float64(pt.Week.ActiveS)/3600)
	default:
		sb.WriteString("Playtime: unavailable right now (the level below counts matches only)\n")
	}
	if rank < MaxRank {
		fmt.Fprintf(&sb, "Season %d: Level %d · %d XP (%d XP to Level %d)\n", season.N, rank, xp, XPToNext(xp), rank+1)
	} else {
		fmt.Fprintf(&sb, "Season %d: Level %d · %d XP (top level)\n", season.N, rank, xp)
	}
	if past, err := b.store.SeasonResultsOf(ctx, target); err == nil && len(past) > 0 {
		var ps []string
		for _, r := range past {
			ps = append(ps, fmt.Sprintf("S%d Level %d", r.Season, r.Rank))
		}
		fmt.Fprintf(&sb, "Past seasons: %s\n", strings.Join(ps, " · "))
	}
	if fin, err := b.store.FinalOf(ctx, target); err == nil {
		x := Extras(fin, target)
		if t := ExtrasText(x, b.displayName(g.GuildID, x.Rival)); t != "" {
			sb.WriteString(t + "\n")
		}
	}
	var names []string
	for _, pr := range ps {
		names = append(names, escapeName(pr.Name))
	}
	fmt.Fprintf(&sb, "In-game names: %s", strings.Join(names, ", "))
	// Batch 16: /history folded in. Your own /profile lists your last matches; a main-server mod looking at
	// someone else's gets them privately.
	viewer := i.Member.User.ID
	switch {
	case viewer == target:
		hist, more := b.historyBlock(ctx, target)
		comps := []discordgo.MessageComponent{}
		if more {
			comps = historyButton(target, 1)
		}
		if w := b.waitingLine(ctx, g.GuildID, target); w != "" {
			hist += "\n" + w
		}
		b.editReplyComps(i, truncRunes(sb.String()+"\n"+hist, 1990), comps)
	case CanModerate(g, i.Member):
		b.editReply(i, sb.String())
		hist, more := b.historyBlock(ctx, target)
		comps := []discordgo.MessageComponent{}
		if more {
			comps = historyButton(target, 1)
		}
		b.followupComps(i, "(Only you can see this.) "+hist, comps)
	default:
		b.editReply(i, sb.String())
	}
}

func (b *Bot) boardText(ctx context.Context, guildID string, limit int) (string, error) {
	return b.boardTextScope(ctx, guildID, ScopeGlobal, limit)
}

// boardTextScope: the board for a server's weekly post: global, or only that server's members (ScopeServer).
func (b *Bot) boardTextScope(ctx context.Context, guildID, scope string, limit int) (string, error) {
	board, err := b.visibleBoard(ctx, guildID, scope == ScopeServer)
	if err != nil {
		return "", err
	}
	names, igns := b.boardNames(ctx, guildID, board, 1, limit)
	title := ""
	if scope == ScopeServer {
		title = "**This server's players**\n"
	}
	return title + LeaderboardPageOf(board, names, igns, 1, limit, "", 0, BoardView{Days: b.cfg().InactiveDays()}), nil
}

// visibleBoard: the leaderboard without banned players, players who chose to be hidden, and deleted (forgotten)
// accounts; serverOnly keeps only guildID's members.
func (b *Bot) visibleBoard(ctx context.Context, guildID string, serverOnly bool) ([]*PlayerRating, error) {
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		return nil, err
	}
	return b.visibleBoardFrom(ctx, guildID, serverOnly, ratings), nil
}

// visibleBoardFrom is visibleBoard for given ratings, without players inactive for longer than
// leaderboard_inactive_days.
func (b *Bot) visibleBoardFrom(ctx context.Context, guildID string, serverOnly bool, ratings map[string]*PlayerRating) []*PlayerRating {
	board := FilterBoard(BoardWindow(ratings, b.now(), b.cfg().InactiveWindow()), b.boardShown(ctx))
	if serverOnly {
		board = FilterBoard(board, func(id string) bool { return b.isMember(guildID, id) })
	}
	return board
}

// profileRatingText: the /profile rating lines: the Elo (all-time, the single rating) with its board place, the
// session record and the inactive note. p = the stored rating; board = the visible board.
func (b *Bot) profileRatingText(target string, p *PlayerRating, board []*PlayerRating) string {
	cfg := b.cfg()
	if p == nil || p.Rated == 0 {
		return "Rating: 1000 (no match has counted for rating yet)\n"
	}
	var sb strings.Builder
	rankText := fmt.Sprintf("not on the leaderboard yet (needs %d matches that counted for rating, one in the last %d days)", LeaderboardMinN, cfg.InactiveDays())
	if rank := RankOf(board, target); rank > 0 {
		rankText = "#" + strconv.Itoa(rank)
	}
	fmt.Fprintf(&sb, "Rating: %d · Place: %s\nMatches won–lost–drawn: %d–%d–%d (%d counted for rating)\n", Shown(p.Rating), rankText,
		p.Wins, p.Losses, p.Draws, p.Rated)
	if t := InactiveText(p, b.now(), cfg.InactiveWindow()); t != "" {
		sb.WriteString(t + "\n")
	}
	return sb.String()
}

// boardShown: who may appear on any public ranking (the leaderboards and the season-end top 10): not banned, not
// hidden by their own /settings, not a deleted (forgotten) account.
func (b *Bot) boardShown(ctx context.Context) func(id string) bool {
	hidden, _ := b.store.HiddenFromBoard(ctx)
	banned := b.bannedSet(ctx)
	return func(id string) bool { return !hidden[id] && !banned[id] && !IsTombstone(id) }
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

// cmdStats: main-server mods only (the counts cover every server); each bot event in the last 7 days.
func (b *Bot) cmdStats(i *discordgo.InteractionCreate, g *GuildConfig) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	counts, err := b.store.EventCounts(ctx, b.now().Add(-7*24*time.Hour))
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the stats.")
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
	label := b.tournamentLabel(ctx, m)
	for _, p := range posts {
		var text string
		var comps []discordgo.MessageComponent
		if p.Kind == "battle" {
			text, comps = BattleText(m), BattleButtons(m, b.displayName(p.GuildID, m.A), b.displayName(p.GuildID, m.B))
			if label != "" {
				text = label + "\n" + text
			}
		} else {
			text = ModQueueText(m)
			comps = ModQueueButtons(m, b.displayName(p.GuildID, m.A), b.displayName(p.GuildID, m.B))
		}
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID: p.MessageID, Channel: p.ChannelID, Content: &text, Components: &comps, AllowedMentions: noMentions(),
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
	bs, err := b.api.Battles(ctx, after, 100)
	if err != nil {
		log.Printf("battles: %v", err)
		b.healthFail(ctx, "game server API", err)
		return
	}
	b.healthOK(ctx)
	for _, sb := range bs {
		if sb.HostDiscord != "" && sb.GuestDiscord != "" && sb.HostDiscord != sb.GuestDiscord {
			if err := b.recordBattle(ctx, sb); err != nil {
				log.Printf("record battle %d: %v (retried next poll)", sb.ID, err)
				return
			}
		}
		if err := b.store.SetMeta(ctx, "battle_cursor", strconv.FormatInt(sb.ID, 10)); err != nil {
			log.Printf("cursor save: %v", err)
			return
		}
	}
}

// NewMatch turns a server battle into the bot's session row: pending, or skipped (too short, or a banned player).
func NewMatch(sb ServerBattle) *Match {
	m := &Match{ID: sb.ID, A: sb.HostDiscord, B: sb.GuestDiscord, APID: sb.HostPID, BPID: sb.GuestPID, MType: sb.MType,
		StartedAt: sb.StartedAt, EndedAt: sb.EndedAt, DurationS: int(sb.DurationS)}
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
	if _, err := b.store.InsertMatch(ctx, m); err != nil {
		return err
	}
	if m.Report.State == StateSkipped {
		return nil
	}
	stored, err := b.store.Match(ctx, m.ID)
	if err != nil {
		return err
	}
	if !stored.Posted {
		b.postMatch(ctx, stored)
	}
	return nil
}

// retryPosts posts every stored session whose post is still missing (last ExpireAfter).
func (b *Bot) retryPosts(ctx context.Context) {
	ms, err := b.store.UnpostedMatches(ctx, b.now().Add(-ExpireAfter))
	if err != nil {
		return
	}
	for _, m := range ms {
		b.postMatch(ctx, m)
	}
}

// postMatch attaches a new session to a tournament set, applies a modded-ROM result, then posts it to every target
// server that doesn't have it yet. Posted once the main server's post exists. One at a time (postMu).
func (b *Bot) postMatch(ctx context.Context, m *Match) {
	b.postMu.Lock()
	defer b.postMu.Unlock()
	if fresh, err := b.store.Match(ctx, m.ID); err == nil {
		*m = *fresh
	}
	if m.Posted || m.Report.State == StateSkipped {
		return
	}
	b.mu.Lock()
	if m.TID == 0 {
		b.tournamentForSession(ctx, m)
	}
	b.applyModded(ctx, m)
	b.mu.Unlock()
	text := BattleText(m)
	if label := b.tournamentLabel(ctx, m); label != "" {
		text = label + "\n" + text
	}
	have := map[string]bool{}
	if posts, err := b.store.Posts(ctx, m.ID); err == nil {
		for _, p := range posts {
			if p.Kind == "battle" {
				have[p.GuildID] = true
			}
		}
	}
	mainPosted := false
	for _, tg := range PostTargets(b.guildList(), b.isMember, m.A, m.B) {
		g := b.guild(tg.GuildID)
		if g == nil {
			continue
		}
		if have[g.GuildID] {
			mainPosted = mainPosted || g.Main
			continue
		}
		msg, err := b.sendTo(g.BattleChannel, text, BattleButtons(m, b.displayName(g.GuildID, m.A), b.displayName(g.GuildID, m.B)), tg.Mentions)
		if err != nil {
			log.Printf("post match %d in %s: %v", m.ID, g.GuildID, err)
			continue
		}
		if err := b.store.AddPost(ctx, Post{MatchID: m.ID, GuildID: g.GuildID, Kind: "battle", ChannelID: msg.ChannelID, MessageID: msg.ID}); err != nil {
			log.Printf("save post: %v", err)
			continue
		}
		mainPosted = mainPosted || g.Main
		b.event(ctx, EventReportPosted, m.ID, g.GuildID)
	}
	if mainPosted {
		m.Posted = true
		if err := b.store.SetMatchFlags(ctx, m); err != nil {
			log.Printf("posted flag %d: %v", m.ID, err)
		}
	}
}

// applyModded: when both consoles ran the modded ROM, the server has confirmed per-battle results for the session;
// the bot settles the session with that score (players can Dispute for 24 h). Called under b.mu, before posting.
func (b *Bot) applyModded(ctx context.Context, m *Match) {
	if m.Report.State != StatePending || m.APID == 0 || m.BPID == 0 || m.ID < 0 {
		return
	}
	rs, err := b.api.Results(ctx, m.APID, m.BPID, m.StartedAt.Add(-time.Minute), m.EndedAt.Add(3*time.Minute))
	if err != nil || len(rs) == 0 {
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

func (b *Bot) ackUpdate(i *discordgo.InteractionCreate) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredMessageUpdate}); err != nil {
		log.Printf("ack: %v", err)
	}
}

// onReportButton: "score" opens the score form (a modal must be the first response, so no ack before it);
// "dnf" records Didn't finish. Checks first (answer within Discord's 3 s), then the change under b.mu.
func (b *Bot) onReportButton(i *discordgo.InteractionCreate, customID string) {
	_, id, answer, ok := parseCustomID(customID)
	switch answer {
	case "score", "dnf", "dispute", "agreea", "agreeb", "fix", "mods":
	default:
		ok = false
	}
	if !ok {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, "I can't find that match.")
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, "This isn't your match.")
		return
	}
	if answer == "dispute" {
		b.ackUpdate(i)
		b.disputeModded(ctx, i, id)
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, "This match is already decided.")
		return
	}
	switch answer {
	case "agreea", "agreeb": // batch 16: one press to agree with the other player's answer
		by, claim := ClaimA, m.Report.ClaimA
		if answer == "agreeb" {
			by, claim = ClaimB, m.Report.ClaimB
		}
		if side == by {
			b.replyEphemeral(i, "That's your own answer. To change it, press **Report score**.")
			return
		}
		if claim == ClaimNone {
			b.replyEphemeral(i, "There's nothing to agree with any more.")
			return
		}
		b.ackUpdate(i)
		if b.applyClaim(ctx, i, id, side, claim) {
			b.followup(i, "Thanks: you agreed, so the result counts now.")
		}
		return
	case "mods": // batch 16: "Send to mods" from the private mismatch prompt
		b.ackUpdate(i)
		b.escalate(ctx, i, id, side)
		return
	}
	if answer == "score" || answer == "fix" {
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
	if b.applyClaim(ctx, i, id, side, ClaimDNF) {
		b.afterAnswer(ctx, i, id, side, "Saved: it didn't finish.")
	}
}

// afterAnswer: the private reply after a player's answer was saved: "saved", or, when it doesn't match the other
// player's answer, the difference with "Fix mine" (the form again) and "Send to mods" (batch 16, owner: no dispute
// at once).
func (b *Bot) afterAnswer(ctx context.Context, i *discordgo.InteractionCreate, id int64, side, saved string) {
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.followup(i, saved)
		return
	}
	r := m.Report
	switch {
	case r.State == StateDisputed:
		b.followup(i, "You both stand by different scores, so the mods decide. You'll see their decision on the post.")
		return
	case r.State == StateFinal:
		b.followup(i, saved+" You both agree, so the result counts now.")
		return
	case !r.Mismatch():
		b.followup(i, saved+" You can change it until the result counts.")
		return
	}
	mine, theirs, other := r.ClaimA, r.ClaimB, m.B
	if side == ClaimB {
		mine, theirs, other = r.ClaimB, r.ClaimA, m.A
	}
	ids := strconv.FormatInt(id, 10)
	b.followupComps(i, MismatchText(side, mine, theirs, mention(other), r.FirstAt.Add(r.Window())),
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Fix mine", Style: discordgo.PrimaryButton, CustomID: "rep:" + ids + ":fix"},
			discordgo.Button{Label: "Send to mods", Style: discordgo.DangerButton, CustomID: "rep:" + ids + ":mods"},
		}}})
}

// MismatchText: the private note to a player whose answer doesn't match the other's (scores from their side).
func MismatchText(side, mine, theirs, otherName string, decideAt time.Time) string {
	return fmt.Sprintf("Your answer (%s) doesn't match %s's (%s). If yours is wrong, press **Fix mine**. If you're sure, "+
		"press **Send to mods**. If nobody changes anything, the mods decide %s.", claimFromSide(side, mine), otherName,
		claimFromSide(side, theirs), ts(decideAt, "R"))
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
func (b *Bot) escalate(ctx context.Context, i *discordgo.InteractionCreate, id int64, side string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return
	}
	prev := m.Report.State
	if !m.Report.Escalate(side, b.now()) {
		b.followup(i, "There's nothing to send: the answers match now, or the result was already decided.")
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		b.followup(i, "Couldn't save that. Try again.")
		return
	}
	b.afterChange(ctx, m, prev)
	b.followup(i, "Sent to the mods. You'll see their decision on the post.")
}

// onScoreSubmit: the score form came back. Validate, then record the claim in the session's A/B frame.
func (b *Bot) onScoreSubmit(i *discordgo.InteractionCreate, d discordgo.ModalSubmitInteractionData) {
	id, err := strconv.ParseInt(strings.TrimPrefix(d.CustomID, scoreModalPrefix), 10, 64)
	if err != nil {
		return
	}
	v := ModalValues(d.Components)
	mine, theirs, draws, msg := ParseScoreForm(v[fieldMine], v[fieldTheirs], v[fieldDraws])
	if msg != "" {
		b.replyEphemeral(i, msg+" Press **Report score** again to fix it.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, "I can't find that match.")
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, "This isn't your match.")
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, "This match is already decided.")
		return
	}
	b.ackUpdate(i) // a modal opened from a message button may update that message
	if b.applyClaim(ctx, i, id, side, ScoreClaim(side, mine, theirs, draws)) {
		saved := fmt.Sprintf("Saved: you %d, them %d", mine, theirs)
		if draws > 0 {
			saved += ", " + plural(draws, "draw", "draws")
		}
		b.afterAnswer(ctx, i, id, side, saved+".")
	}
}

// disputeModded: a player disputes a modded-ROM result within its 24 h window; it goes to the main mod queue.
func (b *Bot) disputeModded(ctx context.Context, i *discordgo.InteractionCreate, id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return
	}
	prev := m.Report.State
	if !m.Report.DisputeAuto(i.Member.User.ID, b.now()) {
		b.followup(i, "This result can't be disputed any more (the 24 h window is over). Ask a mod.")
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		b.followup(i, "Couldn't save that. Try again.")
		return
	}
	b.event(ctx, EventDisputed, m.ID, i.GuildID)
	b.afterChange(ctx, m, prev)
	b.followup(i, "Sent to the mods. They'll keep the automatic score or cancel the match.")
}

// applyClaim records side's claim on session id under b.mu and re-renders. ok=false when it wasn't recorded.
func (b *Bot) applyClaim(ctx context.Context, i *discordgo.InteractionCreate, id int64, side, claim string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		return false
	}
	prev := m.Report.State
	if m.Report.FirstAt.IsZero() {
		// The first answer: a silent player who isn't in the main server gets 48 h (batch 16).
		m.Report.LongWindow = b.outsideMain(OtherPlayer(m, side))
	}
	if !m.Report.Answer(side, claim, b.now()) {
		b.followup(i, "This match is already decided.")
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

// outsideMain: user isn't a member of the main server (where battle posts ping). false when unknown.
func (b *Bot) outsideMain(user string) bool {
	main := b.mainGuild()
	return main != nil && !IsTombstone(user) && !b.isMember(main.GuildID, user)
}

// afterChange: record the state change (prev -> now), replay ratings if a result changed, post to #mod-queue if
// disputed, re-render, and update the tournament set the session belongs to. Caller holds b.mu.
func (b *Bot) afterChange(ctx context.Context, m *Match, prev string) {
	b.afterChangeForce(ctx, m, prev, false)
}

// afterChangeForce is afterChange; force = the outcome changed without a state change (a mod's /match set-score).
func (b *Bot) afterChangeForce(ctx context.Context, m *Match, prev string, force bool) {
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
	if force || m.Report.State == StateFinal || m.Report.State == StateVoid || prev == StateFinal {
		changed := b.replay(ctx)
		if fresh, err := b.store.Match(ctx, m.ID); err == nil {
			*m = *fresh
		}
		for _, id := range changed {
			if id == m.ID {
				continue
			}
			if other, err := b.store.Match(ctx, id); err == nil {
				b.render(ctx, other)
			}
		}
	}
	if m.Report.State == StateDisputed {
		b.postModQueue(ctx, m)
	}
	b.render(ctx, m)
	if m.TID != 0 && (force || m.Report.State != prev) {
		b.onTournamentSession(ctx, m)
	}
}

// replay recomputes every rating; returns matches whose numbers changed.
func (b *Bot) replay(ctx context.Context) []int64 {
	finals, err := b.store.FinalMatches(ctx)
	if err != nil {
		log.Printf("replay read: %v", err)
		return nil
	}
	players, deltas := ReplayWith(ratedInputs(finals), b.cfg().DayOf())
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
	for _, gid := range ModQueueGuilds(b.guildList()) {
		g := b.guild(gid)
		if g == nil || have[gid] {
			continue
		}
		msg, err := b.s.ChannelMessageSendComplex(g.ModQueueChannel, &discordgo.MessageSend{
			Content: ModQueueText(m), Components: ModQueueButtons(m, b.displayName(gid, m.A), b.displayName(gid, m.B)),
			AllowedMentions: noMentions(),
		})
		if err != nil {
			log.Printf("mod queue post %d: %v", m.ID, err)
			continue
		}
		_ = b.store.AddPost(ctx, Post{MatchID: m.ID, GuildID: gid, Kind: "modq", ChannelID: msg.ChannelID, MessageID: msg.ID})
	}
}

func (b *Bot) onModButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	_, id, pick, ok := parseCustomID(customID)
	if !ok || (pick != ClaimA && pick != ClaimB && pick != StateVoid) {
		return
	}
	b.ackUpdate(i)
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.followup(i, "I can't find that match.")
		return
	}
	if PlayedIn(i.Member.User.ID, m.A, m.B) {
		b.followup(i, OwnMatchText)
		return
	}
	prev := m.Report.State
	if !m.Report.ModResolve(pick, i.Member.User.ID, b.now()) {
		b.followup(i, "That match isn't waiting for a mod any more.")
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		b.followup(i, "Couldn't save that. Try again.")
		return
	}
	log.Printf("mod %s settled match %d: %s", i.Member.User.ID, id, pick)
	b.afterChange(ctx, m, prev)
	what := "voided it"
	if pick != StateVoid {
		what = "kept " + claimText(m, m.Report.Outcome)
	}
	b.modLogMain(ctx, fmt.Sprintf("⚖️ %s settled the dispute of match `#%d` (%s vs %s): %s.", mention(i.Member.User.ID), id, mention(m.A), mention(m.B), what))
}

func (b *Bot) cmdVoid(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	id := optInt(opts, "match")
	b.defer_(i, true)
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.editReply(i, "No match with that number.")
		return
	}
	if PlayedIn(i.Member.User.ID, m.A, m.B) {
		b.editReply(i, OwnMatchText)
		return
	}
	prev := m.Report.State
	if !m.Report.Void(i.Member.User.ID, b.now()) {
		b.editReply(i, "That match can't be voided (already void, expired or skipped, or its result is more than 7 days old).")
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	log.Printf("mod %s voided match %d", i.Member.User.ID, id)
	b.afterChange(ctx, m, prev)
	b.modLogMain(ctx, fmt.Sprintf("🚫 %s voided match `#%d` (%s vs %s).", mention(i.Member.User.ID), id, mention(m.A), mention(m.B)))
	b.editReply(i, fmt.Sprintf("Match `#%d` voided; ratings recalculated.", id))
}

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
	b.tickDisputes(now)
	b.tickAutoWindows(now)
	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Minute)
	b.retryPosts(rctx)
	if need, err := b.store.NeedsReplay(rctx); err == nil && need {
		b.mu.Lock()
		for _, id := range b.replay(rctx) {
			if m, err := b.store.Match(rctx, id); err == nil {
				b.render(rctx, m)
			}
		}
		b.mu.Unlock()
	}
	b.mu.Lock()
	b.tournamentTick(rctx)
	b.checkInTick(rctx)
	b.mu.Unlock()
	rcancel()
	b.weekly()
	b.integrityWeekly() // batch 14: integrity.go
	b.seasonRollover()
	sctx, scancel := b.ctx()
	b.seasonEndPosts(sctx) // batch 16: retries of failed season-end posts
	scancel()
}

// tickMatch applies the time rules and reminders to one open session.
func (b *Bot) tickMatch(id int64, now time.Time) {
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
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
		}
	}
}

// tickDisputes posts one reminder in the main mod queue for a dispute open longer than DisputeReminderAfter.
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
		for _, gid := range ModQueueGuilds(b.guildList()) {
			if g := b.guild(gid); g != nil {
				_, _ = b.sendTo(g.ModQueueChannel, fmt.Sprintf("⏰ Match `#%d` (%s vs %s) has been disputed for over 48 h and still needs a mod.",
					m.ID, mention(m.A), mention(m.B)), nil, nil)
			}
		}
		m.ModqReminded = true
		_ = b.store.SetMatchFlags(ctx, m)
	}
}

// tickAutoWindows removes the Dispute button of modded results whose 24 h window is over.
func (b *Bot) tickAutoWindows(now time.Time) {
	ctx, cancel := b.ctx()
	defer cancel()
	ms, err := b.store.AutoWindowOpen(ctx)
	if err != nil {
		return
	}
	for _, m := range ms {
		if m.Report.CanDisputeAuto(now) {
			continue
		}
		b.mu.Lock()
		m.AutoWindowDone = true
		if err := b.store.SetMatchFlags(ctx, m); err == nil {
			b.render(ctx, m)
		}
		b.mu.Unlock()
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
		if last, _ := b.store.Meta(ctx, key); last == today {
			continue
		}
		text, err := b.boardTextScope(ctx, g.GuildID, g.EffectiveWeeklyScope(), 20)
		if err != nil {
			continue
		}
		if _, err := b.s.ChannelMessageSendComplex(g.LeaderboardChannel, &discordgo.MessageSend{Content: text, AllowedMentions: noMentions()}); err != nil {
			log.Printf("weekly post in %s: %v", g.GuildID, err)
			continue
		}
		_ = b.store.SetMeta(ctx, key, today)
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
		if errors.As(err, &ae) && ae.Status == 404 {
			// The server swept the request (finished or expired long ago): stop polling it.
			st, err = LinkStatus{RequestID: r.RequestID, State: "expired"}, nil
		}
		if err != nil {
			continue
		}
		switch st.State {
		case "pending":
			continue
		case "linked":
			b.event(ctx, EventLinkDone, 0, r.GuildID)
			if b.cfg().AnnounceLinks {
				b.announceLink(ctx, r)
			}
		default:
			b.event(ctx, EventLinkExpired, 0, r.GuildID)
		}
		_ = b.store.SetLinkRequestState(ctx, r.RequestID, st.State)
	}
}

func (b *Bot) announceLink(ctx context.Context, r LinkRequest) {
	g := b.guild(r.GuildID)
	if g == nil || g.LinksChannel == "" {
		return
	}
	ps, err := b.api.Profiles(ctx, r.DiscordID)
	if err != nil {
		return
	}
	for _, p := range ps {
		if p.ProfileID != r.ProfileID {
			continue
		}
		text := fmt.Sprintf("✅ %s linked in-game name **%s**", mention(r.DiscordID), escapeName(p.Name))
		if _, err := b.s.ChannelMessageSendComplex(g.LinksChannel, &discordgo.MessageSend{
			Content: text, AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{r.DiscordID}},
		}); err != nil {
			log.Printf("link announce: %v", err)
		}
	}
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

// seasonXPs: every listed player's XP in season s.
func (b *Bot) seasonXPs(ctx context.Context, s Season, ids []string) (map[string]int, error) {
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
	xps, err := b.seasonXPs(ctx, season, ids)
	if err != nil {
		log.Printf("season xp: %v", err)
		return
	}
	banned := b.bannedSet(ctx)
	b.syncCount++
	full := b.syncCount%4 == 1
	for _, g := range b.guildList() {
		roles, err := b.ensureRankRoles(ctx, g.GuildID)
		if err != nil {
			log.Printf("rank roles in %s: %v", g.GuildID, err)
			continue
		}
		for _, id := range ids {
			rank := RankFor(xps[id])
			if banned[id] {
				rank = 0 // no level role
			}
			if have, hs, known, _ := b.store.MemberRank(ctx, g.GuildID, id); !full && known && have == rank && hs == season.N {
				continue
			}
			mem, err := b.s.GuildMember(g.GuildID, id)
			if err != nil {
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
// existing ones to their current name (e.g. "FFC Rank N" -> "FFC Level N") so members keep them, keeps Level 10 highest.
func (b *Bot) ensureRankRoles(ctx context.Context, guildID string) (map[int]string, error) {
	existing, err := b.s.GuildRoles(guildID)
	if err != nil {
		return nil, err
	}
	if old, err := b.store.LevelRoles(ctx, guildID); err == nil {
		dels := OldLevelRoles(existing, old)
		for _, id := range dels {
			if err := b.s.GuildRoleDelete(guildID, id); err != nil {
				log.Printf("delete old level role %s in %s: %v", id, guildID, err)
			}
		}
		if len(old) > 0 || len(dels) > 0 {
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
	for rank := 1; rank <= MaxRank; rank++ {
		if id, ok := roles[rank]; ok && present[id] {
			if want := RankRoleName(rank); names[id] != want {
				if _, err := b.s.GuildRoleEdit(guildID, id, &discordgo.RoleParams{Name: want}); err != nil {
					log.Printf("rename role %s to %q in %s: %v", id, want, guildID, err)
				}
			}
			continue
		}
		hoist, mentionable := false, false
		r, err := b.s.GuildRoleCreate(guildID, &discordgo.RoleParams{Name: RankRoleName(rank), Hoist: &hoist, Mentionable: &mentionable})
		if err != nil {
			return nil, err
		}
		roles[rank] = r.ID
		created = true
		if err := b.store.SetRankRole(ctx, guildID, rank, r.ID); err != nil {
			return nil, err
		}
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
	ended := rule.ByNumber(last)
	ids, err := b.linkedPlayers(ctx)
	if err != nil {
		return
	}
	xps, err := b.seasonXPs(ctx, ended, ids)
	if err != nil {
		log.Printf("season %d xp: %v", ended.N, err)
		return
	}
	var rs []SeasonResult
	for _, id := range ids {
		rs = append(rs, SeasonResult{DiscordID: id, XP: xps[id], Rank: RankFor(xps[id])})
	}
	if err := b.store.SaveSeasonResults(ctx, ended.N, rs); err != nil {
		log.Printf("save season %d: %v", ended.N, err)
		return
	}
	if err := b.store.SetMeta(ctx, "season", strconv.Itoa(cur.N)); err != nil {
		return
	}
	_ = b.store.SetMeta(ctx, metaSeasonPosts, SeasonPostsPending{Season: ended.N, Since: b.now()}.String())
	b.seasonEndPosts(ctx)
	log.Printf("season %d ended, season %d started", ended.N, cur.N)
	b.modLogAll(ctx, fmt.Sprintf("🗓️ Season %d ended and Season %d started: levels reset to 1, final levels saved.", ended.N, cur.N))
	b.syncRanks()
}

func (b *Bot) loop(every time.Duration, f func()) {
	tk := time.NewTicker(every)
	defer tk.Stop()
	f()
	for range tk.C {
		f()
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
// in-game name matches ign (case-insensitive). ok=false means nothing matched (text explains, shown privately).
func CodeText(ps []Profile, ign string) (string, bool) {
	if len(ps) == 0 {
		return "You haven't linked a profile yet. Use /link with your friend code first.", false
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
			return "None of your linked profiles is called **" + escapeName(q) + "**. Yours: " + strings.Join(names, ", "), false
		}
	}
	var lines []string
	for _, p := range sel {
		lines = append(lines, fmt.Sprintf("**%s**: `%s`", escapeName(p.Name), fmtFC(p.FriendCode)))
	}
	return strings.Join(lines, "\n"), true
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
	text, ok := CodeText(ps, optString(opts, "ign"))
	w := b.waitingLine(ctx, i.GuildID, user) // batch 16: privately, never in the public answer
	if !ok {
		if w != "" {
			text += "\n" + w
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
		// Autocomplete can't be deferred: give the game server 2 s, then answer with no suggestions.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if ps, err := b.api.Profiles(ctx, i.Member.User.ID); err == nil {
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
	_ = b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{Choices: choices},
	})
}

// onlyModsText: why a mod action was refused.
func onlyModsText(g *GuildConfig) string {
	if g != nil && !g.Main {
		return "Battle results are handled by the mods of the main FFC server."
	}
	return "Only mods can do that."
}

// metaSeasonPosts: the season-end posts still to make ("<season>:<unix time of the rollover>"; "" = none).
const metaSeasonPosts = "season_posts_pending"

// Season-end posts are retried every seasonPostRetry for seasonPostGiveUp after the rollover (batch 16).
const (
	seasonPostRetry  = 10 * time.Minute
	seasonPostGiveUp = 24 * time.Hour
)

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

// seasonEndPosts posts the ended season's top 10 in every server with a leaderboard channel that doesn't have it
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
	if !ok {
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
	shown := b.boardShown(ctx)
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
		if done, _ := b.store.Meta(ctx, key); done == strconv.Itoa(pend.Season) {
			continue
		}
		names := map[string]string{}
		for _, r := range TopSeason(rs, 10) {
			names[r.DiscordID] = b.displayName(g.GuildID, r.DiscordID)
		}
		if _, err := b.s.ChannelMessageSendComplex(g.LeaderboardChannel, &discordgo.MessageSend{
			Content: SeasonEndText(pend.Season, rs, names), AllowedMentions: noMentions(),
		}); err != nil {
			log.Printf("season post in %s: %v (retried)", g.GuildID, err)
			missing++
			continue
		}
		_ = b.store.SetMeta(ctx, key, strconv.Itoa(pend.Season))
	}
	if missing > 0 && b.now().Sub(pend.Since) < seasonPostGiveUp {
		return
	}
	if missing > 0 {
		log.Printf("season %d posts: gave up on %d server(s) after %v", pend.Season, missing, seasonPostGiveUp)
	}
	_ = b.store.SetMeta(ctx, metaSeasonPosts, "")
}

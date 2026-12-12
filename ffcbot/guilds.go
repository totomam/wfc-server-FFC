package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Hub and offshoots (owner, 2026-12-09): one MAIN server and its offshoots (config.go GuildConfig). The config file is
// the allowlist and names the main server; /setup stores a server's channels, mod role and weekly-post scope in the
// bot database, and those values win over the file. Ratings, XP and levels are combined per Discord account; level
// roles are given in every approved server the player is in. Battle reports, disputes and result changes live in
// the main server only; tournaments run in any approved server.

// Merge: the file's guild entry with a server's /setup overrides (non-empty values win).
func Merge(g GuildConfig, s GuildSettings) GuildConfig {
	pick := func(db, file string) string {
		if db != "" {
			return db
		}
		return file
	}
	g.LinksChannel = pick(s.LinksChannel, g.LinksChannel)
	g.BattleChannel = pick(s.BattleChannel, g.BattleChannel)
	g.LeaderboardChannel = pick(s.LeaderboardChannel, g.LeaderboardChannel)
	g.ModQueueChannel = pick(s.ModQueueChannel, g.ModQueueChannel)
	g.TournamentChannel = pick(s.TournamentChannel, g.TournamentChannel)
	g.ModRole = pick(s.ModRole, g.ModRole)
	g.WeeklyScope = pick(s.WeeklyScope, g.WeeklyScope)
	g.LogChannel = pick(s.LogChannel, g.LogChannel)
	return g
}

// reloadGuilds rebuilds the effective per-server settings from the config and the database.
func (b *Bot) reloadGuilds(ctx context.Context) {
	settings, err := b.store.AllGuildSettings(ctx)
	if err != nil {
		log.Printf("guild settings: %v", err)
		settings = map[string]GuildSettings{}
	}
	m := map[string]GuildConfig{}
	var order []string
	for _, g := range b.cfg().Guilds {
		m[g.GuildID] = Merge(g, settings[g.GuildID])
		order = append(order, g.GuildID)
	}
	b.gmu.Lock()
	b.gs, b.gorder, b.gset = m, order, settings
	b.gmu.Unlock()
}

// guild: the effective settings of an allowlisted server (a copy), nil when not allowlisted.
func (b *Bot) guild(id string) *GuildConfig {
	b.gmu.RLock()
	defer b.gmu.RUnlock()
	if b.gs == nil {
		return b.cfg().Guild(id) // before reloadGuilds (tests)
	}
	g, ok := b.gs[id]
	if !ok {
		return nil
	}
	return &g
}

// guildList: every allowlisted server's effective settings, in config order.
func (b *Bot) guildList() []GuildConfig {
	b.gmu.RLock()
	defer b.gmu.RUnlock()
	if b.gs == nil {
		return append([]GuildConfig(nil), b.cfg().Guilds...)
	}
	out := make([]GuildConfig, 0, len(b.gorder))
	for _, id := range b.gorder {
		out = append(out, b.gs[id])
	}
	return out
}

func (b *Bot) guildSettings(id string) GuildSettings {
	b.gmu.RLock()
	defer b.gmu.RUnlock()
	return b.gset[id]
}

// PostTarget is one copy of a battle post: the server and which players it pings (none for offshoot copies).
type PostTarget struct {
	GuildID  string
	Mentions []string
}

// PostTargets: where a battle between a and b is posted (owner: "battle reports show up in both servers"): ALWAYS the
// main server's battle channel, which is the only copy that pings the two players, plus every offshoot with a battle
// channel where at least one of them is a member: an identical copy (same text with the mentions rendered, same
// working buttons, kept in sync) that pings nobody, so no one is pinged twice. Edits of any copy never ping.
// member(guild, user) reports membership; it is only asked about offshoots.
func PostTargets(guilds []GuildConfig, member func(guild, user string) bool, a, b string) []PostTarget {
	var out []PostTarget
	for _, g := range guilds {
		if g.Main && g.BattleChannel != "" {
			out = append(out, PostTarget{GuildID: g.GuildID, Mentions: []string{a, b}})
		}
	}
	for _, g := range guilds {
		if g.Main || g.BattleChannel == "" {
			continue
		}
		if member(g.GuildID, a) || member(g.GuildID, b) {
			out = append(out, PostTarget{GuildID: g.GuildID}) // same text and buttons, no pings (owner)
		}
	}
	return out
}

// ModQueueGuilds: where a dispute is posted: the main server's mod queue (owner: "sent to the main server mod
// channel"), whatever server the players are in.
func ModQueueGuilds(guilds []GuildConfig) []string {
	for _, g := range guilds {
		if g.Main && g.ModQueueChannel != "" {
			return []string{g.GuildID}
		}
	}
	return nil
}

// CanModerate: a mod (IsMod) in the MAIN server. Required for anything that changes results or reads match history:
// dispute buttons, /void, /unlink-player, /history.
func CanModerate(g *GuildConfig, member *discordgo.Member) bool {
	return g != nil && g.Main && IsMod(g, member)
}

// CanRunTournament: "anyone with mod perms" in that server (owner): the server's mod role, Manage Server or
// Administrator, in any approved server.
func CanRunTournament(g *GuildConfig, member *discordgo.Member) bool {
	return g != nil && (IsMod(g, member) || CanSetup(member))
}

// LinkHint: the extra /link line for an offshoot: reports are posted here and in the main server, where disputes are
// handled; the invite (optional) helps players who aren't in the main server yet.
func LinkHint(g *GuildConfig, invite string) string {
	if g == nil || g.Main {
		return ""
	}
	if invite != "" {
		return "\n📣 Your battle reports appear here and in the main FFC server, where any disputes are handled: " + invite
	}
	return "\n📣 Your battle reports appear here and in the main FFC server, where any disputes are handled."
}

// CanSetup: Manage Server or Administrator.
func CanSetup(member *discordgo.Member) bool {
	return member != nil && member.Permissions&(discordgo.PermissionManageGuild|discordgo.PermissionAdministrator) != 0
}

// FilterBoard keeps the board entries for which keep is true (order unchanged).
func FilterBoard(board []*PlayerRating, keep func(id string) bool) []*PlayerRating {
	var out []*PlayerRating
	for _, p := range board {
		if keep(p.DiscordID) {
			out = append(out, p)
		}
	}
	return out
}

// isMember: whether user is in guild (cached like display names).
func (b *Bot) isMember(guildID, userID string) bool {
	key := "m:" + guildID + ":" + userID
	b.namesMu.Lock()
	if e, ok := b.names[key]; ok && b.now().Sub(e.at) < nameTTL {
		b.namesMu.Unlock()
		return e.name == "1"
	}
	b.namesMu.Unlock()
	_, err := b.s.GuildMember(guildID, userID)
	v := "0"
	if err == nil {
		v = "1"
	}
	b.namesMu.Lock()
	if len(b.names) > 5000 {
		b.names = map[string]nameEntry{}
	}
	b.names[key] = nameEntry{name: v, at: b.now()}
	b.namesMu.Unlock()
	return err == nil
}

// leaveWithNote: a short note in the server's system channel (if any), then leave. For servers not allowlisted.
func (b *Bot) leaveWithNote(g *discordgo.GuildCreate) {
	if g.SystemChannelID != "" {
		_, _ = b.s.ChannelMessageSendComplex(g.SystemChannelID, &discordgo.MessageSend{
			Content:         "👋 FFC BOT only runs in servers the FFC server owner has approved, so it's leaving this one. Ask the FFC team if you'd like it here.",
			AllowedMentions: noMentions(),
		})
	}
	if err := b.s.GuildLeave(g.ID); err != nil {
		log.Printf("leave %s: %v", g.ID, err)
	}
}

// cmdSetup: server admins (Manage Server) set this server's channels and mod role; stored in the bot database.
func (b *Bot) cmdSetup(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanSetup(i.Member) {
		b.replyEphemeral(i, "Only people with **Manage Server** can run /setup.")
		return
	}
	b.defer_(i, true) // posting the rules and the status embed can take a while
	set := GuildSettings{GuildID: g.GuildID}
	for _, o := range opts {
		switch o.Name {
		case "links_channel":
			set.LinksChannel = optID(o)
		case "battle_channel":
			set.BattleChannel = optID(o)
		case "leaderboard_channel":
			set.LeaderboardChannel = optID(o)
		case "modqueue_channel":
			set.ModQueueChannel = optID(o)
		case "tournament_channel":
			set.TournamentChannel = optID(o)
		case "mod_role":
			set.ModRole = optID(o)
		case "weekly_scope":
			if v, ok := o.Value.(string); ok && (v == ScopeGlobal || v == ScopeServer) {
				set.WeeklyScope = v
			}
		case "log_channel":
			set.LogChannel = optID(o)
		case "status_channel": // batch 14: status.go (main server only; kept in meta, not guild_settings)
			if msg := b.setupStatusChannel(i, g, optID(o)); msg != "" {
				b.editReply(i, msg)
				return
			}
		}
	}
	postRules, _ := optBool(opts, "post_rules")
	ctx, cancel := b.ctx()
	defer cancel()
	if err := b.store.SetGuildChannels(ctx, set, i.Member.User.ID); err != nil {
		log.Printf("setup %s: %v", g.GuildID, err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	b.reloadGuilds(ctx)
	log.Printf("setup in %s by %s", g.GuildID, i.Member.User.ID)
	cur := *b.guild(g.GuildID)
	text := SetupText(cur) + SetupWarnings(cur)
	text += b.statusSetupLine(g) // batch 14: status.go
	if postRules {
		text += "\n" + b.postRules(&cur)
	}
	b.modLog(ctx, g.GuildID, "⚙️ "+mention(i.Member.User.ID)+" changed this server's FFC BOT settings with /setup.")
	b.editReply(i, text)
}

// optID: a channel/role option's id.
func optID(o *discordgo.ApplicationCommandInteractionDataOption) string {
	if v, ok := o.Value.(string); ok {
		return v
	}
	return ""
}

// SetupText: the server's current settings, for /setup's reply.
func SetupText(g GuildConfig) string {
	ch := func(id string) string {
		if id == "" {
			return "not set"
		}
		return "<#" + id + ">"
	}
	role := "not set"
	if g.ModRole != "" {
		role = "<@&" + g.ModRole + ">"
	}
	trust := "offshoot server (battle reports and disputes are handled in the main server; mods here run tournaments)"
	if g.Main {
		trust = "main server (battle reports, disputes and result changes happen here)"
	}
	weekly := "everyone"
	if g.EffectiveWeeklyScope() == ScopeServer {
		weekly = "only this server's members"
	}
	return strings.Join([]string{
		"**FFC BOT settings for this server**",
		"Link channel: " + ch(g.LinksChannel),
		"Battle reports: " + ch(g.BattleChannel),
		"Leaderboard: " + ch(g.LeaderboardChannel),
		"Mod queue: " + ch(g.ModQueueChannel),
		"Tournaments: " + ch(g.TournamentChannel),
		"Mod log: " + ch(g.LogChannel),
		"Mod role: " + role,
		"Weekly leaderboard shows: " + weekly,
		"Status: " + trust,
	}, "\n")
}

// SetupWarnings: what the main server still lacks (batch 16, owner): without a mod log channel mod actions are only
// in the bot's journal; without a mod queue disputes go nowhere. "" when nothing is missing (offshoots: nothing).
func SetupWarnings(g GuildConfig) string {
	if !g.Main {
		return ""
	}
	var out []string
	if g.ModQueueChannel == "" {
		out = append(out, "⚠️ No mod queue channel: disputed results have nowhere to go. Set `modqueue_channel`.")
	}
	if g.LogChannel == "" {
		out = append(out, "⚠️ No mod log channel: mod actions and bot alerts only go to the bot's journal. Set `log_channel`.")
	}
	if len(out) == 0 {
		return ""
	}
	return "\n" + strings.Join(out, "\n")
}

// cmdLeaderboardScoped: global board with this server's names; scope "here" keeps only this server's members. page
// (1-based, 20 a page; 0 = 1) and a footer with the viewer's own place.
func (b *Bot) cmdLeaderboardScoped(i *discordgo.InteractionCreate, g *GuildConfig, scope string, page int) {
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	board, err := b.visibleBoard(ctx, g.GuildID, scope == "here")
	if err != nil {
		b.editReply(i, "Couldn't read the leaderboard. Try again in a minute.")
		return
	}
	if page < 1 {
		page = 1
	}
	const per = 20
	if pages := (len(board) + per - 1) / per; pages > 0 && page > pages {
		page = pages
	}
	names, igns := b.boardNames(ctx, g.GuildID, board, page, per)
	title := ""
	if scope == "here" {
		title = "**This server's players**\n"
	}
	viewer := i.Member.User.ID
	b.editReply(i, title+LeaderboardPageOf(board, names, igns, page, per, viewer, RankOf(board, viewer), BoardView{Days: b.cfg().InactiveDays()}))
}

// sendTo posts text in a channel with only the given users pingable.
func (b *Bot) sendTo(channel, text string, comps []discordgo.MessageComponent, users []string) (*discordgo.Message, error) {
	if channel == "" {
		return nil, fmt.Errorf("no channel")
	}
	am := noMentions()
	if len(users) > 0 {
		am = &discordgo.MessageAllowedMentions{Users: users}
	}
	return b.s.ChannelMessageSendComplex(channel, &discordgo.MessageSend{Content: text, Components: comps, AllowedMentions: am})
}

// reloadConfig (SIGHUP): re-reads the config file without a restart. The server list (allowlist, main server,
// channels, mod roles, log channels), main_invite_url, announce_links and weekly_post take effect at once; servers
// no longer listed are left, newly listed ones get the commands. Settings that need a restart (token, API, database,
// rating day, seasons, level table) keep their running values; a log line says when they changed.
func (b *Bot) reloadConfig() {
	cur := b.cfg()
	nc, err := LoadConfig(b.cfgPath)
	if err != nil {
		log.Printf("config reload refused: %v", err)
		ctx, cancel := b.ctx()
		b.modLogMain(ctx, "⚠️ Config reload refused (the running config stays): "+truncRunes(err.Error(), 300))
		cancel()
		return
	}
	merged := *cur
	merged.Guilds, merged.MainInviteURL, merged.AnnounceLinks, merged.WeeklyPost = nc.Guilds, nc.MainInviteURL, nc.AnnounceLinks, nc.WeeklyPost
	if fmt.Sprint(cur.AppID, cur.TokenFile, cur.APIBase, cur.APIKeyFile, cur.DatabaseURL, cur.RatingDay.Zone, cur.RatingDay.ResetHour != nil,
		cur.Seasons, cur.RankXPTable) != fmt.Sprint(nc.AppID, nc.TokenFile, nc.APIBase, nc.APIKeyFile, nc.DatabaseURL, nc.RatingDay.Zone,
		nc.RatingDay.ResetHour != nil, nc.Seasons, nc.RankXPTable) {
		log.Printf("config reload: token/API/database/rating day/seasons/level table changes need a restart; kept the running values")
	}
	b.cfgp.Store(&merged)
	ctx, cancel := b.ctx()
	defer cancel()
	b.reloadGuilds(ctx)
	if b.s != nil && b.s.State != nil {
		for _, g := range b.s.State.Guilds {
			if b.guild(g.ID) == nil {
				log.Printf("config reload: leaving %s (no longer listed)", g.ID)
				b.leaveWithNote(&discordgo.GuildCreate{Guild: g})
				continue
			}
			if _, err := b.s.ApplicationCommandBulkOverwrite(merged.AppID, g.ID, commands); err != nil {
				log.Printf("register commands in %s: %v", g.ID, err)
			}
		}
	}
	log.Printf("config reloaded: %d server(s)", len(merged.Guilds))
	b.modLogMain(ctx, fmt.Sprintf("🔄 Config reloaded: %d server(s).", len(merged.Guilds)))
}

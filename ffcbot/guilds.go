package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Multi-server (owner, 2026-12-09). The config file is the allowlist (and the trusted flag); /setup stores a server's
// channels and mod role in the bot database, and those values win over the file. Ratings, XP and levels are global
// per Discord account; level roles are given in every connected server the player is in.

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
	for _, g := range b.cfg.Guilds {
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
		return b.cfg.Guild(id) // before reloadGuilds (tests)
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
		return append([]GuildConfig(nil), b.cfg.Guilds...)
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

// PostTarget is one copy of a battle post: the server and which players it pings.
type PostTarget struct {
	GuildID  string
	Mentions []string
}

// PostTargets: where a battle between a and b is posted. Every server where BOTH are members; when they share none,
// a copy in each player's own servers, pinging only that server's member. Servers without a battle channel are
// skipped. member(guild, user) reports membership.
func PostTargets(guilds []GuildConfig, member func(guild, user string) bool, a, b string) []PostTarget {
	var shared, own []PostTarget
	for _, g := range guilds {
		if g.BattleChannel == "" {
			continue
		}
		ma, mb := member(g.GuildID, a), member(g.GuildID, b)
		switch {
		case ma && mb:
			shared = append(shared, PostTarget{GuildID: g.GuildID, Mentions: []string{a, b}})
		case ma:
			own = append(own, PostTarget{GuildID: g.GuildID, Mentions: []string{a}})
		case mb:
			own = append(own, PostTarget{GuildID: g.GuildID, Mentions: []string{b}})
		}
	}
	if len(shared) > 0 {
		return shared
	}
	return own
}

// ModQueueGuilds: the trusted servers that get a dispute post: the trusted ones among the servers the match was
// posted in; if none of those is trusted, every trusted server (so a dispute between partner-server players still
// reaches a mod).
func ModQueueGuilds(guilds []GuildConfig, postedIn []string) []string {
	trusted := map[string]bool{}
	var all []string
	for _, g := range guilds {
		if g.Trusted && g.ModQueueChannel != "" {
			trusted[g.GuildID] = true
			all = append(all, g.GuildID)
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range postedIn {
		if trusted[id] && !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

// CanModerate: a mod (IsMod) in a TRUSTED server. Required for anything that changes results.
func CanModerate(g *GuildConfig, member *discordgo.Member) bool {
	return g != nil && g.Trusted && IsMod(g, member)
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
		}
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if err := b.store.SetGuildChannels(ctx, set, i.Member.User.ID); err != nil {
		log.Printf("setup %s: %v", g.GuildID, err)
		b.replyEphemeral(i, "Couldn't save that. Try again.")
		return
	}
	b.reloadGuilds(ctx)
	log.Printf("setup in %s by %s", g.GuildID, i.Member.User.ID)
	b.replyEphemeral(i, SetupText(*b.guild(g.GuildID)))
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
	trust := "partner server (shows results; can't change them)"
	if g.Trusted {
		trust = "trusted (mods here can resolve disputes, void results and run tournaments)"
	}
	return strings.Join([]string{
		"**FFC BOT settings for this server**",
		"Link channel: " + ch(g.LinksChannel),
		"Battle reports: " + ch(g.BattleChannel),
		"Leaderboard: " + ch(g.LeaderboardChannel),
		"Mod queue: " + ch(g.ModQueueChannel),
		"Tournaments: " + ch(g.TournamentChannel),
		"Mod role: " + role,
		"Status: " + trust,
	}, "\n")
}

// cmdLeaderboardScoped: global board with this server's names; scope "here" keeps only this server's members.
func (b *Bot) cmdLeaderboardScoped(i *discordgo.InteractionCreate, g *GuildConfig, scope string) {
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		b.editReply(i, "Couldn't read the leaderboard. Try again in a minute.")
		return
	}
	board := Board(ratings, b.now())
	title := ""
	if scope == "here" {
		board = FilterBoard(board, func(id string) bool { return b.isMember(g.GuildID, id) })
		title = "**This server's players**\n"
	}
	names := map[string]string{}
	for k, p := range board {
		if k >= 20 {
			break
		}
		names[p.DiscordID] = b.displayName(g.GuildID, p.DiscordID)
	}
	b.editReply(i, title+LeaderboardText(board, names, 20))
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

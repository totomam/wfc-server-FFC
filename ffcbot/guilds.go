package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Approved servers (batch 21: all equal, equal21.go; before, one MAIN server and its offshoots). The config file is
// the allowlist; /setup stores a server's channels, mod role and weekly-post scope in the bot database, and those
// values win over the file. Ratings, XP and levels are combined per Discord account; level roles are given in every
// approved server the player is in. Battle reports are copied to every server either player is in and ping each
// player only in their home server; mods of any server settle disputes; tournaments run in any approved server.

// Merge: the file's guild entry with a server's /setup overrides (non-empty values win).
func Merge(g GuildConfig, s GuildSettings) GuildConfig {
	g.TournamentsOff = s.TournamentChannel == offValue
	pick := func(db, file string) string {
		if db == offValue { // turnoff198.go
			return ""
		}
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
	if s.ModRoles != "" { // batch 199: the whole list
		g.setModRoles(strings.Split(s.ModRoles, ","))
	} else if s.ModRole != "" {
		g.setModRoles([]string{s.ModRole})
	} else {
		g.setModRoles(g.AllModRoles())
	}
	g.WeeklyScope = pick(s.WeeklyScope, g.WeeklyScope)
	g.LogChannel = pick(s.LogChannel, g.LogChannel)
	return g
}

// reloadGuilds rebuilds the effective per-server settings from the config and the database.
func (b *Bot) reloadGuilds(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second) // the caller's may be used up by posts
	defer cancel()
	settings, err := b.store.AllGuildSettings(ctx)
	if err != nil {
		log.Printf("guild settings: %v", err)
		// Batch 100: a failed read keeps what is known (it dropped every server's channels until the next reload).
		b.gmu.RLock()
		settings = b.gset
		b.gmu.RUnlock()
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

// CanRunTournament: "anyone with mod perms" in that server (owner): the server's mod role, Manage Server or
// Administrator, in any approved server.
func CanRunTournament(g *GuildConfig, member *discordgo.Member) bool {
	return g != nil && (IsMod(g, member) || CanSetup(member))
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
	} else if !isNotFound(err) {
		// Batch 52 (bot audit M12, UX-5): only Discord's "not found" is remembered as "not a member"; a 429, 5xx or
		// timeout is not cached (it was taken as "not a member" for 10 minutes).
		return false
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
			Content:         "FFC BOT needs an OK for each server, so it's leaving for now. Send " + b.cfg().OwnerContact() + " this number: `" + g.ID + "`. After the OK, invite it again.",
			AllowedMentions: noMentions(),
		})
	}
	if err := b.s.GuildLeave(g.ID); err != nil {
		log.Printf("leave %s: %v", g.ID, err)
	}
}

// setupChangesMods (batch 54): the setup options change who is a mod (mod_role, or the old head_mod_role).
func setupChangesMods(opts []*discordgo.ApplicationCommandInteractionDataOption) bool {
	for _, o := range opts {
		if o != nil && (o.Name == "mod_role" || o.Name == modRoleRemove || o.Name == "head_mod_role") {
			return true
		}
	}
	return false
}

// notApprovedText (batch 52, bot audit M13/UX-16): a long setup run whose server was dropped from the config.
const notApprovedText = "This server isn't approved any more."

// cmdSetup: /mod setup (batch 54: every mod; batch 43 had it /admin) sets this server's channels; stored in the bot
// database. Who is a mod (mod_role, and the old head_mod_role) is for the server's Administrators: /admin mod-role (admin43.go).
func (b *Bot) cmdSetup(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !b.requireBotMod(i, g) {
		return
	}
	if setupChangesMods(opts) { // refused: nothing else in the same command is applied
		if !b.canSetModRole(g, i.Member) {
			b.replyEphemeral(i, ModRoleOwnerText)
			return
		}
		for _, o := range opts {
			if o.Name == "mod_role" && optID(o) == g.GuildID { // the @everyone role has the server's id
				b.replyEphemeral(i, EveryoneModText)
				return
			}
			if o.Name == "mod_role" && managedRole(i, optID(o)) {
				b.replyEphemeral(i, ManagedModText)
				return
			}
		}
		ctx, cancel := b.ctx()
		bots := slices.ContainsFunc(opts, func(o *discordgo.ApplicationCommandInteractionDataOption) bool {
			return o.Name == "mod_role" && b.isBotRole(ctx, g.GuildID, optID(o))
		})
		cancel()
		if bots {
			b.replyEphemeral(i, BotRoleModText)
			return
		}
		if _, no := changedModRoles(b.savedGuild(g), optRoleNamed(opts, "mod_role"), optRoleNamed(opts, modRoleRemove)); no != "" {
			b.replyEphemeral(i, no)
			return
		}
	}
	if create, _ := optBool(opts, "create_channels"); create { // batch 18: setup_channels.go
		if len(opts) > 1 {
			b.replyEphemeral(i, "Run `create-channels` on its own (the new channels then get every setting that isn't set yet). Nothing was changed.")
			return
		}
		b.cmdCreateChannels(i, g)
		return
	}
	if off, _ := optBool(opts, setupSubOff); off { // turnoff198.go
		b.defer_(i, true)
		text, comps := b.turnOffCard(g, i.Member.User.ID, "")
		b.editReplyComps(i, text, comps)
		return
	}
	b.defer_(i, true)   // posting the panel and the status embed can take a while
	if len(opts) == 0 { // only looking
		text, comps := b.setupAnswer(g)
		b.editReplyComps(i, truncRunes(text, 1990), comps)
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
		case "mod_role", modRoleRemove:
			roles, _ := changedModRoles(b.savedGuild(g), optRoleNamed(opts, "mod_role"), optRoleNamed(opts, modRoleRemove))
			if len(roles) > 0 {
				set.ModRole, set.ModRoles = roles[0], strings.Join(roles, ",")
			}
		case "weekly_scope":
			if v, ok := o.Value.(string); ok && (v == ScopeGlobal || v == ScopeServer) {
				set.WeeklyScope = v
			}
		case "log_channel":
			set.LogChannel = optID(o)
		}
	}
	ctx, cancel := b.ctx()
	defer cancel()
	// Batch 52 (bot audit UX-15): the channel settings are saved first, then the options kept in meta (status,
	// panel, live board, dashboard) are applied one by one; their refusals are listed in the answer and the rest
	// still runs (was: the first refusal stopped everything after it, the settings unsaved).
	if err := b.store.SetGuildChannels(ctx, set, i.Member.User.ID); err != nil {
		log.Printf("setup %s: %v", g.GuildID, err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	var refused, on []string
	for _, o := range opts {
		msg := ""
		switch o.Name {
		case "status_channel": // batch 14: status.go (any server since batch 21; kept in meta, not guild_settings)
			msg = b.setupStatusChannel(i, g, optID(o))
		case "panel": // batch 17a: panel.go (any server since batch 21; kept in meta)
			msg = b.setupPanel(g, optID(o))
		case "leaderboard_live": // batch 17a: livelb.go (kept in meta)
			msg = b.setupLiveBoard(g, optID(o))
		case "mod_dashboard": // batch 17c: mod_dashboard.go (any server since batch 21; kept in meta)
			msg = b.setupDashboard(g, optID(o))
		}
		if msg != "" {
			refused = append(refused, msg)
		} else {
			on = append(on, o.Name)
		}
	}
	b.setupIsOn(ctx, g.GuildID, on...)
	b.reloadGuilds(ctx)
	log.Printf("setup in %s by %s", g.GuildID, i.Member.User.ID)
	cg := b.guild(g.GuildID) // Batch 52 (bot audit M13/UX-16): nil when a config reload dropped the server
	if cg == nil {
		b.editReply(i, notApprovedText)
		return
	}
	cur := *cg
	text := strings.Join(refused, "\n")
	if text != "" {
		text += "\n\n"
	}
	line17b := b.setup17b(i, g, opts) // batch 17b: hooks17b.go
	var comps []discordgo.MessageComponent
	seen := ""
	if role := optRoleNamed(opts, "mod_role"); role != "" {
		sees, changed := b.openModChannels(ctx, &cur, role)
		text += ModRoleText(role, sees)
		if changed {
			seen = " That role can see " + channelList(sees) + " now."
		}
	}
	if role := optRoleNamed(opts, modRoleRemove); role != "" {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += "**<@&" + role + ">** isn't a mod role any more. What it can see in your channels didn't change."
	}
	if setupChangesMods(opts) && len(opts) <= 2 { // /admin mod-role
		text += "\nMods here: " + roleMentions(cur.AllModRoles(), "and") + ", and Administrators."
		text += SetupWarnings(cur) + b.setupNotes(&cur)
	} else {
		var summary string
		summary, comps = b.setupAnswer(&cur)
		text += summary + line17b
	}
	b.modAct(ctx, false, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActSetup}, mention(i.Member.User.ID)+" changed the setup: "+setupChanges(opts)+"."+seen) // batch 54: a mod action
	b.editReplyComps(i, truncRunes(text, 1990), comps)
}

// setupChanges: the given options for the mod log: "`battle_channel` → #battles, …".
func setupChanges(opts []*discordgo.ApplicationCommandInteractionDataOption) string {
	var out []string
	for _, o := range opts {
		v := fmt.Sprint(o.Value)
		switch o.Type {
		case discordgo.ApplicationCommandOptionChannel:
			v = "<#" + optID(o) + ">"
		case discordgo.ApplicationCommandOptionRole:
			v = "<@&" + optID(o) + ">"
		}
		switch o.Name {
		case "mod_role":
			out = append(out, "mod role added: "+v)
		case modRoleRemove:
			out = append(out, "mod role removed: "+v)
		default:
			out = append(out, "`"+o.Name+"` → "+v)
		}
	}
	return strings.Join(out, ", ")
}

// optID: a channel/role option's id.
func optID(o *discordgo.ApplicationCommandInteractionDataOption) string {
	if v, ok := o.Value.(string); ok {
		return v
	}
	return ""
}

// SetupWarnings: what a server still lacks (batch 16, owner; batch 21: every server): without a mod log channel mod
// actions are only in the bot's journal. "" when nothing is missing.
func SetupWarnings(g GuildConfig) string {
	out := ""
	note := func(text string) { out += "\n" + iconPrefix("ui_warn") + "Note: " + text }
	if g.ModRole == "" {
		note("no mod role, so only Administrators are mods here. Set one with `/admin mod-role`.")
	}
	if g.ModQueueChannel == "" {
		note("no channel for notes to the mods, so what needs a mod in tournaments and matches isn't posted here.")
	}
	if g.LogChannel == "" {
		note("no mod log channel, so nobody here can see what the mods did.")
	}
	return out
}

// cmdLeaderboardScoped: board_v2.go (batch 17a).

// sendTo posts text in a channel with only the given users pingable.
func (b *Bot) sendTo(channel, text string, comps []discordgo.MessageComponent, users []string) (*discordgo.Message, error) {
	if channel == "" {
		return nil, fmt.Errorf("no channel")
	}
	am := noMentions()
	if len(users) > 0 {
		am = &discordgo.MessageAllowedMentions{Users: users}
	}
	return b.postMessage(channel, &discordgo.MessageSend{Content: text, Components: comps, AllowedMentions: am})
}

// reloadConfig (SIGHUP): re-reads the config file without a restart. The server list (allowlist, legacy main flag,
// channels, mod and head-mod roles, log channels), main_invite_url, announce_links, weekly_post, tier_labels,
// vivosaur_names and rating_modes take effect at once; servers no longer listed are left, newly listed ones get the commands.
// Every other setting needs a restart and keeps its running value; a log line names those that changed.
func (b *Bot) reloadConfig() {
	cur := b.cfg()
	nc, err := LoadConfig(b.cfgPath)
	if err != nil {
		log.Printf("config reload refused (the running config stays): %v", err) // batch 43: the journal only
		return
	}
	merged := reloaded(cur, nc)
	if keys := restartKeys(merged, nc); len(keys) > 0 {
		log.Printf("config reload: changed but needs a restart, the running value stays: %s", strings.Join(keys, ", "))
	}
	// Batch 52 (bot audit B18): the command list only changes with a restart, so only servers that weren't listed
	// before get the commands (each reload overwrote them in every server, which counts against Discord's quota).
	listed := map[string]bool{}
	for _, g := range cur.Guilds {
		listed[g.GuildID] = true
	}
	b.cfgp.Store(merged)
	helpDayCfg.Store(merged) // batch 55: the help's reset time
	ctx, cancel := b.ctx()
	defer cancel()
	b.reloadGuilds(ctx)
	if b.s != nil && b.s.State != nil {
		// Batch 52 (bot audit M19): the gateway's server list is copied under its lock (the gateway changes it).
		b.s.State.RLock()
		gs := append([]*discordgo.Guild(nil), b.s.State.Guilds...)
		b.s.State.RUnlock()
		for _, g := range gs {
			if b.guild(g.ID) == nil {
				log.Printf("config reload: leaving %s (no longer listed)", g.ID)
				b.leaveWithNote(&discordgo.GuildCreate{Guild: g})
				continue
			}
			if listed[g.ID] {
				continue
			}
			if _, err := b.s.ApplicationCommandBulkOverwrite(merged.AppID, g.ID, b.commandList()); err != nil {
				log.Printf("register commands in %s: %v", g.ID, err)
			}
		}
	}
	log.Printf("config reloaded: %d server(s)", len(merged.Guilds)) // batch 43: the journal only
}

// reloaded: the running config with the settings that a reload takes from the file.
func reloaded(cur, nc *Config) *Config {
	c := *cur
	c.Guilds, c.MainInviteURL, c.AnnounceLinks, c.WeeklyPost = nc.Guilds, nc.MainInviteURL, nc.AnnounceLinks, nc.WeeklyPost
	c.Batch22 = nc.Batch22   // batch 22: tier_labels, vivosaur_names
	c.Batch125 = nc.Batch125 // batch 130: rating_modes; modesTick brings the panels and roles in line
	c.Batch177 = nc.Batch177 // server_finals
	return &c
}

// restartKeys: the settings whose value in the file (nc) is not the running one after a reload. Batch 130: every setting is
// compared (was a fixed list, so a newer one could be ignored without a word). Names only: a value can be private.
func restartKeys(run, nc *Config) []string {
	vals := func(c *Config) (m map[string]json.RawMessage) {
		if b, err := json.Marshal(c); err != nil || json.Unmarshal(b, &m) != nil {
			return nil
		}
		return m
	}
	a, b := vals(run), vals(nc)
	var out []string
	for k := range b {
		if string(a[k]) != string(b[k]) {
			out = append(out, k)
		}
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

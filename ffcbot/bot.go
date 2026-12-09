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
	"time"

	"github.com/bwmarrin/discordgo"
)

type Bot struct {
	cfg   *Config
	s     *discordgo.Session
	api   *ServerAPI
	store *Store
	now   func() time.Time

	mu     sync.Mutex // match state changes (buttons, mod actions, ticker) one at a time
	rankMu sync.Mutex // rank role syncs one at a time (the 15-min loop and a season rollover)

	namesMu sync.Mutex
	names   map[string]nameEntry // guild:user -> display name

	gmu    sync.RWMutex             // effective per-server settings (guilds.go)
	gs     map[string]GuildConfig   // allowlisted server -> config file + /setup overrides
	gorder []string                 // config order
	gset   map[string]GuildSettings // raw /setup rows (champion role and holder)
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
	{Name: "profile", Description: "Rating, record, playtime and level", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "Someone else (default: you)"},
	}},
	{Name: "leaderboard", Description: "The Elo leaderboard", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "scope", Description: "Everyone (default) or only this server's members",
			Choices: []*discordgo.ApplicationCommandOptionChoice{{Name: "Everyone", Value: "global"}, {Name: "This server", Value: "here"}}},
	}},
	{Name: "unlink-player", Description: "Mods: unlink a player's profile", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "The player", Required: true},
		{Type: discordgo.ApplicationCommandOptionString, Name: "friend_code", Description: "Which profile (default: all of theirs)"},
	}},
	{Name: "history", Description: "Mods: a player's recent matches", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "The player", Required: true},
	}},
	{Name: "void", Description: "Mods: void a match (within 7 days of its result)", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "Match number (the #number on its post)", Required: true},
	}},
	{Name: "stats", Description: "Mods: bot activity in the last 7 days"},
	{Name: "setup", Description: "Server admins: set this server's FFC BOT channels and mod role", Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "links_channel", Description: "Where /link is used", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "battle_channel", Description: "Battle reports", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "leaderboard_channel", Description: "Weekly leaderboard", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "modqueue_channel", Description: "Private mod queue", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionChannel, Name: "tournament_channel", Description: "Tournament brackets and pairings", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
		{Type: discordgo.ApplicationCommandOptionRole, Name: "mod_role", Description: "The mod role"},
		{Type: discordgo.ApplicationCommandOptionString, Name: "weekly_scope", Description: "Weekly leaderboard: everyone, or only this server's members",
			Choices: []*discordgo.ApplicationCommandOptionChoice{{Name: "Everyone", Value: ScopeGlobal}, {Name: "This server only", Value: ScopeServer}}},
	}},
	tournamentCommand,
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
	if _, err := s.ApplicationCommandBulkOverwrite(b.cfg.AppID, g.ID, commands); err != nil {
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

func optUser(s *discordgo.Session, opts []*discordgo.ApplicationCommandInteractionDataOption, name string) *discordgo.User {
	for _, o := range opts {
		if o.Name == name && o.Type == discordgo.ApplicationCommandOptionUser {
			return o.UserValue(s)
		}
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
			b.cmdLeaderboardScoped(i, g, optString(d.Options, "scope"))
		case "setup":
			b.cmdSetup(i, g, d.Options)
		case "tournament":
			b.cmdTournament(i, g, d)
		case "unlink-player":
			b.cmdUnlinkPlayer(i, g, d.Options)
		case "history":
			b.cmdHistory(i, g, d.Options)
		case "void":
			b.cmdVoid(i, g, d.Options)
		case "stats":
			b.cmdStats(i, g)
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
	ctx, cancel := b.ctx()
	defer cancel()
	res, err := b.api.LinkStart(ctx, user, optString(opts, "friend_code"))
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && linkErrors[ae.Code] != "" {
			b.replyEphemeral(i, linkErrors[ae.Code])
			return
		}
		log.Printf("link start: %v", err)
		b.replyEphemeral(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if res.AlreadyYours {
		b.replyEphemeral(i, fmt.Sprintf("**%s** is already linked to you.", escapeName(res.Name)))
		return
	}
	if err := b.store.AddLinkRequest(ctx, LinkRequest{RequestID: res.RequestID, DiscordID: user, GuildID: i.GuildID, ProfileID: res.ProfileID, CreatedAt: b.now()}); err != nil {
		log.Printf("store link request: %v", err)
	}
	b.event(ctx, EventLinkStarted, 0, i.GuildID)
	b.replyEphemeral(i, fmt.Sprintf("**Link %s to your Discord: 3 steps, within 15 minutes**\n"+
		"**1.** In Fossil Fighters: Champions, add this friend code to your friend roster:\n"+
		"# %s\n"+
		"**2.** Go online: connect to Nintendo Wi-Fi Connection from the game's Wi-Fi menu. Reaching the online menu is enough; you don't need to battle.\n"+
		"**3.** Wait for the ✅ message in this channel. It appears within a minute of you connecting.\n"+
		"If 15 minutes pass first, run /link again for a new code. You can delete this friend afterwards.\n"+
		"ℹ️ Once linked, your battles against other linked players are posted in <#%s> and count for the public leaderboard.",
		escapeName(res.Name), fmtFC(res.ChallengeCode), g.BattleChannel)+LinkHint(g, b.cfg.MainInviteURL))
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
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.replyEphemeral(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	p, msg := pickProfile(ps, optString(opts, "friend_code"))
	if p == nil {
		b.replyEphemeral(i, msg)
		return
	}
	if ok, err := b.api.Unlink(ctx, user, p.ProfileID, false); err != nil || !ok {
		b.replyEphemeral(i, "Couldn't unlink that profile. Try again in a minute.")
		return
	}
	b.replyEphemeral(i, fmt.Sprintf("Unlinked **%s** (%s). Your rating and match history stay.", escapeName(p.Name), fmtFC(p.FriendCode)))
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
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, u.ID)
	if err != nil {
		b.replyEphemeral(i, "The game server didn't answer.")
		return
	}
	fc := optString(opts, "friend_code")
	var targets []Profile
	if fc == "" {
		targets = ps
	} else if p, msg := pickProfile(ps, fc); p != nil {
		targets = []Profile{*p}
	} else {
		b.replyEphemeral(i, msg)
		return
	}
	n := 0
	for _, p := range targets {
		if ok, err := b.api.Unlink(ctx, i.Member.User.ID, p.ProfileID, true); err == nil && ok {
			n++
		}
	}
	log.Printf("mod %s unlinked %d profile(s) of %s", i.Member.User.ID, n, u.ID)
	b.replyEphemeral(i, fmt.Sprintf("Unlinked %d profile(s) from %s.", n, mention(u.ID)))
}

// displayName: server nickname, else global display name, else username. Cached for nameTTL.
func (b *Bot) displayName(guildID, userID string) string {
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
	if u := optUser(b.s, opts, "user"); u != nil {
		target = u.ID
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
		b.editReply(i, escapeName(b.displayName(g.GuildID, target))+" hasn't linked a profile yet (/link in <#"+g.LinksChannel+">).")
		return
	}
	pt, err := b.api.Playtime(ctx, target)
	if err != nil {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	ratings, _ := b.store.Ratings(ctx)
	p := ratings[target]
	season := b.cfg.SeasonRule().At(b.now())
	counts, _ := b.store.RatedSessionXP(ctx, season.Start, season.End)
	xp := b.cfg.SeasonRule().SeasonXP(season, pt.Days, counts[target])
	rank := RankFor(xp)
	board := Board(ratings, b.now())
	var sb strings.Builder
	fmt.Fprintf(&sb, "**%s**\n", escapeName(b.displayName(g.GuildID, target)))
	if p == nil || p.Rated == 0 {
		fmt.Fprintf(&sb, "Rating: 1000 (no rated sessions yet)\n")
	} else {
		rank := RankOf(board, target)
		rankText := fmt.Sprintf("not on the board yet (%d rated sessions, one in the last 30 days)", LeaderboardMinN)
		if rank > 0 {
			rankText = "#" + strconv.Itoa(rank)
		}
		fmt.Fprintf(&sb, "Rating: %d · Rank: %s\nSessions (W–L–D): %d–%d–%d (%d rated)\n", int(p.Rating+0.5), rankText,
			p.Wins, p.Losses, p.Draws, p.Rated)
	}
	if p != nil && p.BattleWins+p.BattleLosses+p.BattleDraws > 0 {
		fmt.Fprintf(&sb, "Battles (W–L–D): %d–%d–%d\n", p.BattleWins, p.BattleLosses, p.BattleDraws)
	}
	fmt.Fprintf(&sb, "Playtime: %.1f h (%.1f h in the last 7 days)\n", float64(pt.All.ActiveS)/3600, float64(pt.Week.ActiveS)/3600)
	if rank < MaxRank {
		fmt.Fprintf(&sb, "Season %d: Level %d · %d XP (%d XP to Level %d)\n", season.N, rank, xp, XPToNext(xp), rank+1)
	} else {
		fmt.Fprintf(&sb, "Season %d: Level %d · %d XP (top level)\n", season.N, rank, xp)
	}
	if season.N > 1 {
		if r, ok, _ := b.store.SeasonResultOf(ctx, season.N-1, target); ok {
			fmt.Fprintf(&sb, "Season %d final level: %d (%d XP)\n", season.N-1, r.Rank, r.XP)
		}
	}
	var names []string
	for _, pr := range ps {
		names = append(names, escapeName(pr.Name))
	}
	fmt.Fprintf(&sb, "In-game names: %s", strings.Join(names, ", "))
	b.editReply(i, sb.String())
}

func (b *Bot) boardText(ctx context.Context, guildID string, limit int) (string, error) {
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		return "", err
	}
	board := Board(ratings, b.now())
	names := map[string]string{}
	for k, p := range board {
		if k >= limit {
			break
		}
		names[p.DiscordID] = b.displayName(guildID, p.DiscordID)
	}
	return LeaderboardText(board, names, limit), nil
}

// boardTextScope: the board for a server's weekly post: global, or only that server's members (ScopeServer).
func (b *Bot) boardTextScope(ctx context.Context, guildID, scope string, limit int) (string, error) {
	if scope != ScopeServer {
		return b.boardText(ctx, guildID, limit)
	}
	ratings, err := b.store.Ratings(ctx)
	if err != nil {
		return "", err
	}
	board := FilterBoard(Board(ratings, b.now()), func(id string) bool { return b.isMember(guildID, id) })
	names := map[string]string{}
	for k, p := range board {
		if k >= limit {
			break
		}
		names[p.DiscordID] = b.displayName(guildID, p.DiscordID)
	}
	return "**This server's players**\n" + LeaderboardText(board, names, limit), nil
}

func (b *Bot) cmdLeaderboard(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	text, err := b.boardText(ctx, g.GuildID, 20)
	if err != nil {
		b.editReply(i, "Couldn't read the leaderboard. Try again in a minute.")
		return
	}
	b.editReply(i, text)
}

// cmdStats: mods only; counts of each bot event in the last 7 days.
func (b *Bot) cmdStats(i *discordgo.InteractionCreate, g *GuildConfig) {
	if !IsMod(g, i.Member) {
		b.replyEphemeral(i, "Only mods can do that.")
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

func (b *Bot) cmdHistory(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	u := optUser(b.s, opts, "user")
	if u == nil {
		b.replyEphemeral(i, "Pick a player.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	ms, err := b.store.History(ctx, u.ID, 15)
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the history.")
		return
	}
	if len(ms) == 0 {
		b.replyEphemeral(i, "No matches for "+mention(u.ID)+".")
		return
	}
	var lines []string
	for _, m := range ms {
		lines = append(lines, BattleText(m))
	}
	text := strings.Join(lines, "\n")
	if len(text) > 1900 {
		text = text[:1900] + "…"
	}
	b.replyEphemeral(i, text)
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
			text, comps = BattleText(m), BattleButtons(m)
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

// pollBattles posts new battles between two linked players (different accounts).
func (b *Bot) pollBattles() {
	ctx, cancel := b.ctx()
	defer cancel()
	cur, err := b.store.Meta(ctx, "battle_cursor")
	if err != nil {
		log.Printf("cursor: %v", err)
		return
	}
	after, _ := strconv.ParseInt(cur, 10, 64)
	bs, err := b.api.Battles(ctx, after, 100)
	if err != nil {
		log.Printf("battles: %v", err)
		return
	}
	for _, sb := range bs {
		if sb.HostDiscord != "" && sb.GuestDiscord != "" && sb.HostDiscord != sb.GuestDiscord {
			b.postBattle(ctx, sb)
		}
		if err := b.store.SetMeta(ctx, "battle_cursor", strconv.FormatInt(sb.ID, 10)); err != nil {
			log.Printf("cursor save: %v", err)
			return
		}
	}
}

func (b *Bot) postBattle(ctx context.Context, sb ServerBattle) {
	m := &Match{ID: sb.ID, A: sb.HostDiscord, B: sb.GuestDiscord, APID: sb.HostPID, BPID: sb.GuestPID, MType: sb.MType,
		StartedAt: sb.StartedAt, EndedAt: sb.EndedAt, DurationS: int(sb.DurationS)}
	m.Report = Report{EndedAt: sb.EndedAt, State: StatePending}
	if m.DurationS < MinSessionS {
		m.Report.State = StateSkipped // a connect-and-drop, not a battle: recorded, never posted
	}
	ok, err := b.store.InsertMatch(ctx, m)
	if err != nil || !ok {
		if err != nil {
			log.Printf("insert match %d: %v", sb.ID, err)
		}
		return
	}
	if m.Report.State == StateSkipped {
		return
	}
	b.mu.Lock() // tournament sets are changed under b.mu (tournament_bot.go)
	label := b.tournamentForSession(ctx, m)
	b.mu.Unlock()
	text := BattleText(m)
	if label != "" {
		text = label + "\n" + text
	}
	for _, tg := range PostTargets(b.guildList(), b.isMember, m.A, m.B) {
		g := b.guild(tg.GuildID)
		if g == nil {
			continue
		}
		msg, err := b.sendTo(g.BattleChannel, text, BattleButtons(m), tg.Mentions)
		if err != nil {
			log.Printf("post match %d in %s: %v", m.ID, g.GuildID, err)
			continue
		}
		if err := b.store.AddPost(ctx, Post{MatchID: m.ID, GuildID: g.GuildID, Kind: "battle", ChannelID: msg.ChannelID, MessageID: msg.ID}); err != nil {
			log.Printf("save post: %v", err)
		}
		b.event(ctx, EventReportPosted, m.ID, g.GuildID)
	}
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
	if !ok || (answer != "score" && answer != "dnf") {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	m, err := b.store.Match(ctx, id)
	if err != nil {
		b.replyEphemeral(i, "I can't find that session.")
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, "This isn't your match.")
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, "This session is already settled.")
		return
	}
	if answer == "score" {
		prev := m.Report.ClaimA
		if side == ClaimB {
			prev = m.Report.ClaimB
		}
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseModal, Data: ScoreModal(m.ID, side, prev),
		}); err != nil {
			log.Printf("score form %d: %v", id, err)
		}
		return
	}
	b.ackUpdate(i)
	b.applyClaim(ctx, i, id, side, ClaimDNF)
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
		b.replyEphemeral(i, "I can't find that session.")
		return
	}
	side := SideOf(m, i.Member.User.ID)
	if side == "" {
		b.replyEphemeral(i, "This isn't your match.")
		return
	}
	if !m.Report.Open() {
		b.replyEphemeral(i, "This session is already settled.")
		return
	}
	b.ackUpdate(i) // a modal opened from a message button may update that message
	if b.applyClaim(ctx, i, id, side, ScoreClaim(side, mine, theirs, draws)) {
		saved := fmt.Sprintf("Saved: you %d, them %d", mine, theirs)
		if draws > 0 {
			saved += ", " + plural(draws, "draw", "draws")
		}
		b.followup(i, saved+". You can change it until the session is settled.")
	}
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
	if !m.Report.Answer(side, claim, b.now()) {
		b.followup(i, "This session is already settled.")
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

// afterChange: record the state change (prev -> now), replay ratings if a result changed, post to #mod-queue if
// disputed, re-render.
func (b *Bot) afterChange(ctx context.Context, m *Match, prev string) {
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
	if m.Report.State == StateFinal || m.Report.State == StateVoid {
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
	if m.TID != 0 && m.Report.State != prev &&
		(m.Report.State == StateFinal || m.Report.State == StateVoid || m.Report.State == StateExpired) {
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
	in := make([]RatedInput, 0, len(finals))
	for _, m := range finals {
		in = append(in, RatedInput{ID: m.ID, A: m.A, B: m.B, Outcome: m.Report.Outcome, StartedAt: m.StartedAt,
			Unrated: m.TID != 0 && !m.TRated, NoCap: m.TID != 0 && m.TRated})
	}
	players, deltas := ReplayWith(in, b.cfg.DayOf())
	changed, err := b.store.SaveReplay(ctx, players, deltas, finals)
	if err != nil {
		log.Printf("replay save: %v", err)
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
	prev := m.Report.State
	if !m.Report.Void(i.Member.User.ID, b.now()) {
		b.editReply(i, "That session can't be voided (already void, expired or skipped, or its result is more than 7 days old).")
		return
	}
	if err := b.store.SaveReport(ctx, m); err != nil {
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	log.Printf("mod %s voided match %d", i.Member.User.ID, id)
	b.afterChange(ctx, m, prev)
	b.editReply(i, fmt.Sprintf("Match `#%d` voided; ratings recalculated.", id))
}

// tick applies the 24 h / 7 day rules and the weekly leaderboard post.
func (b *Bot) tick() {
	b.mu.Lock()
	ctx, cancel := b.ctx()
	ms, err := b.store.OpenMatches(ctx)
	if err != nil {
		log.Printf("open matches: %v", err)
	}
	now := b.now()
	for _, m := range ms {
		prev := m.Report.State
		if m.Report.Tick(now) {
			if err := b.store.SaveReport(ctx, m); err != nil {
				log.Printf("save tick %d: %v", m.ID, err)
				continue
			}
			b.afterChange(ctx, m, prev)
		}
	}
	b.tournamentTick(ctx)
	cancel()
	b.mu.Unlock()
	b.weekly()
	b.seasonRollover()
}

func (b *Bot) weekly() {
	w := b.cfg.WeeklyPost
	if !w.Enabled {
		return
	}
	today, due := w.Due(b.now())
	if !due {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if last, _ := b.store.Meta(ctx, "weekly_last"); last == today {
		return
	}
	if err := b.store.SetMeta(ctx, "weekly_last", today); err != nil {
		return
	}
	for _, g := range b.guildList() {
		if g.LeaderboardChannel == "" {
			continue
		}
		text, err := b.boardTextScope(ctx, g.GuildID, g.EffectiveWeeklyScope(), 20)
		if err != nil {
			continue
		}
		if _, err := b.s.ChannelMessageSendComplex(g.LeaderboardChannel, &discordgo.MessageSend{Content: text, AllowedMentions: noMentions()}); err != nil {
			log.Printf("weekly post in %s: %v", g.GuildID, err)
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
		if err != nil {
			continue
		}
		switch st.State {
		case "pending":
			continue
		case "linked":
			b.event(ctx, EventLinkDone, 0, r.GuildID)
			if b.cfg.AnnounceLinks {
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
	rule := b.cfg.SeasonRule()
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

// syncRanks gives each linked member the role of their current rank (exactly one rank role).
func (b *Bot) syncRanks() {
	b.rankMu.Lock()
	defer b.rankMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids, err := b.linkedPlayers(ctx)
	if err != nil {
		return
	}
	season := b.cfg.SeasonRule().At(b.now())
	xps, err := b.seasonXPs(ctx, season, ids)
	if err != nil {
		log.Printf("season xp: %v", err)
		return
	}
	for _, g := range b.guildList() {
		roles, err := b.ensureRankRoles(ctx, g.GuildID)
		if err != nil {
			log.Printf("rank roles in %s: %v", g.GuildID, err)
			continue
		}
		for _, id := range ids {
			rank := RankFor(xps[id])
			if have, hs, known, _ := b.store.MemberRank(ctx, g.GuildID, id); known && have == rank && hs == season.N {
				continue
			}
			mem, err := b.s.GuildMember(g.GuildID, id)
			if err != nil {
				continue
			}
			b.applyRank(g.GuildID, mem, roles, rank)
			_ = b.store.SetMemberRank(ctx, g.GuildID, id, rank, season.N)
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

// applyRank: the member ends up with exactly the role of rank among the rank roles.
func (b *Bot) applyRank(guildID string, mem *discordgo.Member, roles map[int]string, rank int) {
	has := map[string]bool{}
	for _, r := range mem.Roles {
		has[r] = true
	}
	for r, rid := range roles {
		switch {
		case r == rank && !has[rid]:
			if err := b.s.GuildMemberRoleAdd(guildID, mem.User.ID, rid); err != nil {
				log.Printf("add rank role: %v", err)
			}
		case r != rank && has[rid]:
			if err := b.s.GuildMemberRoleRemove(guildID, mem.User.ID, rid); err != nil {
				log.Printf("remove rank role: %v", err)
			}
		}
	}
}

// seasonRollover: when a new season has started, store the ended season's final XP and ranks, post its top 10 in
// each leaderboard channel, and move every member to their new rank (Rank 1 at the start).
func (b *Bot) seasonRollover() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rule := b.cfg.SeasonRule()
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
	for _, g := range b.guildList() {
		names := map[string]string{}
		for _, r := range TopSeason(rs, 10) {
			names[r.DiscordID] = b.displayName(g.GuildID, r.DiscordID)
		}
		if _, err := b.s.ChannelMessageSendComplex(g.LeaderboardChannel, &discordgo.MessageSend{
			Content: SeasonEndText(ended.N, rs, names), AllowedMentions: noMentions(),
		}); err != nil {
			log.Printf("season post in %s: %v", g.GuildID, err)
		}
	}
	log.Printf("season %d ended, season %d started", ended.N, cur.N)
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
func (b *Bot) cmdCode(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	user := i.Member.User.ID
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.replyEphemeral(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	text, ok := CodeText(ps, optString(opts, "ign"))
	if !ok {
		b.replyEphemeral(i, text)
		return
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, AllowedMentions: noMentions()},
	}); err != nil {
		log.Printf("code reply: %v", err)
	}
}

// autocompleteCode offers the member's own in-game names for /code.
func (b *Bot) autocompleteCode(i *discordgo.InteractionCreate, typed string) {
	var choices []*discordgo.ApplicationCommandOptionChoice
	if i.Member != nil && i.Member.User != nil {
		ctx, cancel := b.ctx()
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

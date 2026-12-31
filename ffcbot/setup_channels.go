package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// /setup create_channels (batch 18, owner: "So I need to make each channel manually?"): one command creates every
// bot channel the server still lacks, with the right privacy, under one "FFC BOT" category (an existing category of
// that name is reused).
//   - Preview first: a private answer lists the settings that are NOT set and the channel each would get, with
//     Create and Cancel buttons that only the asking admin can press, for createChannelsTTL. Settings that are
//     already set are never touched; the plan is worked out again when Create is pressed.
//   - Public, read-only channels: @everyone keeps the server's view permission but can't send messages or start
//     threads; the bot can post. Mod-only channels: @everyone can't see them; the mod role and the bot can (admins
//     see them through their own permissions). Without a mod role only admins see them, and the preview says so.
//   - Every approved server gets the same full set (batch 21: all servers are equal; before, the panel, the status
//     embed and the mod dashboard were main-server only).
//   - Each new channel is then assigned through the same code /setup x:#channel runs (SetGuildChannels, the
//     panel, the live leaderboard, the status embed, the mod dashboard, the looking-for-battle board), and the
//     normal settings summary follows.
//   - The bot needs Manage Channels and Manage Roles, and every permission it sets in an overwrite (Discord refuses
//     an overwrite that grants or denies a permission the bot doesn't have). Anything missing: the answer names it
//     and nothing is created. A failure halfway stops there: what was created is assigned and listed, the rest
//     stays unset (no setting ever points at a channel that wasn't created).
//   - No pings, no DMs; one mod-log line.

const (
	createChannelsPrefix = "cch:"
	createChannelsTTL    = 15 * time.Minute
	// CreateCategoryName: the category the channels go in.
	CreateCategoryName = "FFC BOT"
)

// createSlot: a setting create_channels can fill.
type createSlot struct {
	Key     string // the /setup option
	Label   string // as the preview shows it
	Channel string // the channel created for it
	Share   string // a setting whose channel this one uses when that one is already set ("" = none)
	Mod     bool   // mod-only channel
}

// createSlots: every setting create_channels fills, in the order the channels are created. Batch 29 (owner: "I like
// all your suggestions"): three channels instead of nine:
//   - #start-here (public, read-only): the Get-started panel, with the live status line and a Leaderboard button
//     (the status embed and the live leaderboard are optional now and not created);
//   - #battles (public, read-only): battle reports, link announcements, the weekly leaderboard, highlights and season
//     recap, tournaments with their private set threads, and the looking-for-battle board (kept at the bottom);
//   - #mod (mods only): the mod queue (disputes), the mod log, and the mod dashboard (kept at the bottom).
//
// A setting that shares a channel uses the one already set for its group (Share).
var createSlots = []createSlot{
	{Key: "panel", Label: "Get-started panel with the live status", Channel: "start-here"},
	{Key: "battle_channel", Label: "battle reports", Channel: "battles"},
	{Key: "links_channel", Label: "link announcements", Channel: "battles", Share: "battle_channel"},
	{Key: "leaderboard_channel", Label: "weekly leaderboard, highlights and season recap", Channel: "battles", Share: "battle_channel"},
	{Key: "tournament_channel", Label: "tournaments and set threads", Channel: "battles", Share: "battle_channel"},
	{Key: "lfb_channel", Label: "looking-for-battle board", Channel: "battles", Share: "battle_channel"},
	{Key: "modqueue_channel", Label: "notes for mods", Channel: "mod", Mod: true},
	{Key: "log_channel", Label: "mod log", Channel: "mod", Mod: true, Share: "modqueue_channel"},
	{Key: "mod_dashboard", Label: "mod dashboard", Channel: "mod", Mod: true, Share: "modqueue_channel"},
}

func slotByKey(key string) createSlot {
	for _, s := range createSlots {
		if s.Key == key {
			return s
		}
	}
	return createSlot{}
}

// PlannedChannel: one channel to create and the settings it fills.
type PlannedChannel struct {
	Name string
	Mod  bool
	Keys []string
}

// ChannelAssign: a setting and its channel id.
type ChannelAssign struct {
	Key, ChannelID string
}

// ChannelPlan: what create_channels would do.
type ChannelPlan struct {
	Create []PlannedChannel // new channels, in creation order
	Reuse  []ChannelAssign  // unset settings that use a channel already set for another setting (Share)
	Kept   []ChannelAssign  // settings already set: left as they are
}

// Empty: nothing to create or assign.
func (p ChannelPlan) Empty() bool { return len(p.Create) == 0 && len(p.Reuse) == 0 }

// PlanChannels: the plan for a server. cur maps each setting to its channel id ("" = not set).
func PlanChannels(cur map[string]string) ChannelPlan {
	var p ChannelPlan
	idx := map[string]int{}
	for _, s := range createSlots {
		if id := cur[s.Key]; id != "" {
			p.Kept = append(p.Kept, ChannelAssign{s.Key, id})
			continue
		}
		if s.Share != "" && cur[s.Share] != "" {
			p.Reuse = append(p.Reuse, ChannelAssign{s.Key, cur[s.Share]})
			continue
		}
		k, ok := idx[s.Channel]
		if !ok {
			k = len(p.Create)
			idx[s.Channel] = k
			p.Create = append(p.Create, PlannedChannel{Name: s.Channel, Mod: s.Mod})
		}
		p.Create[k].Keys = append(p.Create[k].Keys, s.Key)
	}
	return p
}

// Permission bits of the channel overwrites.
const (
	// publicDeny: @everyone in a public read-only channel: no messages, no threads of their own.
	publicDeny = discordgo.PermissionSendMessages | discordgo.PermissionCreatePublicThreads | discordgo.PermissionCreatePrivateThreads
	// botAllow: the bot in every channel it creates.
	botAllow = discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks |
		discordgo.PermissionReadMessageHistory
	// botThreads: the bot in #tournaments (private set threads; public ones as the fallback).
	botThreads = discordgo.PermissionCreatePrivateThreads | discordgo.PermissionCreatePublicThreads | discordgo.PermissionSendMessagesInThreads
	// botOptional: given to the bot only when it has it in the server.
	botOptional = discordgo.PermissionManageMessages
	// modAllow: the mod role in a mod-only channel.
	modAllow = discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionReadMessageHistory
	// createNeeds: what creating channels with overwrites needs besides the overwrites' own bits.
	createNeeds = discordgo.PermissionManageChannels | discordgo.PermissionManageRoles
)

// ChannelOverwrites: the permission overwrites of a new channel. botPerms are the bot's server permissions (the
// optional bits are only added when it has them); lfbPings: the looking-for-battle board pings its opt-in role here.
func ChannelOverwrites(name string, mod bool, guildID, botID, modRole string, lfbPings bool, botPerms int64) []*discordgo.PermissionOverwrite {
	bot := int64(botAllow) | botOptional&effectivePerms(botPerms)
	if mod {
		out := []*discordgo.PermissionOverwrite{
			{ID: guildID, Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionViewChannel},
			{ID: botID, Type: discordgo.PermissionOverwriteTypeMember, Allow: bot},
		}
		if modRole != "" {
			out = append(out, &discordgo.PermissionOverwrite{ID: modRole, Type: discordgo.PermissionOverwriteTypeRole, Allow: modAllow})
		}
		return out
	}
	if name == "battles" { // batch 29: tournaments (set threads) and the looking-for-battle board live here
		bot |= botThreads | discordgo.PermissionManageThreads&effectivePerms(botPerms)
		if lfbPings {
			bot |= discordgo.PermissionMentionEveryone
		}
	}
	return []*discordgo.PermissionOverwrite{
		{ID: guildID, Type: discordgo.PermissionOverwriteTypeRole, Deny: publicDeny},
		{ID: botID, Type: discordgo.PermissionOverwriteTypeMember, Allow: bot},
	}
}

// effectivePerms: Administrator means every permission (discordgo's PermissionAll lacks the thread bits).
func effectivePerms(p int64) int64 {
	if p&discordgo.PermissionAdministrator != 0 {
		return ^int64(0)
	}
	return p
}

// permNames: the names Discord shows in the role settings, in the order a missing list is written.
var permNames = []struct {
	Bit  int64
	Name string
}{
	{discordgo.PermissionManageChannels, "Manage Channels"},
	{discordgo.PermissionManageRoles, "Manage Roles"},
	{discordgo.PermissionViewChannel, "View Channels"},
	{discordgo.PermissionSendMessages, "Send Messages"},
	{discordgo.PermissionEmbedLinks, "Embed Links"},
	{discordgo.PermissionReadMessageHistory, "Read Message History"},
	{discordgo.PermissionCreatePublicThreads, "Create Public Threads"},
	{discordgo.PermissionCreatePrivateThreads, "Create Private Threads"},
	{discordgo.PermissionSendMessagesInThreads, "Send Messages in Threads"},
	{discordgo.PermissionMentionEveryone, "Mention @everyone, @here, and All Roles"},
	{discordgo.PermissionManageMessages, "Manage Messages"},
	{discordgo.PermissionManageThreads, "Manage Threads"},
}

// MissingCreatePerms: the permissions the bot lacks to carry out the plan (Discord's names; nil = none).
func MissingCreatePerms(p ChannelPlan, botPerms int64, guildID, botID, modRole string, lfbPings bool) []string {
	have := effectivePerms(botPerms)
	need := int64(createNeeds)
	for _, c := range p.Create {
		for _, o := range ChannelOverwrites(c.Name, c.Mod, guildID, botID, modRole, lfbPings, botPerms) {
			need |= o.Allow | o.Deny
		}
	}
	var out []string
	for _, n := range permNames {
		if need&n.Bit != 0 && have&n.Bit == 0 {
			out = append(out, n.Name)
		}
	}
	return out
}

// MissingPermsText: the refusal when the bot lacks permissions.
func MissingPermsText(missing []string) string {
	return "I can't create the channels yet: give my role **" + strings.Join(missing, "**, **") + "** in Server Settings > Roles, " +
		"then run `/mod setup create_channels` again. Nothing was created."
}

// ---------------------------------------------------------------- the current state and the preview

// createState: a server's current value of every create_channels setting ("" = not set).
func (b *Bot) createState(ctx context.Context, g *GuildConfig) map[string]string {
	cur := map[string]string{
		"links_channel": g.LinksChannel, "battle_channel": g.BattleChannel, "leaderboard_channel": g.LeaderboardChannel,
		"tournament_channel": g.TournamentChannel, "modqueue_channel": g.ModQueueChannel, "log_channel": g.LogChannel,
	}
	cur["status_channel"], _ = b.statusKV().Meta(ctx, "status_channel:"+g.GuildID)
	if kv := b.uxKV(); kv != nil {
		cur["panel"], _ = kv.Meta(ctx, metaPanelChannel+g.GuildID)
		cur["leaderboard_live"], _ = kv.Meta(ctx, metaLiveChannel+g.GuildID)
	}
	cur["mod_dashboard"], _ = b.store.Meta(ctx, "dashboard_channel:"+g.GuildID)
	cur["lfb_channel"], _ = b.store.Meta(ctx, "lfb_channel:"+g.GuildID)
	return cur
}

func slotLabels(keys []string) string {
	var out []string
	for _, k := range keys {
		out = append(out, slotByKey(k).Label)
	}
	return strings.Join(out, ", ")
}

// CreatePreviewText: the private preview. categoryExists: a category named CreateCategoryName is already there.
func CreatePreviewText(p ChannelPlan, modRole string, categoryExists, lfbPings bool) string {
	var sb strings.Builder
	if len(p.Create) == 0 {
		sb.WriteString("**Use the channels you have for these settings?**\n")
	} else {
		var names []string
		for _, c := range p.Create {
			names = append(names, "#"+c.Name)
		}
		fmt.Fprintf(&sb, "**Create %s?**\n", strings.Join(names, ", "))
	}
	where := "a new category **" + CreateCategoryName + "**"
	if categoryExists {
		where = "the existing category **" + CreateCategoryName + "**"
	}
	if len(p.Create) > 0 {
		fmt.Fprintf(&sb, "They go in %s.\n", where)
	}
	var pub, mod []PlannedChannel
	for _, c := range p.Create {
		if c.Mod {
			mod = append(mod, c)
		} else {
			pub = append(pub, c)
		}
	}
	if len(pub) > 0 {
		sb.WriteString("**Public, read-only** (members can read and use the buttons; only the bot posts):\n")
		for _, c := range pub {
			extra := ""
			if c.Name == "battles" {
				extra = " · I can open private set threads here"
				if lfbPings {
					extra += " and ping the role of players who turned **Battle pings** on"
				}
			}
			fmt.Fprintf(&sb, "• #%s: %s%s\n", c.Name, slotLabels(c.Keys), extra)
		}
	}
	if len(mod) > 0 {
		who := "<@&" + modRole + ">, the bot and admins"
		if modRole == "" {
			who = "only admins (Administrator) and the bot"
		}
		fmt.Fprintf(&sb, "**Mods only** (@everyone can't see them; %s can):\n", who)
		for _, c := range mod {
			fmt.Fprintf(&sb, "• #%s: %s\n", c.Name, slotLabels(c.Keys))
		}
		if modRole == "" {
			sb.WriteString("No mod role is set, so only admins will see them. " + adminWho + " can set it first (`/admin mod-role`).\n")
		}
	}
	for _, r := range p.Reuse {
		fmt.Fprintf(&sb, "• %s: uses the existing <#%s> (no new channel)\n", slotByKey(r.Key).Label, r.ChannelID)
	}
	if len(p.Kept) > 0 {
		var kept []string
		for _, k := range p.Kept {
			kept = append(kept, fmt.Sprintf("%s <#%s>", slotByKey(k.Key).Label, k.ChannelID))
		}
		sb.WriteString("Already set, left as they are: " + strings.Join(kept, ", ") + "\n")
	}
	fmt.Fprintf(&sb, "Select **%s** within %d minutes. Nobody is pinged.", createLabel(p), int(createChannelsTTL/time.Minute))
	return sb.String()
}

// createLabel: the preview's button.
func createLabel(p ChannelPlan) string {
	if len(p.Create) == 0 {
		return "Set up"
	}
	return "Create"
}

// ---------------------------------------------------------------- the command and the buttons

// createBusy: servers with a create_channels run in progress (a double press creates nothing twice).
var createBusy sync.Map

// botUserID: the bot's own user id (the gateway's, else the application id, which is the same for a bot).
func (b *Bot) botUserID(i *discordgo.InteractionCreate) string {
	if b.s != nil && b.s.State != nil && b.s.State.User != nil && b.s.State.User.ID != "" {
		return b.s.State.User.ID
	}
	if id := b.cfg().AppID; id != "" {
		return id
	}
	if i == nil {
		return ""
	}
	return i.AppID
}

// botGuildPerms: the bot's server-level permissions (@everyone plus its roles).
func (b *Bot) botGuildPerms(guildID, botID string) (int64, error) {
	mem, err := b.s.GuildMember(guildID, botID)
	if err != nil {
		return 0, err
	}
	roles, err := b.s.GuildRoles(guildID)
	if err != nil {
		return 0, err
	}
	mine := map[string]bool{guildID: true}
	for _, r := range mem.Roles {
		mine[r] = true
	}
	var p int64
	for _, r := range roles {
		if mine[r.ID] {
			p |= r.Permissions
		}
	}
	return p, nil
}

// findCategory: the id of an existing category named CreateCategoryName ("" = none).
func (b *Bot) findCategory(guildID string) (string, error) {
	chs, err := b.s.GuildChannels(guildID)
	if err != nil {
		return "", err
	}
	for _, c := range chs {
		if c.Type == discordgo.ChannelTypeGuildCategory && strings.EqualFold(strings.TrimSpace(c.Name), CreateCategoryName) {
			return c.ID, nil
		}
	}
	return "", nil
}

// createPrep: the plan and the checks shared by the preview and the Create button. text != "" = refused (say it).
func (b *Bot) createPrep(i *discordgo.InteractionCreate, g *GuildConfig) (p ChannelPlan, botID string, botPerms int64, category string, text string) {
	ctx, cancel := b.ctx()
	defer cancel()
	cur := b.createState(ctx, g)
	if v := b.viewServer(g.GuildID, b.botUserID(i)); v != nil {
		cur, _ = v.withoutDeleted(cur) // a deleted channel is made again
	}
	p = PlanChannels(cur)
	if p.Empty() {
		return p, "", 0, "", "Every FFC BOT channel this server uses is already set; nothing to create.\n\n" + b.setupSummary(g)
	}
	botID = b.botUserID(i)
	perms, err := b.botGuildPerms(g.GuildID, botID)
	if err != nil {
		log.Printf("create channels %s: permissions: %v", g.GuildID, err)
		return p, "", 0, "", "I couldn't check my permissions in this server. Try again in a minute. Nothing was created."
	}
	if len(p.Create) > 0 {
		if missing := MissingCreatePerms(p, perms, g.GuildID, botID, g.ModRole, b.cfg().LFBPings(g)); len(missing) > 0 {
			return p, "", 0, "", MissingPermsText(missing)
		}
		if category, err = b.findCategory(g.GuildID); err != nil {
			log.Printf("create channels %s: channels: %v", g.GuildID, err)
			return p, "", 0, "", "I couldn't read this server's channels. Try again in a minute. Nothing was created."
		}
	}
	return p, botID, perms, category, ""
}

// cmdCreateChannels: /setup create_channels:True (the mod check already done): the preview.
func (b *Bot) cmdCreateChannels(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	p, _, _, category, text := b.createPrep(i, g)
	if text != "" {
		b.editReply(i, truncRunes(text, 1990))
		return
	}
	preview := CreatePreviewText(p, g.ModRole, category != "", b.cfg().LFBPings(g))
	stamp := strconv.FormatInt(b.now().Unix(), 10)
	id := func(what string) string { return createChannelsPrefix + what + ":" + i.Member.User.ID + ":" + stamp }
	b.editReplyComps(i, truncRunes(preview, 1990),
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: createLabel(p), Style: discordgo.SuccessButton, CustomID: id("go")},
			discordgo.Button{Label: "Cancel", Style: discordgo.SecondaryButton, CustomID: id("no")},
		}}})
}

// onCreateChannelsButton: "cch:<go|no>:<admin>:<unix>".
func (b *Bot) onCreateChannelsButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	parts := strings.Split(strings.TrimPrefix(customID, createChannelsPrefix), ":")
	if len(parts) != 3 || (parts[0] != "go" && parts[0] != "no") {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	at, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if !b.requireBotMod(i, g) { // batch 54: every mod (was /admin, admin43.go)
		return
	}
	if parts[1] != i.Member.User.ID {
		b.replyEphemeral(i, "That button isn't yours.")
		return
	}
	b.ackUpdate(i)
	if parts[0] == "no" {
		b.replaceComponentMessage(i, "Cancelled. Nothing was created.")
		return
	}
	if b.now().Sub(time.Unix(at, 0)) > createChannelsTTL {
		b.replaceComponentMessage(i, "This preview has expired. Run `/mod setup create_channels` again. Nothing was created.")
		return
	}
	if _, busy := createBusy.LoadOrStore(g.GuildID, true); busy {
		b.replaceComponentMessage(i, "The channels are already being created. Nothing more was created.")
		return
	}
	defer createBusy.Delete(g.GuildID)
	b.replaceComponentMessage(i, truncRunes(b.createChannels(i, g), 1990))
}

// createChannels does the work after Create: checks again, creates, assigns, logs. Returns the answer.
func (b *Bot) createChannels(i *discordgo.InteractionCreate, g *GuildConfig) string {
	p, botID, perms, category, text := b.createPrep(i, g)
	if text != "" {
		return text
	}
	lfbPings := b.cfg().LFBPings(g)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	newCategory := false
	if len(p.Create) > 0 && category == "" {
		c, err := b.s.GuildChannelCreateComplex(g.GuildID, discordgo.GuildChannelCreateData{Name: CreateCategoryName, Type: discordgo.ChannelTypeGuildCategory})
		if err != nil {
			log.Printf("create channels %s: category: %v", g.GuildID, err)
			return "Discord refused to create the **" + CreateCategoryName + "** category (" + discordReason(err) + "). Nothing was created."
		}
		category, newCategory = c.ID, true
	}
	assign := map[string]string{}
	var created []string // "<#id> (labels)"
	var failed []string  // "#name (labels)"
	var failReason string
	for k, c := range p.Create {
		ch, err := b.s.GuildChannelCreateComplex(g.GuildID, discordgo.GuildChannelCreateData{Name: c.Name, Type: discordgo.ChannelTypeGuildText,
			ParentID: category, PermissionOverwrites: ChannelOverwrites(c.Name, c.Mod, g.GuildID, botID, g.ModRole, lfbPings, perms)})
		if err != nil || ch == nil || ch.ID == "" {
			log.Printf("create channels %s: #%s: %v", g.GuildID, c.Name, err)
			failReason = discordReason(err)
			for _, rest := range p.Create[k:] {
				failed = append(failed, "#"+rest.Name+" ("+slotLabels(rest.Keys)+")")
			}
			break
		}
		for _, key := range c.Keys {
			assign[key] = ch.ID
		}
		created = append(created, "<#"+ch.ID+"> ("+slotLabels(c.Keys)+")")
	}
	if len(created) == 0 && newCategory {
		if _, err := b.s.ChannelDelete(category); err != nil { // nothing inside it: don't leave an empty category
			log.Printf("create channels %s: remove empty category: %v", g.GuildID, err)
		}
	}
	for _, r := range p.Reuse {
		if _, ok := assign[r.Key]; !ok {
			assign[r.Key] = r.ChannelID
		}
	}
	notSet, lfbLine := b.assignCreated(ctx, i, g, assign)
	cg := b.guild(g.GuildID) // Batch 52 (bot audit UX-16): nil when a config reload dropped the server
	if cg == nil {
		return notApprovedText
	}
	cur := *cg

	var out []string
	if len(created) > 0 {
		out = append(out, fmt.Sprintf("Created %s in **%s**: %s", plural(len(created), "channel", "channels"), CreateCategoryName, strings.Join(created, ", ")))
	}
	for _, r := range p.Reuse {
		if notSet[r.Key] == "" {
			out = append(out, fmt.Sprintf("%s: <#%s>", slotByKey(r.Key).Label, r.ChannelID))
		}
	}
	if len(failed) > 0 {
		out = append(out, "Not created (Discord said: "+failReason+"): "+strings.Join(failed, ", ")+
			". Their settings stay unset; run `/mod setup create_channels` again to create the rest.")
	}
	var bad []string
	for _, s := range createSlots {
		if why := notSet[s.Key]; why != "" {
			bad = append(bad, s.Label+": "+why)
		}
	}
	if len(bad) > 0 {
		out = append(out, "Created but not set up (set them with `/mod setup channels` or remove the channels): "+strings.Join(bad, "; "))
	}
	logLine := mention(i.Member.User.ID) + " ran /mod setup create_channels"
	if len(created) > 0 {
		logLine += ": created " + strings.Join(created, ", ")
	}
	if len(failed) > 0 {
		logLine += "; not created: " + strings.Join(failed, ", ")
	}
	b.modAct(ctx, false, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActSetup}, logLine+".") // batch 54: a mod action (batch 43: the journal)
	log.Printf("create channels in %s by %s: %d created, %d failed", g.GuildID, i.Member.User.ID, len(created), len(failed))
	summary := b.setupSummary(&cur)
	if lfbLine != "" {
		summary = strings.Replace(summary, b.boardSetupLine(&cur), "\n"+lfbLine, 1)
	}
	return strings.Join(out, "\n") + "\n\n" + summary
}

// assignCreated sets each setting to its channel through the same code /setup x:#channel runs. Returns the settings
// that couldn't be set, with why, and the looking-for-battle board's /setup line ("" = not set here).
func (b *Bot) assignCreated(ctx context.Context, i *discordgo.InteractionCreate, g *GuildConfig, assign map[string]string) (map[string]string, string) {
	lfbLine := ""
	bad := map[string]string{}
	set := GuildSettings{GuildID: g.GuildID, LinksChannel: assign["links_channel"], BattleChannel: assign["battle_channel"],
		LeaderboardChannel: assign["leaderboard_channel"], TournamentChannel: assign["tournament_channel"],
		ModQueueChannel: assign["modqueue_channel"], LogChannel: assign["log_channel"]}
	if set != (GuildSettings{GuildID: g.GuildID}) {
		if err := b.store.SetGuildChannels(ctx, set, i.Member.User.ID); err != nil {
			log.Printf("create channels %s: save: %v", g.GuildID, err)
			for _, k := range []string{"links_channel", "battle_channel", "leaderboard_channel", "tournament_channel", "modqueue_channel", "log_channel"} {
				if assign[k] != "" {
					bad[k] = "couldn't save it"
				}
			}
		}
		b.reloadGuilds(ctx)
	}
	cur := *g
	if cg := b.guild(g.GuildID); cg != nil { // Batch 52 (bot audit UX-16): nil when a config reload dropped the server
		cur = *cg
	}
	try := func(key string, f func(ch string) string) {
		if ch := assign[key]; ch != "" {
			if msg := f(ch); msg != "" {
				bad[key] = strings.TrimSuffix(msg, ".")
			}
		}
	}
	try("panel", func(ch string) string { return b.setupPanel(&cur, ch) })
	try("mod_dashboard", func(ch string) string { return b.setupDashboard(&cur, ch) })
	try("lfb_channel", func(ch string) string {
		line := b.setup17b(i, &cur, []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "lfb_channel", Type: discordgo.ApplicationCommandOptionChannel, Value: ch}})
		if strings.Contains(line, "couldn't save") {
			return line
		}
		lfbLine = strings.TrimPrefix(line, "\n")
		return ""
	})
	return bad, lfbLine
}

// consolidatePrefix: the buttons of /mod setup consolidate, gone since batch 198 (it moved a server from nine channels to three).
const consolidatePrefix = "ccx:"

func (b *Bot) onConsolidateButton(i *discordgo.InteractionCreate, _ *GuildConfig, _ string) {
	b.replyEphemeral(i, StaleButtonText)
}

package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// /mod setup consolidate (batch 29; batch 54: /mod again, owner: "I like all your suggestions, but keep code and tierlist"): a server set
// up with the old nine channels moves to the three of the new layout (setup_channels.go createSlots):
//   - Preview first (private, Move / Cancel for the asking admin, createChannelsTTL): which settings move where.
//   - Move: the channels #start-here, #battles and #mod in the "FFC BOT" category are reused when they exist, else
//     created with the same permissions as /mod setup create_channels; every setting is pointed at them (overwriting
//     the old values); the Get-started panel, the looking-for-battle board and the mod dashboard are posted there
//     (their old copies removed); the separate status embed and the live leaderboard are turned off (the panel shows
//     the status and has a Leaderboard button). The answer lists the old channels the admin can now delete: the
//     bot never deletes a channel. One mod-log line. No pings, no DMs.

const consolidatePrefix = "ccx:"

// consolidateTargets: setting -> the channel of the new layout it moves to.
func consolidateTargets() map[string]string {
	out := map[string]string{}
	for _, s := range createSlots {
		out[s.Key] = s.Channel
	}
	return out
}

// ConsolidatePreviewText: what Move will do. cur = the current settings (createState, plus status_channel and
// leaderboard_live).
func ConsolidatePreviewText(cur map[string]string) string {
	lines := []string{
		"**Move this server to 3 channels?**",
		"• **#start-here**: the Get-started panel with the live status",
		"• **#battles**: battle reports, link announcements, leaderboard posts, tournaments and set threads, the Looking for a battle board",
		"• **#mod**: notes for mods, the mod log, the Mod dashboard",
		"I reuse #start-here, #battles and #mod in **" + CreateCategoryName + "** if they exist, else I create them. Every setting then points there, " +
			"and the panel, the board and the dashboard are posted again there. The separate server status message and the live leaderboard are turned off." +
			" Channels you chose yourself are replaced too, and it can't be undone.",
	}
	if old := oldChannels(cur, nil); len(old) > 0 {
		lines = append(lines, "Afterwards you can delete the old channels ("+channelList(old)+"). I never delete channels.")
	}
	lines = append(lines, fmt.Sprintf("Select **Move** within %d minutes. Nobody is pinged.", int(createChannelsTTL/time.Minute)))
	return strings.Join(lines, "\n")
}

// oldChannels: the channels the current settings use that the new layout doesn't (sorted, no duplicates).
func oldChannels(cur map[string]string, keep map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range cur {
		if id != "" && !seen[id] && !keep[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func channelList(ids []string) string {
	var out []string
	for _, id := range ids {
		out = append(out, "<#"+id+">")
	}
	return strings.Join(out, ", ")
}

// consolidateState: createState plus the optional status embed and live leaderboard channels.
func (b *Bot) consolidateState(ctx context.Context, g *GuildConfig) map[string]string {
	cur := b.createState(ctx, g)
	if cur["status_channel"] == "" {
		delete(cur, "status_channel")
	}
	if cur["leaderboard_live"] == "" {
		delete(cur, "leaderboard_live")
	}
	return cur
}

// cmdConsolidate: /mod setup consolidate (the mod check already done): the preview.
func (b *Bot) cmdConsolidate(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true) // Batch 52 (bot audit UX-5): about 8 meta reads come before the preview
	ctx, cancel := b.ctx()
	defer cancel()
	text := ConsolidatePreviewText(b.consolidateState(ctx, g))
	stamp := strconv.FormatInt(b.now().Unix(), 10)
	id := func(what string) string { return consolidatePrefix + what + ":" + i.Member.User.ID + ":" + stamp }
	b.editReplyComps(i, truncRunes(text, 1990), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Move", Style: discordgo.SuccessButton, CustomID: id("go")},
		discordgo.Button{Label: "Cancel", Style: discordgo.SecondaryButton, CustomID: id("no")},
	}}})
}

// onConsolidateButton: "ccx:<go|no>:<admin>:<unix>".
func (b *Bot) onConsolidateButton(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	parts := strings.Split(strings.TrimPrefix(customID, consolidatePrefix), ":")
	if len(parts) != 3 || (parts[0] != "go" && parts[0] != "no") {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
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
		b.replaceComponentMessage(i, "Cancelled. Nothing was changed.")
		return
	}
	if b.now().Sub(time.Unix(at, 0)) > createChannelsTTL {
		b.replaceComponentMessage(i, "This preview has expired. Run `/mod setup consolidate` again. Nothing was changed.")
		return
	}
	if _, busy := createBusy.LoadOrStore(g.GuildID, true); busy {
		b.replaceComponentMessage(i, "The channels are already being set up. Nothing more was changed.")
		return
	}
	defer createBusy.Delete(g.GuildID)
	b.replaceComponentMessage(i, truncRunes(b.consolidate(i, g), 1990))
}

// layoutChannels: #start-here, #battles and #mod: reused from the FFC BOT category when they exist, else created.
// Returns name -> id, or a refusal text.
func (b *Bot) layoutChannels(i *discordgo.InteractionCreate, g *GuildConfig) (map[string]string, string) {
	botID := b.botUserID(i)
	perms, err := b.botGuildPerms(g.GuildID, botID)
	if err != nil {
		log.Printf("consolidate %s: permissions: %v", g.GuildID, err)
		return nil, "I couldn't check my permissions in this server. Try again in a minute. Nothing was changed."
	}
	chs, err := b.s.GuildChannels(g.GuildID)
	if err != nil {
		log.Printf("consolidate %s: channels: %v", g.GuildID, err)
		return nil, "I couldn't read this server's channels. Try again in a minute. Nothing was changed."
	}
	category := ""
	for _, c := range chs {
		if c.Type == discordgo.ChannelTypeGuildCategory && strings.EqualFold(strings.TrimSpace(c.Name), CreateCategoryName) {
			category = c.ID
		}
	}
	have := map[string]string{}
	if category != "" {
		for _, c := range chs {
			if c.Type == discordgo.ChannelTypeGuildText && c.ParentID == category {
				have[strings.ToLower(c.Name)] = c.ID
				// Batch 52 (bot audit UX-11): a #mod that is reused must be private (disputes and restore
				// requests go there).
				if strings.EqualFold(c.Name, "mod") && !hiddenFromEveryone(c, g.GuildID) {
					return nil, "#mod in the **" + CreateCategoryName + "** category can be seen by everyone. Make it private " +
						"(or rename it) and run this again. Nothing was changed."
				}
			}
		}
	}
	var plan ChannelPlan
	for _, name := range []string{"start-here", "battles", "mod"} {
		if have[name] == "" {
			plan.Create = append(plan.Create, PlannedChannel{Name: name, Mod: name == "mod"})
		}
	}
	lfbPings := b.cfg().LFBPings(g)
	if missing := MissingCreatePerms(plan, perms, g.GuildID, botID, g.ModRole, lfbPings); len(plan.Create) > 0 && len(missing) > 0 {
		return nil, MissingPermsText(missing)
	}
	if len(plan.Create) > 0 && category == "" {
		c, err := b.s.GuildChannelCreateComplex(g.GuildID, discordgo.GuildChannelCreateData{Name: CreateCategoryName, Type: discordgo.ChannelTypeGuildCategory})
		if err != nil {
			log.Printf("consolidate %s: category: %v", g.GuildID, err)
			return nil, "Discord refused to create the **" + CreateCategoryName + "** category (" + discordReason(err) + "). Nothing was changed."
		}
		category = c.ID
	}
	for _, c := range plan.Create {
		ch, err := b.s.GuildChannelCreateComplex(g.GuildID, discordgo.GuildChannelCreateData{Name: c.Name, Type: discordgo.ChannelTypeGuildText,
			ParentID: category, PermissionOverwrites: ChannelOverwrites(c.Name, c.Mod, g.GuildID, botID, g.ModRole, lfbPings, perms)})
		if err != nil || ch == nil || ch.ID == "" {
			log.Printf("consolidate %s: #%s: %v", g.GuildID, c.Name, err)
			return nil, "Discord refused to create #" + c.Name + " (" + discordReason(err) + "). No setting was changed; run it again."
		}
		have[c.Name] = ch.ID
	}
	return map[string]string{"start-here": have["start-here"], "battles": have["battles"], "mod": have["mod"]}, ""
}

// consolidate does the work after Move. Returns the answer.
func (b *Bot) consolidate(i *discordgo.InteractionCreate, g *GuildConfig) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	before := b.consolidateState(ctx, g)
	ids, refusal := b.layoutChannels(i, g)
	if refusal != "" {
		return refusal
	}
	assign := map[string]string{}
	for key, name := range consolidateTargets() {
		assign[key] = ids[name]
	}
	notSet := b.repointAll(ctx, i, g, assign)
	b.turnOffStatusAndLive(ctx, g)
	keep := map[string]bool{ids["start-here"]: true, ids["battles"]: true, ids["mod"]: true}
	old := oldChannels(before, keep)
	cg := b.guild(g.GuildID) // Batch 52 (bot audit UX-16): nil when a config reload dropped the server
	if cg == nil {
		return notApprovedText
	}
	cur := *cg
	out := []string{fmt.Sprintf("Moved. #start-here <#%s>, #battles <#%s>, #mod <#%s>.", ids["start-here"], ids["battles"], ids["mod"])}
	var bad []string
	for _, s := range createSlots {
		if why := notSet[s.Key]; why != "" {
			bad = append(bad, s.Label+": "+why)
		}
	}
	if len(bad) > 0 {
		out = append(out, "Not moved (set them with `/mod setup channels`): "+strings.Join(bad, "; "))
	}
	if len(old) > 0 {
		out = append(out, "You can delete the old channels now: "+channelList(old)+". I never delete channels.")
	}
	b.modAct(ctx, false, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActSetup}, mention(i.Member.User.ID)+" ran /mod setup consolidate: the bot now uses "+ // batch 54: a mod action
		fmt.Sprintf("<#%s>, <#%s> and <#%s>.", ids["start-here"], ids["battles"], ids["mod"]))
	log.Printf("consolidate in %s by %s: %d old channel(s) listed", g.GuildID, i.Member.User.ID, len(old))
	return strings.Join(out, "\n") + "\n\n" + b.setupSummary(&cur)
}

// repointAll: every setting to its new channel, overwriting the old value (the database settings in one save, then
// the panel, the board and the dashboard through their setup code, which removes the old copies).
func (b *Bot) repointAll(ctx context.Context, i *discordgo.InteractionCreate, g *GuildConfig, assign map[string]string) map[string]string {
	bad := map[string]string{}
	set := GuildSettings{GuildID: g.GuildID, LinksChannel: assign["links_channel"], BattleChannel: assign["battle_channel"],
		LeaderboardChannel: assign["leaderboard_channel"], TournamentChannel: assign["tournament_channel"],
		ModQueueChannel: assign["modqueue_channel"], LogChannel: assign["log_channel"]}
	if err := b.store.SetGuildChannels(ctx, set, i.Member.User.ID); err != nil {
		log.Printf("consolidate %s: save: %v", g.GuildID, err)
		for _, k := range []string{"links_channel", "battle_channel", "leaderboard_channel", "tournament_channel", "modqueue_channel", "log_channel"} {
			bad[k] = "couldn't save it"
		}
	}
	b.reloadGuilds(ctx)
	cur := *g
	if cg := b.guild(g.GuildID); cg != nil { // Batch 52 (bot audit UX-16): nil when a config reload dropped the server
		cur = *cg
	}
	try := func(key string, f func(ch string) string) {
		if msg := f(assign[key]); msg != "" {
			bad[key] = strings.TrimSuffix(msg, ".")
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
		return ""
	})
	return bad
}

// turnOffStatusAndLive: the separate status embed and the live leaderboard off (their messages removed, best
// effort): the panel shows the status and opens the leaderboard.
func (b *Bot) turnOffStatusAndLive(ctx context.Context, g *GuildConfig) {
	if b.status.meta != nil || b.store != nil {
		kv := b.statusKV()
		b.status.mu.Lock()
		ch, _ := kv.Meta(ctx, "status_channel:"+g.GuildID)
		msg, _ := kv.Meta(ctx, "status_msg:"+g.GuildID)
		if ch != "" {
			if msg != "" {
				_ = b.s.ChannelMessageDelete(ch, msg)
			}
			_ = kv.SetMeta(ctx, "status_channel:"+g.GuildID, "")
			_ = kv.SetMeta(ctx, "status_msg:"+g.GuildID, "")
		}
		delete(b.status.embed, g.GuildID)
		b.status.mu.Unlock()
	}
	if kv := b.uxKV(); kv != nil {
		ch, _ := kv.Meta(ctx, metaLiveChannel+g.GuildID)
		msg, _ := kv.Meta(ctx, metaLiveMsg+g.GuildID)
		if ch != "" {
			if msg != "" {
				_ = b.s.ChannelMessageDelete(ch, msg)
			}
			_ = kv.SetMeta(ctx, metaLiveChannel+g.GuildID, "")
			_ = kv.SetMeta(ctx, metaLiveMsg+g.GuildID, "")
		}
	}
}

// hiddenFromEveryone: channel c denies View Channel to @everyone (the role with the server's id). Batch 52 (bot
// audit UX-11).
func hiddenFromEveryone(c *discordgo.Channel, guildID string) bool {
	for _, o := range c.PermissionOverwrites {
		if o.Type == discordgo.PermissionOverwriteTypeRole && o.ID == guildID && o.Deny&discordgo.PermissionViewChannel != 0 {
			return true
		}
	}
	return false
}

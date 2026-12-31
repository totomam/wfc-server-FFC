package main

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/bwmarrin/discordgo"
)

// Setting a server up with buttons (batch 198): Set up channels / Create channels open the create_channels preview from the
// hello after joining, /help, the Mod tools page and the setup answer. Every press is checked for mods (onB57Component).

// setupButton opens the create_channels preview ("x57:go:create").
func setupButton(text string) discordgo.MessageComponent {
	return discordgo.Button{Label: text, Style: discordgo.PrimaryButton, CustomID: b57Prefix + "go:create"}
}

func setupRow(text string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{setupButton(text)}}}
}

// NoTournamentChannelText: a tournament started where the bot has no channel for it, with CreateChannelsLabel under it.
const NoTournamentChannelText = "This server has no tournament channel yet."

// TournamentsOffText: a tournament started where they are turned off.
const TournamentsOffText = "Tournaments are turned off in this server. Turn them on again with `/mod setup channels tournament_channel:`."

// noTournaments: why g can't have a tournament now, with its button ("" = it can).
func noTournaments(g *GuildConfig) (string, []discordgo.MessageComponent) {
	switch {
	case g.TournamentsOff:
		return TournamentsOffText, nil
	case g.TournamentChannel == "" && g.BattleChannel == "":
		return NoTournamentChannelText, setupRow(CreateChannelsLabel)
	}
	return "", nil
}

// CreateChannelsLabel: the button where nothing is set yet.
const CreateChannelsLabel = "Create channels"

// ---------------------------------------------------------------- the hello after joining

// HelloText: the one post in a server the bot has just joined.
const HelloText = "FFC BOT is ready. An Administrator can set it up here."

const metaHello = "hello:" // + guild id: said, or not needed

var helloRunning sync.Map

// hello posts HelloText with Set up channels in a server's system channel: once per server ever (the mark is saved first), and
// never where something is set already. Discord sends the join event again at every start.
func (b *Bot) hello(guildID, systemChannel string) {
	g := b.guild(guildID)
	if g == nil || b.store == nil {
		return
	}
	if _, busy := helloRunning.LoadOrStore(guildID, true); busy {
		return
	}
	defer helloRunning.Delete(guildID)
	ctx, cancel := b.ctx()
	defer cancel()
	if v, err := b.store.Meta(ctx, metaHello+guildID); err != nil || v != "" {
		return
	}
	all, err := b.store.AllGuildSettings(ctx) // read here: what the bot holds may be from a failed read
	if err != nil {
		return
	}
	merged := Merge(*g, all[guildID])
	set := false
	for _, ch := range b.createState(ctx, &merged) {
		set = set || ch != ""
	}
	if ctx.Err() != nil || !set && systemChannel == "" {
		return
	}
	mark := "said"
	if set {
		mark = "set up already"
	}
	if err := b.store.SetMeta(ctx, metaHello+guildID, mark); err != nil || set {
		return
	}
	if _, err := b.postMessage(systemChannel, &discordgo.MessageSend{Content: HelloText, Components: setupRow("Set up channels"), AllowedMentions: noMentions()}); err != nil {
		log.Printf("hello in %s: %v", guildID, err)
	}
}

// ---------------------------------------------------------------- what is set

// setupNames: the settings in the order the summary names them.
var setupNames = []struct{ Key, Name string }{
	{"panel", "Get started panel"}, {"battle_channel", "match posts"}, {"links_channel", "link posts"}, {"leaderboard_channel", "Monday leaderboard"},
	{"tournament_channel", "tournaments"}, {"lfb_channel", "Looking for a battle board"}, {"leaderboard_live", "live leaderboard"},
	{"status_channel", "server status message"}, {"status_channel_name", "online count as its name"},
	{"modqueue_channel", "notes for mods"}, {"log_channel", "mod log"}, {"mod_dashboard", "Mod dashboard"},
}

func setupLabel(key string) string {
	for _, s := range setupNames {
		if s.Key == key {
			return s.Name
		}
	}
	return key
}

// SetupText: the server's settings, a line per channel. cur: setting -> channel id (offValue = turned off).
func SetupText(g GuildConfig, cur map[string]string) string {
	lines := []string{"**FFC BOT settings for this server**"}
	var order, unset, off []string
	in := map[string][]string{}
	for _, s := range setupNames {
		id := cur[s.Key]
		if id == offValue {
			off = append(off, s.Name)
			continue
		}
		if id == "" {
			if slotByKey(s.Key).Key != "" { // the others are extras
				unset = append(unset, s.Name)
			}
			continue
		}
		if in[id] == nil {
			order = append(order, id)
		}
		in[id] = append(in[id], s.Name)
	}
	for _, id := range order {
		lines = append(lines, "<#"+id+">: "+strings.Join(in[id], ", "))
	}
	if roles := g.AllModRoles(); len(roles) > 0 {
		lines = append(lines, map[bool]string{true: "Mod role: ", false: "Mod roles: "}[len(roles) == 1]+roleMentions(roles, "and"))
	}
	if g.EffectiveWeeklyScope() == ScopeServer {
		lines = append(lines, "Weekly leaderboard shows: only this server's members")
	}
	if len(unset) > 0 {
		lines = append(lines, "Not set: "+strings.Join(unset, ", "))
	}
	if len(off) > 0 {
		lines = append(lines, "Turned off: "+strings.Join(off, ", "))
	}
	return strings.Join(lines, "\n")
}

// setupAnswer: what is set in g, what is wrong, and a button that makes the missing channels.
func (b *Bot) setupAnswer(g *GuildConfig) (string, []discordgo.MessageComponent) {
	ctx, cancel := b.ctx()
	defer cancel()
	if cg := b.guild(g.GuildID); cg != nil { // as saved: an interaction's copy leaves out a deleted mod role
		g = cg
	}
	cur := b.createState(ctx, g)
	any := false
	for _, id := range cur {
		any = any || id != ""
	}
	if !any && len(b.metaList(ctx, metaSetupOff+g.GuildID)) == 0 {
		return "**Nothing is set up here yet.** The bot can make its channels.", setupRow(CreateChannelsLabel)
	}
	v := b.viewServer(g.GuildID, b.botUserID(nil))
	left, shown := maps.Clone(cur), *g
	if v != nil {
		left, _ = v.withoutDeleted(cur)
		shown.setModRoles(slices.DeleteFunc(g.AllModRoles(), func(r string) bool { return v.roles[r] == nil }))
	}
	left = b.withOff(ctx, g.GuildID, left)
	text := SetupText(shown, left) + SetupWarnings(*g) + b.setupNotesOf(ctx, g, v, cur)
	if PlanChannels(left).Empty() {
		return text, nil
	}
	return text, setupRow("Create the missing ones")
}

// ---------------------------------------------------------------- a new mod role

// openModChannels lets role see and write in g's mod channels, but only in those that are hidden from @everyone; what else is
// set for the role there stays. Returns the channels role can see now, and whether this changed one.
func (b *Bot) openModChannels(ctx context.Context, g *GuildConfig, role string) (sees []string, changed bool) {
	v := b.viewServer(g.GuildID, b.botUserID(nil))
	if v == nil || role == "" || role == g.GuildID {
		return nil, false
	}
	cur := b.createState(ctx, g)
	for _, s := range createSlots {
		c := v.channel(cur[s.Key])
		if !s.Mod || c == nil || slices.Contains(sees, c.ID) || v.perms(c, "")&discordgo.PermissionViewChannel != 0 {
			continue
		}
		if v.perms(c, "", role)&discordgo.PermissionViewChannel == 0 {
			allow, deny := int64(modAllow), int64(0)
			for _, o := range c.PermissionOverwrites {
				if o.Type == discordgo.PermissionOverwriteTypeRole && o.ID == role {
					allow, deny = o.Allow|modAllow, o.Deny&^modAllow
				}
			}
			if err := b.s.ChannelPermissionSet(c.ID, role, discordgo.PermissionOverwriteTypeRole, allow, deny); err != nil {
				log.Printf("mod role in %s: channel %s: %v", g.GuildID, c.ID, err) // the setup note says what to do
				continue
			}
			changed = true
		}
		sees = append(sees, c.ID)
	}
	return sees, changed
}

// ModRoleText: the answer after a new mod role.
func ModRoleText(role string, sees []string) string {
	text := "**<@&" + role + ">** are mods now."
	if len(sees) > 0 {
		text += " They can see " + channelList(sees) + "."
	}
	return text
}

// channelList: "<#1> and <#2>".
func channelList(ids []string) string {
	var out []string
	for _, id := range ids {
		out = append(out, "<#"+id+">")
	}
	return andList(out)
}

func andList(out []string) string {
	if n := len(out); n > 1 {
		return strings.Join(out[:n-1], ", ") + " and " + out[n-1]
	}
	return strings.Join(out, "")
}

// setupNotesOf: SetupWarnings' companion: everything setup_check.go finds in g, one line each.
func (b *Bot) setupNotesOf(ctx context.Context, g *GuildConfig, v *serverView, cur map[string]string) string {
	if v == nil {
		return ""
	}
	b.setupFound(g.GuildID, v, b.lostLines(ctx, g, v, cur))
	b.pokeDashboard()
	notes := v.channelNotes(cur, g.AllModRoles(), b.cfg().LFBPings(g), b.metaList(ctx, metaSetupLost+g.GuildID)...)
	if n := v.roleNote(b.givenRoles(ctx, g.GuildID)); n != "" {
		notes = append(notes, n)
	}
	out := ""
	for _, n := range notes {
		out += fmt.Sprintf("\n%sNote: %s", iconPrefix("ui_warn"), n)
	}
	return out
}

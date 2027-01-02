package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Turning off what the bot posts in a server (batch 198): `/mod setup turn-off`, or the button on the Mod tools page, shows what
// is on; a pick turns it off and deletes its post. It is on again as soon as `/mod setup channels` gives it a channel. Match
// posts, notes for mods and the mod log are always on.
//
// Off is kept in meta (`setup_off:<guild>`), so create-channels doesn't take it for missing. The settings that the config file can
// have too also hold offValue in guild_settings, which beats the file (Merge).

const (
	offValue     = "off"
	metaSetupOff = "setup_off:"
)

// alwaysOn: what can't be turned off.
var alwaysOn = map[string]bool{"battle_channel": true, "modqueue_channel": true, "log_channel": true}

// setupMeta: the settings kept in meta: the key of the channel and of the post ("" = no post of its own).
var setupMeta = map[string][2]string{
	"panel": {metaPanelChannel, metaPanelMsg}, "leaderboard_live": {metaLiveChannel, metaLiveMsg}, "lfb_channel": {"lfb_channel:", "lfb_msg:"},
	"status_channel": {"status_channel:", "status_msg:"}, "mod_dashboard": {"dashboard_channel:", "dashboard_msg:"}, nameKey: {"status_name_channel:", ""},
}

// metaList and setMetaList: a comma-separated list in meta.
func (b *Bot) metaList(ctx context.Context, key string) []string {
	v, _ := b.store.Meta(ctx, key)
	return slices.DeleteFunc(strings.Split(v, ","), func(k string) bool { return k == "" })
}

func (b *Bot) setMetaList(ctx context.Context, key string, l []string) error {
	slices.Sort(l)
	return b.store.SetMeta(ctx, key, strings.Join(slices.Compact(l), ","))
}

// withOff marks the settings that are turned off in cur (setting -> channel id) with offValue.
func (b *Bot) withOff(ctx context.Context, guild string, cur map[string]string) map[string]string {
	for _, k := range b.metaList(ctx, metaSetupOff+guild) {
		if cur[k] == "" {
			cur[k] = offValue
		}
	}
	return cur
}

// setupIsOn: the settings that got a channel are on again (and not lost any more, see lost198.go).
func (b *Bot) setupIsOn(ctx context.Context, guild string, keys ...string) {
	for _, meta := range []string{metaSetupOff + guild, metaSetupLost + guild} {
		was := b.metaList(ctx, meta)
		now := slices.DeleteFunc(slices.Clone(was), func(k string) bool { return slices.Contains(keys, k) })
		if len(now) == len(was) {
			continue
		}
		if err := b.setMetaList(ctx, meta, now); err != nil {
			log.Printf("setup of %s: %v", guild, err)
		}
	}
	b.forgetSetupCheck(guild)
}

// turnOffCard: what is on, to pick from.
func (b *Bot) turnOffCard(g *GuildConfig, mod, head string) (string, []discordgo.MessageComponent) {
	ctx, cancel := b.ctx()
	defer cancel()
	if cg := b.guild(g.GuildID); cg != nil {
		g = cg
	}
	cur := b.createState(ctx, g)
	for _, k := range b.metaList(ctx, metaSetupLost+g.GuildID) { // its channel is gone, the bot still asks for it
		cur[k] = offValue
	}
	var opts []discordgo.SelectMenuOption
	for _, s := range setupNames {
		if cur[s.Key] != "" && !alwaysOn[s.Key] {
			opts = append(opts, discordgo.SelectMenuOption{Label: strings.ToUpper(s.Name[:1]) + s.Name[1:], Value: s.Key})
		}
	}
	if head != "" {
		head += "\n"
	}
	if len(opts) == 0 {
		return head + "Nothing that can be turned off is on here.", withModMenu(nil, "")
	}
	return head + "**Turn something off**\nMatch posts, notes for mods and the mod log always stay on.", withModMenu([]discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
			CustomID: b57Prefix + "to:" + mod, Placeholder: "What should stop?", Options: opts}}}}, "")
}

// turnOffPicked: a pick on the card (deferred).
func (b *Bot) turnOffPicked(i *discordgo.InteractionCreate, g *GuildConfig, key string) {
	mod := i.Member.User.ID
	name := setupLabel(key)
	msg, left := b.turnOff(g, mod, key)
	if msg == "" {
		msg = fmt.Sprintf("**%s** is off", strings.ToUpper(name[:1])+name[1:])
		switch {
		case left != "":
			msg += ". I couldn't delete its post in <#" + left + ">: please delete it."
		case setupMeta[key][1] != "":
			msg += "; its post is deleted."
		default:
			msg += "."
		}
		msg += " Turn it on again with `/mod setup channels " + key + ":`."
	}
	text, comps := b.turnOffCard(g, mod, msg)
	b.editReplyComps(i, text, comps)
}

// turnOff turns setting key of g off for mod. Returns a refusal ("" when done), and the channel where its post is still up.
func (b *Bot) turnOff(g *GuildConfig, mod, key string) (refusal, left string) {
	ctx, cancel := b.ctx()
	defer cancel()
	const failed = "Couldn't save that. Try again."
	if alwaysOn[key] || setupLabel(key) == key || b.store == nil {
		return StaleButtonText, ""
	}
	if cg := b.guild(g.GuildID); cg != nil {
		g = cg
	}
	ch := b.createState(ctx, g)[key]
	lost := b.metaList(ctx, metaSetupLost+g.GuildID)
	if ch == "" && !slices.Contains(lost, key) {
		return "That is off already.", ""
	}
	if key == "tournament_channel" {
		if t, err := b.store.ActiveTournament(ctx, g.GuildID); err != nil {
			return failed, ""
		} else if t != nil {
			return "**" + escapeName(t.Name) + "** is in sign-ups or running. Finish or cancel it first.", ""
		}
	}
	if m, ok := setupMeta[key]; ok {
		gone, err := b.clearSetupPost(g.GuildID, key, m)
		if err != nil {
			log.Printf("turn off %s in %s: %v", key, g.GuildID, err)
			return failed, ""
		}
		if !gone {
			left = ch
		}
	} else {
		set := GuildSettings{GuildID: g.GuildID}
		switch key {
		case "links_channel":
			set.LinksChannel = offValue
		case "leaderboard_channel":
			set.LeaderboardChannel = offValue
		case "tournament_channel":
			set.TournamentChannel = offValue
		}
		if err := b.store.SetGuildChannels(ctx, set, mod); err != nil {
			log.Printf("turn off %s in %s: %v", key, g.GuildID, err)
			return failed, ""
		}
		b.reloadGuilds(ctx)
	}
	ctx, done := b.ctx() // the lock of the post may have used the other one up
	defer done()
	if err := b.setMetaList(ctx, metaSetupOff+g.GuildID, append(b.metaList(ctx, metaSetupOff+g.GuildID), key)); err != nil {
		log.Printf("turn off %s in %s: %v (create-channels will offer it again)", key, g.GuildID, err)
	}
	if err := b.setMetaList(ctx, metaSetupLost+g.GuildID, slices.DeleteFunc(lost, func(k string) bool { return k == key })); err != nil {
		log.Printf("turn off %s in %s: %v", key, g.GuildID, err)
	}
	b.forgetSetupCheck(g.GuildID)
	where := ""
	if ch != "" {
		where = " (it was in <#" + ch + ">)"
	}
	b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActSetup}, mention(mod)+" turned off: "+setupLabel(key)+where+".")
	if key == "mod_dashboard" { // what waited there is a note for the mods now
		b.scoreNotes()
		b.restoreNotes()
	}
	return "", left
}

// scoreNotes posts the open scores that have no note yet, where there is no dashboard.
func (b *Bot) scoreNotes() {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // after the lock
	defer cancel()
	ms, err := b.store.DisputedMatches(ctx)
	if err != nil {
		log.Printf("notes for open scores: %v", err)
		return
	}
	for _, m := range ms {
		b.postModQueue(ctx, m)
	}
}

// clearSetupPost forgets the channel of key and deletes its post, under the lock of the code that keeps that post up to date.
// gone=false: Discord refused the delete.
func (b *Bot) clearSetupPost(guild, key string, m [2]string) (gone bool, err error) {
	var store kv = b.store
	switch key {
	case "panel", "leaderboard_live":
		store = b.uxKV()
		b.ux.postMu.Lock()
		defer b.ux.postMu.Unlock()
	case "status_channel":
		store = b.statusKV()
		b.status.mu.Lock()
		defer b.status.mu.Unlock()
		delete(b.status.embed, guild)
	case "lfb_channel":
		b.b17.refreshMu.Lock()
		defer b.b17.refreshMu.Unlock()
	case "mod_dashboard":
		b.dash.run.Lock()
		defer b.dash.run.Unlock()
	}
	ctx, cancel := b.ctx() // after the lock: a slow refresh can hold it for long
	defer cancel()
	ch, err := store.Meta(ctx, m[0]+guild)
	if err != nil {
		return false, err
	}
	if err := store.SetMeta(ctx, m[0]+guild, ""); err != nil {
		return false, err
	}
	b.stickyChannelsChanged()
	if m[1] == "" {
		return true, nil
	}
	gone = true
	if msg, _ := store.Meta(ctx, m[1]+guild); msg != "" && ch != "" {
		if err := b.s.ChannelMessageDelete(ch, msg); err != nil && !isNotFound(err) {
			log.Printf("turn off %s in %s: delete its post: %v", key, guild, err)
			gone = false
		}
	}
	return gone, store.SetMeta(ctx, m[1]+guild, "")
}

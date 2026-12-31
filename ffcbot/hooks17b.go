package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 17b (owner-approved social features: matchmaking and engagement). Everything lives in its own files; the
// shared files only carry one-line calls into this one, so the parallel batches touch as little of the same code as
// possible:
//   - bot.go onInteraction: `if b.route17b(i, g) { return }` (buttons, menus, forms and commands added here),
//   - bot.go tick: b.tick17b(); guilds.go cmdSetup: b.setup17b(...); status.go statusTick: b.status17b(...),
//   - store.go: schema17b in OpenStore, memberRewriteHooks in RewriteMember.
// New slash-command options and commands are added to the command list by init() below, so bot.go's list is
// unchanged. No DMs anywhere: buttons answer privately (ephemeral) or post in the channel the board lives in.

// social17b: the batch 17b state on the Bot (one field, Bot.b17).
type social17b struct {
	mu        sync.Mutex
	online    int  // the status poll's "online" count
	onlineOK  bool // false until the first answer, or while the game server doesn't answer
	timer     *time.Timer
	shown     map[string]string // guild -> last board text + buttons sent (edits only on change)
	started   bool              // the first tick refreshed the boards
	sync      bool              // tests: board refreshes and tier checks run at once (not debounced, not in the background)
	refreshMu sync.Mutex        // one board refresh at a time
	pingMu    sync.Mutex        // the 15-minute ping limit is checked and set one server at a time
	tierAt    time.Time         // last tier-role check started (tiers.go)
	tierMu    sync.Mutex        // one tier-role check at a time

	roleMu    sync.Mutex  // batch 52 (bot audit M10): one Battle pings role creation at a time
	tierRerun atomic.Bool // batch 52 (bot audit R11): a tier sync was asked for while one was running
	// unsaved (batch 52, bot audit M10): guild -> a board posted whose id couldn't be saved (used and saved again
	// at the next refresh, so the board isn't posted once more). Under mu.
	unsaved map[string]string

	// preDeferred: interactions already deferred privately by a context menu (contextmenu.go).
	preDeferred sync.Map
	errTable    []ErrorEntry // the database copy of the /error table (errorcodes_db.go), nil = read again
	errAt       time.Time
	errSeeded   bool
}

// setupOptions17b: the /setup options this batch adds.
var setupOptions17b = []*discordgo.ApplicationCommandOption{
	{Type: discordgo.ApplicationCommandOptionChannel, Name: "lfb_channel", Description: "The \"Looking for a battle\" board (one message with buttons, kept at the bottom)",
		ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}},
	statusNameOption, // status17b.go
}

func init() {
	setupCommand.Options = append(setupCommand.Options, setupOptions17b...) // batch 29; batch 54: /mod setup channels
	// errorSubcommands17b (errorcodes_db.go): batch 54: /mod bot error-edit and error-list (zmod_groups.go).
	commands = append(commands, contextMenus17b...) // contextmenu.go
}

// route17b handles the interactions this batch adds; true = handled (onInteraction returns).
func (b *Bot) route17b(i *discordgo.InteractionCreate, g *GuildConfig) bool {
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		if d := i.ApplicationCommandData(); d.Name == "mod" {
			if sub, opts := subOpts(d); sub == "error-edit" || sub == "error-list" {
				b.onErrorCommand(i, g, sub, opts)
				return true
			}
		}
		return b.onContextMenu(i, g)
	case discordgo.InteractionModalSubmit:
		if d := i.ModalSubmitData(); strings.HasPrefix(d.CustomID, errModalPrefix) {
			b.onErrorModal(i, g, d)
			return true
		} else if strings.HasPrefix(d.CustomID, lfbTierModalPrefix) { // batch 22: lfb.go
			b.onLFBTierModal(i, d)
			return true
		}
	case discordgo.InteractionMessageComponent:
		id := i.MessageComponentData().CustomID
		switch {
		case strings.HasPrefix(id, lfbPrefix):
			b.onLFBButton(i, g, id)
			return true
		case strings.HasPrefix(id, rematchPrefix):
			b.onRematchButton(i, g, id)
			return true
		}
	}
	return false
}

// tick17b runs every minute from tick().
func (b *Bot) tick17b() {
	b.errorCodesTick()
	b.lfbTick()
	cctx, ccancel := b.ctx()
	b.challengeTick(cctx) // batch 60 (P8): challenges that ran out (find60.go)
	ccancel()
	b.tierTick()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b.achievementsTick(ctx)
	b.seasonRecapPosts(ctx)
}

// setup17b applies this batch's /setup options (Manage Server already checked) and returns lines for the reply.
func (b *Bot) setup17b(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) string {
	out := ""
	for _, o := range opts {
		switch o.Name {
		case "lfb_channel":
			out += "\n" + b.lfbSetup(g, optID(o))
		case "status_channel_name":
			out += "\n" + b.statusNameSetup(g, optID(o))
		}
	}
	return out
}

// status17b: the status poll's answer (every minute, statusTick).
func (b *Bot) status17b(st ServerStatus, err error) {
	b.lfbSetOnline(st.Online, err == nil)
	b.onlineSample(st.Online, err == nil) // batch 38: the hourly profile for "Busiest" (batch38_besttime.go)
	b.statusRename(st.Online, err == nil)
}

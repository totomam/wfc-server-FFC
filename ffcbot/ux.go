package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 17a (owner, 2026-12-12): player UX and onboarding. Every new button, select and form of this batch has a
// custom id starting with uxPrefix, so the interaction router needs one line for each kind; the handlers are in
// their own files (linkflow.go, ...). No DMs: every answer is ephemeral, a channel post or an edit.

const uxPrefix = "ux:"

// onUXComponent: a button or select of batch 17a ("ux:<kind>:...").
func (b *Bot) onUXComponent(i *discordgo.InteractionCreate, g *GuildConfig, id string) {
	kind, rest, _ := strings.Cut(strings.TrimPrefix(id, uxPrefix), ":")
	switch kind {
	case "fc":
		b.onFCButton(i, g, rest)
	case "help":
		b.onHelpSelect(i, g)
	case helpBtnKind: // batch 20: a help topic button (help_card.go)
		b.onHelpButton(i, g, rest)
	case "lang": // batch 202: lang.go
		b.onLang(i, rest)
	case "ec": // batch 198: errorcodes.go
		b.openErrorForm(i)
	case "ans": // batch 198: contest.go
		b.openContestAnswer(i, rest)
	case "p":
		b.onPanelButton(i, g, rest)
	case "q":
		b.onQuickPick(i, rest)
	case "qt": // batch 44: the tier select on the who-won card (quickreport.go)
		b.onQuickTier(i, rest)
	case "pm":
		b.onMoreStats(i, g, rest)
	case "lb", "lbs", "lbt": // lbt: batch 46, the tier select
		b.onBoardComponent(i, g, id)
	case "ph": // batch 56: players56.go (the panel's Help menu)
		b.onPanelHelp(i, g)
	case "wf": // batch 56: What else can I do?
		b.onWhatElse(i)
	case "mm": // batch 56: My matches (the presser's own)
		b.showMyMatches(i, g)
	case "st": // batch 56: the settings card
		b.onSettingsComponent(i, g, rest)
	case "lk": // batch 56: link status (Check again, New code)
		b.onLinkStatus(i, g, rest)
	default:
		b.replyEphemeral(i, StaleButtonText)
	}
}

// onUXModal: a form of batch 17a.
func (b *Bot) onUXModal(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ModalSubmitInteractionData) {
	switch d.CustomID {
	case linkModalID:
		b.onLinkModal(i, g, d)
	case errorFormID:
		b.onErrorForm(i, d)
	}
}

// fromEphemeral: the interaction came from a component on an ephemeral message (it can be updated in place).
func fromEphemeral(i *discordgo.InteractionCreate) bool {
	return i.Message != nil && i.Message.Flags&discordgo.MessageFlagsEphemeral != 0
}

// respondPrivate answers with an ephemeral message: it replaces the ephemeral message the component is on, else it
// is a new ephemeral message (a button on a public post never changes that post).
func (b *Bot) respondPrivate(i *discordgo.InteractionCreate, data *discordgo.InteractionResponseData) error {
	typ := discordgo.InteractionResponseChannelMessageWithSource
	if fromEphemeral(i) {
		typ = discordgo.InteractionResponseUpdateMessage
	}
	data.Flags |= discordgo.MessageFlagsEphemeral
	if data.AllowedMentions == nil {
		data.AllowedMentions = noMentions()
	}
	return b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: typ, Data: b.sayData(i, data)})
}

// deferPrivate: a deferred private answer to a component: the ephemeral message it is on is updated later, else a
// new ephemeral message follows (editReply fills it in either case).
func (b *Bot) deferPrivate(i *discordgo.InteractionCreate) {
	if fromEphemeral(i) {
		b.ackUpdate(i)
		return
	}
	b.defer_(i, true)
}

// uxState: batch 17a's in-memory state (the ids it keeps are in the meta table).
type uxState struct {
	postMu   sync.Mutex // one panel / live-leaderboard post or linked-role creation at a time (no doubles)
	mu       sync.Mutex
	meta     kv                   // nil = b.store (tests: a map)
	linkedOK map[string]bool      // "guild:user" already holds the linked role (linkedrole.go)
	linkedAt time.Time            // last linked-role sync
	fullAt   time.Time            // last full linked-role sync (also members already seen)
	panelAt  time.Time            // last check that the panel exists (panel.go)
	live     map[string]liveState // per server: the live leaderboard's last text and edit (livelb.go)

	// linkedAbsent (batch 52, bot audit M11): "guild:user" not in that server (cleared by the hourly full sync)
	linkedAbsent map[string]bool
}

// uxKV: the meta table (nil without a database).
func (b *Bot) uxKV() kv {
	if b.ux.meta != nil {
		return b.ux.meta
	}
	if b.store == nil {
		return nil
	}
	return b.store
}

// uxTick: batch 17a's minute loop (main.go): the panel check every panelCheckEvery, the live leaderboards (each
// edited at most every liveEvery), the linked-role sync every linkedSyncEvery.
func (b *Bot) uxTick() {
	now := b.now()
	b.ux.mu.Lock()
	due := now.Sub(b.ux.linkedAt) >= linkedSyncEvery
	full := now.Sub(b.ux.fullAt) >= linkedFullEvery
	if due {
		b.ux.linkedAt = now
	}
	if full {
		b.ux.fullAt = now
	}
	panel := now.Sub(b.ux.panelAt) >= panelCheckEvery
	if panel {
		b.ux.panelAt = now
	}
	b.ux.mu.Unlock()
	if panel {
		ctx, cancel := b.ctx()
		b.checkPanel(ctx)
		cancel()
	}
	lctx, lcancel := context.WithTimeout(context.Background(), time.Minute)
	b.liveTick(lctx)
	lcancel()
	if due {
		b.syncLinkedRoles(full)
		if full {
			b.syncModeRoles()
			b.syncJARoles()
		}
	}
}

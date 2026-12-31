package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The "Get started" panel (batch 17a, owner): `/setup panel:#channel` (admins, Manage Server; batch 21: in any approved server) posts ONE message there
// (batch 19: not pinned; it is kept the channel's last message, sticky.go) with four buttons: Link my game (the
// friend-code form, then the /link flow), My friend code, Connection help, How it works. Every answer is ephemeral. The
// channel and message id are kept in meta (panel_channel:<guild>, panel_msg:<guild>); the minute loop checks every
// panelCheckEvery that the message still exists and posts it again when it was deleted.

const (
	metaPanelChannel = "panel_channel:"
	metaPanelMsg     = "panel_msg:"
	panelCheckEvery  = 10 * time.Minute
)

var panelOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionChannel, Name: "panel",
	Description: "Get started panel: how to join, with buttons", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}

// PanelMessage: the panel post (an embed, buttons, no pings). Batch 29: the
// panel lives in #start-here and carries the live status line ("N online · M battling", the separate status embed is
// optional now) and a Leaderboard button; no emoji. statusLine "" = not known yet (left out). No season line: see
// PanelMessageSeason.
func PanelMessage(statusLine string) *discordgo.MessageSend {
	return PanelMessageSeason(statusLine, Season{})
}

// PanelMessageSeason is PanelMessage with the season countdown (batch 56, P29: "Season 1 ends <in 104 days>", a
// Discord time, so it counts down by itself; a zero season = no line).
//
// Batch 56 (U3, WR-W3): phone-width rows of three: [Link my game] [My matches] [Find a battle], then [My friend
// code] [Leaderboard] [My settings], then the help menu (help_card.go). The old buttons' ids (conn, how, feat) still
// answer, for old posts.
func PanelMessageSeason(statusLine string, s Season) *discordgo.MessageSend {
	// Linking needs a friend code the server has seen, so connecting is step 1.
	// Batch 53 (wording audit W1): step 2 names the key step (adding the bot's code); "friend" suggested they must
	// already be friends.
	desc := "1. Connect the game to our server once: **Connection help**\n" +
		"2. Select **Link my game**. Add the code it gives you in the game, then go online\n" +
		"3. Battle a linked player. The score shows by itself"
	if statusLine != "" {
		desc = "**" + statusLine + "**\n" + desc
	}
	if l := SeasonEndsLine(s); l != "" {
		desc += "\n-# " + l
	}
	btn := func(lbl, act string, style discordgo.ButtonStyle) discordgo.MessageComponent {
		return discordgo.Button{Label: lbl, Style: style, CustomID: uxPrefix + "p:" + act}
	}
	return &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{{
			Title:       "New here? Get started",
			Description: desc,
			Footer:      &discordgo.MessageEmbedFooter{Text: "Only you see the answers to these buttons."},
		}},
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				btn("Link my game", "link", discordgo.SuccessButton),
				btn("My matches", "mm", discordgo.PrimaryButton),
				btn("Find a battle", "lfb", discordgo.SecondaryButton),
			}},
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				btn("My friend code", "code", discordgo.SecondaryButton),
				btn("Leaderboard", "lb", discordgo.SecondaryButton),
				btn("My settings", "set", discordgo.SecondaryButton),
			}},
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{HelpButton(HelpConnection)}},
			HelpMenu(""),
		},
		AllowedMentions: noMentions(),
	}
}

// panelMessage: the panel as it is now (status line and season), with the way to Japanese (lang.go).
func (b *Bot) panelMessage(statusLine string) *discordgo.MessageSend {
	if b.cfg().JapaneseOff {
		return b.panelIn(statusLine)
	}
	m := b.panelIn(statusLine, langButton(true))
	m.Embeds[0].Description += "\n" + panelJALine
	return m
}

// panelIn: the panel with more buttons next to **Connection help**.
func (b *Bot) panelIn(statusLine string, more ...discordgo.MessageComponent) *discordgo.MessageSend {
	m := PanelMessageSeason(statusLine, b.cfg().SeasonRule().At(b.now()))
	m.Embeds[0].Description = b.modesText(m.Embeds[0].Description)
	row := []discordgo.MessageComponent{HelpButton(HelpConnection)}
	if b.cfg().RatingModes { // batch 198: the choice in plain sight, above the help menu
		row = append(row, rankedOrCasualButton())
	}
	m.Components[len(m.Components)-2] = discordgo.ActionsRow{Components: append(row, more...)}
	return m
}

// panelStatusLine: the status line the panel shows now ("" before the first status round).
func (b *Bot) panelStatusLine() string {
	b.status.mu.Lock()
	defer b.status.mu.Unlock()
	return b.status.panelLine
}

// refreshPanels: every server's panel edited in place to the new status line (batch 29; statusTick calls it only
// when the line changed). A panel that is gone is re-posted by checkPanel.
func (b *Bot) refreshPanels(ctx context.Context, line string) {
	store := b.uxKV()
	if store == nil {
		return
	}
	b.ux.postMu.Lock()
	defer b.ux.postMu.Unlock()
	m := b.panelMessage(line)
	for _, g := range b.guildList() {
		ch, _ := store.Meta(ctx, metaPanelChannel+g.GuildID)
		id, _ := store.Meta(ctx, metaPanelMsg+g.GuildID)
		if ch == "" || id == "" {
			continue
		}
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: id, Channel: ch, Embeds: &m.Embeds, Components: &m.Components,
			AllowedMentions: noMentions()}); err != nil {
			log.Printf("panel status in %s: %v", g.GuildID, err)
		}
	}
}

// onPanelButton: one of the panel's buttons; every answer is private.
func (b *Bot) onPanelButton(i *discordgo.InteractionCreate, g *GuildConfig, act string) {
	switch act {
	case "link":
		b.openLinkModal(i, "")
	case "code":
		b.deferPrivate(i)
		ctx, cancel := b.ctx()
		defer cancel()
		ps, err := b.api.Profiles(ctx, i.Member.User.ID)
		if err != nil {
			b.editReply(i, "The game server didn't answer. Try again in a minute.")
			return
		}
		if len(ps) == 0 {
			b.editReplyComps(i, LinkFirstText("select **My friend code** again"), linkFirstButtons())
			return
		}
		text, _ := CodeText(ps, "", b.bothCodesOn(ctx))
		b.editReply(i, text)
	case "conn": // old posts
		b.openHelp(i, g, HelpConnection)
	case "how", "feat": // old posts
		b.openHelp(i, g, "")
	case "mm": // batch 56 (U2): the matches waiting for your score
		b.showMyMatches(i, g)
	case "lfb": // batch 56 (U3): the board, privately, with its buttons
		b.showBoardPrivately(i, g)
	case "mode": // batch 198: modes.go
		b.showModeCard(i)
	case "mode:ranked", "mode:casual": // batch 198: the choice on that card
		b.pickMode(i, act == "mode:ranked")
	case "set": // batch 56 (U1): the settings card
		b.showSettingsCard(i, g)
	case "lb": // batch 29: the leaderboard, privately (the leaderboard channel is gone from the default layout)
		b.deferPrivate(i)
		ctx, cancel := b.ctx()
		defer cancel()
		text, comps, err := b.boardMessage(ctx, g.GuildID, BoardQuery{Scope: scopeAll, Sort: SortRating, Page: 1, Owner: i.Member.User.ID},
			i.Member.User.ID, false)
		if err != nil {
			b.editReply(i, "Couldn't read the leaderboard. Try again in a minute.")
			return
		}
		b.editReplyComps(i, text, comps)
	}
}

// setupPanel (/setup panel, Manage Server already checked): any approved server (batch 21). Stores the channel,
// removes the old panel (best effort) and posts the new one. Returns a refusal text, "" when done.
func (b *Bot) setupPanel(g *GuildConfig, ch string) string {
	store := b.uxKV()
	if ch == "" || store == nil {
		return "Pick a text channel."
	}
	ctx, cancel := b.ctx()
	defer cancel()
	b.ux.postMu.Lock() // the minute loop's check: one panel
	defer b.ux.postMu.Unlock()
	oldCh, _ := store.Meta(ctx, metaPanelChannel+g.GuildID)
	oldMsg, _ := store.Meta(ctx, metaPanelMsg+g.GuildID)
	if oldCh != "" && oldMsg != "" {
		_ = b.s.ChannelMessageDelete(oldCh, oldMsg)
	}
	if err := store.SetMeta(ctx, metaPanelMsg+g.GuildID, ""); err != nil {
		return "Couldn't save that. Try again."
	}
	if err := store.SetMeta(ctx, metaPanelChannel+g.GuildID, ch); err != nil {
		return "Couldn't save that. Try again."
	}
	b.stickyChannelsChanged() // batch 52 (bot audit UX-14)
	if note := b.postPanel(ctx, g.GuildID, ch); note != "" {
		return note
	}
	return ""
}

// postPanel posts the panel in ch and stores its id. Returns a problem text, "" when it was posted.
func (b *Bot) postPanel(ctx context.Context, guildID, ch string) string {
	msg, err := b.s.ChannelMessageSendComplex(ch, silent(b.panelMessage(b.panelStatusLine())))
	if err != nil {
		log.Printf("panel post in %s: %v", guildID, err)
		b.forgetChannelIfGone(ctx, b.uxKV(), metaPanelChannel+guildID, err) // batch 52 (bot audit UX-10)
		return "Couldn't post the panel in <#" + ch + "> (can I send messages there?)."
	}
	if err := b.uxKV().SetMeta(ctx, metaPanelMsg+guildID, msg.ID); err != nil {
		log.Printf("panel id: %v", err)
	}
	return ""
}

// checkPanel: every server's panel still exists; posted again when it was deleted (or never posted).
func (b *Bot) checkPanel(ctx context.Context) {
	store := b.uxKV()
	if store == nil {
		return
	}
	b.ux.postMu.Lock()
	defer b.ux.postMu.Unlock()
	for _, g := range b.guildList() {
		ch, err := store.Meta(ctx, metaPanelChannel+g.GuildID)
		if err != nil || ch == "" {
			continue
		}
		msgID, _ := store.Meta(ctx, metaPanelMsg+g.GuildID)
		if msgID != "" {
			_, err := b.s.ChannelMessage(ch, msgID)
			var re *discordgo.RESTError
			if err == nil || !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusNotFound {
				continue // there (or Discord didn't answer: checked again later)
			}
			log.Printf("panel in %s was deleted: posting it again", g.GuildID)
		}
		b.postPanel(ctx, g.GuildID, ch)
	}
}

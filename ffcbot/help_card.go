package main

import (
	"log"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// The players' one help menu (batch 198): the same select on the Get started panel, on /help and under every help page, and /help's
// topic choices. Every answer is private; picking a topic turns the private card. A topic is an embed with its title and short lines.
// The menus and buttons before batch 198 (the panel's own Help menu, "What else can I do?", topic buttons on old posts) open the
// same card: helpAlias.

const (
	helpSelectID = uxPrefix + "help"
	helpBtnKind  = "ht"
	helpStart    = "how" // the menu value of the first page; HelpTopic's "" is the same page
)

// helpTopics: the menu, in order.
var helpTopics = []struct{ Value, Label, Desc string }{
	{helpStart, "How it works", "Connect, link, battle"},
	{HelpConnection, "Connection help", "DNS, steps for each system, error codes"},
	{HelpLinking, "Linking and friend codes", "/link, /code"},
	{HelpFinding, "Finding a battle", "The board, battle pings, the computer"},
	{HelpBattles, "Battles and scores", "Ranked or Casual, wrong scores"},
	{HelpRating, "Rating and leaderboards", "How rating works, daily limits"},
	{HelpLevels, "Levels and seasons", "XP, levels, seasons, badges"},
	{HelpTournaments, "Tournaments", "Join, play your sets"},
	{HelpTierList, "Vivosaurs and tier list", "/vivo, /tierlist"},
	{HelpData, "Your profile, settings and data", "/profile, /settings, what the bot keeps"},
}

// helpAlias: the menu values and topic buttons of older posts, and the page that has their content now.
var helpAlias = map[string]string{
	helpStart: "", "else": "", // the old panel's "What else can I do?"
	"deadlines": HelpBattles, HelpDNS: HelpConnection,
	// the old "What else can I do?" menu ("rating" is the same page)
	"report": HelpBattles, "board": HelpRating, "find": HelpFinding, "tournament": HelpTournaments, "vivo": HelpTierList,
	"tiers": HelpTierList, "code": HelpLinking, "player": HelpData, "error": HelpConnection, "settings": HelpData,
}

// helpTopicOf: the page a menu value or an old button stands for ("" = How it works).
func helpTopicOf(v string) string {
	if t, ok := helpAlias[v]; ok {
		return t
	}
	return v
}

// helpLabel: a topic's label ("" when unknown).
func helpLabel(topic string) string {
	if topic == HelpPolicy { // behind the button on Your profile, settings and data
		return "What the bot keeps"
	}
	for _, t := range helpTopics {
		if t.Value == topic {
			return t.Label
		}
	}
	return ""
}

// HelpButton: a button that opens one help topic privately.
func HelpButton(topic string) discordgo.MessageComponent {
	return discordgo.Button{Label: helpLabel(topic), Style: discordgo.SecondaryButton, CustomID: uxPrefix + helpBtnKind + ":" + topic}
}

// HelpMenu: the menu; current = the page shown (marked as picked), "" = none (the panel).
func HelpMenu(current string) discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	for _, t := range helpTopics {
		opts = append(opts, discordgo.SelectMenuOption{Label: t.Label, Value: t.Value, Description: t.Desc, Default: t.Value == current})
	}
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		MenuType: discordgo.StringSelectMenu, CustomID: helpSelectID, Placeholder: "Help…", Options: opts,
	}}}
}

// topicEmbed: a help text as an embed: a first line "**Title**" becomes the embed's title.
func topicEmbed(text string) *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{}
	if first, rest, ok := strings.Cut(text, "\n"); ok && strings.HasPrefix(first, "**") && strings.HasSuffix(first, "**") && len(first) > 4 {
		e.Title, text = strings.Trim(first, "*"), rest
	}
	e.Description = truncRunes(text, 4000)
	return e
}

// helpText: a topic's text with the configured DNS and limits.
func (b *Bot) helpText(g *GuildConfig, topic string) string {
	switch topic {
	case HelpConnection:
		return connectionHelp(b.cfg().DNSIP)
	case HelpRating:
		return b.modesText(ratingHelp(b.cfg()))
	}
	return b.modesText(HelpTopic(g, topic))
}

// helpCard: the private help card for member: the page topic stands for (an unknown one: How it works) and the menu; for mods
// also the Mod tools menu, and Set up channels while the server has no dashboard. The mods' page of older posts is the mods'
// menu now.
func (b *Bot) helpCard(g *GuildConfig, member *discordgo.Member, topic string) *discordgo.InteractionResponseData {
	mods := CanModerate(g, member)
	if topic == HelpMods && mods {
		return ModMenuPage("", b.cfg().DNSIP)
	}
	topic = helpTopicOf(topic)
	text := ""
	if topic != "" {
		text = b.helpText(g, topic)
	}
	current := topic
	if text == "" {
		text, current = b.modesText(HelpIndex()), helpStart
	}
	var comps []discordgo.MessageComponent
	switch current {
	case helpStart, HelpLinking:
		comps = append(comps, linkFirstButtons()...)
	case HelpConnection:
		comps = append(append(comps, DNSSelect("")), buttonRow(errorCodeButton())...)
	case HelpData:
		comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{HelpButton(HelpPolicy)}})
	case HelpPolicy:
		current = HelpData
		comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{HelpButton(HelpData)}}) // picking the marked entry again does nothing
	}
	comps = append(comps, HelpMenu(current))
	if mods {
		if current == helpStart && b.store != nil {
			ctx, cancel := b.ctx()
			defer cancel()
			if !b.hasDashboard(ctx, g.GuildID) && !slices.Contains(b.metaList(ctx, metaSetupOff+g.GuildID), "mod_dashboard") {
				comps = append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{setupButton("Set up channels")}})
			}
		}
		comps = withModMenu(comps, "")
	}
	return &discordgo.InteractionResponseData{Embeds: []*discordgo.MessageEmbed{topicEmbed(text)}, Content: "", Components: comps}
}

// openHelp answers a component with the help card.
func (b *Bot) openHelp(i *discordgo.InteractionCreate, g *GuildConfig, topic string) {
	if err := b.respondPrivate(i, b.helpCard(g, i.Member, topic)); err != nil {
		log.Printf("help: %v", err)
	}
}

// onHelpSelect: a topic picked in the help menu, or in one of the menus it replaced.
func (b *Bot) onHelpSelect(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.openHelp(i, g, pickedValue(i))
}

// onHelpButton: "ux:ht:<topic>", a topic button (on a help card, or under a public post: then a new private card).
func (b *Bot) onHelpButton(i *discordgo.InteractionCreate, g *GuildConfig, topic string) {
	b.openHelp(i, g, topic)
}

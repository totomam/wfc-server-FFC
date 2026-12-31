package main

import (
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// The /help card (batch 17a, owner): the steps (HelpIndex) and a topic select under it. Every answer is ephemeral;
// picking a topic turns the same private card to that topic. The mods topic is offered to mods only (and refused to
// anyone else who sends it).
//
// Batch 20 (owner: short and scannable): the topic is an embed with its title and short lines; a row of buttons
// ("ux:ht:<topic>") opens the related topics in one press (the index: the owner's example, Rating & levels,
// Tournaments, and connection help). The same buttons work under public posts: the answer is then a new private card.

const (
	helpSelectID = uxPrefix + "help"
	helpBtnKind  = "ht"
)

// helpTopics: the select's entries, in order (the mods one last, for mods only). /help's choices are the same list.
var helpTopics = []struct{ Value, Label, Desc string }{
	{HelpLinking, "Linking your game", "/link, /code, /crosscode"},
	{HelpBattles, "Battles: Ranked or Casual", "Which battles count, the score"},
	{HelpDeadlines, "Report deadlines", "No answer in 24 h, wrong scores"},
	{HelpRating, "Rating", "Your rating, daily limits, leaderboard"},
	{HelpLevels, "Levels and seasons", "XP, levels, seasons, badges"},
	{HelpFinding, "Finding a battle", "The board, battle pings, rematch"},
	{HelpTierList, "Vivosaurs and tier list", "/vivo, /tierlist"}, // batch 22; batch 25: /vivo
	{HelpTournaments, "Tournaments", "Join, play your sets"},
	{HelpConnection, "Connection help", "DNS, steps for each system, error codes"}, // batch 29: with the DNS topic
	{HelpData, "Your data", "Profile, settings, delete"},
	{HelpPolicy, "What the bot keeps", "And for how long"},
	{HelpMods, "For mods", "Only mods can open it"},
}

// helpRelated: the buttons under a topic ("" = the index).
var helpRelated = map[string][]string{
	"":              {HelpRating, HelpLevels, HelpTournaments, HelpConnection},
	HelpLinking:     {HelpBattles, HelpConnection},
	HelpBattles:     {HelpDeadlines, HelpFinding},
	HelpDeadlines:   {HelpBattles},
	HelpRating:      {HelpLevels},
	HelpLevels:      {HelpRating},
	HelpFinding:     {HelpBattles, HelpTierList},
	HelpTierList:    {HelpFinding},
	HelpTournaments: {HelpBattles},
	HelpConnection:  {HelpLinking},
	HelpData:        {HelpPolicy},
	HelpPolicy:      {HelpData},
}

// helpLabel: a topic's label ("" when unknown).
func helpLabel(topic string) string {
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

// HelpSelect: the topic select (mods = include the mods topic); current = the topic shown (marked as default). The
// related topics' buttons come first.
func HelpSelect(mods bool, current string) []discordgo.MessageComponent {
	var out []discordgo.MessageComponent
	var btns []discordgo.MessageComponent
	for _, t := range helpRelated[current] {
		btns = append(btns, HelpButton(t))
	}
	if len(btns) > 0 {
		out = append(out, discordgo.ActionsRow{Components: btns})
	}
	var opts []discordgo.SelectMenuOption
	for _, t := range helpTopics {
		if t.Value == HelpMods && !mods {
			continue
		}
		opts = append(opts, discordgo.SelectMenuOption{Label: t.Label, Value: t.Value, Description: t.Desc, Default: t.Value == current})
	}
	return append(out, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		MenuType: discordgo.StringSelectMenu, CustomID: helpSelectID, Placeholder: "More help…", Options: opts,
	}}})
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

// helpText: a topic's text; HelpDNS needs the configured DNS value.
func (b *Bot) helpText(g *GuildConfig, topic string) string {
	if topic == HelpConnection || topic == HelpDNS { // batch 29: one topic; the configured DNS
		return "**Connection help**\n" + DNSText(b.cfg().DNSIP) + "\n" +
			"Error code? `/help error:<code>` (or hold / right-click the message > Apps > **Explain FFC error**)."
	}
	if topic == HelpRating {
		return b.modesText(ratingHelp(b.cfg()))
	}
	return b.modesText(HelpTopic(g, topic))
}

// helpCard: the private help card for member: the steps (topic ""), or one topic, with its buttons and the select.
func (b *Bot) helpCard(g *GuildConfig, member *discordgo.Member, topic string) *discordgo.InteractionResponseData {
	mods := IsMod(g, member) || CanSetup(member)
	text := b.modesText(HelpIndex(mods))
	if topic != "" {
		if t := b.helpText(g, topic); t != "" && (topic != HelpMods || mods) {
			text = t
		} else {
			if topic == HelpMods {
				text += "\n-# Only mods can open that page."
			}
			topic = ""
		}
	}
	if topic == HelpDNS { // old "DNS and Wi-Fi" buttons: the connection topic (batch 29)
		topic = HelpConnection
	}
	comps := HelpSelect(mods, topic)
	if topic == HelpConnection { // batch 27/29: the system select (one home)
		comps = append([]discordgo.MessageComponent{DNSSelect("")}, comps...)
	}
	return &discordgo.InteractionResponseData{Embeds: []*discordgo.MessageEmbed{topicEmbed(text)}, Content: "", Components: comps}
}

// onHelpSelect: a topic picked on a help card.
func (b *Bot) onHelpSelect(i *discordgo.InteractionCreate, g *GuildConfig) {
	topic := ""
	if v := i.MessageComponentData().Values; len(v) > 0 {
		topic = v[0]
	}
	if err := b.respondPrivate(i, b.helpCard(g, i.Member, topic)); err != nil {
		log.Printf("help topic: %v", err)
	}
}

// onHelpButton: "ux:ht:<topic>", a topic button (on a help card, or under a public post: then a new private card).
func (b *Bot) onHelpButton(i *discordgo.InteractionCreate, g *GuildConfig, topic string) {
	if err := b.respondPrivate(i, b.helpCard(g, i.Member, topic)); err != nil {
		log.Printf("help button: %v", err)
	}
}

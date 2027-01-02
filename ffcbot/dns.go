package main

import (
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// /dns (batch 14; batch 27 rewritten to the owner's join instructions, owner: "The /dns command is slightly wrong.
// Here are the join instructions for you to reference"). The owner's text is the source; the wording is theirs.
//   - The public reply (DNSText): what every system needs, the DNS in the form the DS takes (066.042.113.101, from
//     the config's dns_ip, zero-padded). Under it a select "Which system?": DS / DS Lite, DSi, 3DS / 2DS, melonDS, "Played on Wiimmfi or Nintendo WFC before?" and "Other errors".
//   - A choice answers privately with that section's numbered steps (DNSSection); the private answer keeps the select,
//     so picking another system turns the same private message.
//   - One home: /help "DNS and Wi-Fi" shows the same DNSText with the same select (help_card.go); "Connection help"
//     and the panel point to /dns. The restore steps (Wiimmfi section) use the config's restore_url; the owner's
//     contact is the plain name owner_contact_name ("@totomam"; every reply still has empty allowed_mentions).
//   - No emoji (owner: "No emojis, they are cringe"). "Plaza: TBA" and "Modded play: TBA" are left out.

const (
	dnsSelectID = "dns:sys"
	// DefaultDNSPadded: the owner's DNS as the DS takes it, when the config has no dns_ip.
	DefaultDNSPadded = "066.042.113.101"
	// dnsNeeds: the owner's first line.
	dnsNeeds = "Needs: Multiplayer unlocked in story. DS and DS Lite need open or WEP Wi-Fi. DSi and 3DS can use normal WPA/WPA2 Wi-Fi. melonDS uses your computer's own connection."
)

// DNSPadded: an IPv4 address as the DS settings take it, each part three digits ("66.42.113.101" ->
// "066.042.113.101"); empty or not an address -> DefaultDNSPadded.
func DNSPadded(ip string) string {
	parts := strings.Split(strings.TrimSpace(ip), ".")
	if len(parts) != 4 {
		return DefaultDNSPadded
	}
	for k, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return DefaultDNSPadded
		}
		parts[k] = fmt.Sprintf("%03d", n)
	}
	return strings.Join(parts, ".")
}

// DNSText: the /dns reply and the body of the /help topic "DNS and Wi-Fi" (one home). dnsIP = the config's dns_ip.
func DNSText(dnsIP string) string {
	return strings.Join([]string{
		dnsNeeds,
		"DNS: `" + DNSPadded(dnsIP) + "` for Primary and Secondary DNS, with Auto-obtain DNS: No.",
		"Select your system below for the steps.",
	}, "\n")
}

// dnsSections: the select's options, in the owner's order.
var dnsSections = []struct{ Value, Label string }{
	{"ds", "DS / DS Lite"},
	{"dsi", "DSi"},
	{"3ds", "3DS / 2DS"},
	{"melonds", "melonDS"},
	{"restore", "Played on Wiimmfi or Nintendo WFC before?"},
	{"errors", "Other errors"},
}

// DNSSelect: the "Which system?" select (current = the section shown, marked as default).
func DNSSelect(current string) discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	for _, s := range dnsSections {
		opts = append(opts, discordgo.SelectMenuOption{Label: s.Label, Value: s.Value, Default: s.Value == current})
	}
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
		CustomID: dnsSelectID, Placeholder: "Which system?", Options: opts}}}
}

// DNSSection: one section of the owner's join instructions ("" for an unknown one). dns = DNSPadded, restoreURL =
// the restore page, owner = the owner's mention.
func DNSSection(section, dns, restoreURL, owner string) string {
	dnsSteps := []string{"3. Auto-obtain DNS: No", "   Primary and Secondary DNS: `" + dns + "`", "4. Save > Test Connection",
		"5. In the game, go online once. Then select **Link my game**."} // the test alone doesn't count as being online
	var lines []string
	switch section {
	case "ds":
		lines = append([]string{"**DS / DS Lite**",
			"1. In game: Multiplayer > Settings > Yes",
			"2. In the game's Settings: Nintendo Wi-Fi Connection Settings > Connection 1 > Search for an Access Point (do NOT hit manual) > your network"},
			dnsSteps...)
	case "dsi":
		lines = append([]string{"**DSi**",
			"Use the console's System Settings, not the game's:",
			"1. System Settings > Internet > Connection Settings > Advanced Setup > Connection 4, 5 or 6 (1-3 only work with open or WEP)",
			"2. Set up your network"}, dnsSteps...)
	case "3ds":
		lines = append([]string{"**3DS / 2DS**",
			"Use the console's System Settings, not the game's:",
			"1. System Settings > Internet Settings > Connection Settings (the big button, NOT Nintendo DS Connections) > Connection 1",
			"2. Set up your network"}, append(dnsSteps, "Our DNS is only for the game: set Auto-obtain DNS back to Yes for other online use.")...)
	case "melonds":
		lines = append([]string{"**Emulator: melonDS**",
			"1. In game: Multiplayer > Settings > Yes",
			"2. In the game's Settings: Nintendo Wi-Fi Connection Settings > Connection 1 > Search for an Access Point > melonAP"},
			dnsSteps...)
	case "restore":
		lines = []string{"**Played on Wiimmfi or Nintendo WFC before?**",
			"Don't erase anything. You keep your old friend code.",
			"1. Connect once. You'll get error 60000, that's expected.",
			"2. Within 24 hours, and before battling anyone, put your friend code and in-game name here: " + restoreURL,
			"3. Connect again",
			"If the page says it didn't work, message " + owner}
	case "errors":
		lines = []string{"**Other errors**",
			"Any other code: select **I have an error code**",
			"20100 / 20110: DNS wrong or still on auto. Recheck the DNS.",
			"23502: Usually DNS too. Recheck it first.",
			"52xxx, 53xxx, 003-xxxx (3DS): Recheck the DNS first.",
			"50xxx, 51xxx: Wi-Fi/router problem. A DSi needs Advanced Setup, Connection 4, 5 or 6 for WPA/WPA2 Wi-Fi.",
			"54xxx: the console lost its Wi-Fi.",
			"Other codes starting with 23: Wait a few minutes and try again. Still there? Message " + owner + " with the code."}
	default:
		return ""
	}
	return strings.Join(lines, "\n")
}

// cmdDNS: the public /dns reply with the system select (no pings).
func (b *Bot) cmdDNS(i *discordgo.InteractionCreate) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: DNSText(b.cfg().DNSIP), Components: []discordgo.MessageComponent{DNSSelect("")},
			AllowedMentions: noMentions()}}); err != nil {
		log.Printf("dns reply: %v", err)
		return
	}
	b.stickyPosted(i.ChannelID)
}

// onDNSSelect: a system picked (under /dns or on the help card): that section privately, with the select to pick
// another (a new private message from a public post, the same message turned on a private one).
func (b *Bot) onDNSSelect(i *discordgo.InteractionCreate) {
	section := ""
	if v := i.MessageComponentData().Values; len(v) > 0 {
		section = v[0]
	}
	cfg := b.cfg()
	text := DNSSection(section, DNSPadded(cfg.DNSIP), cfg.Restore(), cfg.OwnerContact())
	if text == "" {
		b.replyEphemeral(i, "Pick a system from the list under `/help` > **Connection help**.")
		return
	}
	comps := []discordgo.MessageComponent{DNSSelect(section)}
	switch section {
	case "ds", "dsi", "3ds", "melonds":
		comps = append(comps, linkFirstButtons()...)
	case "errors":
		comps = append(comps, buttonRow(errorCodeButton())...)
	}
	if fromEphemeral(i) { // the help card: keep the way back to the other topics
		comps = append(comps, HelpMenu(HelpConnection))
	}
	if err := b.respondPrivate(i, &discordgo.InteractionResponseData{Content: text, Embeds: []*discordgo.MessageEmbed{},
		Components: comps}); err != nil {
		log.Printf("dns section: %v", err)
	}
}

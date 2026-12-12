package main

import (
	"strings"

	"github.com/bwmarrin/discordgo"
)

// /dns (batch 14): our DNS value (config dns_ip) and connection tips, as a public help reply. With no dns_ip in the
// config the value line says to ask a mod.

var dnsCommand = &discordgo.ApplicationCommand{Name: "dns", Description: "The DNS to enter in the game, and connection tips"}

// DNSText: the /dns reply.
func DNSText(dnsIP string) string {
	value := "Our DNS: **ask a mod** (it isn't set in the bot yet)."
	if dnsIP != "" {
		value = "Our DNS: `" + dnsIP + "`"
	}
	return strings.Join([]string{
		"**Connecting Fossil Fighters: Champions**",
		value,
		"**Where:** in the game: Wi-Fi menu > Nintendo WFC Settings > Nintendo Wi-Fi Connection Settings > your connection. " +
			"Set **Auto-obtain DNS: No**, then **Primary DNS and Secondary DNS both to the same value** above. Save and run the connection test.",
		"**Real DS / DS Lite / DSi:** DS games only join an **Open** (no password) or **WEP** Wi-Fi. WPA/WPA2 doesn't work, also for DS games on a 3DS.",
		"**3DS / 2DS:** put the DNS in System Settings > Internet Settings > Nintendo DS Connections (not your normal 3DS connection, which stays on Auto).",
		"**Phone hotspot:** a hotspot works if it can be Open or WEP. Turn the phone's hotspot power saving / auto-off off and keep the phone awake, " +
			"or it drops the console mid-battle.",
		"**melonDS:** set the DNS in the game's own WFC settings as above, not in your PC's network settings. Its built-in Wi-Fi needs no password.",
		"**Delta:** if Delta's settings let you choose a Wi-Fi Connection server or DNS, enter ours there; otherwise set it in the game's WFC settings as above.",
		"An error code? `/error code:<number>`.",
	}, "\n")
}

func (b *Bot) cmdDNS(i *discordgo.InteractionCreate) { b.replyPublic(i, DNSText(b.cfg().DNSIP)) }

package main

import (
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// /error code:<n> (batch 14): fix steps for the error codes Fossil Fighters: Champions shows online, from the table
// below. Nothing is looked up live (no Wiimmfi or WiiLink calls). The reply is public: it is help text.
//
// MODS: this table is the one place to edit. Each entry is a code range [From, To] (one code: From == To); the
// narrowest range containing the code wins, so a single code can override its range. Src says where the meaning
// comes from; "unverified" means we have no source for it and the text says so. Don't add meanings without a source.
// Keep it in step with the server's /ffc/errors page (wwfc api/ffc_info_pages.go), which uses the same sources:
//   DSi manual    = Nintendo DSi Operations Manual, "Error Code List" (pages 50-51)
//   Nintendo a_id = Nintendo support pages (en-americas-support.nintendo.com, answer id)
//   ops notes     = what we saw on this server (wfc-server-FFC FFC.md, ops logs)
//   decomp        = the FFC decompilation (relayed by the decomp chat)
//   DWC structure = how DWC builds a code: 6xxxx login, 8xxxx matchmaking, and the GameSpy part in the thousands
//                   digit (x6xxx = NAT negotiation). It tells WHICH step failed, not why.

// ErrorEntry is one row of the error table.
type ErrorEntry struct {
	From, To int
	Title    string
	Fix      string
	DNS      bool   // the fix involves the DNS: /error adds our DNS value (dns_ip)
	Src      string // where the meaning comes from (not shown to players)
}

// restorePage: where the self-service restore page's URL goes in a Fix text. ErrorTextURL puts the configured
// restore_url there (config_batch16.go; default DefaultRestoreURL, the page so far).
const restorePage = "{restore_url}"

// ErrorTable: mods edit here.
var ErrorTable = []ErrorEntry{
	{60000, 60000, "Your save was used on another online service",
		"Your save was online on another server before (Nintendo WFC, Wiimmfi, WiiLink or another one) and still remembers its old friend code. " +
			"This is expected the first time.\n" +
			"**Fix:** within 24 hours, and before you battle anyone, enter your OLD friend code and in-game name on the restore page: " + restorePage + " , then connect again. Don't erase anything.\n" +
			"No old friend code, or more than 24 hours passed? Ask a mod here: they can move your old friend code for you. " +
			"If you'd rather start fresh, a mod can help you set up a new profile (new friend code: your friends add you again).",
		false, "ops notes 2026-11-28 + wwfc api/ffc_restore_fc.go (profile id mismatch at login, DWCi_GPConnectCallback)"},
	{60001, 60999, "Login problem",
		"A 60xxx code comes from the login step. The usual cause is the same as **60000**: the save was used on another online service. " +
			"Try the restore page: " + restorePage + " . If it doesn't help, ask a mod with the exact code.",
		false, "DWC structure (6xxxx = login); the shared cause with 60000 is unverified"},
	{20100, 20103, "Can't reach the server (DNS)",
		"The game tried Nintendo's old servers instead of ours, or couldn't reach any server. Your DNS is wrong or still on Auto.\n" +
			"**Fix:** in the game's Nintendo WFC Settings, open your connection, set Auto-obtain DNS to **No** and both Primary and Secondary DNS to our DNS, save, and run the connection test.",
		true, "Nintendo a_id 4279 (20100); DSi manual 020100-020999 (can't connect to Nintendo WFC); ops notes"},
	{20110, 20110, "Can't reach the server (DNS)",
		"The game reached Nintendo's old (closed) service instead of ours. Your DNS is wrong or still on Auto.\n" +
			"**Fix:** set Auto-obtain DNS to **No** and both Primary and Secondary DNS to our DNS, save, and test again.",
		true, "Nintendo a_id 4522 (20110: Nintendo WFC service ended); ops notes"},
	{20000, 20999, "Couldn't connect to the online service",
		"Usually the DNS. Check both Primary and Secondary DNS are our DNS (Auto-obtain DNS: No), then try again.",
		true, "DSi manual 020100-020999 (could not connect to Nintendo WFC)"},
	{23502, 23502, "Can't reach the server (DNS)",
		"Seen on this server only when the DNS was left on Auto. Recheck it first: Auto-obtain DNS **No**, both DNS set to ours.",
		true, "ops notes 2026-11-28"},
	{23000, 23999, "The connection to the server timed out",
		"The server didn't answer in time: it was busy, restarting, or your connection dropped. Wait a few minutes and try again. " +
			"If it keeps happening, recheck your DNS and tell us here with the code.",
		true, "DSi manual 023000-025999 (servers busy or under maintenance); \"timed out\" wording unverified"},
	{24000, 25999, "The server is busy",
		"The server is busy or down for maintenance. Wait a few minutes and try again; tell us here if it lasts.",
		false, "DSi manual 023000-025999"},
	{31000, 32999, "Connection problem (unconfirmed code)",
		"We haven't confirmed what this code means for Fossil Fighters: Champions. Recheck your Wi-Fi and DNS settings, run the connection test, and try again. " +
			"If it comes back, tell us here with the exact code and what you were doing.",
		true, "unverified: no DS source found; not in the DSi manual"},
	{50000, 50099, "No access point found",
		"The console found no Wi-Fi network. Move closer to the router and check it is on and broadcasting 2.4 GHz.",
		false, "DSi manual 050000-050099"},
	{51000, 51099, "Wi-Fi network name not found",
		"The network name (SSID) saved in the game doesn't match your router. Search for the access point again in the game's Nintendo WFC Settings." + realDSWiFi,
		false, "DSi manual 051000-051099"},
	{51100, 51199, "Couldn't join the Wi-Fi",
		"Wrong security key, or a security type the console can't use." + realDSWiFi,
		false, "DSi manual 051100-051199; Nintendo a_id 3145 (51110-51112: key changed)"},
	{51200, 51299, "The Wi-Fi is full",
		"The router has as many devices as it allows. Disconnect one and try again.",
		false, "DSi manual 051200-051299"},
	{51000, 51999, "Couldn't join the Wi-Fi",
		"The console couldn't join your Wi-Fi network: wrong key, security type, or router settings." + realDSWiFi,
		false, "DSi manual 051000-051399"},
	{52000, 52099, "No address from the router (DHCP)",
		"Joined the Wi-Fi but got no address. Check DHCP is on in your router, or set an IP address by hand; recheck the security settings.",
		false, "DSi manual 052000-052099; Nintendo a_id 3140 (52000-52002)"},
	{52000, 52999, "Joined the Wi-Fi, but no internet",
		"The connection test failed after joining the Wi-Fi: no internet, DNS, proxy or a firewall. Recheck the DNS (both set to ours), " +
			"that no proxy is set, and that your router lets the console out. A phone hotspot: keep the phone awake and turn its power saving off.",
		true, "DSi manual 052100-052799; Nintendo a_id 3151 (52210-52212)"},
	{53000, 54299, "Wi-Fi connection dropped",
		"Communication error or the Wi-Fi connection dropped. Move closer to the router, reduce interference, and try again.",
		false, "DSi manual 053000-053299, 054000-054299"},
	{80430, 80430, "Couldn't reach the other player",
		"The game couldn't connect to your opponent. Try again. If you and the other player are on the same home Wi-Fi this is common: " +
			"put one console on a different network (for example a phone hotspot).",
		false, "ops notes 2026-11-28; wwfc FFC.md same-home NATNEG"},
	{80431, 80431, "Matchmaking gave up",
		"No match was found in about a minute. Try again, or ask someone here for a friend battle.",
		false, "decomp: ov000/DWCi_MatchProcess.c (60 s), relayed 2026-12-05"},
	{86420, 86420, "The connection to your opponent failed",
		"In Battle with Anyone the game already retried several times by itself. In a friend battle there is no second try: both go back and start again. " +
			"Two consoles on the same home Wi-Fi: put one on a different network.",
		false, "decomp: DWCi_ProcessNNFailure / DWCi_NNCompletedCallback; Nintendo UK Wii support page 86420"},
	{86000, 86999, "Couldn't connect to your opponent (NAT)",
		"The direct connection between the two consoles failed (NAT negotiation). Both try again; if it keeps failing, one of you switches networks " +
			"(for example a phone hotspot). Strict routers or two consoles behind one home connection cause this most.",
		false, "DWC structure (8xxxx matchmaking, x6xxx NAT negotiation); exact sub-codes unverified"},
	{80000, 89999, "Matchmaking problem",
		"Something failed while finding or connecting to an opponent. Try again; if one code keeps coming back, tell us here with it.",
		false, "DWC structure (8xxxx = matchmaking); exact sub-codes unverified"},
}

// realDSWiFi: the security-type note for Wi-Fi errors.
const realDSWiFi = "\nOn a real DS, DS Lite or DSi running a DS game (also DS games on a 3DS): only an **Open** (no password) or **WEP** network works. " +
	"WPA/WPA2 doesn't, even on a 3DS. melonDS and Delta don't have this limit."

// threeDSEntry: 003-xxxx codes come from the 3DS's own connection test, not the DS game.
var threeDSEntry = ErrorEntry{Title: "3DS system error (not the DS game)",
	Fix: "003-xxxx comes from the 3DS's own internet settings. DS games on a 3DS use their own settings: System Settings > Internet Settings > " +
		"Nintendo DS Connections > Connection 1. Put the DNS there and test it there. Set your normal 3DS connection's DNS back to Auto.",
	DNS: true, Src: "wwfc /ffc/errors page; Nintendo a_id 939 (003-1100..1199)"}

// discordInvite: the FFC Discord (same link as the server's pages).
const discordInvite = "https://discord.gg/Qrtjxj4"

// LookupError: the entry for what the player typed ("60000", "060000", "86 420", "003-2002"). ok=false: unknown or
// not a code.
func LookupError(typed string) (code string, e ErrorEntry, ok bool) {
	t := strings.TrimSpace(typed)
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, t)
	if digits == "" || len(digits) > 7 {
		return "", ErrorEntry{}, false
	}
	if strings.HasPrefix(digits, "003") && len(digits) == 7 {
		return digits[:3] + "-" + digits[3:], threeDSEntry, true
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return "", ErrorEntry{}, false
	}
	code = strconv.Itoa(n)
	best := -1
	for k, row := range ErrorTable {
		if n < row.From || n > row.To {
			continue
		}
		if best < 0 || row.To-row.From < ErrorTable[best].To-ErrorTable[best].From {
			best = k
		}
	}
	if best < 0 {
		return code, ErrorEntry{}, false
	}
	return code, ErrorTable[best], true
}

// ErrorText: the /error reply with the default restore page. dnsIP = the config's dns_ip ("" = ask a mod).
func ErrorText(typed, dnsIP string) string { return ErrorTextURL(typed, dnsIP, DefaultRestoreURL) }

// ErrorTextURL is ErrorText with the configured restore page URL (restore_url).
func ErrorTextURL(typed, dnsIP, restoreURL string) string {
	code, e, ok := LookupError(typed)
	if !ok {
		shown := code
		if shown == "" {
			shown = truncRunes(strings.TrimSpace(typed), 20)
		}
		return fmt.Sprintf("**Error %s**\nWe don't have fix steps for that code yet. Check that your DNS is set (`/dns`), run the connection test in the game's "+
			"Nintendo WFC Settings, and try again. Still stuck? Ask in this Discord with the code and what you were doing (%s).", escapeName(shown), discordInvite)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "**Error %s: %s**\n%s", code, e.Title, strings.ReplaceAll(e.Fix, restorePage, restoreURL))
	if e.DNS {
		if dnsIP != "" {
			fmt.Fprintf(&sb, "\nOur DNS: `%s` (Primary and Secondary the same). More tips: `/dns`.", dnsIP)
		} else {
			sb.WriteString("\nOur DNS: ask a mod. More tips: `/dns`.")
		}
	}
	if strings.HasPrefix(e.Src, "unverified") {
		sb.WriteString("\n-# This code's meaning is not confirmed.")
	}
	return truncRunes(sb.String(), 1900)
}

var errorCommand = &discordgo.ApplicationCommand{Name: "error", Description: "Fix steps for an error code the game shows (e.g. 60000)",
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "code", Description: "The error code, e.g. 60000 or 86420", Required: true, MaxLength: 12},
	}}

// cmdError answers publicly (help text, no pings).
func (b *Bot) cmdError(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.replyPublic(i, ErrorTextURL(optString(opts, "code"), b.cfg().DNSIP, b.cfg().Restore()))
}

// replyPublic: a public interaction answer with no pings.
func (b *Bot) replyPublic(i *discordgo.InteractionCreate, text string) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, AllowedMentions: noMentions()},
	}); err != nil {
		log.Printf("public reply: %v", err)
	}
}

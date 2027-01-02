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
// Batch 17b: mods (batch 21: of any approved server) edit the titles and steps in Discord (/mod bot error-edit, errorcodes_db.go); that copy
// lives in the bot database, seeded from this table, and wins. This table stays the fallback (database down) and the
// seed for codes added here later.
//
// The Go table (developers edit it here; mods use /mod bot error-edit). Each entry is a code range [From, To] (one code:
// From == To); the narrowest range containing the code wins, so a single code can override its range. Src says where the meaning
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

// numberedStep: "1. ..." .. "9. ...".
func numberedStep(l string) bool {
	return len(l) > 2 && l[0] >= '1' && l[0] <= '9' && l[1] == '.' && l[2] == ' '
}

// restorePage: where the self-service restore page's URL goes in a Fix text. ErrorTextURL puts the configured
// restore_url there (config_batch16.go; default DefaultRestoreURL, the page so far).
const restorePage = "{restore_url}"

// Team Plaza's connection errors (batch 150): 40455 a search, 40755 your own team, 41155 opening a team or a random one.
const (
	plazaFix = "Your team is safe. The game drops this connection when you haven't used it for about 2 minutes.\n" +
		"1. Leave Nintendo Wi-Fi Connection\n" +
		"2. Connect again\n" +
		"3. Search, check or remove your team within 2 minutes\n" +
		"A Plaza battle takes longer than that, so do this after each one."
	plazaSrc = "decomp: Sake result codes (x55 = connection error) and ov000/CPSi_SslPeriodical (119.8 s); ops notes 2026-12-25"
)

// openWiFiFix: codes starting with 5, but not 52 to 54 (there the console has joined the Wi-Fi).
const openWiFiFix = "Your Wi-Fi. Check the password and stay close to the router. A DS or DS Lite needs an open or WEP network; a DSi (Advanced Setup, Connection 4, 5 or 6) or 3DS can also use WPA/WPA2."

// droppedWiFiFix (batch 185): the console was on the Wi-Fi and lost it, for example during a Team Plaza battle (54010).
const droppedWiFiFix = "Your console lost its Wi-Fi while you were online.\n" +
	"1. Connect again\n" +
	"2. Play close to the router\n" +
	"3. Keep the console charged and its lid open\n" +
	"4. On a phone hotspot, keep the phone's screen on: some switch off when idle\n" +
	"Still happening? Try another network. If you get it there too, tell us here with the time and what you play on."

// ErrorTable: the built-in table (the seed and fallback of the mods' copy, errorcodes_db.go).
var ErrorTable = []ErrorEntry{
	{60000, 60000, "Your save was used on another online service",
		"Your save was online on another server before (Nintendo WFC, Wiimmfi, WiiLink or another one). That's expected. Don't erase anything: you keep your old friend code.\n" +
			"1. Connect once. You'll get error 60000, that's expected.\n" +
			"2. Within 24 hours, and before battling anyone, put your friend code and in-game name here: " + restorePage + "\n" +
			"3. Connect again\n" +
			"If the page says it didn't work, message " + ownerContactToken + ".\n" +
			"No old friend code, or more than 24 hours passed? Message " + ownerContactToken + ": they can move your old friend code for you, or give you a new friend code.",
		false, "owner's join instructions 2026-12-13; ops notes 2026-11-28 + wwfc api/ffc_restore_fc.go (profile id mismatch at login, DWCi_GPConnectCallback)"},
	{60001, 60999, "Login problem",
		"A 60xxx code comes from the login step. The usual cause is the same as **60000**: the save was used on another online service. " +
			"Try the restore page: " + restorePage + " . If it doesn't help, message " + ownerContactToken + " with the exact code.",
		false, "DWC structure (6xxxx = login); the shared cause with 60000 is unverified"},
	{20100, 20103, "Can't reach the server (DNS)",
		"DNS wrong or still on auto. Recheck the DNS.",
		true, "owner's join instructions 2026-12-13; Nintendo a_id 4279 (20100); DSi manual 020100-020999"},
	{20110, 20110, "Can't reach the server (DNS)",
		"DNS wrong or still on auto. Recheck the DNS.",
		true, "owner's join instructions 2026-12-13; Nintendo a_id 4522 (20110)"},
	{20000, 20999, "Couldn't connect to the online service",
		"Usually the DNS. Check both Primary and Secondary DNS are our DNS (Auto-obtain DNS: No), then try again.",
		true, "DSi manual 020100-020999 (could not connect to Nintendo WFC)"},
	{23502, 23502, "Can't reach the server (DNS)",
		"Usually DNS too. Recheck it first.",
		true, "owner's join instructions 2026-12-13; ops notes 2026-11-28"},
	{23000, 23999, "Connection problem",
		"Wait a few minutes and try again. Still there? Message " + ownerContactToken + " with the code.",
		false, "owner 2026-12-31; DSi manual 023000-025999"},
	{24000, 25999, "The server is busy",
		"The server is busy or down for maintenance. Wait a few minutes and try again; tell us here if it lasts.",
		false, "DSi manual 023000-025999"},
	{31000, 32999, "Connection problem (unconfirmed code)",
		"We haven't confirmed what this code means for Fossil Fighters: Champions. Recheck your Wi-Fi and DNS settings, run the connection test, and try again. " +
			"If it comes back, tell us here with the exact code and what you were doing.",
		true, "unverified: no DS source found; not in the DSi manual"},
	{50000, 50099, "No access point found",
		openWiFiFix,
		false, "owner's join instructions 2026-12-13 (codes starting with 5); DSi manual 05xxxx"},
	{51000, 51099, "Wi-Fi network name not found",
		openWiFiFix,
		false, "owner's join instructions 2026-12-13 (codes starting with 5); DSi manual 05xxxx"},
	{51100, 51199, "Couldn't join the Wi-Fi",
		openWiFiFix,
		false, "owner's join instructions 2026-12-13 (codes starting with 5); DSi manual 05xxxx"},
	{51200, 51299, "The Wi-Fi is full",
		"Disconnect another device from the Wi-Fi, then try again.",
		false, "owner 2026-12-31; DSi manual 05xxxx"},
	{51000, 51999, "Couldn't join the Wi-Fi",
		openWiFiFix,
		false, "owner's join instructions 2026-12-13 (codes starting with 5); DSi manual 05xxxx"},
	{52000, 52099, "No address from the router (DHCP)",
		"Recheck the DNS, then your router.",
		true, "owner 2026-12-25 (the console is on the Wi-Fi already); DSi manual 05xxxx"},
	{52000, 52999, "Joined the Wi-Fi, but no internet",
		"Recheck the DNS, then your router.",
		true, "owner 2026-12-25 (the console is on the Wi-Fi already); DSi manual 05xxxx"},
	{53000, 53299, "Joined the Wi-Fi, but no internet",
		"Recheck the DNS, then your router.",
		true, "decomp: ov000/GetNotFoundInet (53000/53100/53200 = the connection test failed, as 52xxx)"},
	{53000, 54299, "Wi-Fi connection dropped", // 54000-54299: 53xxx has its own row above; the range stays, as the live table has it
		droppedWiFiFix,
		false, "DSi manual 054000-054299; decomp: ov000/DWC_UpdateConnection (54000 + connection: the access point is gone); ops notes 2026-12-29 (54010 in Plaza battles)"},
	{50000, 59999, "Wi-Fi/router problem",
		openWiFiFix,
		false, "owner's join instructions 2026-12-13 (codes starting with 5)"},
	{40455, 40455, "Team Plaza lost its connection", plazaFix, false, plazaSrc},
	{40755, 40755, "Team Plaza lost its connection", plazaFix, false, plazaSrc},
	{41155, 41155, "Team Plaza lost its connection", plazaFix, false, plazaSrc},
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
	// Batch 36 (owner): the seed adds this row to the database copy (ON CONFLICT DO NOTHING: a row a mod made for
	// 91010 stays as they wrote it).
	{91010, 91010, "Couldn't keep the connection to the friend server",
		"Check your friend roster: delete your own friend code if it's in there. Then restart the game or emulator. " +
			"Don't reset the DS Wi-Fi settings: that gives you a new friend code.",
		false, "ops notes 2026-12-15 (player report, melonDS): own friend code in the roster, GP connection dropped at login; wwfc gpcm/friend.go"},
}

// threeDSEntry: 003-xxxx codes come from the 3DS's own connection test, not the DS game.
var threeDSEntry = ErrorEntry{Title: "3DS system error (not the DS game)",
	Fix: "003-xxxx comes from the 3DS's own connection test, before the game reaches us. Recheck the DNS: System Settings > Internet Settings > " +
		"Connection Settings (the big button, not Nintendo DS Connections) > Connection 1. Then save and test again.",
	DNS: true, Src: "wwfc /ffc/errors page; Nintendo a_id 939 (003-1100..1199)"}

// discordInvite: the FFC Discord (same link as the server's pages).
const discordInvite = "https://discord.gg/Qrtjxj4"

// LookupError: the entry for what the player typed ("60000", "060000", "86 420", "003-2002"). ok=false: unknown or
// not a code.
func LookupError(typed string) (code string, e ErrorEntry, ok bool) {
	return LookupErrorIn(ErrorTable, typed)
}

// LookupErrorIn is LookupError in a given table (batch 17b: the mods' copy in the database, errorcodes_db.go).
func LookupErrorIn(table []ErrorEntry, typed string) (code string, e ErrorEntry, ok bool) {
	digits := fcDigits(typed)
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
	for k, row := range table {
		if n < row.From || n > row.To {
			continue
		}
		if best < 0 || row.To-row.From < table[best].To-table[best].From {
			best = k
		}
	}
	if best < 0 {
		return code, ErrorEntry{}, false
	}
	return code, table[best], true
}

// ErrorText: the /error reply with the default restore page. dnsIP = the config's dns_ip ("" = ask a mod).
func ErrorText(typed, dnsIP string) string { return ErrorTextURL(typed, dnsIP, DefaultRestoreURL) }

// ErrorTextURL is ErrorText with the configured restore page URL (restore_url).
func ErrorTextURL(typed, dnsIP, restoreURL string) string {
	return ErrorTextIn(ErrorTable, typed, dnsIP, restoreURL)
}

// ErrorTextIn is ErrorTextURL from a given table (batch 17b: the mods' copy in the database, errorcodes_db.go), with
// the default owner contact.
func ErrorTextIn(table []ErrorEntry, typed, dnsIP, restoreURL string) string {
	return ErrorTextOwner(table, typed, dnsIP, restoreURL, DefaultOwnerContactName)
}

// ErrorTextFor: the /error reply with the config's DNS, restore page and owner contact.
func ErrorTextFor(cfg *Config, table []ErrorEntry, typed string) string {
	return ErrorTextOwner(table, typed, cfg.DNSIP, cfg.Restore(), cfg.OwnerContact())
}

// ErrorTextOwner is ErrorTextIn with the owner's contact name (batch 27: {owner_contact} in a fix text; numbered
// steps "1. ..." keep their number instead of a bullet).
func ErrorTextOwner(table []ErrorEntry, typed, dnsIP, restoreURL, owner string) string {
	code, e, ok := LookupErrorIn(table, typed)
	if !ok {
		shown := code
		if shown == "" {
			shown = truncRunes(strings.TrimSpace(typed), 20)
		}
		return fmt.Sprintf("**Error %s**\n• No fix steps for this code yet.\n• Check your DNS (select **Connection help**) and run the connection test.\n"+
			"• Still stuck? Ask in this Discord with the code and what you were doing (%s).", escapeName(shown), discordInvite)
	}
	// Batch 20: the table's text is kept as it is (mods edit it); each of its lines becomes a bullet.
	var sb strings.Builder
	fmt.Fprintf(&sb, "**Error %s: %s**", code, e.Title)
	fix := strings.ReplaceAll(strings.ReplaceAll(e.Fix, restorePage, restoreURL), ownerContactToken, owner)
	for _, l := range strings.Split(fix, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		} else if numberedStep(l) {
			sb.WriteString("\n" + l)
		} else {
			sb.WriteString("\n• " + l)
		}
	}
	if e.DNS { // batch 27: the DNS as the owner's instructions give it
		fmt.Fprintf(&sb, "\n• DNS: `%s` for Primary and Secondary DNS, with Auto-obtain DNS: No. Steps: select **Connection help**.", DNSPadded(dnsIP))
	}
	if strings.HasPrefix(e.Src, "unverified") {
		sb.WriteString("\n-# This code's meaning is not confirmed.")
	}
	return truncRunes(sb.String(), 1900)
}

// cmdError answers privately (batch 198; mods post help for a player from Mod tools). Batch 51 (bot audit R2): a defer first, then ONE read of
// the table (each read can wait 2 s on a slow database; two of them before the answer missed Discord's 3 s).
func (b *Bot) cmdError(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	table := b.errorTable()
	b.countUsage(UsageErrorCode, ErrorCodeUsageName(table, optString(opts, "code"))) // batch 38: code and count only
	code := optString(opts, "code")
	b.editReplyComps(i, ErrorTextFor(b.cfg(), table, code), errorHelpButtons(table, code)) // batch 17b: mods' table; batch 27: owner contact
}

// errorHelpButtons: **Connection help** under an answer that names it: the DNS is part of the fix, or the code isn't known.
func errorHelpButtons(table []ErrorEntry, typed string) []discordgo.MessageComponent {
	if _, e, ok := LookupErrorIn(table, typed); ok && !e.DNS {
		return nil
	}
	return buttonRow(HelpButton(HelpConnection))
}

// The form behind **I have an error code** (batch 198): on a phone a player can't type a command where the button is, and the bot
// can't read a photo of the error.
const (
	errorFormID    = uxPrefix + "ecm"
	errorCodeField = "code"
)

func errorCodeButton() discordgo.MessageComponent {
	return discordgo.Button{Label: "I have an error code", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "ec"}
}

// openErrorForm: the form (it must be the first answer to a press).
func (b *Bot) openErrorForm(i *discordgo.InteractionCreate) {
	form := &discordgo.InteractionResponseData{CustomID: errorFormID, Title: "I have an error code",
		Components: buttonRow(discordgo.TextInput{CustomID: errorCodeField, Label: "The code the game shows", Style: discordgo.TextInputShort,
			Placeholder: "60000", Required: true, MinLength: 3, MaxLength: 20})}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal, Data: b.sayData(i, form)}); err != nil {
		log.Printf("error form: %v", err)
	}
}

// onErrorForm: the code came back: the fix steps, privately, on the card the form was opened from.
func (b *Bot) onErrorForm(i *discordgo.InteractionCreate, d discordgo.ModalSubmitInteractionData) {
	code := ModalValues(d.Components)[errorCodeField]
	b.deferPrivate(i) // the table can be slow (cmdError)
	table := b.errorTable()
	b.countUsage(UsageErrorCode, ErrorCodeUsageName(table, code))
	text, none := ErrorTextFor(b.cfg(), table, code), []*discordgo.MessageEmbed{} // the help card is an embed
	text, comps := b.say(i, text, append(buttonRow(HelpButton(HelpConnection), errorCodeButton()), HelpMenu(HelpConnection)))
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &text, Embeds: &none, Components: &comps,
		AllowedMentions: noMentions()}); err != nil {
		log.Printf("error form answer: %v", err)
	}
}

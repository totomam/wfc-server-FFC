package main

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

// Batch 27 (owner: "The /dns command is slightly wrong. Here are the join instructions"; "Instead of a mod it has to
// be specifically me"; "My username is @totomam"; /h2h "the 2nd it's not clear how to add"): the pure parts and the
// commands through onInteraction.

func TestBatch27DNSSections(t *testing.T) {
	if DNSPadded("66.42.113.101") != "066.042.113.101" || DNSPadded("") != DefaultDNSPadded || DNSPadded("x") != DefaultDNSPadded ||
		DNSPadded("1.2.3.4") != "001.002.003.004" {
		t.Fatal(DNSPadded("66.42.113.101"))
	}
	main := DNSText("66.42.113.101")
	if !strings.HasPrefix(main, "Needs: Multiplayer unlocked in story. DS and DS Lite need open or WEP Wi-Fi. DSi and 3DS can use normal WPA/WPA2 Wi-Fi. melonDS uses your computer's own connection.\n") ||
		!strings.Contains(main, "DNS: `066.042.113.101` for Primary and Secondary DNS, with Auto-obtain DNS: No.") ||
		!strings.Contains(main, "Select your system") || !strings.Contains(main, "Bonus Data: The original gifts are back.") {
		t.Fatal(main)
	}
	want := map[string][]string{
		"ds": {"**DS / DS Lite**", "1. In game: Multiplayer > Settings > Yes",
			"2. In the game's Settings: Nintendo Wi-Fi Connection Settings > Connection 1 > Search for an Access Point (do NOT hit manual) > your network",
			"3. Auto-obtain DNS: No", "Primary and Secondary DNS: `066.042.113.101`", "4. Save > Test Connection"},
		"dsi": {"**DSi**", "Use the console's System Settings, not the game's:",
			"1. System Settings > Internet > Connection Settings > Advanced Setup > Connection 4, 5 or 6 (1-3 only work with open or WEP)", "2. Set up your network", "Auto-obtain DNS: No"},
		"3ds": {"**3DS / 2DS**", "Use the console's System Settings, not the game's:",
			"1. System Settings > Internet Settings > Connection Settings (the big button, NOT Nintendo DS Connections) > Connection 1", "2. Set up your network", "4. Save > Test Connection"},
		"melonds": {"**Emulator: melonDS**", "> Search for an Access Point > melonAP", "Primary and Secondary DNS: `066.042.113.101`"},
		"restore": {"Don't erase anything. You keep your old friend code.", "1. Connect once. You'll get error 60000, that's expected.",
			"2. Within 24 hours, and before battling anyone, put your friend code and in-game name here: https://r.example/fc", "3. Connect again",
			"If the page says it didn't work, message @totomam"},
		"errors": {"20100 / 20110: DNS wrong or still on auto. Recheck the DNS.", "23502: Usually DNS too. Recheck it first.",
			"52xxx, 53xxx, 003-xxxx (3DS): Recheck the DNS first.", "50xxx, 51xxx: Wi-Fi/router problem.",
			"Other codes starting with 23: Verify you have read the directions carefully, then message @totomam directly"},
	}
	for _, sec := range dnsSections {
		s := DNSSection(sec.Value, DNSPadded("66.42.113.101"), "https://r.example/fc", DefaultOwnerContactName)
		for _, w := range want[sec.Value] {
			if !strings.Contains(s, w) {
				t.Errorf("%s: missing %q in\n%s", sec.Value, w, s)
			}
		}
		noEmojiOrMention(t, sec.Value, s)
		for _, bad := range []string{"hotspot", "Delta", "power saving", " mod"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s says %q", sec.Value, bad)
			}
		}
		if n := strings.Count(s, "\n") + 1; n > 8 || utf8.RuneCountInString(s) > 700 {
			t.Errorf("%s: %d lines, %d characters", sec.Value, n, utf8.RuneCountInString(s))
		}
	}
	if DNSSection("x", "", "", "") != "" || len(dnsSections) != 6 {
		t.Fatal("sections")
	}
	noEmojiOrMention(t, "main", main)
	for _, tp := range []string{HelpConnection, HelpDNS} {
		noEmojiOrMention(t, tp, HelpTopic(nil, tp))
	}
}

// emojiRune27: a rune in the Unicode emoji ranges (pictographs, symbols and dingbats, flags, variation selector,
// joiner); arrows, "·", "•" and "≈" are punctuation.
func emojiRune27(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF, r >= 0x2600 && r <= 0x27BF, r >= 0x2B00 && r <= 0x2BFF, r >= 0x2300 && r <= 0x23FF,
		r == 0xFE0F, r == 0x200D, r == 0x20E3, r >= 0x1F1E6 && r <= 0x1F1FF:
		return true
	}
	return false
}

// noEmojiOrMention: no Unicode emoji and no <@ mention.
func noEmojiOrMention(t *testing.T, name, s string) {
	t.Helper()
	for _, r := range s {
		if emojiRune27(r) {
			t.Errorf("%s: emoji %q", name, r)
		}
	}
	if strings.Contains(s, "<@") {
		t.Errorf("%s: a mention: %s", name, s)
	}
}

// The player-facing restore / 60000 texts send players to the owner by name, never to "a mod".
func TestBatch27OwnerNotMod(t *testing.T) {
	cfg := &Config{}
	if cfg.OwnerContact() != "@totomam" || (&Config{Batch27: Batch27{OwnerContactName: "@someone"}}).OwnerContact() != "@someone" {
		t.Fatal(cfg.OwnerContact())
	}
	for _, bad := range []string{"<@1>", "a`b", "**x**", strings.Repeat("x", 41)} {
		if errs := (&Config{Batch27: Batch27{OwnerContactName: bad}}).validateBatch27(); len(errs) == 0 {
			t.Error(bad)
		}
	}
	texts := map[string]string{
		"60000":      ErrorTextFor(cfg, ErrorTable, "60000"),
		"60123":      ErrorTextFor(cfg, ErrorTable, "60123"),
		"23400":      ErrorTextFor(cfg, ErrorTable, "23400"),
		"restore":    DNSSection("restore", DefaultDNSPadded, DefaultRestoreURL, cfg.OwnerContact()),
		"connection": HelpTopic(nil, HelpConnection),
	}
	for name, s := range texts {
		low := strings.ToLower(s)
		if strings.Contains(low, " mod ") || strings.Contains(low, " mod.") || strings.Contains(low, " mod:") || strings.Contains(low, "a mod") ||
			strings.Contains(s, "R-code") {
			t.Errorf("%s still sends players to a mod: %s", name, s)
		}
		noEmojiOrMention(t, name, s)
		if name != "connection" && !strings.Contains(s, "message @totomam") && !strings.Contains(s, "Message @totomam") {
			t.Errorf("%s: no owner contact: %s", name, s)
		}
	}
	s := texts["60000"]
	for _, w := range []string{"1. Connect once.", "2. Within 24 hours, and before battling anyone,", DefaultRestoreURL, "3. Connect again",
		"If the page says it didn't work, message @totomam.",
		"No old friend code, or more than 24 hours passed? Message @totomam: they can move your old friend code for you, or set you up with a new profile."} {
		if !strings.Contains(s, w) {
			t.Fatal(w, s)
		}
	}
	if strings.Contains(s, ownerContactToken) || strings.Contains(s, restorePage) || strings.Contains(s, "• 1.") {
		t.Fatal(s)
	}
	for _, code := range []string{"20100", "20110"} {
		if s := ErrorTextFor(cfg, ErrorTable, code); !strings.Contains(s, "DNS wrong or still on auto. Recheck the DNS.") || !strings.Contains(s, "`066.042.113.101`") {
			t.Fatal(s)
		}
	}
	if s := ErrorTextFor(cfg, ErrorTable, "23502"); !strings.Contains(s, "Usually DNS too. Recheck it first.") {
		t.Fatal(s)
	}
	for _, code := range []string{"50010", "51110", "59999"} {
		if s := ErrorTextFor(cfg, ErrorTable, code); !strings.Contains(s, "A DS or DS Lite needs an open or WEP network") || strings.Contains(s, "Delta") || strings.Contains(s, "hotspot") {
			t.Fatal(code, s)
		}
	}
	// Retention (owner: "I agree with your suggestions"): IPs cleared after 1 year; the rest kept; no 30-day sweep.
	if p := DataPolicyText(); strings.Contains(p, "IP addresses cleared after 30 days") || !strings.Contains(p, "IP addresses cleared after 1 year; friend codes, names, battle reports and device IDs kept") {
		t.Fatal(p)
	}
	// The old built-in rows are all still known (for the database update) and differ from the new ones.
	for _, old := range errorDefaultsBefore27 {
		found := false
		for _, e := range ErrorTable {
			if e.From == old.From && e.To == old.To {
				found = e.Fix != old.Fix
			}
		}
		if !found {
			t.Fatal(old.From, old.To)
		}
	}
}

func TestBatch27Commands(t *testing.T) {
	b, fd, _ := b17Bot(t)
	cfg := *b.cfg()
	cfg.DNSIP = "66.42.113.101"
	b.cfgp.Store(&cfg)
	// /dns: public, no pings, the select.
	b.onInteraction(b.s, slash(testMain, member("1"), "dns"))
	calls := fd.take()
	out := sentText(calls)
	var resp struct {
		Data struct {
			AllowedMentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(calls[0].Body), &resp)
	if !strings.Contains(out, `"custom_id":"dns:sys"`) || !strings.Contains(out, `"placeholder":"Which system?"`) || strings.Contains(out, `"flags":64`) ||
		!strings.Contains(out, "Played on Wiimmfi or Nintendo WFC before?") || resp.Data.AllowedMentions == nil ||
		len(resp.Data.AllowedMentions.Parse) != 0 || len(resp.Data.AllowedMentions.Users) != 0 {
		t.Fatal(out)
	}
	// A section: private, the select kept with the choice marked; on the private message it turns.
	b.onInteraction(b.s, selectMenu(testMain, member("1"), dnsSelectID, false, "restore"))
	out = sentText(fd.take())
	if !strings.Contains(out, `"type":4`) || !strings.Contains(out, `"flags":64`) || !strings.Contains(out, DefaultRestoreURL) ||
		!strings.Contains(out, "message @totomam") || !strings.Contains(out, `"value":"restore","description":"","default":true`) || !strings.Contains(out, `"parse":[]`) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, selectMenu(testMain, member("1"), dnsSelectID, true, "dsi"))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":7`) || !strings.Contains(out, "Connection 4, 5 or 6 (1-3 only work with open or WEP)") {
		t.Fatal(out)
	}
	// /help "DNS and Wi-Fi": the same text and the same select.
	b.onInteraction(b.s, button(testMain, member("1"), "ux:ht:"+HelpDNS))
	if out := sentText(fd.take()); !strings.Contains(out, "Bonus Data: The original gifts are back.") || !strings.Contains(out, `"custom_id":"dns:sys"`) ||
		!strings.Contains(out, "066.042.113.101") {
		t.Fatal(out)
	}
	// /h2h: yourself as the player without versus; the same player twice.
	b.onInteraction(b.s, slashUsers(testMain, member("1"), "h2h", "player", "1"))
	if out := sentText(fd.take()); !strings.Contains(out, "That's you. To compare two other players, add the **versus** option") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	b.cool.Reset()
	b.onInteraction(b.s, slashUsers(testMain, member("1"), "h2h", "player", "2", "versus", "2"))
	if out := sentText(fd.take()); !strings.Contains(out, "Pick two different players.") {
		t.Fatal(out)
	}
	// Batch 29: /h2h is /profile player:@x versus:@y.
	var prof *discordgo.ApplicationCommand
	for _, c := range commands {
		if c.Name == "profile" {
			prof = c
		}
	}
	if len(prof.Options) != 2 || prof.Options[0].Name != "player" || prof.Options[1].Name != "versus" ||
		prof.Options[0].Type != discordgo.ApplicationCommandOptionUser || prof.Options[1].Type != discordgo.ApplicationCommandOptionUser {
		t.Fatal(prof.Options)
	}
	if s := HelpTopic(nil, HelpData); !strings.Contains(s, "`/profile player:@x versus:@y`: x vs y") {
		t.Fatal(s)
	}
}

// slashUsers: a slash command with user options (name, id pairs), resolved like Discord sends them.
func slashUsers(guild string, m *discordgo.Member, name string, pairs ...string) *discordgo.InteractionCreate {
	var opts []*discordgo.ApplicationCommandInteractionDataOption
	res := &discordgo.ApplicationCommandInteractionDataResolved{Users: map[string]*discordgo.User{}}
	for k := 0; k+1 < len(pairs); k += 2 {
		opts = append(opts, &discordgo.ApplicationCommandInteractionDataOption{Name: pairs[k], Type: discordgo.ApplicationCommandOptionUser, Value: pairs[k+1]})
		res.Users[pairs[k+1]] = &discordgo.User{ID: pairs[k+1]}
	}
	i := slash(guild, m, name, opts...)
	d := i.Data.(discordgo.ApplicationCommandInteractionData)
	d.Resolved = res
	i.Data = d
	return i
}

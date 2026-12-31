package main

import "strings"

// What the bot keeps and for how long (batch 17c, owner-approved): the text of the /help topic "What the bot keeps" (batch 20), and of the
// README section the owner pastes into the rules post. Plain words for young players. Every period here is one the
// code really has: the bot itself deletes nothing on a timer (everything stays until /forget-me, /unlink or a mod);
// the game server clears IP addresses (also restore-request IPs) after `personalDataRetentionDays` (default 365 days,
// wwfc `purge`) and keeps friend codes, names, raw battle reports, device IDs and ownership checks (batch 27/28,
// owner: "I agree with your suggestions"); link codes expire after 15 minutes (wwfc FFC.md). If a period changes
// in the code, change it here too. Helper agents' new /help (batch 17a) can call DataPolicyText().

// policyURL is the whole privacy policy: on the same site as the restore page.
func policyURL(restore string) string {
	return strings.TrimSuffix(restore, "/restore_fc") + "/privacy"
}

// bansURL is the page where players look up a ban, on the same site.
func bansURL(restore string) string { return strings.TrimSuffix(restore, "/restore_fc") + "/bans" }

// DataPolicyText: "what the bot keeps and for how long" (batch 20: one short line per kind of data).
func DataPolicyText() string {
	return strings.Join([]string{
		"**What the bot keeps** (all of it: <" + policyURL(DefaultRestoreURL) + ">)",
		"• **Links** (game, friend code, name): until you unlink or delete your data (banned: until the ban ends). Link codes: 15 minutes.",
		"• **Matches, battles, tournaments**: kept, old too; after `/settings forget_me`: \"(deleted player)\".",
		"• **Rating, levels, seasons, badges, challenges, settings, home server**: until you delete your data.",
		"• **Looking for a battle**: up to 2 hours. **Playtime**, mods' \"one player\" marks: kept.",
		"• **Restore requests, ownership checks**: kept; IPs cleared after 1 year.",
		"• **Usage stats** (commands, board/tournament steps, online/hour; never by whom), **mod log**: kept.",                                                                                                                                // batch 53 (wording audit W83)
		"• **Game server**: IP addresses cleared after 1 year; friend codes, names, battle reports and device IDs kept; login history 2 years; recorded battles 90 days, then a private archive. Scrambled network ID (no address): 30 days.", // batch 48
		"**Never**: your chat (the bot can't read it), DMs (it never sends any), IPs or locations in the bot.",
	}, "\n")
}

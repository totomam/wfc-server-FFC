package main

import "context"

// Batch 27 (owner: "The /dns command is slightly wrong. Here are the join instructions"; "Instead of a mod it has to be
// specifically me"): the /error rows the owner's join instructions cover got new built-in texts (errorcodes.go):
// 20100-20103 and 20110, 23502, other 23xxx, the 5xxxx Wi-Fi rows (plus a 50000-59999 catch-all, added by the usual
// seed), 60000 and 60001-60999 (message the owner instead of a mod). The database copy (batch 17b) is seeded with
// ON CONFLICT DO NOTHING, so the old rows stay; UpdateErrorDefaults27 rewrites a row only while it still holds exactly
// the old built-in title and text and no mod edited it (edited_by empty). A mod's edit is never overwritten, and
// running it again changes nothing.

// realDSWiFiBefore27: the old Wi-Fi note (part of the old texts below).
const realDSWiFiBefore27 = "\nOn a real DS, DS Lite or DSi running a DS game (also DS games on a 3DS): only an **Open** (no password) or **WEP** network works. " +
	"WPA/WPA2 doesn't, even on a 3DS. melonDS and Delta don't have this limit."

// errorDefaultsBefore27: the built-in rows as they were before batch 27 (what an unedited database row holds).
var errorDefaultsBefore27 = []ErrorEntry{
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
	{23502, 23502, "Can't reach the server (DNS)",
		"Seen on this server only when the DNS was left on Auto. Recheck it first: Auto-obtain DNS **No**, both DNS set to ours.",
		true, "ops notes 2026-11-28"},
	{23000, 23999, "The connection to the server timed out",
		"The server didn't answer in time: it was busy, restarting, or your connection dropped. Wait a few minutes and try again. " +
			"If it keeps happening, recheck your DNS and tell us here with the code.",
		true, "DSi manual 023000-025999 (servers busy or under maintenance); \"timed out\" wording unverified"},
	{50000, 50099, "No access point found",
		"The console found no Wi-Fi network. Move closer to the router and check it is on and broadcasting 2.4 GHz.",
		false, "DSi manual 050000-050099"},
	{51000, 51099, "Wi-Fi network name not found",
		"The network name (SSID) saved in the game doesn't match your router. Search for the access point again in the game's Nintendo WFC Settings." + realDSWiFiBefore27,
		false, "DSi manual 051000-051099"},
	{51100, 51199, "Couldn't join the Wi-Fi",
		"Wrong security key, or a security type the console can't use." + realDSWiFiBefore27,
		false, "DSi manual 051100-051199; Nintendo a_id 3145 (51110-51112: key changed)"},
	{51200, 51299, "The Wi-Fi is full",
		"The router has as many devices as it allows. Disconnect one and try again.",
		false, "DSi manual 051200-051299"},
	{51000, 51999, "Couldn't join the Wi-Fi",
		"The console couldn't join your Wi-Fi network: wrong key, security type, or router settings." + realDSWiFiBefore27,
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
}

// UpdateErrorDefaults27 moves unedited rows from the old built-in text to the new one; n = rows changed.
func (s *Store) UpdateErrorDefaults27(ctx context.Context) (n int, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, old := range errorDefaultsBefore27 {
		var cur *ErrorEntry
		for k := range ErrorTable {
			if ErrorTable[k].From == old.From && ErrorTable[k].To == old.To {
				cur = &ErrorTable[k]
			}
		}
		if cur == nil {
			continue
		}
		tag, err := tx.Exec(ctx, `UPDATE error_codes SET title = $3, fix = $4, dns = $5, src = $6
			WHERE from_code = $1 AND to_code = $2 AND edited_by = '' AND title = $7 AND fix = $8`,
			old.From, old.To, cur.Title, cur.Fix, cur.DNS, cur.Src, old.Title, old.Fix)
		if err != nil {
			return 0, err
		}
		n += int(tag.RowsAffected())
	}
	return n, tx.Commit(ctx)
}

// UpdateWiFiTexts (batch 152) moves the rows of codes starting with 5 that nobody edited to the built-in text: batch 53 changed it
// from "Wi-Fi/router problem.", batch 152 changed 52 and batch 193 the open or WEP rule, but the seed never touches a row that exists. n = rows changed.
func (s *Store) UpdateWiFiTexts(ctx context.Context) (n int, err error) {
	for _, e := range ErrorTable {
		if e.From < 50000 || e.To > 59999 {
			continue
		}
		tag, err := s.pool.Exec(ctx, `UPDATE error_codes SET fix = $3, dns = $4, src = $5
			WHERE from_code = $1 AND to_code = $2 AND edited_by = '' AND fix = ANY($6) AND fix <> $3`,
			e.From, e.To, e.Fix, e.DNS, e.Src, []string{"Wi-Fi/router problem.", openWiFiFix193, openWiFiFix})
		if err != nil {
			return n, err
		}
		n += int(tag.RowsAffected())
	}
	return n, nil
}

// UpdatePlazaTexts (batch 164) moves the Team Plaza rows that nobody edited from batch 150's text to the built-in one. n = rows changed.
func (s *Store) UpdatePlazaTexts(ctx context.Context) (int, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE error_codes SET fix = $1 WHERE from_code = ANY($2) AND from_code = to_code AND edited_by = '' AND fix = $3`,
		plazaFix, []int{40455, 40755, 41155}, plazaFix150)
	return int(tag.RowsAffected()), err
}

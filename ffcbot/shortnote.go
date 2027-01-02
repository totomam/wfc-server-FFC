package main

import (
	"context"
	"fmt"
	"log"
	"time"
)

// Missing battles explained (batch 17a, owner): /reports, the /link steps and /profile say plainly which battles show
// up. The game server sends the bot every battle; the bot stores those between two linked players on different
// accounts, and of those it posts the ones of MinSessionS (2 minutes) or more. So /profile can count the short
// sessions against linked players (stored as skipped, never posted); sessions against unlinked players aren't
// stored at all, so they can't be counted.

// ShortNote: the one-line pointer (batch 20: the rule itself lives in /help Battles and reports).
var ShortNote = "Missing a battle? See " + HelpRef(HelpBattles) + "."

// shortWindow: how far back /profile counts short matches.
const shortWindow = 30 * 24 * time.Hour

// ShortCountText: "2 short matches (under 2 minutes) not posted in the last 30 days." ("" for none).
func ShortCountText(n int) string {
	if n <= 0 {
		return ""
	}
	return iconPrefix("ui_timer") + fmt.Sprintf("%s (under 2 minutes) not posted in the last 30 days.", plural(n, "short match", "short matches"))
}

// shortLines: the /profile lines for player id (batch 20: the count only; the pointer is the card's footer).
func (b *Bot) shortLines(ctx context.Context, id string) []string {
	var lines []string
	if b.store == nil || b.cfg().RatingModes && !b.isRanked(ctx, id) { // a Casual player's matches are never posted
		return lines
	}
	n, err := b.store.ShortMatchesSince(ctx, id, b.now().Add(-shortWindow))
	if err != nil {
		log.Printf("short matches of %s: %v", id, err)
	} else if t := ShortCountText(n); t != "" {
		lines = append(lines, t)
	}
	return lines
}

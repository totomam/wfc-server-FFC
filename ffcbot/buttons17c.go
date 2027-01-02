package main

import (
	"strings"

	"github.com/bwmarrin/discordgo"
)

// b17Prefix: every batch 17c button ("x17:<kind>:..."), routed here from onInteraction.
const b17Prefix = "x17:"

func (b *Bot) onB17Button(i *discordgo.InteractionCreate, g *GuildConfig, customID string) {
	rest := strings.TrimPrefix(customID, b17Prefix)
	switch {
	case strings.HasPrefix(rest, "cf:"), strings.HasPrefix(rest, "cx:"):
		b.onCorrectionButton(i, g, customID)
	case strings.HasPrefix(rest, "sj:"), strings.HasPrefix(rest, "sl:"):
		b.onSignupButton(i, g, rest)
	case isConfirm55(rest): // batch 55: confirm55.go
		b.onConfirm55(i, g, rest)
	case isDashboardID(rest):
		b.onDashboardButton(i, g, rest)
	default:
		b.replyEphemeral(i, StaleButtonText)
	}
}

// isDashboardID: a Mod dashboard component (after the x17: prefix). Batch 50: "dh" = the How to mod menu (bot audit
// UX-1: it wasn't routed, so every pick failed).
func isDashboardID(rest string) bool {
	switch rest {
	case "di", "df", "dh":
		return true
	}
	for _, p := range []string{"dd:", "ds:", "dt:", "dr:", "rr:", "rd:"} { // batch 43: rd = "Not theirs"
		if strings.HasPrefix(rest, p) {
			return true
		}
	}
	return false
}

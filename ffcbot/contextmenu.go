package main

import (
	"regexp"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Context menus (batch 17b, owner). Neither reads chat on its own: Discord sends the clicked member or message with
// the interaction, and only when someone picks the menu item.
//   - User menu "View FFC profile": that member's /profile (the same render, cmdProfile), answered privately.
//   - Message menu "Explain FFC error": the error codes (5-6 digit numbers in the error table, and 003-xxxx) in the
//     clicked message, each with its /help explanation, privately; "No error code found in that message." when
//     none. Discord puts the target message in the interaction (data.resolved.messages[target_id]) and includes its
//     content without the message-content intent: "Content of the message a message context menu command is used
//     on" is one of the listed exceptions (developer docs, Gateway > Message Content Intent). The bot keeps nothing.

const (
	ViewProfileMenu  = "View FFC profile"
	ExplainErrorMenu = "Explain FFC error"
	explainMaxCodes  = 3
)

var contextMenus17b = []*discordgo.ApplicationCommand{
	{Type: discordgo.UserApplicationCommand, Name: ViewProfileMenu},
	{Type: discordgo.MessageApplicationCommand, Name: ExplainErrorMenu},
}

// numberRE: a friend code typed in two halves (so neither half counts), a 3DS code (003-2002), else a run of digits (a code
// is a run of 5 or 6, so "123456789012" is not one).
var numberRE = regexp.MustCompile(`\b[0-9]{6}[ -][0-9]{6}\b|\b003-[0-9]{4}\b|[0-9]+`)

// FindErrorCodes: the distinct 5-6 digit numbers and 3DS codes in text that known accepts, in message order, at most max.
func FindErrorCodes(text string, known func(code string) bool, max int) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range numberRE.FindAllString(plainDigits(text), -1) {
		if len(c) < 5 || len(c) > 6 && !(len(c) == 8 && c[3] == '-') || seen[c] || !known(c) {
			continue
		}
		seen[c] = true
		out = append(out, c)
		if len(out) == max {
			break
		}
	}
	return out
}

// ExplainText: the private answer for the codes found in a message.
func ExplainText(text string, explain func(code string) string, known func(code string) bool) string {
	codes := FindErrorCodes(text, known, explainMaxCodes)
	if len(codes) == 0 {
		return "No error code in that message. The bot can't read pictures: select **I have an error code**."
	}
	var parts []string
	for _, c := range codes {
		parts = append(parts, explain(c))
	}
	return truncRunes(strings.Join(parts, "\n\n"), 1990)
}

// onContextMenu: the two menu items; false when the interaction isn't one of them.
func (b *Bot) onContextMenu(i *discordgo.InteractionCreate, g *GuildConfig) bool {
	d := i.ApplicationCommandData()
	switch d.Name {
	case ViewProfileMenu:
		if d.TargetID == "" {
			return true
		}
		// The profile render defers publicly; this menu answers privately, so the answer is deferred privately first
		// and cmdProfile's own defer is skipped (preDefer).
		b.defer_(i, true)
		b.preDefer(i)
		b.cmdProfile(i, g, []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "player", Type: discordgo.ApplicationCommandOptionUser, Value: d.TargetID}})
		return true
	case LookupMenuName: // batch 57 (U17, M10): tools57.go
		b.onLookupMenu(i, g, d.TargetID)
		return true
	case FixMatchMenu: // batch 58 (M20): fix58.go
		b.onFixMenu(i, g, d.TargetID)
		return true
	case ChallengeMenu: // batch 60 (P8): find60.go
		b.onChallengeMenu(i, g, d.TargetID)
		return true
	case ExplainErrorMenu:
		content := ""
		if d.Resolved != nil && d.Resolved.Messages[d.TargetID] != nil {
			content = d.Resolved.Messages[d.TargetID].Content
		}
		cfg := b.cfg()
		table := b.errorTable() // the mods' copy (errorcodes_db.go)
		known := func(c string) bool { _, _, ok := LookupErrorIn(table, c); return ok }
		codes := FindErrorCodes(content, known, explainMaxCodes)
		var comps []discordgo.MessageComponent
		if len(codes) == 0 {
			comps = buttonRow(errorCodeButton())
		}
		for _, c := range codes {
			if comps == nil {
				comps = errorHelpButtons(table, c)
			}
		}
		b.replyEphemeralComps(i, ExplainText(content, func(c string) string { return ErrorTextFor(cfg, table, c) }, known), comps)
		return true
	}
	return false
}

// preDefer marks i as already deferred, so the next defer_ for it does nothing.
func (b *Bot) preDefer(i *discordgo.InteractionCreate) { b.b17.preDeferred.Store(i.ID, true) }

// preDeferred17b: the defer_ hook: true (and forgotten) when i was deferred already.
func (b *Bot) preDeferred17b(i *discordgo.InteractionCreate) bool {
	_, ok := b.b17.preDeferred.LoadAndDelete(i.ID)
	return ok
}

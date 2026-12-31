package main

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Friend-code read-back (batch 17a, owner): /link and the "Link my game" form first show the friend code the way the
// game does ("123456 789012", fmtFC) with Confirm / Edit buttons; only Confirm asks the game server. A code that
// isn't 12 digits is refused at once, without a call. The answer is private wherever it is asked.

const (
	linkModalID = uxPrefix + "lm"
	linkFCField = "fc"
)

// plainDigits: s with the full-width digits of a Japanese keyboard ("１２３") as plain ones.
func plainDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '０' && r <= '９' {
			return r - '０' + '0'
		}
		return r
	}, s)
}

// fcDigits: the digits of a typed friend code or error code.
func fcDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, plainDigits(s))
}

// ReadBack: the read-back card for a typed friend code; ok=false when it isn't 12 digits (text = why, with Try again).
func ReadBack(typed string) (string, []discordgo.MessageComponent, bool) {
	d := fcDigits(typed)
	if len(d) != 12 {
		return linkErrors["bad_friend_code"], buttonRow(linkGameButton("Try again")), false
	}
	if friendCodeTypo(d) {
		return "**There seems to be a typo.**\n# " + fmtFC(d) + "\nCheck every digit in your game, then select **Edit**. Sure it's right? Select **Confirm**.",
			buttonRow(discordgo.Button{Label: "Edit", Style: discordgo.PrimaryButton, CustomID: uxPrefix + "fc:edit:" + d},
				discordgo.Button{Label: "Confirm", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "fc:ok:" + d}), true
	}
	return "**Is this your friend code?**\n# " + fmtFC(d) + "\nCheck it in your game, then select **Confirm**. Wrong? Select **Edit**.",
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Confirm", Style: discordgo.SuccessButton, CustomID: uxPrefix + "fc:ok:" + d},
			discordgo.Button{Label: "Edit", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "fc:edit:" + d},
		}}}, true
}

// linkGameButton: opens the "Link my game" form, like the panel's button.
func linkGameButton(text string) discordgo.MessageComponent {
	return discordgo.Button{Label: text, Style: discordgo.PrimaryButton, CustomID: uxPrefix + "p:link"}
}

func buttonRow(bs ...discordgo.MessageComponent) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: bs}}
}

// LinkFirstText: the answer to a player without a linked game; then = what to do after linking. With linkFirstButtons.
func LinkFirstText(then string) string {
	return "Link your game first: select **Link my game**. Then " + then + "."
}

func linkFirstButtons() []discordgo.MessageComponent {
	return buttonRow(linkGameButton("Link my game"))
}

// linkErrorButtons: the way on from a refused link start for friend code fc ("" = the game server didn't answer).
func linkErrorButtons(code, fc string) []discordgo.MessageComponent {
	switch code {
	case "":
		return buttonRow(discordgo.Button{Label: "Try again", Style: discordgo.PrimaryButton, CustomID: uxPrefix + "fc:ok:" + fc})
	case "unknown_profile":
		return buttonRow(discordgo.Button{Label: "Try again", Style: discordgo.PrimaryButton, CustomID: uxPrefix + "fc:ok:" + fc},
			discordgo.Button{Label: "Edit", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "fc:edit:" + fc}, HelpButton(HelpConnection))
	case "bad_friend_code":
		return buttonRow(discordgo.Button{Label: "Try again", Style: discordgo.PrimaryButton, CustomID: uxPrefix + "fc:edit:" + fc})
	}
	return []discordgo.MessageComponent{}
}

const linkNoAnswerText = "The game server didn't answer. Try again in a minute."

// withoutLinkError: a link card without the error an earlier New code put above it.
func withoutLinkError(text string) string {
	for _, e := range append(slices.Collect(maps.Values(linkErrors)), linkNoAnswerText) {
		ja, _ := jaLines(e)
		text = strings.TrimPrefix(strings.TrimPrefix(text, e+"\n\n"), ja+"\n\n")
	}
	return text
}

// LinkModal: the "Link my game" form (one box: the friend code), prefilled with prev.
func LinkModal(prev string) *discordgo.InteractionResponseData {
	if d := fcDigits(prev); len(d) == 12 {
		prev = fmtFC(d)
	} else {
		prev = ""
	}
	return &discordgo.InteractionResponseData{CustomID: linkModalID, Title: "Link my game",
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{
			CustomID: linkFCField, Label: "Your own friend code in the game (12 digits)", Style: discordgo.TextInputShort,
			Placeholder: "123456 789012", Value: prev, Required: true, MinLength: 12, MaxLength: 20,
		}}}}}
}

// cmdLink: /link friend_code shows the read-back card. It works in any channel (owner: no "please use /link in
// #links"); the answer is private wherever it is used, and the public link post still goes to the links channel when one
// is set (announceLink).
func (b *Bot) cmdLink(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	text, comps, _ := ReadBack(optString(opts, "friend_code"))
	b.replyReadBack(i, text, comps)
}

func (b *Bot) replyReadBack(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) {
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	if err := b.respondPrivate(i, &discordgo.InteractionResponseData{Content: text, Components: comps}); err != nil {
		log.Printf("link read-back: %v", err)
	}
}

// onLinkModal: the "Link my game" form came back: the read-back card.
func (b *Bot) onLinkModal(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ModalSubmitInteractionData) {
	text, comps, _ := ReadBack(ModalValues(d.Components)[linkFCField])
	b.replyReadBack(i, text, comps)
}

// openLinkModal: the "Link my game" form (a modal must be the first answer).
func (b *Bot) openLinkModal(i *discordgo.InteractionCreate, prev string) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal,
		Data: b.sayData(i, LinkModal(prev))}); err != nil {
		log.Printf("link form: %v", err)
	}
}

// onFCButton: "ok:<digits>" (Confirm: start the link) or "edit:<digits>" (the form again) on the read-back card.
// The card is ephemeral, so only its owner sees the buttons.
func (b *Bot) onFCButton(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	act, code, _ := strings.Cut(rest, ":")
	if len(fcDigits(code)) != 12 || fcDigits(code) != code {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	switch act {
	case "edit":
		b.openLinkModal(i, code)
	case "ok":
		// Batch 52 (bot audit B12): the card's buttons go at once, so a second Confirm press during a slow game
		// server can't start a second link challenge.
		if fromEphemeral(i) {
			b.updateComponentMessage(i, "Starting your link…", nil)
		} else {
			b.defer_(i, true)
		}
		b.startLink(i, g, code, "", nil)
	default:
		b.replyEphemeral(i, StaleButtonText)
	}
}

// startLink asks the game server for a link challenge for code and fills in the (deferred) private answer: the
// three steps, or why not. The buttons of the read-back card go. card and buttons ("" = none): the link card New code was
// on. When there is no new code it comes back under the error: its code may be the one being typed in right now.
func (b *Bot) startLink(i *discordgo.InteractionCreate, g *GuildConfig, code, card string, buttons []discordgo.MessageComponent) {
	old, watched := b.dropLinkCard(i) // from here on the end of the old code must not land on the new card
	refuse := func(text, reason string) {
		if card == "" {
			b.editReplyComps(i, text, linkErrorButtons(reason, code))
			return
		}
		text = truncRunes(text+"\n\n"+card, 1990)
		if !watched || !b.showLinkCard(i, old, text, buttons) {
			b.editReplyComps(i, text, buttons)
		}
	}
	user := i.Member.User.ID
	ctx, cancel := b.ctx()
	defer cancel()
	res, err := b.api.LinkStart(ctx, user, code)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && linkErrors[ae.Code] != "" {
			refuse(linkErrors[ae.Code], ae.Code)
			return
		}
		log.Printf("link start: %v", err)
		refuse(linkNoAnswerText, "")
		return
	}
	if res.AlreadyYours {
		text := fmt.Sprintf("**%s** is already linked to you.", escapeName(res.Name))
		if w := b.waitingLine(ctx, i.GuildID, user); w != "" {
			text += "\n" + w
		}
		b.editReplyComps(i, text, LinkedNextButtons(b.cfg().RatingModes)) // batch 56 (P46): what next
		return
	}
	if b.store != nil { // nil in tests without a database
		if err := b.store.AddLinkRequest(ctx, LinkRequest{RequestID: res.RequestID, DiscordID: user, GuildID: i.GuildID, ProfileID: res.ProfileID, CreatedAt: b.now()}); err != nil {
			log.Printf("store link request: %v", err)
		}
		b.event(ctx, EventLinkStarted, 0, i.GuildID)
	}
	text := LinkStepsText(res.Name, res.ChallengeCode)
	if w := b.waitingLine(ctx, i.GuildID, user); w != "" {
		text += "\n" + w
	}
	// Batch 56 (P43, M14): Check again (how long is left, or linked) and New code (when it ran out or was mistyped).
	exp := res.ExpiresAt
	if exp.IsZero() {
		exp = b.now().Add(linkCodeTTL)
	}
	b.showLinkCard(i, linkCard{request: res.RequestID, fc: code}, truncRunes(text, 1990), LinkStepsButtons(user, res.RequestID, exp, res.ChallengeCode, code))
}

package main

import (
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Sign-up buttons (batch 17c, owner-approved): the tournament's bracket post (its announcement) has **Sign up** and
// **Withdraw** while sign-ups are open (only Withdraw during check-in), doing exactly what /tournament join and
// /tournament leave do (same checks, private answers). The buttons go when the tournament starts.

// SignupButtons: the bracket post's buttons for tournament t's state (an empty list removes them). Batch 59: while
// it runs, [My next set] (P34: who, friend code, deadline, the set post; private); before it ends, [Tournament news]
// (P2: opt in or out of the ping when sign-ups open; private). 3 buttons at most (phones).
// withoutSignup: the buttons once sign-ups have closed (Sign up answered "closed").
func withoutSignup(rows []discordgo.MessageComponent) []discordgo.MessageComponent {
	for k, r := range rows {
		row, ok := r.(discordgo.ActionsRow)
		if !ok {
			continue
		}
		var keep []discordgo.MessageComponent
		for _, c := range row.Components {
			if bt, ok := c.(discordgo.Button); !ok || !strings.HasPrefix(bt.CustomID, b17Prefix+"sj:") {
				keep = append(keep, c)
			}
		}
		rows[k] = discordgo.ActionsRow{Components: keep}
	}
	return rows
}

func SignupButtons(t *Tournament) []discordgo.MessageComponent {
	id := strconv.FormatInt(t.ID, 10)
	var bs []discordgo.MessageComponent
	switch t.State {
	case TStateSignup:
		bs = append(bs, discordgo.Button{Label: "Sign up", Style: discordgo.SuccessButton, CustomID: b17Prefix + "sj:" + id})
		fallthrough
	case TStateCheckIn:
		bs = append(bs, discordgo.Button{Label: "Leave", Style: discordgo.SecondaryButton, CustomID: b17Prefix + "sl:" + id})
	case TStateRunning:
		bs = append(bs, discordgo.Button{Label: "My next set", Style: discordgo.PrimaryButton, CustomID: b59Prefix + "ns:" + id})
	}
	if len(bs) == 0 {
		return []discordgo.MessageComponent{}
	}
	bs = append(bs, discordgo.Button{Label: NewsRoleName, Style: discordgo.SecondaryButton, CustomID: b59Prefix + "tn"})
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: bs}}
}

// onSignupButton: "sj:<tournament>" = /tournament join, "sl:<tournament>" = /tournament leave, for the
// tournament of the post only.
func (b *Bot) onSignupButton(i *discordgo.InteractionCreate, g *GuildConfig, rest string) {
	tid, err := strconv.ParseInt(rest[3:], 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText) // Batch 52 (bot audit M14): was no answer
		return
	}
	b.defer_(i, true) // Batch 52 (bot audit T15): before the tournament read (it came before any answer)
	ctx, cancel := b.ctx()
	t, err := b.currentT(ctx, g, tid)
	cancel()
	if err != nil || t == nil || (t.State != TStateSignup && t.State != TStateCheckIn) {
		b.editReply(i, "Sign-ups for this tournament are closed.")
		return
	}
	if rest[:2] == "sj" {
		b.joinDeferred(i, g, tid)
		return
	}
	b.leaveDeferred(i, g, tid)
}
